package stored

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
)

func ValidateInstalledBtreeGiST(n plan.InstalledBtreeGiSTExpr, view catalog.Read) error {
	_, err := currentBtreeGiSTProcedure(n, view)
	return err
}

func currentBtreeGiSTProcedure(n plan.InstalledBtreeGiSTExpr, view catalog.Read) (*catalog.Procedure, error) {
	captured, err := routine.ExpressionRoutineDescriptor(n)
	if err != nil {
		return nil, err
	}
	current, _, err := routine.ValidateBtreeGiSTScalarCall(view, n.Ref, captured, n.ResultUsage(), n.Args)
	return current, err
}
