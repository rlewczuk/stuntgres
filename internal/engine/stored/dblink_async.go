package stored

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
)

func ValidateInstalledDblinkAsync(n plan.InstalledDblinkAsyncExpr, view catalog.Read) error {
	if !ReferenceEpochValid(view, nil, n.Ref) {
		return fmt.Errorf("stuntgres: invalid installed dblink async reference")
	}
	p, _, err := currentInstalledProcedure(view, n.Ref, n.Procedure)
	if err != nil {
		return err
	}
	if n.CallRoutineReference() != n.Procedure || extension.DblinkProviderOf(p) != extension.StockDblink {
		return fmt.Errorf("stuntgres: invalid installed dblink async carrier")
	}
	boundary := n.DblinkAsync
	boundary.RoutineReference = p
	return extension.ValidateDblinkAsyncCall(view, p, boundary)
}

func ValidateInstalledDblinkGetResult(n plan.InstalledDblinkGetResultExpr, view catalog.Read) error {
	if n.Procedure == nil || n.Ref.Address != n.Procedure.Address() || n.Ref.Address.SubID != 0 ||
		!ReferenceEpochValid(view, nil, n.Ref) || n.RoutineReference != n.Procedure {
		return fmt.Errorf("stuntgres: invalid installed dblink_get_result capture")
	}
	p, err := routine.ValidateStoredRoutineDescriptor(view, n.Procedure)
	if err != nil {
		return err
	}
	call := n.DblinkGetResult
	call.RoutineReference = p
	return extension.ValidateDblinkGetResultCall(view, p, call)
}
