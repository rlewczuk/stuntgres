package partitioncmds

import (
	"fmt"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/tablecmds"
	"stuntgres/internal/parser"
)

// AttachPartitionAndUnlock runs ALTER TABLE ... ATTACH PARTITION.
//
// Engine.mu is held on entry and consumed on every return. The parent SUE grant
// is already admitted. All bound/provider work and manager waits run unlocked.
func AttachPartitionAndUnlock(
	scope *core.StatementScope,
	auth core.AuthorizationView,
	raw *parser.AlterTableAttachPartition,
	count int,
) (core.Result, error) {
	e := scope.Engine()
	op := scope.Op
	fail := func(err error) (core.Result, error) { e.Mu.Unlock(); return core.Result{}, err }
	if count != 0 {
		return fail(fmt.Errorf("stuntgres: got %d arguments, want 0", count))
	}
	if scope.LockedRef.Domain() == nil {
		return tablecmds.SkipMissingRelationAndUnlock(scope, raw.Name.Parts[len(raw.Name.Parts)-1].Text, true)
	}
	parent := scope.LockedDescriptor.(*catalog.Relation)
	if err := partition.CheckAttachTarget(parent); err != nil {
		return fail(err)
	}
	lookupAuth, err := e.PartitionAttachAuthorization(op, auth)
	if err != nil {
		return fail(err)
	}
	if err = partitionAttachName(e, lookupAuth, raw.Name, scope.LockedRef); err != nil {
		return fail(err)
	}
	stage := e.BeginAuthorizedCatalogStage(auth, op.Session)
	bound, err := partition.PrepareBounds(parent, raw.Bound)
	if err != nil {
		e.DiscardCatalogStage(stage)
		return fail(err)
	}
	pending := &tablecmds.PendingPartitionDefinition{Definition: partition.Definition{Parent: parent, Bound: bound, Raw: raw.Bound}, Stage: stage, Auth: auth}
	e.Mu.Unlock()
	defer func() { e.DiscardCatalogStage(pending.Stage) }()
	ctx := scope.ActivateRuntime(op.Context())
	if bound.DefaultBound {
		if err = partition.EvaluateBounds(ctx, &pending.Definition, nil, nil); err != nil {
			return core.Result{}, err
		}
	} else {
		evaluation := exec.Context{EvalStatement: exec.EvalStatement{Context: ctx, Host: core.HostOf(scope), Input: scope.Input, Output: scope.Output}}
		if err = partition.EvaluateBounds(ctx, &pending.Definition, tablecmds.PartitionBoundBinder{Scope: scope, Pending: pending}, &evaluation); err != nil {
			return core.Result{}, err
		}
	}
	// PostgreSQL demands incumbent DEFAULT AX before candidate AX. Its proof
	// can elide descendant admission; candidate descendants always receive AX.
	var defaultScans []partition.AttachScan
	if !bound.DefaultBound && parent.Partition.DefaultChild != (ids.ObjectAddress{}) {
		ref := e.Catalog.Domain.Ref(auth.Catalog.Epoch(), parent.Partition.DefaultChild)
		if err = scope.AcquirePartitionLock(ref, lock.AccessExclusive); err != nil {
			return core.Result{}, err
		}
		catalog, root, err := partitionAttachRelation(scope, ref)
		if err != nil {
			return core.Result{}, err
		}
		defaultScans, err = partition.AttachFrontier(scope.Op.Context(), scope.Input, catalog, parent, root, bound, true, lockPartitionAttachChild(scope))
		if err != nil {
			return core.Result{}, err
		}
	}
	e.Mu.Lock()
	candidate, auth, err := resolveAttachCandidateLocked(e, op, raw)
	e.Mu.Unlock()
	if err != nil {
		return core.Result{}, err
	}
	if err = scope.AcquirePartitionLock(candidate, lock.AccessExclusive); err != nil {
		return core.Result{}, err
	}
	catalog, child, err := partitionAttachRelation(scope, candidate)
	if err != nil {
		return core.Result{}, err
	}
	if err = partition.AttachEligibility(catalog, parent, child); err != nil {
		return core.Result{}, err
	}
	if err = scope.AcquirePartitionDescendants(candidate, lock.AccessExclusive); err != nil {
		return core.Result{}, err
	}
	catalog, _, err = partitionAttachRelation(scope, candidate)
	if err != nil {
		return core.Result{}, err
	}
	if current, ok := catalog.Relation(parent.Address()); !ok || current != parent {
		return core.Result{}, ids.ErrCatalogReplaced
	}
	if err = lockAttachForeignKeys(scope, catalog, parent); err != nil {
		return core.Result{}, err
	}

	// Capture the actual grant-time catalog, not the pre-wait index/provider set.
	// Evaluated datums survive this refresh and are never transformed twice.
	e.Mu.Lock()
	auth, stage, child, err = restageAttachLocked(scope, raw, parent, candidate, pending)
	e.Mu.Unlock()
	if err != nil {
		return core.Result{}, err
	}
	if err = partition.AttachEligibility(auth.Catalog, parent, child); err != nil {
		return core.Result{}, err
	}
	next, err := partition.AttachSchema(scope.Op.Context(), auth.Catalog, parent, child)
	if err != nil {
		return core.Result{}, err
	}
	pending.Child = next
	if err = partition.ValidateBounds(scope.Op.Context(), scope.Input, &pending.Definition); err != nil {
		return core.Result{}, err
	}
	if err = partition.CheckDefaultConflict(auth.Catalog, parent, bound, child.Name(), raw.Bound.Pos); err != nil {
		return core.Result{}, err
	}
	if !bound.DefaultBound {
		if err = partition.CheckOverlap(scope.Op.Context(), scope.Input, pending.Stage.Base, &pending.Definition); err != nil {
			return core.Result{}, err
		}
	}
	candidateScans, err := partition.AttachFrontier(scope.Op.Context(), scope.Input, auth.Catalog, parent, child, bound, false, nil)
	if err != nil {
		return core.Result{}, err
	}
	jobs := append(defaultScans, candidateScans...)
	if err = partitionAttachCapture(scope, stage, auth.Catalog, child, jobs); err != nil {
		return core.Result{}, err
	}
	scanContext := scope.ActivateRuntime(scope.Op.Context())
	evaluation := exec.Context{EvalStatement: exec.EvalStatement{Context: scanContext, Host: core.HostOf(scope), Input: scope.Input, Output: scope.Output}}
	if err = partition.ValidateAttachRows(scanContext, &evaluation, scope.PartitionsOrZero().ValidationView, auth.Catalog, parent, bound, jobs); err != nil {
		return core.Result{}, err
	}
	changed, next, err := partition.AttachDescriptors(parent, next, bound)
	if err != nil {
		return core.Result{}, err
	}
	if err = stage.Replace(changed); err != nil {
		return core.Result{}, err
	}
	if err = stage.Replace(next); err != nil {
		return core.Result{}, err
	}
	e.Mu.Lock()
	h := tablecmds.NewTableHost(e, op, stage)
	err = partition.StageIndexChildren(h, auth, parent, child.Address(), true)
	var checks []table.ForeignKeyCheck
	if err == nil {
		stagedParent := stage.StageRead().MustRelation(parent.Address())
		if err = table.StagePartitionForeignKeyChild(h, stagedParent, child.Address()); err == nil {
			stagedLeaf := stage.StageRead().MustRelation(child.Address())
			checks = table.PartitionForeignKeyAttachChecks(stagedParent, stagedLeaf)
		}
	}
	e.Mu.Unlock()
	if err != nil {
		return core.Result{}, err
	}
	if err = scope.AcquireDefinitionProviders(stage); err != nil {
		return core.Result{}, err
	}
	if len(checks) != 0 {
		if err = tablecmds.ValidateForeignKeys(scope, stage.StageRead(), checks); err != nil {
			return core.Result{}, err
		}
	}
	if _, err = e.ValidateCatalogStage(op.Context(), stage); err != nil {
		return core.Result{}, err
	}
	stage.RecordDDLCommand("ALTER TABLE", parent.Address())
	// The canonical overlay builds real populated key roots before returning;
	// implicit Finish and explicit COMMIT/savepoints own their publication.
	err = e.StageCatalogOverlay(scope, stage, scope.PendingCatalog().Clone())
	return core.Result{}, err
}

// resolveAttachCandidateLocked is the lock window of AttachPartitionAndUnlock.
// Engine.Mu is held on entry and on every return.
func resolveAttachCandidateLocked(e *core.Engine, op *session.Operation, raw *parser.AlterTableAttachPartition) (ids.ObjectRef, core.AuthorizationView, error) {
	var auth core.AuthorizationView
	var lookupAuth core.AuthorizationView
	var err error
	auth, err = e.StatementAuthorizationLocked(op, raw)
	if err != nil {
		return ids.ObjectRef{}, auth, err
	}
	lookupAuth, err = e.PartitionAttachAuthorization(op, auth)
	if err != nil {
		return ids.ObjectRef{}, auth, err
	}
	candidate, err := e.ResolveRelationReference(lookupAuth, raw.Partition, true)
	if err == nil {
		err = lookupAuth.Check(access.Requirement{Object: candidate, OwnerOnly: true, OwnerNoun: "table"})
	}
	return candidate, auth, err
}

// restageAttachLocked reauthorizes ATTACH PARTITION at grant time, rechecks
// both names, ownership and the parent, and replaces the pending definition's
// stage with one begun on the current catalog, which it returns.
// Engine.Mu is held on entry and on every return.
func restageAttachLocked(
	scope *core.StatementScope,
	raw *parser.AlterTableAttachPartition,
	parent *catalog.Relation,
	candidate ids.ObjectRef,
	pending *tablecmds.PendingPartitionDefinition,
) (core.AuthorizationView, *core.CatalogStage, *catalog.Relation, error) {
	e := scope.Engine()
	op := scope.Op
	auth, err := e.StatementAuthorizationLocked(op, raw)
	var lookupAuth core.AuthorizationView
	if err == nil {
		lookupAuth, err = e.PartitionAttachAuthorization(op, auth)
	}
	if err == nil {
		err = partitionAttachName(e, lookupAuth, raw.Name, scope.LockedRef)
	}
	if err == nil {
		err = partitionAttachName(e, lookupAuth, raw.Partition, candidate)
	}
	if err == nil {
		err = lookupAuth.Check(access.Requirement{Object: scope.LockedRef, OwnerOnly: true, OwnerNoun: "table"})
	}
	if err == nil {
		err = lookupAuth.Check(access.Requirement{Object: candidate, OwnerOnly: true, OwnerNoun: "table"})
	}
	if err == nil {
		err = scope.ValidateLockedRelation()
	}
	if err != nil {
		return core.AuthorizationView{}, nil, nil, err
	}
	if auth.Catalog.Get(parent.Address()) != parent {
		return core.AuthorizationView{}, nil, nil, ids.ErrCatalogReplaced
	}
	child := auth.Catalog.MustRelation(candidate.Address)
	e.DiscardCatalogStage(pending.Stage)
	stage := e.BeginAuthorizedCatalogStage(auth, op.Session)
	stage.Indexes().Output = scope.Output
	pending.Stage, pending.Auth, pending.Child = stage, auth, child
	for address := range scope.PartitionRelations {
		stage.DomainBases = append(stage.DomainBases, auth.Catalog.Get(address))
	}
	stage.DomainBases = append(stage.DomainBases, parent, child)
	return auth, stage, child, nil
}

func partitionAttachName(e *core.Engine, auth core.AuthorizationView, name parser.ObjectName, held ids.ObjectRef) error {
	current, err := e.ResolveRelationReference(auth, name, true)
	if err != nil || current != held {
		return ids.ErrCatalogReplaced
	}
	return nil
}

func partitionAttachRelation(scope *core.StatementScope, ref ids.ObjectRef) (catalog.Read, *catalog.Relation, error) {
	e := scope.Engine()
	e.Mu.Lock()
	defer e.Mu.Unlock()
	view := e.PrivateCatalogLocked(scope.PendingCatalog())
	d, ok := view.Relation(ref.Address)
	if !ok || ref.Domain() != e.Catalog.Domain || ref.Epoch != view.Epoch() || ref.Epoch != scope.TxRef.Epoch() {
		return catalog.Read{}, nil, ids.ErrCatalogReplaced
	}
	return view, d, nil
}
