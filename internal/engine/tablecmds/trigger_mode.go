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
	var partitions, riOwners map[ids.ObjectAddress]struct{}
	discoverPartitions := true
	selectCandidates := func(read catalog.Read) ([]*catalog.Relation, error) {
		riOwners = nil
		unlockedPartition := false
		candidates, err := table.TriggerModeCandidate(scope.Op.Context(), read, target, action, !only, actor.Superuser,
			func(relation, owner ids.ObjectAddress) {
				if relation != target.Address() {
					if discoverPartitions {
						if partitions == nil {
							partitions = make(map[ids.ObjectAddress]struct{})
						}
						partitions[relation] = struct{}{}
					} else if _, locked := partitions[relation]; !locked {
						unlockedPartition = true
					}
				}
				if relation != owner {
					if riOwners == nil {
						riOwners = make(map[ids.ObjectAddress]struct{})
					}
					riOwners[owner] = struct{}{}
				}
			})
		if err == nil && unlockedPartition {
			err = ids.ErrCatalogReplaced
		}
		return candidates, err
	}
	candidates, err := selectCandidates(read)
	if err != nil {
		return nil, err
	}
	discoverPartitions = false
	addresses := slices.Collect(maps.Keys(partitions))
	slices.SortFunc(addresses, func(a, b ids.ObjectAddress) int { return cmp.Compare(a.ObjectID, b.ObjectID) })
	acquire := func(address ids.ObjectAddress) error {
		return scope.AcquirePartitionLock(read.Domain().Ref(read.Epoch(), address), lock.ShareRowExclusive)
	}
	for _, address := range addresses {
		if address != scope.LockedRef.Address {
			if err := acquire(address); err != nil {
				return nil, err
			}
		}
	}

	// Use a read-only overlay for selection after each grant pass. The real
	// stage must retain its predecessors until we know which owners are locked
	// and which of their descriptors we actually need to edit.
	readBase := stage.Base
	refresh := func() error {
		e.Mu.Lock()
		current := e.PrivateCatalogLocked(scope.PendingCatalog())
		e.Mu.Unlock()
		if current.Epoch() != stage.Base.Epoch() || current.Get(target.Address()) != stage.Base.Get(target.Address()) {
			return ids.ErrCatalogReplaced
		}
		if current.State() == readBase.State() {
			return nil
		}
		preview := stage.Candidate
		preview.Base = current
		next, err := selectCandidates(current.WithState(preview.State()))
		if err != nil {
			return err
		}
		readBase, candidates = current, next
		return nil
	}
	if err := refresh(); err != nil {
		return nil, err
	}

	// An action clone fires on the named relation or one of its locked
	// partitions but is stored on the referencing root. Do not lock that
	// separate owner for a no-op, even when it has selected RI triggers.
	var owners map[ids.ObjectAddress]struct{}
	for _, next := range candidates {
		address := next.Address()
		if _, partition := partitions[address]; partition || address == scope.LockedRef.Address {
			continue
		}
		if err := acquire(address); err != nil {
			return nil, err
		}
		if owners == nil {
			owners = make(map[ids.ObjectAddress]struct{})
		}
		owners[address] = struct{}{}
	}
	if len(owners) != 0 {
		if err := refresh(); err != nil {
			return nil, err
		}
	}
	if err := fenceTriggerModePredecessors(stage, scope.LockedRef.Address, readBase, candidates, partitions, owners, riOwners); err != nil {
		return nil, err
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

// Advance only locked RI predecessors. Other observations and earlier edits
// in this stage still belong to the ALTER that captured them.
func fenceTriggerModePredecessors(
	stage *core.CatalogStage, locked ids.ObjectAddress, current catalog.Read, candidates []*catalog.Relation,
	partitions, owners, riOwners map[ids.ObjectAddress]struct{},
) error {
	var base *catalog.State
	advance := func(address ids.ObjectAddress, ri bool) error {
		before, beforeOK := stage.Base.Relation(address)
		after, afterOK := current.Relation(address)
		if before == after {
			return nil
		}
		if !ri || address == locked || stage.Get(address) != nil ||
			!beforeOK || !afterOK || catalog.DescriptorNameKey(before) != catalog.DescriptorNameKey(after) {
			return ids.ErrCatalogReplaced
		}
		if base == nil {
			base = catalog.CloneState(stage.Base.State())
		}
		base.SetDescriptor(address, after)
		return nil
	}
	for address := range partitions {
		if err := advance(address, true); err != nil {
			return err
		}
	}
	for _, next := range candidates {
		address := next.Address()
		if _, partition := partitions[address]; partition {
			continue
		}
		if _, granted := owners[address]; !granted && address != locked {
			return ids.ErrCatalogReplaced
		}
		_, ri := riOwners[address]
		if err := advance(address, ri); err != nil {
			return err
		}
	}
	if base != nil {
		stage.Base = stage.Base.WithState(base)
	}
	return nil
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
