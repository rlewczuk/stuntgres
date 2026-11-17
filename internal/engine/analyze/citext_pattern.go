package analyze

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func (b *Binder) bindSelectedCitextPattern(raw parser.FunctionExpr, selected sqlCallableSelection, symbol string) (expr.Expr, error) {
	p := selected.Procedure
	view := selected.auth.ReadCatalog()
	if err := extension.StockCitext.ValidateProcedure(view, p); err != nil {
		return nil, err
	}
	if err := functions.ValidateCallSyntax(b, raw); err != nil {
		return nil, err
	}
	if err := functions.CallDecorationError(raw); err != nil {
		return nil, err
	}
	if len(raw.Args) != 2 || len(selected.Inputs) != 2 || len(raw.ArgNames) != 0 || raw.Variadic {
		return nil, b.functionSignatureError(raw)
	}
	var args [2]expr.Expr
	properties := expr.Properties{Volatility: expr.Immutable}
	for i := range args {
		args[i] = selected.args[i]
		if args[i] == nil {
			operand, err := b.comparisonOperand(raw.Args[i])
			if err != nil {
				return nil, err
			}
			args[i], err = b.CoerceConditional(operand, selected.Inputs[i], "function")
			if err != nil {
				return nil, err
			}
		}
		properties = expr.MergeProperties(properties, args[i].Properties())
	}
	kind := uint8(len(extension.CitextPatternNames))
	for i, name := range extension.CitextPatternNames {
		if name == symbol {
			kind = uint8(i)
			break
		}
	}
	if kind >= 4 {
		return nil, fmt.Errorf("stuntgres: invalid citext pattern operation")
	}
	input, err := b.comparisonInfo(args[0], args[1])
	if err != nil {
		return nil, err
	}
	result := b.Type(sqltype.Bool)
	comparison, err := sqltype.BindCitextPattern(
		kind,
		args[0].ResultUsage(),
		args[1].ResultUsage(),
		result.Usage(),
		b.Type(sqltype.Text).Usage(),
		input.Usage.Collation,
		input.CollationConflict,
	)
	if err != nil {
		return nil, err
	}
	info := b.Info(result.Usage(), raw.Pos, properties)
	info.RoutineReference = p
	ref := view.CatalogOwner().Domain.Ref(view.Epoch(), p.Address())
	b.dependency(ref, p.Revision())
	return plan.CitextPatternExpr{
		Info:          info,
		Ref:           ref,
		Args:          args,
		Pattern:       comparison,
		Text:          b.Type(sqltype.Text).Usage(),
		Kind:          kind,
		Namespace:     view.Get(p.Namespace()).Name(),
		Collation:     input.Usage.Collation,
		Indeterminate: input.CollationConflict,
	}, nil
}
