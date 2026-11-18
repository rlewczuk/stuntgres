package partitioncmds

import (
	"fmt"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/tablecmds"
	"stuntgres/internal/parser"
)

// DetachPartitionAndUnlock dispatches ordinary, concurrent and FINALIZE execution.
// Engine.Mu is consumed on every return. Admission owns parent AX for ordinary
// detach and SUE for the phase-aware modes; all subsequent waits run unlocked.
func DetachPartitionAndUnlock(
	e *core.Engine,
	scope *core.StatementScope,
	op *session.Operation,
	auth core.AuthorizationView,
	raw *parser.AlterTableDetachPartition,
	count int,
) (core.Result, error) {
	fail := func(err error) (core.Result, error) { e.Mu.Unlock(); return core.Result{}, err }
	if count != 0 {
		return fail(fmt.Errorf("stuntgres: got %d arguments, want 0", count))
	}
	if scope.LockedRef.Domain() == nil {
		return tablecmds.SkipMissingRelationAndUnlock(e, scope, op, raw.Name.Parts[len(raw.Name.Parts)-1].Text, true)
	}
	parent := scope.LockedDescriptor.(*catalog.Relation)
	if raw.Mode != parser.DetachOrdinary {
		return detachConcurrentAndUnlock(e, scope, op, auth, raw, parent)
	}
	if parent.Partition == nil {
		return fail(partition.DetachKindError(auth.Catalog, parent, false))
	}
	if err := partitionAttachName(e, auth, raw.Name, scope.LockedRef); err != nil {
		return fail(err)
	}
	defaultAddress := parent.Partition.DefaultChild
	if defaultAddress != (ids.ObjectAddress{}) {
		ref := e.Catalog.Domain.Ref(auth.Catalog.Epoch(), defaultAddress)
		if err := scope.ObservePartitionRelationLocked(e, ref); err != nil {
			return fail(err)
		}
	}
	e.Mu.Unlock()
	if defaultAddress != (ids.ObjectAddress{}) {
		ref := e.Catalog.Domain.Ref(auth.Catalog.Epoch(), defaultAddress)
		if err := scope.AcquirePartitionLock(ref, lock.AccessExclusive); err != nil {
			return core.Result{}, err
		}
	}
	e.Mu.Lock()
	auth, err := e.StatementAuthorizationLocked(op, raw)
	var candidate ids.ObjectRef
	if err == nil {
		candidate, err = e.ResolveRelationReference(auth, raw.Partition, true)
	}
	if err == nil {
		child := auth.Catalog.MustRelation(candidate.Address)
		if child.RelationKind == catalog.IndexRelation || child.RelationKind == catalog.CompositeRelation {
			err = partition.DetachKindError(auth.Catalog, child, true)
		}
		if err == nil {
			err = scope.ObservePartitionRelationLocked(e, candidate)
		}
	}
	e.Mu.Unlock()
	if err != nil {
		return core.Result{}, err
	}
	if err = scope.AcquirePartitionLock(candidate, lock.AccessExclusive); err != nil {
		return core.Result{}, err
	}
	_, child, err := partitionAttachRelation(e, scope, candidate)
	if err != nil {
		return core.Result{}, err
	}
	if err = partition.DetachMembership(parent, child); err != nil {
		return core.Result{}, err
	}
	if child.Membership.DetachPending {
		return core.Result{}, partition.PendingDetachError(child, true)
	}
	if err = scope.AcquirePartitionDescendants(candidate, lock.AccessExclusive); err != nil {
		return core.Result{}, err
	}
	e.Mu.Lock()
	stage, child, err := restageDetachLocked(e, scope, op, raw, parent, candidate)
	e.Mu.Unlock()
	if err != nil {
		return core.Result{}, err
	}
	defer e.DiscardCatalogStage(stage)
	if err = partition.StageDetach(stage, stage.Base, parent, child); err != nil {
		return core.Result{}, err
	}
	if _, err = e.ValidateCatalogStage(op.Context(), stage); err != nil {
		return core.Result{}, err
	}
	stage.RecordDDLCommand("ALTER TABLE", parent.Address())
	return core.Result{}, e.StageCatalogOverlay(scope, stage, scope.PendingCatalog().Clone())
}

// restageDetachLocked reauthorizes DETACH PARTITION after its partition locks
// were granted, rechecks both names and the parent, and begins the detach
// stage on the current catalog.
// Engine.Mu is held on entry and on every return.
func restageDetachLocked(
	e *core.Engine,
	scope *core.StatementScope,
	op *session.Operation,
	raw *parser.AlterTableDetachPartition,
	parent *catalog.Relation,
	candidate ids.ObjectRef,
) (*core.CatalogStage, *catalog.Relation, error) {
	auth, err := e.StatementAuthorizationLocked(op, raw)
	if err == nil {
		err = partitionAttachName(e, auth, raw.Name, scope.LockedRef)
	}
	if err == nil {
		err = partitionAttachName(e, auth, raw.Partition, candidate)
	}
	if err == nil {
		err = auth.Check(access.Requirement{Object: scope.LockedRef, OwnerOnly: true, OwnerNoun: "table"})
	}
	if err == nil {
		err = scope.ValidateLockedRelation(e)
	}
	if err == nil && auth.Catalog.Get(parent.Address()) != parent {
		err = ids.ErrCatalogReplaced
	}
	if err != nil {
		return nil, nil, err
	}
	child := auth.Catalog.MustRelation(candidate.Address)
	stage := e.BeginCatalogStage(auth.Catalog)
	stage.AuthorizeLocked(auth, op.Session)
	stage.Indexes().Output = scope.Output
	for address := range scope.PartitionRelations {
		stage.DomainBases = append(stage.DomainBases, auth.Catalog.Get(address))
	}
	return stage, child, nil
}
