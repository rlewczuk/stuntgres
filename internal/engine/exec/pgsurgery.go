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

// PgsurgeryRuntime is the live statement host's pg_surgery service; core's
// statementHost implements it.
type PgsurgeryRuntime interface {
	Pgsurgery(n plan.InstalledPgsurgeryExpr, oid uint32, tids sqltype.Value) error
}

func (r installedRuntime) EvalPgsurgery(n plan.InstalledPgsurgeryExpr) (sqltype.Value, error) {
	c := r.c
	if err := EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	// The initialization receipt belongs to the selected expression, not the
	// current descriptor substituted below for the physical surgery kernel.
	info := n.Info
	auth, current, err := admitInstalledCall(c, n.Procedure, n.CallRoutineReference(), n.Ref, "stuntgres: invalid installed pg_surgery reference",
		func(view catalog.Read, current *catalog.Procedure) error {
			boundary := n.Pgsurgery
			boundary.RoutineReference = current
			return extension.ValidatePgsurgeryCall(view, current, boundary)
		})
	if err != nil {
		return sqltype.Value{}, err
	}
	if err := auth.Check(access.Requirement{Object: auth.Ref(current.Namespace()), Privileges: authorization.UsagePrivilege}); err != nil {
		return sqltype.Value{}, err
	}
	n.Ref.Epoch = auth.Catalog.Epoch()
	n.Procedure, n.RoutineReference = current, current
	var values [2]sqltype.Value
	null := false
	for slot := range values {
		i := slot
		if n.Slots[0] == 1 {
			i = 1 - slot
		}
		value, err := n.Args[i].Eval(c)
		if err != nil {
			return sqltype.Value{}, err
		}
		values[n.Slots[i]] = value
		null = null || value.IsNull()
	}
	if null {
		return sqltype.Null(n.Usage.Type), nil
	}
	// STRICT suppresses actual fmgr entry, not the earlier executor execute
	// admission. Surgery itself owns target/method/owner checks and effects;
	// it is not a SQL UPDATE and has no executor table-write hook.
	body, err := info.EnterRoutine(c, values[:])
	if err != nil {
		return sqltype.Value{}, err
	}
	defer body.Leave()
	oid, err := values[0].ClassOID()
	if err != nil {
		return sqltype.Value{}, err
	}
	host, ok := c.LiveHost().(PgsurgeryRuntime)
	if !ok {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing pg_surgery statement runtime")
	}
	if err := host.Pgsurgery(n, oid, values[1]); err != nil {
		return sqltype.Value{}, err
	}
	return sqltype.VoidValue(n.Usage.Type), nil
}
