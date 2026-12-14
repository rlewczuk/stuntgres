package rolecmds

import (
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
)

// Session.mu is held, and all revision checks have reserved rollback capacity.
func touchOperationIdentityLocked(op *session.Operation) {
	t := op.Session.Transactions
	scope := core.ActiveScopeOfLease(op.Lease)
	if (scope != nil && scope.Catalog != nil || t.RetainsTransaction() || t.State == session.TxActive) && !t.IdentityCaptured {
		t.IdentityEntry = op.Session.Authorization.State
		t.IdentityCaptured = true
	}
}

// A selected ACL tail on a private actual-role root is a mixed journal. Reserve
// its fresh record through the existing allocator, just like actual role
// installation; ACL-only journals retain their unreserved logical delta.
// Caller owns Engine.mu and this statement's newly cloned role record.
func reserveMixedACLRevisionLocked(e *core.Engine, c *session.Journal) error {
	if c.Roles.SameAuthority(c.RolesBase) {
		return nil
	}
	revision, err := e.RoleStore.RevisionCandidateLocked()
	if err != nil {
		return err
	}
	c.Roles.Revision = max(c.Roles.Revision, revision)
	e.RoleStore.AdvanceRevisionFrontierLocked(c.Roles.Revision)
	return nil
}

// finalizeMixedACLJournalRelock finalizes a prepared mixed ACL journal under
// Engine.Mu, rechecking authorization and revision fences across the dependency
// relock before installing scope.Catalog and scope.CatalogAuthority.
func finalizeMixedACLJournalRelock(
	scope *core.StatementScope,
	changes *session.Journal,
	auth core.AuthorizationView,
	publishedRoles *access.RoleRecord,
) error {
	e := scope.Engine()
	if changes.RolesBase == nil {
		changes.RolesBase = e.RoleStore.Published
	}
	changes.Roles = auth.RoleRecord.Advance()
	if err := scope.AcquireJournalRoleDependenciesRelock(changes); err != nil {
		return err
	}
	fresh, err := e.AuthorizationLocked(scope.Op)
	if err != nil {
		return err
	}
	if fresh.Revision != auth.Revision || !fresh.RoleRecord.SameAuthority(auth.RoleRecord) || !e.RoleStore.Published.SameAuthority(publishedRoles) {
		return catalog.Conflict{}
	}
	if err := e.CatalogPreflightLocked(changes); err != nil {
		return err
	}
	if err := scope.Op.Context().Err(); err != nil {
		return err
	}
	if err := reserveMixedACLRevisionLocked(e, changes); err != nil {
		return err
	}
	if err := e.AssignTransactionXIDLocked(scope.TxRef); err != nil {
		return err
	}
	scope.Catalog = changes
	scope.CatalogAuthority = auth.CatalogAuthorityLocked(ids.ObjectRef{}, nil)
	scope.CatalogAuthority.ACLRoles = auth.RoleRecord
	scope.CatalogAuthority.ACLPublishedRoles = publishedRoles
	return nil
}
