package stored

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
)

func ValidateInstalledSegInterval(n plan.InstalledSegIntervalExpr, view catalog.Read) error {
	_, err := currentSegIntervalProcedure(n, view)
	return err
}

func currentSegIntervalProcedure(n plan.InstalledSegIntervalExpr, view catalog.Read) (*catalog.Procedure, error) {
	captured, err := routine.ExpressionRoutineDescriptor(n)
	if err != nil {
		return nil, err
	}
	if captured == nil || captured != n.Procedure {
		return nil, fmt.Errorf("stuntgres: invalid stored seg interval carrier")
	}
	current, symbol, err := currentInstalledProcedure(view, n.Ref, captured)
	if err != nil {
		return nil, err
	}
	if symbol != n.Plan.Operation().Routine() {
		return nil, fmt.Errorf("stuntgres: invalid stored seg interval operation")
	}
	// Validate current installation authority without grafting it onto the
	// original executable carrier, reference, or captured recipe.
	boundary := functions.SegInterval{
		Info: expr.Info{Usage: n.ResultUsage(), RoutineReference: current},
		Plan: n.Plan,
		Args: n.Args,
	}
	if err := extension.ValidateSegIntervalCall(view, current, boundary); err != nil {
		return nil, err
	}
	if err := extension.StockSeg.ValidateProcedure(view, current); err != nil {
		return nil, err
	}
	return current, nil
}
