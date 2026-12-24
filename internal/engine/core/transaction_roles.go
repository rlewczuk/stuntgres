package core

import (
	"context"
	"fmt"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/role"
	"stuntgres/internal/engine/session"
)

// Engine.mu protects committed and pending immutable role roots; statement
// admission prevents concurrent mutation of this session's transaction overlay.
func (e *Engine) OperationRolesLocked(op *session.Operation) *access.RoleRecord {
	if c := OperationCatalog(op); c != nil && c.Roles != nil {
		return c.Roles
	}
	if op != nil {
		return e.sessionRolesLocked(op.Session)
	}
	return e.RoleStore.Published
}

func (e *Engine) sessionRolesLocked(session *session.Session) *access.RoleRecord {
	if session != nil && session.Transactions != nil {
		if c := session.Transactions.Catalog; c != nil && c.Roles != nil {
			return c.Roles
		}
	}
	return e.RoleStore.Published
}

// stageRolesLocked returns the role record s validates against: the statement's
// pending one while it runs, otherwise its session's.
func (e *Engine) stageRolesLocked(s *CatalogStage) *access.RoleRecord {
	if s.statement != nil && !s.statement.Finished {
		if c := s.statement.PendingCatalog(); c != nil && c.Roles != nil {
			return c.Roles
		}
	}
	return e.sessionRolesLocked(s.Authorization.Session)
}

// The operation/session publication preflight has passed before this call.
func InstallOperationRolesLocked(e *Engine, op *session.Operation, next *access.RoleRecord) error {
	revision, err := e.RoleStore.RevisionCandidateLocked()
	if err != nil {
		return err
	}
	root, membershipFrontier, err := next.Root.AssignMembershipOIDs(e.RoleStore.NextMembershipOID())
	if err != nil {
		return err
	}
	// The caller owns this fresh candidate; retained records are never mutated.
	next.Root = root
	next.Revision = revision
	e.RoleStore.InstallRevisionFrontierLocked(revision + 1)
	e.RoleStore.InstallMembershipFrontierLocked(membershipFrontier)
	if !OperationUsesJournal(op) {
		e.RoleStore.PublishLocked(next)
		return nil
	}
	c := OperationCatalog(op).Clone()
	if c.Roles == nil {
		// Completed metadata and producer read fences do not supply this
		// first installed role root's write predecessor.
		c.RolesBase = e.OperationRolesLocked(op)
	}
	c.Roles = next
	if scope := ActiveScopeOfLease(op.Lease); scope.UsesCatalogOverlay() {
		scope.Catalog = c
	} else {
		op.Session.Transactions.Catalog = c
	}
	return nil
}

// OperationUsesJournal reports whether op's shared effects stay private until
// its transaction or enclosing statement publishes them.
func OperationUsesJournal(op *session.Operation) bool {
	t := op.Session.Transactions
	return t.State == session.TxActive || t.RetainsTransaction() || ActiveScopeOfLease(op.Lease).UsesCatalogOverlay()
}

// Called only at final publication under Engine.mu, with the prepared combined
// catalog validated against the current committed root. Shared-role retirement
// must also reject dependencies in the other registered databases.
func (e *Engine) roleRetirementPreflightLocked(c *session.Journal, state *catalog.State) error {
	if err := role.RetirementPreflightLocked(c, &e.Catalog.Owner, &e.RoleStore.Domain, state); err != nil {
		return err
	}
	for ref := range c.RetiredRoles {
		if len((DDLHost{E: e}).OtherDatabaseDependencies(ref)) != 0 {
			return ids.ErrCatalogReplaced
		}
	}
	return nil
}

// A publication/read refresh merges the existing immutable roots, never a
// statement replay or a second touched-object journal.
func (e *Engine) mergedJournalRolesLocked(ctx context.Context, c *session.Journal) (*access.RoleRecord, error) {
	if c == nil || c.Roles == nil {
		return e.RoleStore.Published, nil
	}
	if c.RolesBase == nil {
		return nil, catalog.Conflict{}
	}
	if c.Roles.SameAuthority(c.RolesBase) {
		return e.journalRolePublishLocked(c, true)
	}
	revision, err := e.RoleStore.RevisionCandidateLocked()
	if err != nil {
		return nil, err
	}
	settings, err := access.MergeRoleSettings(ctx, c.RolesBase.Settings, c.Roles.Settings, e.RoleStore.Published.Settings)
	if err != nil {
		return nil, err
	}
	if e.RoleStore.Published.SameAuthority(c.RolesBase) {
		// Only settings or ACLs were published since: the statement's own
		// principal graph, and what was validated against it, stay current.
		next := c.Roles.WithSettings(settings)
		next.Revision = revision
		return next, nil
	}
	root, err := authorization.MergeRoots(ctx, &c.RolesBase.Root, &c.Roles.Root, &e.RoleStore.Published.Root)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, catalog.Conflict{}
	}
	return &access.RoleRecord{Root: *root, Settings: settings, Revision: revision}, nil
}

func (e *Engine) refreshOperationRolesLocked(op *session.Operation) error {
	current := OperationCatalog(op)
	if current == nil || current.Roles == nil || current.RolesBase == e.RoleStore.Published {
		return nil
	}
	// A peer ACL publication changed no principal graph. Preserve the owner's
	// exact private root/base and logical ACL delta until final publication.
	if e.RoleStore.Published.SameAuthority(current.RolesBase) && e.RoleStore.Published.Settings == current.RolesBase.Settings {
		return nil
	}
	if current.Roles.SameAuthority(current.RolesBase) {
		// Graph-unchanged work still has an independent settings delta. Refresh
		// both roots while retaining the checked logical revision delta,
		// without reserving the allocator frontier during a read.
		if _, err := e.journalRolePublishLocked(current, false); err != nil {
			return err
		}
		settings, err := access.MergeRoleSettings(op.Context(), current.RolesBase.Settings, current.Roles.Settings, e.RoleStore.Published.Settings)
		if err != nil {
			return err
		}
		revision := e.RoleStore.Published.Revision + (current.Roles.Revision - current.RolesBase.Revision)
		next := materializeGraphUnchangedRoles(e.RoleStore.Published, current.RolesBase, current.Roles, settings, revision)
		installOperationCatalog(op, current.RebaseRoles(next, e.RoleStore.Published))
		return nil
	}
	next, err := e.mergedJournalRolesLocked(op.Context(), current)
	if err != nil {
		return err
	}
	e.RoleStore.AdvanceRevisionFrontierLocked(next.Revision)
	installOperationCatalog(op, current.RebaseRoles(next, e.RoleStore.Published))
	return nil
}

func (e *Engine) publishRolesLocked(ctx context.Context, c *session.Journal) (*session.Journal, error) {
	if c == nil || c.Roles == nil {
		return c, nil
	}
	if c.RolesBase != nil && c.Roles.SameAuthority(c.RolesBase) {
		// Only final installation mints the allocator-consistent ACL stamp.
		// Rebasing here would also let the actual-role merge frontier overwrite
		// the logical delta later in combined publication.
		if _, err := e.journalRolePublishLocked(c, false); err != nil {
			return nil, err
		}
		return c, nil
	}
	if c.RolesBase == e.RoleStore.Published {
		return c, nil
	}
	next, err := e.mergedJournalRolesLocked(ctx, c)
	if err != nil {
		return nil, err
	}
	copy := *c
	copy.Roles, copy.RolesBase = next, e.RoleStore.Published
	return &copy, nil
}

// Graph-unchanged journals preserve their checked revision delta and merge
// settings independently into current authority. SameAuthority only supplies
// the zero principal delta, never complete-record equality or a publication
// fence. Actual-role journals retain the explicit graph-and-settings merge.
// materialize is false during validation, avoiding a new publication record.
func (e *Engine) journalRolePublishLocked(c *session.Journal, materialize bool) (*access.RoleRecord, error) {
	if c == nil {
		return nil, nil
	}
	if c.Roles == nil {
		if c.RolesBase != nil && c.RolesBase != e.RoleStore.Published {
			return nil, catalog.Conflict{}
		}
		return nil, nil
	}
	base, next, current := c.RolesBase, c.Roles, e.RoleStore.Published
	if base == nil || current == nil {
		return nil, fmt.Errorf("stuntgres: missing authorization publication predecessor")
	}
	if next.Revision <= base.Revision {
		return nil, fmt.Errorf("stuntgres: invalid authorization revision delta")
	}
	if !next.SameAuthority(base) {
		if current == base {
			if materialize {
				return next, nil
			}
			return nil, nil
		}
		merged, err := e.mergedJournalRolesLocked(context.Background(), c)
		if err != nil || materialize {
			return merged, err
		}
		return nil, nil
	}
	if !current.SameAuthority(base) {
		// SameAuthority above proves that next has exactly base's principal
		// graph. Canonicalize that zero delta so MergeRoots takes its existing
		// candidate==base path instead of rescanning an unchanged graph.
		if _, err := authorization.MergeRoots(context.Background(), &base.Root, &base.Root, &current.Root); err != nil {
			return nil, catalog.Conflict{}
		}
	}
	settings, err := access.MergeRoleSettings(context.Background(), base.Settings, next.Settings, current.Settings)
	if err != nil {
		return nil, err
	}
	delta := next.Revision - base.Revision
	if current.Revision > ^uint64(0)-delta {
		return nil, fmt.Errorf("stuntgres: authorization revision exhausted")
	}
	revision, err := e.RoleStore.RevisionCandidateLocked()
	if err != nil {
		return nil, err
	}
	if !materialize {
		return nil, nil
	}
	revision = max(revision, current.Revision+delta)
	if current == base && next.Revision == revision {
		return next, nil
	}
	return materializeGraphUnchangedRoles(current, base, next, settings, revision), nil
}

// Preserve the installed authority for a settings-only owner delta. An ACL or
// mixed delta must break settings lineage even after its settings are rebased.
func materializeGraphUnchangedRoles(current, base, next *access.RoleRecord, settings *access.RoleSettings, revision uint64) *access.RoleRecord {
	var merged *access.RoleRecord
	if next.SameSettingsLineage(base) {
		merged = current.WithSettings(settings)
	} else {
		merged = current.Advance()
		merged.Settings = settings
	}
	merged.Revision = revision
	return merged
}
