package stored

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/plan"
)

func ValidateInstalledDblinkNotify(n plan.InstalledDblinkNotifyExpr, view catalog.Read) error {
	if n.Procedure == nil || n.RoutineReference != n.Procedure || !ReferenceEpochValid(view, nil, n.Ref) {
		return fmt.Errorf("stuntgres: invalid stored dblink_get_notify reference")
	}
	current, _, err := currentInstalledProcedure(view, n.Ref, n.Procedure)
	if err != nil {
		return err
	}
	call := n.DblinkNotify
	call.RoutineReference = current
	return extension.ValidateDblinkNotifyCall(view, current, call)
}
