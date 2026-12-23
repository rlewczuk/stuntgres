package analyze

import (
	"fmt"
	"strconv"
	"strings"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

func (b *Binder) plLocal(names []string, pos parser.Position) (expr.Expr, bool, error) {
	if b.PL == nil {
		return nil, false, nil
	}
	f := b.PL
	for count := len(names); count > 0; count-- {
		slot, ok := f.Program.Lookup(names[:count], f.Scopes)
		if !ok {
			continue
		}
		variable := f.Program.Variables[slot]
		value := f.Values[slot]
		if value.Type() == nil {
			d := sqlstate.New("55000", fmt.Sprintf("record %q is not assigned yet", variable.Name))
			d.Detail = "The tuple structure of a not-yet-assigned record is indeterminate."
			return nil, true, &proc.PLDatumAccessError{Err: d}
		}
		usage := f.Usage(slot)
		if variable.Record {
			usage = value.Type().Usage()
		}
		source := plan.PLLocalSource{Kind: plan.PLVariableSource, Slot: slot}
		if variable.Record && count < len(names) {
			source.Kind, source.Field = plan.PLRecordFieldSource, names[count]
		}
		var node expr.Expr = plan.PLLocalExpr{
			Info:   b.Info(usage, pos, expr.Properties{ParameterDependent: true}),
			Value:  value,
			Source: source,
		}
		for _, field := range names[count:] {
			typ := node.ResultUsage().Type.BaseType()
			found := false
			if typ.IsComposite() {
				for i := range typ.CompositeLen() {
					if typ.CompositeMember(i).Name == field {
						found = true
						break
					}
				}
			}
			if !found {
				return nil, true, sqlstate.New("42703", fmt.Sprintf("record %q has no field %q", variable.Name, field))
			}
			var err error
			node, err = b.SelectCompositeField(node, field, pos)
			if err != nil {
				return nil, true, err
			}
		}
		if b.Consumer.CallArguments && len(names)-count <= 1 {
			target := proc.PLTarget{Slot: slot}
			if count < len(names) {
				field := parser.Identifier{Text: names[count], Pos: pos}
				target.Steps = []parser.TargetStep{{Field: &field}}
			}
			b.plDatums = append(b.plDatums, plCallDatum{node: node, target: target})
		}
		return node, true, nil
	}
	return nil, false, nil
}

func (b *Binder) plParameter(raw parser.ParameterExpr) (expr.Expr, error) {
	if raw.Number >= 0 {
		node, found, err := b.plLocal([]string{"$" + strconv.Itoa(raw.Number)}, raw.Pos)
		if found || err != nil {
			return node, err
		}
	}
	return nil, expr.ErrorAt("42P02", fmt.Sprintf("there is no parameter $%d", raw.Number), raw.Pos)
}

func (b *Binder) Column(raw parser.ColumnExpr) (expr.Expr, error) {
	if b.PL == nil {
		return b.column(raw)
	}
	for _, part := range raw.Name.Parts {
		if !strings.ContainsRune(part.Text, 0) {
			continue
		}
		slot, valid := b.PL.Program.SearchSlot(part.Text)
		if len(raw.Name.Parts) != 1 || !valid || slot >= len(b.PL.Searches) {
			return nil, fmt.Errorf("stuntgres: invalid private PL search binding")
		}
		search := b.PL.Searches[slot]
		if !search.Usage.Valid() || search.Value.Type() != search.Usage.Type {
			return nil, fmt.Errorf("stuntgres: inactive private PL search binding")
		}
		return plan.PLLocalExpr{
			Info:   b.Info(search.Usage, raw.Pos, expr.Properties{ParameterDependent: true}),
			Value:  search.Value,
			Source: plan.PLLocalSource{Kind: plan.PLSearchSource, Slot: slot},
		}, nil
	}
	names := make([]string, len(raw.Name.Parts))
	for i, p := range raw.Name.Parts {
		names[i] = p.Text
	}
	local, found, localErr := b.plLocal(names, raw.Pos)
	column, err := b.column(raw)
	if !found {
		return column, err
	}
	if err == nil {
		d := expr.ErrorAt("42702", fmt.Sprintf("column reference %q is ambiguous", names[len(names)-1]), raw.Pos).(*sqlstate.Error)
		d.Detail = "It could refer to either a PL/pgSQL variable or a table column."
		return nil, d
	}
	if diagnostic, ok := err.(*sqlstate.Error); !ok || diagnostic.Code != "42703" && diagnostic.Code != "42P01" {
		return nil, err
	}
	return local, localErr
}
