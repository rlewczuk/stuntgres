package contrib

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/storage"
)

// targetStorage names the storage an admission captures and fences besides the target descriptor.
type targetStorage uint8

const (
	targetOwnStorage        targetStorage = iota // store at the target; an index's table is not fenced
	targetTableStorage                           // store at the index's table for an index, else at the target; table fenced
	targetIndexTableStorage                      // store at the index's table for an index, none otherwise; table fenced
	targetNoStorage                              // no store; an index's table is fenced
)

// relationTarget is a target resolved, authorized and captured in one Engine.Mu window.
type relationTarget struct {
	ref     ids.ObjectRef // the target at epoch
	epoch   ids.CatalogEpoch
	target  *catalog.Relation
	parent  *catalog.Relation // an index's table; nil otherwise
	storage targetStorage
	store   *storage.Relation // captured at storeAddress; nil when none
}

// storeAddress reports the address storage is captured and fenced at, if any.
func (t relationTarget) storeAddress() (ids.ObjectAddress, bool) {
	switch t.storage {
	case targetOwnStorage:
		return t.target.Address(), true
	case targetTableStorage:
		if t.parent != nil {
			return t.parent.Address(), true
		}
		return t.target.Address(), true
	case targetIndexTableStorage:
		if t.parent != nil {
			return t.parent.Address(), true
		}
	}
	return ids.ObjectAddress{}, false
}

// captureRelationTarget(oid, storage, authority) is entered and returns with nothing held: one window doing steps 1-3, then ref.
func captureRelationTarget[A Authority](h Host[A], oid uint32, storage targetStorage, authority func(A) error) (relationTarget, error) {
	t := relationTarget{storage: storage}
	h.LockEngine()
	auth, err := h.RoutineAuthorizationLocked()
	if err == nil {
		err = authority(auth)
	}
	if err == nil {
		t.target, t.parent, err = amcheckTargetIdentity(auth.Access().Catalog, oid)
	}
	if err == nil {
		if address, ok := t.storeAddress(); ok {
			t.store = h.PrivateStorageLocked(address)
		}
	}
	t.epoch = h.CatalogEpochLocked()
	h.UnlockEngine()
	if err != nil {
		return relationTarget{}, err
	}
	t.ref = h.CatalogDomain().Ref(t.epoch, t.target.Address())
	return t, nil
}

// readmitRelationTargetLocked(t, authority) runs with Engine.Mu held (under any relock): auth, authority, then
// epoch/target/[parent]/[store] fence -> ids.ErrCatalogReplaced. It neither marks nor kind-checks.
func readmitRelationTargetLocked[A Authority](h Host[A], t relationTarget, authority func(A) error) (A, error) {
	auth, err := h.RoutineAuthorizationLocked()
	if err == nil {
		err = authority(auth)
	}
	if err == nil && auth.Access().Catalog.Epoch() != t.epoch {
		err = ids.ErrCatalogReplaced
	}
	if err == nil && auth.Access().Catalog.Get(t.target.Address()) != t.target {
		err = ids.ErrCatalogReplaced
	}
	if err == nil && t.storage != targetOwnStorage && t.parent != nil && auth.Access().Catalog.Get(t.parent.Address()) != t.parent {
		err = ids.ErrCatalogReplaced
	}
	if err == nil {
		if address, ok := t.storeAddress(); ok && h.PrivateStorageLocked(address) != t.store {
			err = ids.ErrCatalogReplaced
		}
	}
	return auth, err
}
