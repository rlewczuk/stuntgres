package exec

import (
	"fmt"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

func (r installedRuntime) EvalDblinkConnection(n plan.InstalledDblinkConnectionExpr) (sqltype.Value, error) {
	c := r.c
	if err := EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	auth, current, err := admitInstalledCall(c, n.Procedure, n.CallRoutineReference(), n.Ref, "stuntgres: invalid installed dblink reference",
		func(view catalog.Read, current *catalog.Procedure) error {
			boundary := n.DblinkConnection
			boundary.RoutineReference = current
			return extension.ValidateDblinkConnectionCall(view, current, boundary)
		})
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
	host, ok := c.LiveHost().(DblinkRuntime)
	if !ok {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing dblink statement runtime")
	}
	return host.DblinkConnection(n, values, auth.State.CurrentUser)
}
