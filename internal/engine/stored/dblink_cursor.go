package stored

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
)

func ValidateInstalledDblinkCursor(n plan.InstalledDblinkCursorExpr, view catalog.Read) error {
	if !ReferenceEpochValid(view, nil, n.Ref) {
		return fmt.Errorf("stuntgres: invalid installed dblink cursor reference")
	}
	p, _, err := currentInstalledProcedure(view, n.Ref, n.Procedure)
	if err != nil {
		return err
	}
	if n.CallRoutineReference() != n.Procedure || extension.DblinkProviderOf(p) != extension.StockDblink {
		return fmt.Errorf("stuntgres: invalid installed dblink cursor carrier")
	}
	boundary := n.DblinkCursor
	boundary.RoutineReference = p
	return extension.ValidateDblinkCursorCall(view, p, boundary)
}

func ValidateInstalledDblinkFetch(n plan.InstalledDblinkFetchExpr, view catalog.Read) error {
	if n.Procedure == nil || n.Ref.Address != n.Procedure.Address() || n.Ref.Address.SubID != 0 ||
		!ReferenceEpochValid(view, nil, n.Ref) || n.RoutineReference != n.Procedure {
		return fmt.Errorf("stuntgres: invalid installed dblink_fetch capture")
	}
	p, err := routine.ValidateStoredRoutineDescriptor(view, n.Procedure)
	if err != nil {
		return err
	}
	call := n.DblinkFetch
	call.RoutineReference = p
	return extension.ValidateDblinkFetchCall(view, p, call)
}
