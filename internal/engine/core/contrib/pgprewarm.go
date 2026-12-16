package contrib

import (
	"fmt"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/sqlstate"
)

// pgprewarmHost is the statement host of pgprewarm.
type pgprewarmHost[A Authority] interface {
	Host[A]
	// PrewarmBlockLocked admits and releases one actual coordinate through the
	// existing cluster cache. Caller holds owner -> Engine and current authority.
	PrewarmBlockLocked(ref ids.ObjectRef, fork int16, block int64) error
}

func pgPrewarmAuthority[A Authority](auth A, n plan.InstalledPgPrewarmExpr) error {
	view := auth.Access()
	if n.Procedure == nil ||
		n.CallRoutineReference() != n.Procedure ||
		n.Ref.Domain() != view.Catalog.CatalogOwner().Domain ||
		n.Ref.Epoch != view.Catalog.Epoch() {
		return ids.ErrCatalogReplaced
	}
	current, ok := view.Catalog.Procedure(n.Ref.Address)
	if !ok || !routine.SameRoutineDeclaration(current, n.Procedure) {
		return ids.ErrCatalogReplaced
	}
	if err := extension.ValidatePgPrewarmIdentity(view.Catalog, current, n.Ref); err != nil {
		return err
	}
	call := n.PgPrewarm
	call.RoutineReference = current
	if err := extension.ValidatePgPrewarmCall(view.Catalog, current, call); err != nil {
		return err
	}
	return auth.Check(access.Requirement{Object: n.Ref, Privileges: authorization.ExecutePrivilege, RoutineACLOnly: true})
}

func pgPrewarmSelect[A Authority](auth A, target, parent *catalog.Relation) error {
	selected := target
	if parent != nil {
		selected = parent
	}
	err := auth.Check(access.Requirement{Object: auth.Access().Ref(selected.Address()), Privileges: authorization.SelectPrivilege})
	if parent != nil && err != nil {
		if diagnostic, ok := err.(*sqlstate.Error); ok && diagnostic.Code == "42501" && diagnostic.Message == "permission denied for table "+parent.Name() {
			copy := *diagnostic
			copy.Message = "permission denied for index " + target.Name()
			return &copy
		}
	}
	return err
}

// PgPrewarm captures scalar storage authority under owner -> Engine locks,
// computes logical geometry unlocked, then readmits each real block. No range
// sized allocation, retained cache lease, alternate store or arithmetic-only
// success path is used; ineligible private/TEMP reads still process their range.
func (rt Runtime[A, H]) PgPrewarm(n plan.InstalledPgPrewarmExpr, oid uint32, request storage.PrewarmRequest) (int64, error) {
	h := rt.Host
	if err := h.Active(); err != nil {
		return 0, err
	}
	authority := func(auth A) error { return pgPrewarmAuthority(auth, n) }
	t, err := captureRelationTarget(h, oid, targetNoStorage, authority)
	if err != nil {
		return 0, err
	}
	var tableLock, targetLock lock.RelationContribution
	defer h.LockManager().ReleaseRelation(&tableLock)
	defer h.LockManager().ReleaseRelation(&targetLock)
	if t.parent != nil {
		if err := h.AcquireRelationContribution(h.CatalogDomain().Ref(t.epoch, t.parent.Address()), lock.AccessShare, &tableLock); err != nil {
			return 0, err
		}
	}
	if err := h.AcquireRelationContribution(t.ref, lock.AccessShare, &targetLock); err != nil {
		return 0, err
	}
	h.LockOwnerEngine()
	auth, err := readmitRelationTargetLocked(h, t, authority)
	if err == nil {
		err = pgPrewarmSelect(auth, t.target, t.parent)
	}
	if err == nil {
		h.MarkTemporaryTargetLocked(t.ref)
		err = pgFreespaceTargetCheckable(auth.Access().Catalog, t.target)
	}
	address := t.target.Address()
	if t.parent != nil {
		address = t.parent.Address()
	}
	store := h.PrivateStorageLocked(address)
	var generation uint64
	var roots []storage.RowVersion
	var ends *storage.DeletionRoot
	var headers *storage.HeapHeaderRoot
	var auxiliary storage.AuxiliaryForks
	if store != nil {
		generation, roots, ends, headers, auxiliary = store.Generation, store.Versions, store.Ends, store.Headers, store.Auxiliary
	}
	var generator *storage.SequenceGenerator
	var allocation storage.Allocation
	var view *visibility.View
	local := false
	if err == nil {
		switch {
		case t.target.Sequence != nil:
			generator = h.SequenceGeneratorLocked(t.target.Address())
			if generator == nil {
				err = ids.ErrCatalogReplaced
			}
		case t.target.SQLIndex != nil:
			allocation = h.RelationAllocationLocked(auth.Access().Catalog, t.target)
			if !allocation.Allocated || allocation.Index == nil || allocation.Parent != t.parent || store == nil {
				err = ids.ErrCatalogReplaced
			}
		case t.target.RelationKind == catalog.CatalogRelation:
		default:
			if store == nil {
				err = ids.ErrCatalogReplaced
			} else if request.Fork == 0 {
				view, local, err = h.RelationDataViewLocked(t.ref)
			}
		}
	}
	h.UnlockOwnerEngine()
	if local && view != nil {
		defer view.Release()
	}
	if err != nil {
		return 0, err
	}
	ctx := h.Operation().Context()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	var main int64
	if request.Fork == 0 {
		switch {
		case t.target.Sequence != nil:
			main = 1
		case t.target.SQLIndex != nil:
			forks, failure := allocation.Forks(ctx)
			err = failure
			if err == nil {
				main = forks.Main / 8192
				if forks.Main%8192 != 0 {
					main++
				}
			}
		case t.target.RelationKind == catalog.CatalogRelation:
			var payload int64
			payload, err = h.PgvisibilityCatalogBytes(t.ref, t.target)
			if err == nil {
				var layout storage.FreespaceLayout
				layout, err = storage.FreespacePayload(ctx, payload)
				main = layout.Blocks
			}
		default:
			source, failure := exec.CaptureSource(ctx, view, t.ref)
			err = failure
			if err == nil {
				var payload int64
				for i := range source.Count() {
					if err = ctx.Err(); err != nil {
						break
					}
					var weight int64
					weight, err = storage.RowAllocation(ctx, source.Row(i))
					if err != nil {
						break
					}
					weight, err = storage.AddSize(weight, 4)
					if err != nil {
						break
					}
					payload, err = storage.AddSize(payload, weight)
					if err != nil {
						break
					}
				}
				source.Close()
				if err == nil {
					var layout storage.FreespaceLayout
					layout, err = storage.FreespacePayload(ctx, payload)
					main = layout.Blocks
				}
			}
		}
	}
	if err != nil {
		return 0, err
	}
	blocks, present := main, true
	switch request.Fork {
	case 0:
	case 1, 2:
		if t.target.SQLIndex != nil || t.target.Sequence != nil || t.target.RelationKind == catalog.CatalogRelation {
			present = false
		} else {
			blocks, present = auxiliary.Fork(request.Fork)
		}
	case 3:
		persistence := t.target.Persistence
		if t.target.Sequence != nil {
			persistence = t.target.Sequence.Persistence
		}
		if t.parent != nil {
			persistence = t.parent.Persistence
		}
		present, blocks = persistence == "unlogged", 0
		if t.target.SQLIndex != nil || t.target.Sequence != nil {
			blocks = 1
		}
	default:
		return 0, fmt.Errorf("stuntgres: invalid typed prewarm fork")
	}
	if !present {
		return 0, sqlstate.New("22023", fmt.Sprintf("fork %q does not exist for this relation", [...]string{"main", "fsm", "vm", "init"}[request.Fork]))
	}
	first, last, err := request.Bounds(blocks)
	if err != nil {
		return 0, err
	}
	var count int64
	// Also readmit empty/reversed calls. Stale capture or cancellation must not
	// become a fabricated successful zero merely because no block was admitted.
	for block := first; ; block++ {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		h.LockOwnerEngine()
		auth, err = h.RoutineAuthorizationLocked()
		if err == nil {
			err = pgPrewarmAuthority(auth, n)
		}
		valid := err == nil &&
			h.CatalogEpochLocked() == t.epoch &&
			auth.Access().Catalog.Get(t.target.Address()) == t.target &&
			h.PrivateStorageLocked(address) == store &&
			(t.parent == nil || auth.Access().Catalog.Get(t.parent.Address()) == t.parent)
		if valid && store != nil {
			valid = store.Generation == generation &&
				storage.SameVersionRoot(store.Versions, roots) &&
				store.Ends == ends &&
				store.Headers == headers &&
				store.Auxiliary == auxiliary
		}
		if valid && generator != nil {
			valid = h.SequenceGeneratorLocked(t.target.Address()) == generator
		}
		if valid && t.target.SQLIndex != nil {
			current := h.RelationAllocationLocked(auth.Access().Catalog, t.target)
			valid = current.Index == allocation.Index
		}
		if err == nil && !valid {
			err = ids.ErrCatalogReplaced
		}
		if err == nil {
			err = pgPrewarmSelect(auth, t.target, t.parent)
		}
		if err == nil && block <= last {
			err = h.PrewarmBlockLocked(t.ref, request.Fork, block)
		}
		h.UnlockOwnerEngine()
		if err != nil {
			return 0, err
		}
		if block > last {
			return count, ctx.Err()
		}
		count++
		if block == last {
			return count, ctx.Err()
		}
	}
}
