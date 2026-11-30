package analyze

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func (b *Binder) finishPostgresFDWConnectionCall(raw parser.FunctionExpr, selected sqlCallableSelection) (expr.Expr, error) {
	p := selected.Procedure
	view := selected.auth.ReadCatalog()
	operation, err := extension.StockPostgresFDW.ConnectionOperation(view, p)
	if err != nil {
		return nil, err
	}
	if err := functions.ValidateCallSyntax(b, raw); err != nil {
		return nil, err
	}
	if err := functions.CallDecorationError(raw); err != nil {
		return nil, err
	}
	args, defaulted := selected.args, false
	var usage sqltype.Usage
	if operation == catalog.PostgresFDWList {
		if b.Params.ExecuteParameters {
			return nil, expr.ErrorAt("0A000", "set-returning functions are not allowed in EXECUTE parameters", raw.Pos)
		}
		if err := b.AdmitSetReturning(raw.Pos); err != nil {
			return nil, err
		}
		if len(args) == 0 {
			recipe := p.LiteralDefaults.At(0) // ConnectionOperation authenticated the typed false default.
			value := sqltype.Boolean(b.Type(sqltype.ID(recipe.SourceType)), false)
			args, defaulted = []expr.Expr{b.Literal(value, raw.Pos)}, true
		}
		outputs := p.OutputDeclaration()
		members := make([]sqltype.CompositeMember, outputs.Len())
		for i := range members {
			members[i] = sqltype.CompositeMember{
				Attribute: int32(i + 1),
				Name:      outputs.Name(outputs.Inputs() + i),
				Usage:     b.Type(sqltype.ID(outputs.Type(i))).Usage(),
			}
		}
		shape, err := sqltype.RecordShape(members)
		if err != nil {
			return nil, err
		}
		usage = shape.Usage()
	} else {
		usage = b.Type(sqltype.ID(p.Result)).Usage()
	}
	info := b.Info(usage, raw.Pos, selected.properties)
	info.RoutineReference = p
	ref := view.CatalogOwner().Domain.Ref(view.Epoch(), p.Address())
	b.dependency(ref, p.Revision())
	node := plan.PostgresFDWConnectionExpr{Info: info, Ref: ref, Operation: operation, Args: args, Defaulted: defaulted}
	return node, node.ValidateStoredProvider()
}
