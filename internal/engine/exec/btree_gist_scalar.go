package exec

import (
	"fmt"

	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func (r installedRuntime) EvalInstalledBtreeGiST(n plan.InstalledBtreeGiSTExpr) (result sqltype.Value, err error) {
	c := r.c
	if err := EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	view := preparation.DomainCatalog(c)
	if !preparation.StoredReferenceValid(view, c.RoutineConsumer, n.Ref) {
		return sqltype.Value{}, fmt.Errorf("stuntgres: invalid installed btree_gist scalar reference")
	}
	captured, err := routine.ExpressionRoutineDescriptor(n)
	if err != nil {
		return sqltype.Value{}, err
	}
	current, signature, err := routine.ValidateBtreeGiSTScalarCall(view, n.Ref, captured, n.ResultUsage(), n.Args)
	if err != nil {
		return sqltype.Value{}, err
	}
	for i := range signature.Arity {
		if c.FunctionLiteralNull(n.Args[i]) {
			return sqltype.Null(signature.Result), nil
		}
	}
	var values [2]sqltype.Value
	null := false
	for i := range signature.Arity {
		values[i], err = n.Args[i].Eval(c)
		if err != nil {
			return sqltype.Value{}, err
		}
		null = null || values[i].IsNull()
	}
	if null {
		return sqltype.Null(signature.Result), nil
	}
	if current.Configuration != nil || current.SecurityDefiner {
		host := c.LiveHost()
		if host == nil {
			return sqltype.Value{}, fmt.Errorf("stuntgres: configured btree_gist scalar requires serial invocation")
		}
		leave, err := host.EnterNativeRoutineConfiguration(current)
		if err != nil {
			return sqltype.Value{}, err
		}
		defer func() { err = leave(err) }()
	}
	body, err := n.EnterRoutine(c, values[:signature.Arity])
	if err != nil {
		return sqltype.Value{}, err
	}
	defer body.Leave()
	switch signature.Symbol {
	case "gbtreekey_in":
		// A direct SQL call has only cstring, not the type-I/O parameter
		// supplied when the same declaration is called by a type conversion.
		return sqltype.Value{}, sqlstate.New("0A000", "cannot accept a value of type ???")
	case "gbtreekey_out":
		_, err := signature.Input.OutputEnteredTypeIO(c.Context, values[0], c.Output)
		return sqltype.Value{}, err
	case "gist_translate_cmptype_btree":
		return sqltype.BtreeGiSTTranslateComparison(signature.Result, values[0])
	default:
		return sqltype.BtreeGiSTDistance(signature.Result, values[0], values[1])
	}
}
