package rolecmds

import (
	"fmt"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/role"
	"stuntgres/internal/parser"
)

// statisticsOwnershipPlan is the captured target of one statistics ownership change.
type statisticsOwnershipPlan struct {
	host      RoleHost
	address   ids.ObjectAddress
	original  catalog.Descriptor
	namespace catalog.Descriptor
	base      catalog.Read
	target    authorization.PrincipalRef
}

// planStatisticsOwnershipLocked resolves the target and captures its authority.
// Engine.Mu is held on entry and on return.
func planStatisticsOwnershipLocked(scope *core.StatementScope, s *parser.AlterOwner, name string, identity bool) (statisticsOwnershipPlan, error) {
	e := scope.Engine()
	var plan statisticsOwnershipPlan
	auth, err := e.AuthorizationLocked(scope.Op)
	if err != nil {
		return plan, err
	}
	host := newRoleHost(e, scope.Op, nil)
	change, err := role.PlanStatisticsOwnership(host, auth, s, name, identity)
	if err != nil {
		return plan, err
	}
	address := change.Address
	if change.Object != nil {
		address = change.Object.Address()
	}
	original := auth.Catalog.Get(address)
	base := auth.Catalog
	namespace := base.Get(original.Namespace())
	plan = statisticsOwnershipPlan{
		host:      host,
		address:   address,
		original:  original,
		namespace: namespace,
		base:      base,
		target:    change.Target,
	}
	return plan, nil
}

// stageStatisticsOwnershipLocked rechecks live authority against the captured
// plan and stages the ownership change. Engine.Mu is held on entry and on return.
func stageStatisticsOwnershipLocked(scope *core.StatementScope, s *parser.AlterOwner, name string, identity bool, plan statisticsOwnershipPlan) (*core.CatalogStage, error) {
	e := scope.Engine()
	auth, err := e.AuthorizationLocked(scope.Op)
	if err == nil &&
		(auth.Catalog.Domain() != plan.base.Domain() ||
			auth.Catalog.Epoch() != plan.base.Epoch() ||
			auth.Catalog.NameAddress(catalog.DescriptorNameKey(plan.original)) != plan.address ||
			auth.Catalog.Get(plan.address) == nil ||
			auth.Catalog.Get(plan.address).Namespace() != plan.original.Namespace() ||
			plan.namespace == nil ||
			auth.Catalog.NameAddress(catalog.DescriptorNameKey(plan.namespace)) != plan.namespace.Address()) {
		err = ids.ErrCatalogReplaced
	}
	var change role.OwnerChange
	if err == nil {
		change, err = role.PlanStatisticsOwnership(plan.host, auth, s, name, identity)
	}
	if err == nil && change.Target != plan.target {
		err = ids.ErrCatalogReplaced
	}
	if err == nil {
		current := change.Address
		if change.Object != nil {
			current = change.Object.Address()
		}
		if current != plan.address {
			err = ids.ErrCatalogReplaced
		}
	}
	if err != nil {
		return nil, err
	}
	if change.Object == nil {
		scope.RecordDDLCommand("ALTER STATISTICS", plan.address)
		return nil, nil
	}
	stage := core.OwnershipStage(e, auth, scope.Op)
	err = role.StageOwnership(stage, change.Object, change.Target)
	return stage, err
}

// Capture under Mu, wait without Mu, then recheck live authority against the
// original generation/name/namespace and recipient. Never adopt a successor.
func executeStatisticsOwnership(scope *core.StatementScope, s *parser.AlterOwner, name string, identity bool, count int) (core.Result, error) {
	e := scope.Engine()
	if count != 0 {
		return core.Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	e.Mu.Lock()
	plan, err := planStatisticsOwnershipLocked(scope, s, name, identity)
	e.Mu.Unlock()
	if err != nil {
		return core.Result{}, err
	}
	ref := e.Catalog.Domain.Ref(plan.base.Epoch(), plan.address)
	if err = scope.AcquireCatalogResource(lock.Resource{ObjectRef: ref}, lock.AccessExclusive); err != nil {
		return core.Result{}, err
	}
	// Statistics have no relation-ownership companions. Ordinary publication
	// admits their real definition dependencies and principal/namespace fences.
	e.Mu.Lock()
	stage, err := stageStatisticsOwnershipLocked(scope, s, name, identity, plan)
	e.Mu.Unlock()
	if stage == nil {
		if err != nil {
			return core.Result{}, err
		}
		scope.CompleteUtility()
		return core.Result{}, scope.Op.Context().Err()
	}
	scope.ReleaseReplacementRead()
	if err != nil {
		e.DiscardCatalogStage(stage)
		return core.Result{}, err
	}
	stage.RecordDDLCommand("ALTER STATISTICS", plan.address)
	return core.PublishOwnership(scope, stage)
}
