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

func (r installedRuntime) OpenDblinkQuery(n plan.InstalledDblinkQueryExpr) (expr.SourceCursor, error) {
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
	auth, current, err := admitInstalledCall(c, n.Procedure, n.CallRoutineReference(), n.Ref, "stuntgres: invalid installed dblink query reference",
		func(view catalog.Read, current *catalog.Procedure) error {
			boundary := n.DblinkQuery
			boundary.RoutineReference = current
			return extension.ValidateDblinkQueryCall(view, current, boundary)
		})
	if err != nil {
		return expr.SourceCursor{}, err
	}
	if err := auth.Check(access.Requirement{Object: auth.Ref(current.Namespace()), Privileges: authorization.UsagePrivilege}); err != nil {
		return expr.SourceCursor{}, err
	}
	shape := n.ResultUsage().Type
	var values [3]sqltype.Value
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
	rows, err := host.DblinkQuery(n, values, auth.State.CurrentUser, c.FunctionInput())
	if err != nil {
		return expr.SourceCursor{}, err
	}
	return expr.OwnedSource(shape, rows), nil
}
