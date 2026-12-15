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

type pgFreespacePurpose uint8

const (
	pgFreespaceScalarProbe pgFreespacePurpose = iota
	pgFreespaceWrapperExtent
)

func pgFreespaceAuthority[A Authority](auth A, n plan.InstalledPgFreespaceExpr, purpose pgFreespacePurpose) error {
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
	if err := extension.ValidatePgFreespaceIdentity(view.Catalog, current, n.Ref); err != nil {
		return err
	}
	call := n.PgFreespace
	call.RoutineReference = current
	if err := extension.ValidatePgFreespaceCall(view.Catalog, current, call); err != nil {
		return err
	}
	if purpose == pgFreespaceScalarProbe && !n.Kind.Block() || purpose == pgFreespaceWrapperExtent && !n.Kind.Set() {
		return fmt.Errorf("stuntgres: invalid pg_freespace capture purpose")
	}
	if err := auth.Check(access.Requirement{Object: view.Ref(current.Namespace()), Privileges: authorization.UsagePrivilege}); err != nil {
		return err
	}
	if err := auth.Check(access.Requirement{Object: n.Ref, Privileges: authorization.ExecutePrivilege, RoutineACLOnly: true}); err != nil {
		return err
	}
	return nil
}

// pgFreespaceTargetCheckable dispatches genuine descriptor kinds, before block
// bounds. Unlike visibility inquiries this operation reads no foreign buffers.
func pgFreespaceTargetCheckable(v catalog.Read, target *catalog.Relation) error {
	label, err := pgFreespaceStorageKind(v, target)
	if err != nil || label == "" {
		return err
	}
	return &sqlstate.Error{
		Severity:            "ERROR",
		SeverityUnlocalized: "ERROR",
		Code:                "42809",
		Message:             fmt.Sprintf("relation %q does not have storage", target.Name()),
		Detail:              "This operation is not supported for " + label + ".",
	}
}

func pgFreespaceStorageKind(v catalog.Read, target *catalog.Relation) (string, error) {
	label := ""
	if target.RelationKind == catalog.CatalogRelation && target.CatalogView {
		label = "views"
	} else {
		switch target.RelationKind {
		case catalog.TableRelation, catalog.MaterializedViewRelation, catalog.CatalogRelation, catalog.SequenceRelation:
		case catalog.IndexRelation:
			if target.SQLIndex == nil {
				return "", ids.ErrCatalogReplaced
			}
			if parent, ok := v.Relation(target.SQLIndex.Parent); ok && parent.Partition != nil {
				label = "partitioned indexes"
			}
		case catalog.ViewRelation:
			label = "views"
		case catalog.ForeignRelation:
			label = "foreign tables"
		case catalog.PartitionedRelation:
			label = "partitioned tables"
		default:
			label = "composite types"
		}
	}
	return label, nil
}

// PgFreespace captures only the caller's visible population, never the physical
// statistics owner cohort. Entry and exit are unlocked; owner precedes Engine
// when borrowing a view. Sizing and producer iteration run outside both locks.
func (rt Runtime[A, H]) PgFreespace(n plan.InstalledPgFreespaceExpr, oid uint32, block int64) (storage.FreespaceLayout, error) {
	layout, _, err := capturePgFreespace(rt.Host, n, oid, block, pgFreespaceScalarProbe)
	return layout, err
}

// PgFreespaceExtent borrows the same logical layout for the entered SQL
// wrapper's relation-size child. It is not a scalar C2 invocation or admission.
func (rt Runtime[A, H]) PgFreespaceExtent(n plan.InstalledPgFreespaceExpr, oid uint32) (storage.FreespaceLayout, bool, error) {
	return capturePgFreespace(rt.Host, n, oid, 0, pgFreespaceWrapperExtent)
}

func capturePgFreespace[A Authority](
	h Host[A],
	n plan.InstalledPgFreespaceExpr,
	oid uint32,
	block int64,
	purpose pgFreespacePurpose,
) (storage.FreespaceLayout, bool, error) {
	if err := h.Active(); err != nil {
		return storage.FreespaceLayout{}, false, err
	}
	authority := func(auth A) error { return pgFreespaceAuthority(auth, n, purpose) }
	h.LockEngine()
	auth, err := h.RoutineAuthorizationLocked()
	if err == nil {
		err = authority(auth)
	}
	var target, parent *catalog.Relation
	var store *storage.Relation
	var generator *storage.SequenceGenerator
	if err == nil {
		if purpose == pgFreespaceWrapperExtent {
			view := auth.Access().Catalog
			var found bool
			target, found = view.Relation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: ids.OID(oid)})
			if !found {
				h.UnlockEngine()
				return storage.FreespaceLayout{}, false, h.Operation().Context().Err()
			}
			var kind string
			kind, err = pgFreespaceStorageKind(view, target)
			if err == nil && kind != "" {
				h.UnlockEngine()
				return storage.FreespaceLayout{}, true, h.Operation().Context().Err()
			}
			if err == nil && target.SQLIndex != nil {
				parent, found = view.Relation(target.SQLIndex.Parent)
				if !found {
					err = ids.ErrCatalogReplaced
				}
			}
		} else {
			target, parent, err = amcheckTargetIdentity(auth.Access().Catalog, oid)
		}
	}
	address := ids.ObjectAddress{}
	if err == nil {
		address = target.Address()
		if parent != nil {
			address = parent.Address()
		}
		store = h.PrivateStorageLocked(address)
		if target.Sequence != nil {
			generator = h.SequenceGeneratorLocked(target.Address())
		}
	}
	epoch := h.CatalogEpochLocked()
	h.UnlockEngine()
	if err != nil {
		return storage.FreespaceLayout{}, false, err
	}
	t := relationTarget{
		ref:     h.CatalogDomain().Ref(epoch, target.Address()),
		epoch:   epoch,
		target:  target,
		parent:  parent,
		storage: targetTableStorage,
		store:   store,
	}
	var contribution lock.RelationContribution
	defer h.LockManager().ReleaseRelation(&contribution)
	if err := h.AcquireRelationContribution(t.ref, lock.AccessShare, &contribution); err != nil {
		return storage.FreespaceLayout{}, false, err
	}
	h.LockOwnerEngine()
	auth, err = readmitRelationTargetLocked(h, t, authority)
	if err == nil {
		h.MarkTemporaryTargetLocked(t.ref)
		err = pgFreespaceTargetCheckable(auth.Access().Catalog, t.target)
	}
	if err == nil && purpose == pgFreespaceScalarProbe && (block < 0 || block > 4294967294) {
		err = sqlstate.New("22023", "invalid block number")
	}
	var view *visibility.View
	local := false
	var allocation storage.Allocation
	if err == nil {
		switch {
		case t.target.Sequence != nil:
			if generator == nil || h.SequenceGeneratorLocked(t.target.Address()) != generator {
				err = ids.ErrCatalogReplaced
			}
		case t.target.SQLIndex != nil:
			allocation = h.RelationAllocationLocked(auth.Access().Catalog, t.target)
			if !allocation.Allocated || allocation.Index == nil || allocation.Parent != t.parent || t.store == nil {
				err = ids.ErrCatalogReplaced
			}
		case t.target.RelationKind == catalog.CatalogRelation:
			// Registered catalog producer capture follows below with no mutex held.
		default:
			if t.store == nil {
				err = ids.ErrCatalogReplaced
			} else {
				view, local, err = h.RelationDataViewLocked(t.ref)
			}
		}
	}
	h.UnlockOwnerEngine()
	if local && view != nil {
		defer view.Release()
	}
	if err != nil {
		return storage.FreespaceLayout{}, false, err
	}
	var result storage.FreespaceLayout
	ctx := h.Operation().Context()
	switch {
	case t.target.Sequence != nil:
		result, err = storage.FreespacePayload(ctx, 52)
	case t.target.SQLIndex != nil:
		forks, failure := allocation.Forks(ctx)
		err = failure
		if err == nil {
			result.Blocks = forks.Main / 8192
			if forks.Main%8192 != 0 {
				result.Blocks++
			}
		}
	case t.target.RelationKind == catalog.CatalogRelation:
		payload, failure := h.PgvisibilityCatalogBytes(t.ref, t.target)
		err = failure
		if err == nil {
			result, err = storage.FreespacePayload(ctx, payload)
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
				result, err = storage.FreespacePayload(ctx, payload)
			}
		}
	}
	if err != nil {
		return storage.FreespaceLayout{}, false, err
	}
	h.LockEngine()
	auth, err = h.RoutineAuthorizationLocked()
	if err == nil {
		err = authority(auth)
	}
	valid := err == nil &&
		h.CatalogEpochLocked() == t.epoch &&
		auth.Access().Catalog.Get(t.target.Address()) == t.target &&
		h.PrivateStorageLocked(address) == t.store &&
		(t.parent == nil || auth.Access().Catalog.Get(t.parent.Address()) == t.parent)
	if t.target.Sequence != nil {
		valid = valid && h.SequenceGeneratorLocked(t.target.Address()) == generator
	}
	h.UnlockEngine()
	if err != nil {
		return storage.FreespaceLayout{}, false, err
	}
	if !valid {
		return storage.FreespaceLayout{}, false, ids.ErrCatalogReplaced
	}
	if err := ctx.Err(); err != nil {
		return storage.FreespaceLayout{}, false, err
	}
	return result, true, nil
}
