package exec

import (
	"fmt"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

// PgstattupleRuntime is the live statement host's pgstattuple service; core's
// statementHost implements it.
type PgstattupleRuntime interface {
	Pgstattuple(n plan.InstalledPgstattupleExpr, input sqltype.Value) (storage.HeapStatistics, error)
	PgstattupleStats(n plan.InstalledPgstattupleStatsExpr, input sqltype.Value) ([8]int64, [2]float64, error)
}

func (r installedRuntime) EvalPgstattuple(n plan.InstalledPgstattupleExpr) (sqltype.Value, error) {
	c := r.c
	original := n.Info
	if err := EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	auth, current, err := admitInstalledCall(c, n.Procedure, n.CallRoutineReference(), n.Ref, "stuntgres: invalid installed pgstattuple reference",
		func(view catalog.Read, current *catalog.Procedure) error {
			boundary := n.Pgstattuple
			boundary.RoutineReference = current
			return extension.ValidatePgstattupleCall(view, current, boundary)
		})
	if err != nil {
		return sqltype.Value{}, err
	}
	if err := auth.Check(access.Requirement{Object: auth.Ref(current.Namespace()), Privileges: authorization.UsagePrivilege}); err != nil {
		return sqltype.Value{}, err
	}
	n.Ref.Epoch = auth.Catalog.Epoch()
	n.Procedure, n.RoutineReference = current, current
	value, err := n.Args[0].Eval(c)
	if err != nil {
		return sqltype.Value{}, err
	}
	if value.IsNull() {
		return sqltype.Null(n.Usage.Type), nil
	}
	body, err := original.EnterRoutine(c, []sqltype.Value{value})
	if err != nil {
		return sqltype.Value{}, err
	}
	defer body.Leave()
	host, ok := c.LiveHost().(PgstattupleRuntime)
	if !ok {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing pgstattuple statement runtime")
	}
	stats, err := host.Pgstattuple(n, value)
	if err != nil {
		return sqltype.Value{}, err
	}
	d := n.Usage.Type
	if n.Kind == functions.HeapStatisticsPages {
		return sqltype.Integer(d, stats.TableLen/8192)
	}
	integers := [...]int64{stats.TableLen, stats.TupleCount, stats.TupleLen, stats.DeadCount, stats.DeadLen, stats.FreeSpace}
	floats := [...]float64{stats.TuplePercent, stats.DeadPercent, stats.FreePercent}
	fields := make([]sqltype.Value, d.CompositeLen())
	intSlots := [...]int{0, 1, 2, 4, 5, 7}
	floatSlots := [...]int{3, 6, 8}
	if n.Kind == functions.HeapStatisticsApprox {
		intSlots = [...]int{0, 2, 3, 5, 6, 8}
		floatSlots = [...]int{4, 7, 9}
		fields[1], err = sqltype.Float(d.CompositeMember(1).Usage.Type, stats.ScannedPercent)
		if err != nil {
			return sqltype.Value{}, err
		}
	}
	for i, slot := range intSlots {
		fields[slot], err = sqltype.Integer(d.CompositeMember(slot).Usage.Type, integers[i])
		if err != nil {
			return sqltype.Value{}, err
		}
	}
	for i, slot := range floatSlots {
		fields[slot], err = sqltype.Float(d.CompositeMember(slot).Usage.Type, floats[i])
		if err != nil {
			return sqltype.Value{}, err
		}
	}
	return sqltype.OwnedCompositeValue(d, fields)
}
