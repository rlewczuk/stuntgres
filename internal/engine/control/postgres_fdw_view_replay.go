package control

import (
	"slices"
	"strconv"
	"strings"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

type viewRoutineReplay struct {
	before, after string
	parked        []ids.ObjectAddress
}

// A defaulted overload can tie even a fully typed, qualified call. Isolate
// stock members when replaying a captured stock or ordinary overload. The
// detached catalog lets the existing renderer follow the temporary names
// without renaming ordinary routines or changing the source catalog.
func postgresFDWViewReplay(view catalog.Read, definition *stored.View) (catalog.Read, viewRoutineReplay, error) {
	var ambiguous []*catalog.Procedure
	for _, ref := range definition.RoutineRefs() {
		p, ok := view.Procedure(ref.Address)
		if !ok {
			continue
		}
		bucket := view.State().ProceduresNamed(p.Namespace(), p.Name())
		if len(bucket) < 2 {
			continue
		}
		if p.Implementation == extension.StockPostgresFDW && p.Foreign == nil {
			if postgresFDWReplayAmbiguous(view, p, bucket) && !slices.Contains(ambiguous, p) {
				ambiguous = append(ambiguous, p)
			}
			continue
		}
		// An ordinary call retains its written argument/default shape. Keep
		// every stock sibling out of that name bucket for this declaration.
		for _, address := range bucket {
			other, ok := view.Procedure(address)
			if ok && other.Implementation == extension.StockPostgresFDW && other.Foreign == nil &&
				!slices.Contains(ambiguous, other) {
				ambiguous = append(ambiguous, other)
			}
		}
	}
	if len(ambiguous) == 0 {
		return view, viewRoutineReplay{}, nil
	}
	slices.SortFunc(ambiguous, func(a, b *catalog.Procedure) int {
		if order := strings.Compare(view.MustNamespace(a.Namespace()).Name(), view.MustNamespace(b.Namespace()).Name()); order != 0 {
			return order
		}
		if order := strings.Compare(a.Name(), b.Name()); order != 0 {
			return order
		}
		return strings.Compare(string(a.Signature), string(b.Signature))
	})
	candidate := catalog.NewCandidate(view)
	var before, after strings.Builder
	serial := 0
	parked := make([]ids.ObjectAddress, 0, len(ambiguous))
	for _, p := range ambiguous {
		if _, err := extension.StockPostgresFDW.ConnectionOperation(view, p); err != nil {
			return view, viewRoutineReplay{}, err
		}
		parked = append(parked, p.Address())
		next := *p
		for {
			serial++
			next.ObjectName = "__stuntgres_fdw_view_" + strconv.Itoa(serial)
			if len(view.State().ProceduresNamed(p.Namespace(), next.Name())) == 0 &&
				view.NameAddress(ids.NameKey{ClassID: ids.TypeClassID, Namespace: p.Namespace(), Name: next.Name()}) == (ids.ObjectAddress{}) {
				break
			}
		}
		if err := candidate.Replace(&next); err != nil {
			return view, viewRoutineReplay{}, err
		}
		qualified := catalog.QuoteIdentifier(view.MustNamespace(p.Namespace()).Name()) + "."
		var args strings.Builder
		regobj.WriteRoutineArguments(&args, view, nil, nil, p.Signature, false)
		alter := "(" + args.String() + ") RENAME TO "
		label, alias := catalog.QuoteIdentifier(p.Name()), catalog.QuoteIdentifier(next.Name())
		before.WriteString("ALTER FUNCTION " + qualified + label + alter + alias + ";\n")
		after.WriteString("ALTER FUNCTION " + qualified + alias + alter + label + ";\n")
	}
	return view.WithState(candidate.State()), viewRoutineReplay{before: before.String(), after: after.String(), parked: parked}, nil
}

func postgresFDWReplayAmbiguous(view catalog.Read, p *catalog.Procedure, bucket []ids.ObjectAddress) bool {
	// SelectDumpSQL writes all inputs positionally, including the list's
	// explicit boolean default. Only identical supplied inputs can tie that
	// exact match, and a fixed declaration beats a variadic expansion.
	var call parser.FunctionExpr
	var input [1]parser.Expr
	if p.Signature != "" {
		call.Args = input[:]
	}
	target, ok := analyze.SQLCallableShape(view, nil, p, call)
	if !ok {
		return false
	}
	for _, address := range bucket {
		if address == p.Address() {
			continue
		}
		other, ok := view.Procedure(address)
		if !ok {
			continue
		}
		shape, ok := analyze.SQLCallableShape(view, nil, other, call)
		if ok && !shape.Variadic && slices.EqualFunc(target.Inputs, shape.Inputs, func(a, b sqltype.Usage) bool { return a.Type == b.Type }) {
			return true
		}
	}
	return false
}
