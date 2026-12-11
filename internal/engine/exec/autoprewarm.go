package exec

import (
	"fmt"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/sqltype"
)

func (r installedRuntime) EvalAutoprewarm(n plan.InstalledAutoprewarmExpr) (sqltype.Value, error) {
	c := r.c
	if err := EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	view, current, err := storedInstalledRoutine(c, n.Procedure, n.CallRoutineReference(), n.Ref, "stuntgres: invalid installed autoprewarm reference")
	if err != nil {
		return sqltype.Value{}, err
	}
	boundary := n.Autoprewarm
	boundary.RoutineReference = current
	if err := extension.ValidateAutoprewarmCall(view, current, boundary); err != nil {
		return sqltype.Value{}, err
	}
	auth, current, err := admitInstalledRoutine(c, n.Procedure)
	if err != nil {
		return sqltype.Value{}, err
	}
	if err := auth.Check(access.Requirement{Object: auth.Ref(current.Address()), Privileges: authorization.ExecutePrivilege, RoutineACLOnly: true}); err != nil {
		return sqltype.Value{}, err
	}
	body, err := n.EnterRoutine(c, nil)
	if err != nil {
		return sqltype.Value{}, err
	}
	defer body.Leave()
	auth, dependencies, err := RoutineInvocationAuthority(c)
	if err != nil {
		return sqltype.Value{}, err
	}
	if err := CheckRecipeRoutineDescriptor(c, auth, dependencies, n.Procedure); err != nil {
		return sqltype.Value{}, err
	}
	current, err = routine.ValidateRoutineDescriptor(auth.Catalog, auth.Roles, n.Procedure)
	if err != nil {
		return sqltype.Value{}, err
	}
	n.Ref, n.Procedure, n.RoutineReference = auth.Ref(current.Address()), current, current
	host := c.LiveHost()
	if host == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing autoprewarm statement runtime")
	}
	count, err := host.Contrib().Autoprewarm(n)
	if err != nil {
		return sqltype.Value{}, err
	}
	if n.Kind == functions.AutoprewarmStart {
		return sqltype.VoidValue(n.Usage.Type), nil
	}
	return sqltype.Integer(n.Usage.Type, count)
}
