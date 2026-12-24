package session

import (
	"slices"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

// CatalogAuthority is a statement's entry authority over the catalog: the
// session's authorization and role revisions, the object it resolved and the
// providers it consulted. It expires at the statement's successful Finish,
// never at the outer Commit.
type CatalogAuthority struct {
	Session              *Session
	Authorization, Roles uint64
	SessionRoles         *access.RoleRecord
	PublishedRoles       *access.RoleRecord
	// ACLPublishedRoles is set only for selected ACL/default stages, which may
	// survive revision-only peer ACL work.
	// Ordinary stages may survive settings-only publication, but provisional
	// private role revision numbers cannot stand in for the published record.
	ACLPublishedRoles                      *access.RoleRecord
	Ref                                    ids.ObjectRef
	Descriptor                             catalog.Descriptor
	DatabaseAuthority, DatabasePredecessor catalog.Descriptor
	// Immutable consulted providers captured by the statement's catalog stage.
	Observations []catalog.Descriptor
}

// Clone returns an independent copy for a PL/pgSQL exception checkpoint.
func (s *CatalogAuthority) Clone() *CatalogAuthority {
	if s == nil {
		return nil
	}
	owned := *s
	owned.Observations = slices.Clone(owned.Observations)
	return &owned
}

// PreflightLocked fences the authority against the committed catalog, the
// session's current role record roles and the published role record, with
// database the catalog's database address. A non-nil c retains the owning
// transaction's validated installed predecessors and records the database
// predecessor in c.Originals; the journal preflight of c has passed. The caller
// holds Engine.mu and the authority session's mutex; this takes no lock and
// returns catalog.Conflict.
func (a *CatalogAuthority) PreflightLocked(committed *catalog.State, roles, published *access.RoleRecord, database ids.ObjectAddress, c *Journal) error {
	if a.Session.Authorization.Revision != a.Authorization || committed.Get(a.Ref.Address) != a.Descriptor {
		return catalog.Conflict{}
	}
	// The journal preflight merged the statement's own role changes with the
	// published record, so other sessions' role commits since the statement's
	// entry are no conflict with the owning transaction's record.
	ownRoles := c != nil && c.Roles != nil && c.Roles != roles
	if a.ACLPublishedRoles != nil {
		if !roles.SameAuthority(a.SessionRoles) || !published.SameAuthority(a.ACLPublishedRoles) {
			return catalog.Conflict{}
		}
	} else if (!ownRoles && roles.Revision != a.Roles && !roles.SameSettingsLineage(a.SessionRoles)) ||
		(a.PublishedRoles != nil && !published.SameSettingsLineage(a.PublishedRoles)) {
		return catalog.Conflict{}
	}
	if a.DatabasePredecessor != nil {
		if committed.Get(database) != a.DatabasePredecessor {
			return catalog.Conflict{}
		}
		if c != nil {
			if original, ok := c.Originals[database]; ok && original != a.DatabasePredecessor {
				return catalog.Conflict{}
			}
			c.Originals[database] = a.DatabasePredecessor
		}
	}
	for _, observed := range a.Observations {
		address := observed.Address()
		installed := committed.Get(address)
		if installed == observed {
			continue
		}
		if c != nil {
			original, owned := c.Originals[address]
			// Only an exact owner-private provider may use its predecessor.
			// An installed observation must never be rescued by the overlay.
			if owned && original != observed && installed == original && c.Descriptors[address] == observed {
				continue
			}
		}
		return catalog.Conflict{}
	}
	return nil
}
