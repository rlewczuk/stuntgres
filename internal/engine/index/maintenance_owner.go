package index

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
)

// MaintenanceHost runs work over view as the owner of parent, in a
// security-restricted operation with the maintenance search path.
type MaintenanceHost interface {
	WithMaintenanceOwnerOver(view catalog.Read, parent *catalog.Relation, work func(*exec.Context) error) error
}

// asMaintenanceOwner runs the evaluation of a heap's index expressions as the
// owner of that heap, as PostgreSQL's index_build does. Without a live host no
// user routine can run, so work keeps the given evaluation. Evaluating as the
// caller instead is never an option.
func asMaintenanceOwner(evaluation *exec.Context, parent *catalog.Relation, work func(*exec.Context) error) error {
	host := evaluation.LiveHost()
	if host == nil {
		return work(evaluation)
	}
	owner, ok := host.(MaintenanceHost)
	if !ok {
		return fmt.Errorf("stuntgres: index build host %T has no owner environment", host)
	}
	return owner.WithMaintenanceOwnerOver(evaluation.Catalog, parent, func(local *exec.Context) error {
		local.Context, local.Output = evaluation.Context, evaluation.Output
		return work(local)
	})
}
