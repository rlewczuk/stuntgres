package stored

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
)

func ValidateInstalledAutoprewarm(n plan.InstalledAutoprewarmExpr, v catalog.Read) error {
	_, err := currentAutoprewarmProcedure(n, v)
	return err
}

func currentAutoprewarmProcedure(n plan.InstalledAutoprewarmExpr, v catalog.Read) (*catalog.Procedure, error) {
	if n.Procedure == nil || n.RoutineReference != n.Procedure || n.Ref.Address != n.Procedure.Address() ||
		!ReferenceEpochValid(v, nil, n.Ref) {
		return nil, fmt.Errorf("stuntgres: invalid installed autoprewarm reference")
	}
	proc, err := routine.ValidateStoredRoutineDescriptor(v, n.Procedure)
	if err != nil {
		return nil, err
	}
	call := n.Autoprewarm
	call.RoutineReference = proc
	if err := extension.ValidateAutoprewarmCall(v, proc, call); err != nil {
		return nil, err
	}
	return proc, nil
}
