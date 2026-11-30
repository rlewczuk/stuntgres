package stored

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
)

func ValidateInstalledDblinkQuery(n plan.InstalledDblinkQueryExpr, view catalog.Read) error {
	if n.Procedure == nil || n.Ref.Address != n.Procedure.Address() || n.Ref.Address.SubID != 0 ||
		!ReferenceEpochValid(view, nil, n.Ref) || n.RoutineReference != n.Procedure {
		return fmt.Errorf("stuntgres: invalid installed dblink query capture")
	}
	p, err := routine.ValidateStoredRoutineDescriptor(view, n.Procedure)
	if err != nil {
		return err
	}
	call := n.DblinkQuery
	call.RoutineReference = p
	return extension.ValidateDblinkQueryCall(view, p, call)
}
