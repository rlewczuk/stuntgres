package core

import (
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
)

// Caller holds Engine.mu; never derive entry authority from a later live view.
func (v AuthorizationView) CatalogAuthorityLocked(ref ids.ObjectRef, descriptor catalog.Descriptor) *session.CatalogAuthority {
	roles := v.ownerRoles()
	return &session.CatalogAuthority{
		Session:             v.Session,
		Authorization:       v.Revision,
		Roles:               roles.Revision,
		SessionRoles:        roles,
		PublishedRoles:      v.publishedRoleAuthority,
		Ref:                 ref,
		Descriptor:          descriptor,
		DatabaseAuthority:   v.Catalog.Get(v.CatalogOwner.DatabaseAddress()),
		DatabasePredecessor: v.DatabasePredecessor,
	}
}

// ownerRoles is the role record of the view's owning transaction. A Finish
// authority is compared with that one, not with a statement's pending record.
func (v AuthorizationView) ownerRoles() *access.RoleRecord {
	if v.roleAuthority != nil {
		return v.roleAuthority
	}
	return v.RoleRecord
}

// catalogAuthorityPreflightLocked fences a statement's catalog authority (nil
// passes). Caller holds Engine.mu and the authority session's mutex.
func (e *Engine) catalogAuthorityPreflightLocked(a *session.CatalogAuthority, c *session.Journal) error {
	if a == nil {
		return nil
	}
	return a.PreflightLocked(e.Catalog.State, e.sessionRolesLocked(a.Session), e.RoleStore.Published, e.Catalog.DatabaseAddress(), c)
}

// Callers hold Engine.mu; private storage is never installed before Finish/Commit.
func (e *Engine) PrivateStorageLocked(c *session.Journal, a ids.ObjectAddress) *storage.Relation {
	return session.PrivateStorage(&e.Storage, c, a)
}
