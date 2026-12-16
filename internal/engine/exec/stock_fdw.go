package exec

import (
	"fmt"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// StockFDWRuntime is the live statement host's stock FDW service; core's
// statementHost implements it.
type StockFDWRuntime interface {
	StockFDWValidate(plan.StockFDWExpr, [2]sqltype.Value) error
}

func (r installedRuntime) EvalStockFDW(n plan.StockFDWExpr) (sqltype.Value, error) {
	c := r.c
	if err := EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	if err := n.ValidateStoredProvider(); err != nil {
		return sqltype.Value{}, err
	}
	captured := n.RoutineReference.(*catalog.Procedure)
	view := preparation.DomainCatalog(c)
	if !preparation.StoredReferenceValid(view, c.RoutineConsumer, n.Ref) {
		return sqltype.Value{}, fmt.Errorf("stuntgres: invalid installed stock FDW reference")
	}
	current, err := routine.ValidateStoredRoutineDescriptor(view, captured)
	if err != nil {
		return sqltype.Value{}, err
	}
	if current.Implementation == extension.StockPostgresFDW {
		err = extension.StockPostgresFDW.ValidateProcedure(view, current)
	} else {
		err = extension.StockFileFDW.ValidateProcedure(view, current)
	}
	if err != nil {
		return sqltype.Value{}, err
	}
	auth, current, err := admitInstalledRoutine(c, captured)
	if err != nil {
		return sqltype.Value{}, err
	}
	if err := auth.Check(access.Requirement{Object: auth.Ref(current.Namespace()), Privileges: authorization.UsagePrivilege}); err != nil {
		return sqltype.Value{}, err
	}
	var values [2]sqltype.Value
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
	body, err := n.EnterRoutine(c, values[:len(n.Args)])
	if err != nil {
		return sqltype.Value{}, err
	}
	defer body.Leave()
	if extension.StockFileFDW.SupportsHandler(current) || extension.StockPostgresFDW.SupportsHandler(current) {
		return sqltype.Value{}, sqlstate.New("0A000", "cannot display a value of type fdw_handler")
	}
	host, ok := c.LiveHost().(StockFDWRuntime)
	if !ok {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing stock FDW statement runtime")
	}
	n.RoutineReference = current
	if err := host.StockFDWValidate(n, values); err != nil {
		return sqltype.Value{}, err
	}
	return sqltype.VoidValue(n.Usage.Type), nil
}
