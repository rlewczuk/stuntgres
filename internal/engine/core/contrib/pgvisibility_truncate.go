package contrib

import (
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/storage"
)

// PgvisibilityTruncate is a physical, non-journaled VM publication. It neither
// changes tuple headers/MVCC nor retains its AccessExclusive contribution until
// transaction end. Current routine/schema/EXECUTE and target lifetime are checked
// again after the real lock wait; every failure precedes the sole publication.
func (rt Runtime[A, H]) PgvisibilityTruncate(n plan.InstalledPgvisibilityExpr, oid uint32) error {
	h := rt.Host
	if n.Kind != functions.VisibilityTruncateMap {
		return fmt.Errorf("stuntgres: invalid pg_visibility truncate operation")
	}
	if err := h.Active(); err != nil {
		return err
	}
	authority := func(auth A) error { return pgvisibilityAuthority(auth, n) }
	t, err := captureRelationTarget(h, oid, targetOwnStorage, authority)
	if err != nil {
		return err
	}
	var contribution lock.RelationContribution
	defer h.LockManager().ReleaseRelation(&contribution)
	if err := h.AcquireRelationContribution(t.ref, lock.AccessExclusive, &contribution); err != nil {
		return err
	}
	h.LockEngine()
	auth, err := readmitRelationTargetLocked(h, t, authority)
	if err == nil {
		h.MarkTemporaryTargetLocked(t.ref)
		err = pgvisibilityTargetCheckable(auth.Access().Catalog, t.target)
	}
	if err == nil && t.store == nil && t.target.RelationKind != catalog.CatalogRelation {
		err = ids.ErrCatalogReplaced
	}
	if err == nil {
		err = h.Operation().Context().Err()
	}
	if err == nil {
		current := h.PgvisibilityMapLocked(t.target, t.store)
		if current == nil || !current.Invalidated {
			h.SetPgvisibilityMapLocked(t.target, t.store, storage.EmptyVisibilityRoot())
		}
	}
	h.UnlockEngine()
	return err
}
