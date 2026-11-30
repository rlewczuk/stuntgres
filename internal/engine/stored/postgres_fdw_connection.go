package stored

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
)

func currentPostgresFDWConnectionProcedure(n plan.PostgresFDWConnectionExpr, view catalog.Read) (*catalog.Procedure, error) {
	if err := n.ValidateStoredProvider(); err != nil {
		return nil, err
	}
	if view.CatalogOwner() == nil || n.Ref.Domain() != view.CatalogOwner().Domain {
		return nil, fmt.Errorf("stuntgres: invalid installed postgres_fdw connection reference")
	}
	current, err := routine.ValidateStoredRoutineDescriptor(view, n.RoutineReference.(*catalog.Procedure))
	if err != nil {
		return nil, err
	}
	operation, err := extension.StockPostgresFDW.ConnectionOperation(view, current)
	if err != nil {
		return nil, err
	}
	if operation != n.Operation {
		return nil, fmt.Errorf("stuntgres: mismatched installed postgres_fdw connection operation")
	}
	return current, nil
}
