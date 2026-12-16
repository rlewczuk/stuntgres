package exec

import (
	"fmt"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

func (r installedRuntime) EvalDblinkAsync(n plan.InstalledDblinkAsyncExpr) (sqltype.Value, error) {
	c := r.c
	if err := EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	auth, current, err := admitInstalledCall(c, n.Procedure, n.CallRoutineReference(), n.Ref, "stuntgres: invalid installed dblink async reference",
		func(view catalog.Read, current *catalog.Procedure) error {
			boundary := n.DblinkAsync
			boundary.RoutineReference = current
			return extension.ValidateDblinkAsyncCall(view, current, boundary)
		})
	if err != nil {
		return sqltype.Value{}, err
	}
	if err := auth.Check(access.Requirement{Object: auth.Ref(current.Namespace()), Privileges: authorization.UsagePrivilege}); err != nil {
		return sqltype.Value{}, err
	}
	var values [2]sqltype.Value
	null := false
	for i, child := range n.Children() {
		values[i], err = child.Eval(c)
		if err != nil {
			return sqltype.Value{}, err
		}
		null = null || values[i].IsNull()
	}
	if null {
		return sqltype.Null(n.Usage.Type), nil
	}
	body, err := n.EnterRoutine(c, values[:n.Count])
	if err != nil {
		return sqltype.Value{}, err
	}
	defer body.Leave()
	n.Ref.Epoch = auth.Catalog.Epoch()
	n.Procedure, n.RoutineReference = current, current
	host, ok := c.LiveHost().(DblinkRuntime)
	if !ok {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing dblink statement runtime")
	}
	return host.DblinkAsync(n, values, auth.State.CurrentUser)
}

func (r installedRuntime) OpenDblinkGetResult(n plan.InstalledDblinkGetResultExpr) (expr.SourceCursor, error) {
	c := r.c
	if err := EvaluationContext(c); err != nil {
		return expr.SourceCursor{}, err
	}
	if recipe := n.RoutineRecipeReference; recipe != nil && (!c.RoutineGraft || c.RoutineGraftSource != recipe) || recipe == nil && c.RoutineGraft {
		local := *c
		if err := SelectExpressionRecipe(&local, recipe); err != nil {
			return expr.SourceCursor{}, err
		}
		c = &local
	}
	auth, current, err := admitInstalledCall(c, n.Procedure, n.CallRoutineReference(), n.Ref, "stuntgres: invalid installed dblink_get_result reference",
		func(view catalog.Read, current *catalog.Procedure) error {
			boundary := n.DblinkGetResult
			boundary.RoutineReference = current
			return extension.ValidateDblinkGetResultCall(view, current, boundary)
		})
	if err != nil {
		return expr.SourceCursor{}, err
	}
	if err := auth.Check(access.Requirement{Object: auth.Ref(current.Namespace()), Privileges: authorization.UsagePrivilege}); err != nil {
		return expr.SourceCursor{}, err
	}
	shape := n.ResultUsage().Type
	var values [2]sqltype.Value
	children := n.Children()
	null := false
	for i, child := range children {
		values[i], err = child.Eval(c)
		if err != nil {
			return expr.SourceCursor{}, err
		}
		null = null || values[i].IsNull()
	}
	if null {
		return expr.OwnedSource(shape, nil), nil
	}
	body, err := n.EnterRoutine(c, values[:len(children)])
	if err != nil {
		return expr.SourceCursor{}, err
	}
	defer body.Leave()
	n.Ref.Epoch = auth.Catalog.Epoch()
	n.Procedure, n.RoutineReference = current, current
	host, ok := c.LiveHost().(DblinkRuntime)
	if !ok {
		return expr.SourceCursor{}, fmt.Errorf("stuntgres: missing dblink statement runtime")
	}
	rows, err := host.DblinkGetResult(n, values, auth.State.CurrentUser, c.FunctionInput())
	if err != nil {
		return expr.SourceCursor{}, err
	}
	return expr.OwnedSource(shape, rows), nil
}
