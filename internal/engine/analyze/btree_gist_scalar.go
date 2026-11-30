package analyze

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/parser"
)

func (b *Binder) finishBtreeGiSTScalarCall(raw parser.FunctionExpr, selected sqlCallableSelection, freezeSyntax bool) (expr.Expr, error) {
	if err := functions.ValidateCallSyntax(b, raw); err != nil {
		return nil, err
	}
	if err := functions.CallDecorationError(raw); err != nil {
		return nil, err
	}
	node, symbol, err := b.bindBtreeGiSTScalar(selected.auth.ReadCatalog(), selected.Procedure, selected.args, raw.Pos, selected.properties)
	if err != nil {
		return nil, err
	}
	if freezeSyntax {
		frozen := raw
		frozen.StoredProviderRoutine, frozen.StoredProviderSymbol = true, symbol
		if b.Stored.Syntax == nil {
			b.Stored.Syntax = make(map[storedExpressionSyntaxKey]parser.Expr)
		}
		b.Stored.Syntax[b.storedExpressionSyntaxKey(raw)] = frozen
	}
	return node, nil
}

// The named call and an operator's already-selected oprcode use the same
// installed declaration admission. Neither this binder nor the operator needs
// to look up the procedure's presentation name.
func (b *Binder) bindBtreeGiSTScalar(view catalog.Read, p *catalog.Procedure, operands []expr.Expr, pos parser.Position, properties expr.Properties) (expr.Expr, string, error) {
	signature, err := routine.ResolveBtreeGiSTScalar(view, p)
	if err != nil {
		return nil, "", err
	}
	if len(operands) != signature.Arity {
		return nil, "", fmt.Errorf("stuntgres: invalid installed btree_gist scalar arity")
	}
	var args [2]expr.Expr
	copy(args[:], operands)
	info := b.Info(signature.Result.Usage(), pos, properties)
	if err := signature.ValidateOperands(info.Usage, args); err != nil {
		return nil, "", err
	}
	if err := b.captureNativeDeclarationBody(p); err != nil {
		return nil, "", err
	}
	info.RoutineReference = p
	ref := view.CatalogOwner().Domain.Ref(view.Epoch(), p.Address())
	b.dependency(ref, p.Revision())
	return plan.InstalledBtreeGiSTExpr{Info: info, Ref: ref, Args: args}, signature.Symbol, nil
}
