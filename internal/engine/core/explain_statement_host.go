package core

import (
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core/explain"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/stored"
)

// The EXPLAIN renderer's host is the statement host; AuthorizationView is its
// authority. Context, Operation, Environments and AdmittedPlannerMethods are
// shared with exec.Host.
var _ explain.Host = (*statementHost)(nil)
var _ explain.Authority = AuthorizationView{}

func (h *statementHost) PendingCatalog() *session.Journal { return h.scope().PendingCatalog() }
func (h *statementHost) CatalogDomain() *ids.Domain       { return h.scope().Engine().Catalog.Domain }

func (h *statementHost) PartitionCatalog(current catalog.Read) catalog.Read {
	s := h.scope()
	return partition.CaptureCatalog(s.inheritanceRead(current), s.PartitionRelations, s.PendingDetachSnapshot())
}

func (h *statementHost) EngineStorageLocked() *storage.Store { return &h.scope().Engine().Storage }

func (h *statementHost) PublishedCatalogLocked() *catalog.State {
	return h.scope().Engine().Catalog.State
}

func (h *statementHost) PrivateStorageLocked(address ids.ObjectAddress) *storage.Relation {
	s := h.scope()
	return s.Engine().PrivateStorageLocked(s.PendingCatalog(), address)
}

func (h *statementHost) ImplicitStatement() bool { return h.implicit && h.Catalog == nil }

func (h *statementHost) CheckRestoreEffect() error { return CheckRestoreEffect(h.Op) }

func (h *statementHost) CurrentAccessLocked() (access.View, error) {
	current, err := h.scope().Engine().AuthorizationLocked(h.Op)
	return current.View, err
}

func (h *statementHost) AuthorizeViewSourceLocked(
	ref ids.ObjectRef,
	definition *stored.View,
	invoker authorization.PrincipalRef,
	mark plan.RowMark,
	current authorization.PrincipalRef,
) (explain.Authority, error) {
	s := h.scope()
	auth, err := s.Engine().authorizeViewSourceLocked(s, ref, definition, invoker, mark)
	if err != nil {
		return nil, err
	}
	auth.State.CurrentUser = current
	return auth, nil
}

// RunOffLockRelock brackets a renderer provider-callback or detached-comparison
// window: Engine.Mu is released (followed by ReplacementMu when requested), fn
// runs with no engine lock held, and Engine.Mu is reacquired before returning.
func (h *statementHost) RunOffLockRelock(releaseReplacementRead bool, fn func() error) error {
	s := h.scope()
	e := s.Engine()
	e.Mu.Unlock()
	defer e.Mu.Lock()
	if releaseReplacementRead {
		s.ReleaseReplacementRead()
	}
	return fn()
}
