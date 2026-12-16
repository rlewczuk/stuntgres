package rolecmds

import (
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/role"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

func roleTupleUnchanged(s *core.StatementScope, captured authorization.RoleDescriptor) error {
	e := s.Engine()
	e.Mu.Lock()
	defer e.Mu.Unlock()
	v, err := e.AuthorizationLocked(s.Op)
	if err != nil {
		return err
	}
	return checkRoleTupleUnchanged(v.Roles, captured)
}

func checkRoleTupleUnchanged(roles authorization.Read, captured authorization.RoleDescriptor) error {
	actual, exists := roles.Find(captured.Ref)
	if !exists {
		return sqlstate.New("XX000", "tuple concurrently deleted")
	}
	if actual.AuthIDVersion != captured.AuthIDVersion {
		return sqlstate.New("XX000", "tuple concurrently updated")
	}
	return nil
}

// roleNameTakenLocked reports whether a role name already exists.
// Engine.Mu is held on entry and on return.
func roleNameTakenLocked(s *core.StatementScope, name string) (bool, error) {
	e := s.Engine()
	v, err := e.AuthorizationLocked(s.Op)
	if err != nil {
		return false, err
	}
	_, exists := v.Roles.Lookup(name)
	return exists, nil
}

func acquireRoleAttributeLocks(s *core.StatementScope, stmt parser.Statement, target authorization.RoleDescriptor) error {
	if create, ok := stmt.(*parser.CreateRole); ok {
		e := s.Engine()
		resource := lock.Resource{ObjectRef: e.Cluster.RoleDomain.Ref(1, ids.ObjectAddress{}), Name: ids.NameKey{ClassID: ids.RoleClassID, Name: create.Name.Text}}
		if err := s.AcquireRoleResource(resource, lock.AccessExclusive); err != nil {
			return err
		}
		e.Mu.Lock()
		exists, err := roleNameTakenLocked(s, create.Name.Text)
		e.Mu.Unlock()
		if err != nil {
			return err
		}
		if exists {
			return &sqlstate.Error{
				Severity:            "ERROR",
				SeverityUnlocalized: "ERROR",
				Code:                "23505",
				Message:             `duplicate key value violates unique constraint "pg_authid_rolname_index"`,
				Detail:              "Key (rolname)=(" + create.Name.Text + ") already exists.",
				Schema:              "pg_catalog",
				Table:               "pg_authid",
				Constraint:          "pg_authid_rolname_index",
			}
		}
		return nil
	}
	if err := s.AcquireRolePrincipal(target.Ref, lock.AccessExclusive, true); err != nil {
		return err
	}
	return roleTupleUnchanged(s, target)
}

// dropRoleTargetLocked reauthorizes the actor and resolves one DROP ROLE name.
// Engine.Mu is held on entry and on return.
func dropRoleTargetLocked(s *core.StatementScope, name string, ifExists bool) (authorization.RoleDescriptor, bool, error) {
	e := s.Engine()
	v, err := e.AuthorizationLocked(s.Op)
	if err != nil {
		return authorization.RoleDescriptor{}, false, err
	}
	if err := role.CheckDropRoleActor(v.View); err != nil {
		return authorization.RoleDescriptor{}, false, err
	}
	return role.DropRoleTarget(v.View, name, ifExists)
}

// AcquireRoleRetirementLocks locks and rechecks existing operands, returning
// only their occurrences for this execution. Missing notices run outside Engine.Mu.
func AcquireRoleRetirementLocks(s *core.StatementScope, statement *parser.DropRole) ([]string, error) {
	if s.Owner.State == session.TxAborted {
		return statement.Names, nil
	}
	names := statement.Names
	filtered := false
	for i, name := range statement.Names {
		e := s.Engine()
		e.Mu.Lock()
		d, exists, err := dropRoleTargetLocked(s, name, statement.IfExists)
		e.Mu.Unlock()
		if err != nil {
			return nil, err
		}
		if !exists {
			if !filtered {
				// Own the filtered backing; never append into the parsed AST.
				names = make([]string, i, len(statement.Names)-1)
				copy(names, statement.Names[:i])
				filtered = true
			}
			s.Op.EmitNotice(session.LevelNotice, sqlstate.Error{
				Severity:            "NOTICE",
				SeverityUnlocalized: "NOTICE",
				Code:                "00000",
				Message:             fmt.Sprintf(`role "%s" does not exist, skipping`, name),
			})
			continue
		}
		if filtered {
			names = append(names, name)
		}
		// Retained driver batches use the final optimistic retirement fence.
		if s.Owner.State != session.TxActive && s.Owner.RetainedMessage {
			continue
		}
		if err := s.AcquireRolePrincipal(d.Ref, lock.AccessExclusive, false); err != nil {
			return nil, err
		}
		if err := roleRetirementUnchanged(s, d); err != nil {
			return nil, err
		}
		if err := s.AcquireRolePrincipal(d.Ref, lock.AccessExclusive, true); err != nil {
			return nil, err
		}
		if err := roleRetirementUnchanged(s, d); err != nil {
			return nil, err
		}
	}
	return names, nil
}

func roleRetirementUnchanged(s *core.StatementScope, captured authorization.RoleDescriptor) error {
	e := s.Engine()
	e.Mu.Lock()
	defer e.Mu.Unlock()
	v, err := e.AuthorizationLocked(s.Op)
	if err != nil {
		return err
	}
	if err := role.CheckDropRoleActor(v.View); err != nil {
		return err
	}
	if err := role.CheckDropRoleIdentity(v.View, captured.Ref); err != nil {
		return err
	}
	return checkRoleTupleUnchanged(v.Roles, captured)
}

func acquireMembershipLocks(s *core.StatementScope, v core.AuthorizationView, statement *parser.RoleMembership, candidate *authorization.Root) error {
	for _, spec := range statement.Targets {
		ref, err := authorization.MembershipRole(v.Roles, v.State, spec)
		if err != nil {
			return err
		}
		if err := s.AcquireRolePrincipal(ref, lock.ShareUpdateExclusive, false); err != nil {
			return err
		}
		if err := s.RoleStillPresent(ref); err != nil {
			return err
		}
	}
	dependency := func(spec parser.RoleSpec) error {
		ref, err := authorization.MembershipRole(v.Roles, v.State, spec)
		if err != nil {
			return err
		}
		if err := s.AcquireRolePrincipal(ref, lock.AccessShare, false); err != nil {
			return err
		}
		return s.RoleStillPresent(ref)
	}
	for _, spec := range statement.Members {
		if err := dependency(spec); err != nil {
			return err
		}
	}
	if statement.Grantor != nil {
		if err := dependency(*statement.Grantor); err != nil {
			return err
		}
	}
	return s.AcquireRoleDependencies(authorization.AddedMembershipReferences(&v.RoleRecord.Root, candidate))
}

func acquireInitialMembershipLocks(s *core.StatementScope, base, candidate *authorization.Root, created authorization.PrincipalRef) error {
	for edge := range authorization.AddedMemberships(base, candidate) {
		if edge.Role != created {
			if err := s.AcquireRolePrincipal(edge.Role, lock.ShareUpdateExclusive, false); err != nil {
				return err
			}
			if err := s.RoleStillPresent(edge.Role); err != nil {
				return err
			}
		}
		for _, ref := range [...]authorization.PrincipalRef{edge.Role, edge.Member, edge.Grantor} {
			if ref == created {
				continue
			}
			if err := s.AcquireRolePrincipal(ref, lock.AccessShare, false); err != nil {
				return err
			}
			if err := s.RoleStillPresent(ref); err != nil {
				return err
			}
		}
	}
	return nil
}
