package regobj

import (
	"context"
	"slices"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

type OperatorInput struct {
	types     TypeInput
	path      []ids.ObjectAddress
	groups    exec.OperatorGroups
	qualified *[]ids.ObjectAddress
	operands  *[]catalog.ExpressionDependency
}

// NewOperatorInput returns the regoper and regoperator resolver: operand
// types resolve through types, operator names on path over the operator
// groups of the types' catalog.
func NewOperatorInput(types TypeInput, path []ids.ObjectAddress) OperatorInput {
	return OperatorInput{types: types, path: path, groups: CollectOperatorGroups(types.capture.Authority.View.Catalog)}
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
func (r OperatorInput) candidates(text string) ([]*catalog.Operator, error) {
	raw, err := parser.ParseRegclassName(text)
	if err != nil {
		return nil, sqlstate.SoftInputError(sqlstate.New("42602", "invalid name syntax"))
	}
	parts := raw.Parts
	names := make([]string, len(parts))
	for i, p := range parts {
		names[i] = p.Text
	}
	spelling := strings.Join(names, ".")
	if len(parts) > 3 {
		return nil, sqlstate.New("42601", "improper qualified name (too many dotted names): "+spelling)
	}
	if len(parts) == 3 {
		if parts[0].Text != r.types.capture.Database {
			return nil, sqlstate.New("0A000", "cross-database references are not implemented: "+spelling)
		}
		parts = parts[1:]
	}
	path := r.path
	if len(parts) == 2 {
		a := r.types.capture.Authority
		ns := a.View.Catalog.NameAddress(ids.NameKey{ClassID: ids.NamespaceClassID, Name: parts[0].Text})
		if parts[0].Text == "pg_temp" {
			ns = r.types.capture.Temporary
		}
		if ns == (ids.ObjectAddress{}) {
			return nil, nil
		}
		if err := a.View.CanUse(a.Environment, a.View.Ref(ns)); err != nil {
			return nil, err
		}
		if r.qualified != nil && !slices.Contains(*r.qualified, ns) {
			*r.qualified = append(*r.qualified, ns)
		}
		path = []ids.ObjectAddress{ns}
	}
	return VisibleOperators(r.groups, path, parts[len(parts)-1].Text), nil
}
func (r OperatorInput) ResolveRegoper(ctx context.Context, text string) (uint32, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if n, ok, err := r.numeric(ctx, text); ok {
		return n, err
	}
	candidates, err := r.candidates(text)
	if err != nil {
		return 0, err
	}
	if len(candidates) == 0 {
		return 0, sqlstate.SoftInputError(sqlstate.New("42883", "operator does not exist: "+text))
	}
	if len(candidates) > 1 {
		return 0, sqlstate.SoftInputError(sqlstate.New("42725", "more than one operator named "+text))
	}
	return uint32(candidates[0].Address().ObjectID), nil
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
	candidates, err := r.candidates(name)
	if err != nil {
		return 0, err
	}
	for _, d := range candidates {
		if d.Left == oids[0] && d.Right == oids[1] {
			return uint32(d.Address().ObjectID), nil
		}
	}
	return 0, sqlstate.SoftInputError(sqlstate.New("42883", "operator does not exist: "+text))
}
