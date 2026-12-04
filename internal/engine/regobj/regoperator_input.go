package regobj

import (
	"context"
	"slices"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

type OperatorInput struct {
	types     TypeInput
	path      []ids.ObjectAddress
	qualified *[]ids.ObjectAddress
	operands  *[]catalog.ExpressionDependency
}

// NewOperatorInput captures the operand type resolver and operator path.
// Operator membership is consulted only when a name is requested.
func NewOperatorInput(types TypeInput, path []ids.ObjectAddress) OperatorInput {
	return OperatorInput{types: types, path: path}
}

func (r OperatorInput) OperatorParameter(slot int, empty bool) sqltype.OperatorResolver {
	r.types = r.types.RegtypeParameter(slot, empty).(TypeInput)
	return r
}
func (r OperatorInput) numeric(ctx context.Context, text string) (uint32, bool, error) {
	if len(text) == 0 {
		return 0, false, nil
	}
	for i := range text {
		if text[i] < '0' || text[i] > '9' {
			return 0, false, nil
		}
	}
	oid, _ := r.types.capture.Authority.View.Catalog.LookupType(sqltype.Oid)
	v, err := oid.Input(ctx, text, -1)
	if err != nil {
		return 0, true, err
	}
	n, err := v.OID()
	return n, true, err
}

// lookup returns the first exact ordered signature, or the sole visible
// signature when operands is nil. A second distinct signature is ambiguous.
func (r OperatorInput) lookup(text string, operands *[2]ids.OID) (operator *catalog.Operator, ambiguous bool, err error) {
	raw, err := parser.ParseRegclassName(text)
	if err != nil {
		return nil, false, sqlstate.SoftInputError(sqlstate.New("42602", "invalid name syntax"))
	}
	parts := raw.Parts
	names := make([]string, len(parts))
	for i, p := range parts {
		names[i] = p.Text
	}
	spelling := strings.Join(names, ".")
	if len(parts) > 3 {
		return nil, false, sqlstate.New("42601", "improper qualified name (too many dotted names): "+spelling)
	}
	if len(parts) == 3 {
		if parts[0].Text != r.types.capture.Database {
			return nil, false, sqlstate.New("0A000", "cross-database references are not implemented: "+spelling)
		}
		parts = parts[1:]
	}
	a := r.types.capture.Authority
	view := a.View.Catalog
	path := r.path
	if len(parts) == 2 {
		ns := view.NameAddress(ids.NameKey{ClassID: ids.NamespaceClassID, Name: parts[0].Text})
		if parts[0].Text == "pg_temp" {
			ns = r.types.capture.Temporary
		}
		if ns == (ids.ObjectAddress{}) {
			return nil, false, nil
		}
		if err := a.View.CanUse(a.Environment, a.View.Ref(ns)); err != nil {
			return nil, false, err
		}
		if r.qualified != nil && !slices.Contains(*r.qualified, ns) {
			*r.qualified = append(*r.qualified, ns)
		}
		path = []ids.ObjectAddress{ns}
	}
	buckets := view.State().OperatorNames().Buckets
	key := catalog.OperatorNameKey{Name: parts[len(parts)-1].Text}
	var first *catalog.Operator
	for _, ns := range path {
		key.Namespace = ns
		for _, address := range buckets[key] {
			d := view.MustOperator(address)
			if operands != nil {
				if d.Left == operands[0] && d.Right == operands[1] {
					return d, false, nil
				}
				continue
			}
			if first == nil {
				first = d
			} else if d.Left != first.Left || d.Right != first.Right {
				return nil, true, nil
			}
		}
	}
	return first, false, nil
}
func (r OperatorInput) ResolveRegoper(ctx context.Context, text string) (uint32, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if n, ok, err := r.numeric(ctx, text); ok {
		return n, err
	}
	operator, ambiguous, err := r.lookup(text, nil)
	if err != nil {
		return 0, err
	}
	if ambiguous {
		return 0, sqlstate.SoftInputError(sqlstate.New("42725", "more than one operator named "+text))
	}
	if operator == nil {
		return 0, sqlstate.SoftInputError(sqlstate.New("42883", "operator does not exist: "+text))
	}
	return uint32(operator.Address().ObjectID), nil
}
func (r OperatorInput) ResolveRegoperator(ctx context.Context, text string) (uint32, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if n, ok, err := r.numeric(ctx, text); ok {
		return n, err
	}
	var name string
	var oids [2]ids.OID
	count := 0
	types := r.types
	types.qualified = r.qualified
	types.resolved = r.operands
	err := parser.ParseRegOperatorSignature(text, func(raw string) error {
		name = raw
		// Split syntax precedes the right delimiter; semantic namespace checks
		// still follow resolution of every operand.
		if _, err := parser.ParseRegclassName(name); err != nil {
			return sqlstate.SoftInputError(sqlstate.New("42602", "invalid name syntax"))
		}
		return nil
	}, func(arg string) error {
		var id uint32
		if !strings.EqualFold(arg, "NONE") {
			var err error
			id, err = types.resolveTypeName(ctx, arg)
			if err != nil {
				return err
			}
		}
		// PostgreSQL resolves even the first over-limit operand before checking
		// FUNC_MAX_ARGS. Only the first two identities are needed for lookup.
		if count >= 100 {
			return sqlstate.SoftInputError(sqlstate.New("54023", "too many arguments"))
		}
		if count < len(oids) {
			oids[count] = ids.OID(id)
		}
		count++
		return nil
	})
	if err != nil {
		return 0, err
	}
	if count != 2 {
		d := &sqlstate.Error{
			Severity:            "ERROR",
			SeverityUnlocalized: "ERROR",
			Code:                "54023",
			Message:             "too many arguments",
			Hint:                "Provide two argument types for operator.",
		}
		if count == 1 {
			d.Code = "42P02"
			d.Message = "missing argument"
			d.Hint = "Use NONE to denote the missing argument of a unary operator."
		}
		return 0, sqlstate.SoftInputError(d)
	}
	operator, _, err := r.lookup(name, &oids)
	if err != nil {
		return 0, err
	}
	if operator != nil {
		return uint32(operator.Address().ObjectID), nil
	}
	return 0, sqlstate.SoftInputError(sqlstate.New("42883", "operator does not exist: "+text))
}
