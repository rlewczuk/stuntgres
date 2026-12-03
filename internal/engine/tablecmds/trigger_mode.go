package tablecmds

import (
	"cmp"
	"maps"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/parser"
)

type triggerModeGrant uint8

const (
	triggerModeEditedOwner triggerModeGrant = iota + 1
	triggerModeRIOwner
	triggerModeRIPartition
)

// stageTriggerMode uses the current statement stage, including ADD-pass FKs.
// Additional grants are acquired on the statement ticket outside Engine.Mu:
// physical partitions first, then other descriptor owners, each in OID order.
func stageTriggerMode(
	e *core.Engine,
	scope *core.StatementScope,
	auth core.AuthorizationView,
	stage *core.CatalogStage,
	target *catalog.Relation,
	action parser.AlterTableAction,
	only bool,
) (*catalog.Relation, error) {
	actor, err := auth.Roles.Descriptor(auth.State.CurrentUser)
	if err != nil {
		return nil, err
	}
	read := e.StageRead(stage)
	var grants map[ids.ObjectAddress]triggerModeGrant
	candidates, err := table.TriggerModeCandidate(scope.Op.Context(), read, target, action, !only, actor.Superuser,
		func(relation, owner ids.ObjectAddress) {
			if grants == nil {
				grants = make(map[ids.ObjectAddress]triggerModeGrant)
			}
			grants[relation] = triggerModeRIPartition
			grants[owner] = max(grants[owner], triggerModeRIOwner)
		})
	if err != nil {
		return nil, err
	}
	for _, next := range candidates {
		address := next.Address()
		if address != scope.LockedRef.Address && grants[address] == 0 {
			if grants == nil {
				grants = make(map[ids.ObjectAddress]triggerModeGrant)
			}
			grants[address] = triggerModeEditedOwner
		}
	}
	addresses := slices.Collect(maps.Keys(grants))
	slices.SortFunc(addresses, func(a, b ids.ObjectAddress) int {
		aPartition, bPartition := grants[a] == triggerModeRIPartition, grants[b] == triggerModeRIPartition
		if aPartition != bPartition {
			if aPartition {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.ObjectID, b.ObjectID)
	})
	for _, address := range addresses {
		if address == scope.LockedRef.Address {
			continue
		}
		ref := read.Domain().Ref(read.Epoch(), address)
		if err := scope.AcquirePartitionLock(ref, lock.ShareRowExclusive); err != nil {
			return nil, err
		}
	}
	e.Mu.Lock()
	refreshed, err := refreshTriggerModeBaseLocked(e, scope, stage, target.Address(), grants)
	e.Mu.Unlock()
	if err != nil {
		return nil, err
	}
	if refreshed {
		read = e.StageRead(stage)
		outsideGrants := false
		candidates, err = table.TriggerModeCandidate(scope.Op.Context(), read, target, action, !only, actor.Superuser,
			func(relation, owner ids.ObjectAddress) {
				outsideGrants = outsideGrants || grants[relation] != triggerModeRIPartition || grants[owner] < triggerModeRIOwner
			})
		if err != nil {
			return nil, err
		}
		if outsideGrants {
			return nil, ids.ErrCatalogReplaced
		}
		for _, next := range candidates {
			address := next.Address()
			if address != scope.LockedRef.Address && grants[address] == 0 {
				return nil, ids.ErrCatalogReplaced
			}
		}
	}
	for _, next := range candidates {
		before, ok := stage.Base.Relation(next.Address())
		if !ok {
			return nil, ids.ErrCatalogReplaced
		}
		if err := table.BumpAlterRevision(before, next); err != nil {
			return nil, err
		}
		if err := stage.ReplaceDescriptor(next, false, false); err != nil {
			return nil, err
		}
		if next.Address() == target.Address() {
			target = next
		}
	}
	if err := stage.SepgsqlPostAlter(target, target.Address(), false); err != nil {
		return nil, err
	}
	return target, scope.Op.Context().Err()
}

// The same-identity RI successors are now protected by our grants. Advance
// only those predecessors, preserving all other observations of a mixed ALTER
// and any edits already staged by earlier actions.
// Engine.Mu is held on entry and every return.
func refreshTriggerModeBaseLocked(
	e *core.Engine, scope *core.StatementScope, stage *core.CatalogStage,
	target ids.ObjectAddress, grants map[ids.ObjectAddress]triggerModeGrant,
) (bool, error) {
	current := e.PrivateCatalogLocked(scope.PendingCatalog())
	if current.Epoch() != stage.Base.Epoch() || current.Get(target) != stage.Base.Get(target) {
		return false, ids.ErrCatalogReplaced
	}
	var base *catalog.State
	for address, grant := range grants {
		before, beforeOK := stage.Base.Relation(address)
		after, afterOK := current.Relation(address)
		if before == after {
			continue
		}
		if grant == triggerModeEditedOwner || address == scope.LockedRef.Address || stage.Get(address) != nil ||
			!beforeOK || !afterOK || catalog.DescriptorNameKey(before) != catalog.DescriptorNameKey(after) {
			return false, ids.ErrCatalogReplaced
		}
		if base == nil {
			base = catalog.CloneState(stage.Base.State())
		}
		base.SetDescriptor(address, after)
	}
	if base == nil {
		return false, nil
	}
	stage.Base = stage.Base.WithState(base)
	return true, nil
}

// Called with Engine.Mu held. Only metadata enters the statement journal;
// Finish owns the one atomic publication and all descriptor fences.
func triggerModesAndUnlock(
	e *core.Engine,
	scope *core.StatementScope,
	op *session.Operation,
	auth core.AuthorizationView,
	old *catalog.Relation,
	raw *parser.AlterTable,
) (core.Result, error) {
	scope.CatalogAuthority = auth.CatalogAuthorityLocked(scope.LockedRef, e.Catalog.State.Get(old.Address()))
	changes := scope.PendingCatalog().Clone()
	stage := authorizedStage(e, nil, auth, op.Session)
	e.Mu.Unlock()
	defer e.DiscardCatalogStage(stage)
	next := old
	for _, action := range raw.Actions {
		var err error
		next, err = stageTriggerMode(e, scope, auth, stage, next, action, raw.Only)
		if err != nil {
			return core.Result{}, err
		}
	}
	changed := false
	for address, descriptor := range stage.Descriptors() {
		candidate, ok := descriptor.(*catalog.Relation)
		original, _ := stage.Base.Relation(address)
		if ok && original != nil && table.TriggerModesEqual(candidate, original) {
			if err := stage.ReplaceDescriptor(original, false, false); err != nil {
				return core.Result{}, err
			}
		} else {
			changed = true
		}
	}
	if !changed {
		return core.Result{}, op.Context().Err()
	}
	if _, err := e.ValidateCatalogStage(op.Context(), stage); err != nil {
		return core.Result{}, err
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	if err := scope.ValidateLockedRelation(e); err != nil {
		return core.Result{}, err
	}
	for _, descriptor := range stage.Descriptors() {
		if descriptor == stage.Base.Get(descriptor.Address()) {
			continue
		}
		e.CatalogChangeLocked(changes, descriptor.Address(), descriptor)
	}
	scope.Catalog = changes
	return core.Result{}, op.Context().Err()
}
