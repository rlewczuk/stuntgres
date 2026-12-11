package exec

import (
	"fmt"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

func (r installedRuntime) EvalDblinkConnection(n plan.InstalledDblinkConnectionExpr) (sqltype.Value, error) {
	c := r.c
	if err := EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	view, current, err := storedInstalledRoutine(c, n.Procedure, n.CallRoutineReference(), n.Ref, "stuntgres: invalid installed dblink reference")
	if err != nil {
		return sqltype.Value{}, err
	}
	boundary := n.DblinkConnection
	boundary.RoutineReference = current
	if err := extension.ValidateDblinkConnectionCall(view, current, boundary); err != nil {
		return sqltype.Value{}, err
	}
	auth, current, err := admitInstalledRoutine(c, n.Procedure)
	if err != nil {
		return sqltype.Value{}, err
	}
	if err := auth.Check(access.Requirement{Object: auth.Ref(current.Namespace()), Privileges: authorization.UsagePrivilege}); err != nil {
		return sqltype.Value{}, err
	}
	var values [3]sqltype.Value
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
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing dblink statement runtime")
	}
	return host.Contrib().DblinkConnection(n, values, auth.State.CurrentUser)
}
