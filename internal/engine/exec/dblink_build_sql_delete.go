package exec

import (
	"fmt"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

func (r installedRuntime) EvalDblinkBuildSQLDelete(n plan.InstalledDblinkBuildSQLDeleteExpr) (sqltype.Value, error) {
	c := r.c
	if err := EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	view, current, err := storedInstalledRoutine(c, n.Procedure, n.CallRoutineReference(), n.Ref, "stuntgres: invalid installed dblink reference")
	if err != nil {
		return sqltype.Value{}, err
	}
	boundary := n.DblinkBuildSQLDelete
	boundary.RoutineReference = current
	if err := extension.ValidateDblinkBuildSQLDeleteCall(view, current, boundary); err != nil {
		return sqltype.Value{}, err
	}
	auth, current, err := admitInstalledRoutine(c, n.Procedure)
	if err != nil {
		return sqltype.Value{}, err
	}
	if err := auth.Check(access.Requirement{Object: auth.Ref(current.Namespace()), Privileges: authorization.UsagePrivilege}); err != nil {
		return sqltype.Value{}, err
	}
	var values [4]sqltype.Value
	null := false
	for i, child := range n.Args {
		values[i], err = child.Eval(c)
		if err != nil {
			return sqltype.Value{}, err
		}
		null = null || values[i].IsNull()
	}
	if null {
		return sqltype.Null(n.Usage.Type), nil
	}
	body, err := n.EnterRoutine(c, values[:])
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
	text, err := host.Contrib().DblinkBuildSQLDelete(n, values)
	if err != nil {
		return sqltype.Value{}, err
	}
	return sqltype.String(n.Usage.Type, text), nil
}
