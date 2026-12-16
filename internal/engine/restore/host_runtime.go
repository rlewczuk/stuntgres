package restore

import (
	"context"
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/hostroutine"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
)

func (r *restoreRun) decodeRestoreHostRequirement(comment string, _ parser.Position) (bool, error) {
	requirement, recognized, err := hostroutine.DecodeRequirement(comment)
	if err != nil || !recognized {
		return recognized, err
	}
	if r.prerequisites.hostRequirements[requirement.Provider] {
		return true, fmt.Errorf("stuntgres: duplicate host runtime prerequisite")
	}
	if err = hostroutine.ValidateRequirement(requirement, r.stage.Catalog.HostRuntimes); err != nil {
		return true, err
	}
	if r.prerequisites.hostRequirements == nil {
		r.prerequisites.hostRequirements = make(map[string]bool)
	}
	r.prerequisites.hostRequirements[requirement.Provider] = true
	return true, nil
}
func (r *restoreRun) finishRestoreHostRequirements(ctx context.Context, _ *session.Operation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(r.prerequisites.hostRequirements) != 0 && (r.prerequisites.hostAbsences == nil || !r.prerequisites.hostAbsences.applied) {
		return fmt.Errorf("stuntgres: unconsumed host pair absence boundary")
	}
	for _, descriptor := range r.stage.Catalog.Current().UnseededDescriptors() {
		var runtime *hostroutine.Runtime
		switch d := descriptor.(type) {
		case *catalog.Language:
			runtime = d.Host
		case *catalog.Transform:
			runtime = d.Runtime
		case *catalog.Procedure:
			runtime = d.HostHandler
			if d.Host != nil {
				runtime = d.Host.Program.Runtime()
			}
			if d.HostConversion != nil {
				runtime = d.HostConversion.Token.Runtime()
			}
		}
		if procedure, ok := descriptor.(*catalog.Procedure); ok && procedure.Host != nil && runtime != nil && !r.prerequisites.hostRequirements[runtime.Provider()] {
			return fmt.Errorf("stuntgres: missing host runtime prerequisite")
		}
	}
	return nil
}
