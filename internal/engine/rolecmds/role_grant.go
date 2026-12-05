package rolecmds

import (
	"fmt"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/role"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
)

// ExecuteObjectGrant runs GRANT and REVOKE on objects other than databases
// and foreign-data objects.
//
// Object grants own only their statement candidate. Finish decides whether to
// retain it privately or publish it with the transaction's other effects.
func ExecuteObjectGrant(scope *core.StatementScope, statement *parser.ObjectGrant, count int) (outcome core.Result, failure error) {
	e := scope.Engine()
	if count != 0 {
		return core.Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	defer func() {
		if failure == nil && statement.Kind != parser.ObjectGrantKindParameter && statement.Kind != parser.ObjectGrantKindTablespace {
			tag := "GRANT"
			if statement.Revoke {
				tag = "REVOKE"
			}
			scope.RecordDDLPrivileges(tag, string(statement.Kind))
		}
	}()
	var parameterScratch [8]privilegeClaim
	parameters := parameterScratch[:0]
	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(scope.Op)
	publishedRoles := e.RoleStore.Published
	var request role.GrantRequest
	if err == nil {
		request, err = role.ObjectGrantRequest(newRoleHost(e, scope.Op, nil), auth, statement)
	}
	if err == nil {
		for _, descriptor := range request.Targets() {
			if descriptor.Address().ClassID != ids.ParameterClassID {
				continue
			}
			name := catalog.DescriptorNameKey(descriptor)
			binding := e.Catalog.State.NameAddress(name)
			parameters = append(parameters, privilegeClaim{name: name, binding: binding,
				original: e.Catalog.State.Get(binding), incarnation: auth.Catalog.State().ParameterIncarnation()})
		}
	}
	e.Mu.Unlock()
	if err != nil {
		return core.Result{}, err
	}
	if err = admitObjectGrant(scope, request, statement, parameters); err != nil {
		return core.Result{}, err
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	fresh, err := e.AuthorizationLocked(scope.Op)
	if err != nil {
		return core.Result{}, err
	}
	for _, claim := range parameters {
		if fresh.Catalog.State().ParameterIncarnation() != claim.incarnation {
			return core.Result{}, ids.ErrCatalogReplaced
		}
	}
	if fresh.Revision != auth.Revision || !fresh.RoleRecord.SameAuthority(auth.RoleRecord) || !e.RoleStore.Published.SameAuthority(publishedRoles) {
		return core.Result{}, catalog.Conflict{}
	}
	for _, target := range request.Targets() {
		installed := fresh.Catalog.Get(target.Address())
		if installed != target && (installed != nil || target.Address().ClassID != ids.ParameterClassID) {
			return core.Result{}, catalog.Conflict{}
		}
	}
	result, err := stageObjectGrantRelock(scope, fresh, statement, request, publishedRoles)
	if err == nil && scope.CatalogAuthority != nil {
		scope.CatalogAuthority.DatabasePredecessor = auth.DatabasePredecessor
		scope.CatalogAuthority.DatabaseAuthority = auth.Catalog.Get(auth.CatalogOwner.DatabaseAddress())
	}
	return result, err
}

func stageObjectGrantRelock(
	scope *core.StatementScope,
	auth core.AuthorizationView,
	statement *parser.ObjectGrant,
	request role.GrantRequest,
	publishedRoles *access.RoleRecord,
) (core.Result, error) {
	e := scope.Engine()
	plan, warnings, err := role.ObjectGrantPlan(scope.Op.Context(), auth.View, statement, request, e.Catalog.RevisionLocked)
	for _, warning := range warnings {
		scope.Op.EmitNotice(session.LevelWarning, warning)
	}
	if err != nil {
		return core.Result{}, err
	}
	if plan.Candidate == nil {
		return core.Result{}, scope.Op.Context().Err()
	}
	if statement.Kind == parser.ObjectGrantKindSchema {
		// Preserve the early overflow diagnostic. The combined publisher owns
		// the actual namespace invalidation event, including peer-root rebasing.
		if err := plan.Candidate.AdvanceNamespaceGeneration(); err != nil {
			return core.Result{}, err
		}
	}
	if auth.RoleRecord.Revision == ^uint64(0) {
		return core.Result{}, fmt.Errorf("stuntgres: authorization revision exhausted")
	}
	if _, err := e.RoleStore.RevisionCandidateLocked(); err != nil {
		return core.Result{}, err
	}
	changes := scope.PendingCatalog().Clone()
	for address, change := range plan.Changed {
		e.CatalogChangeLocked(changes, address, change.Descriptor)
	}
	if changes.RolesBase == nil {
		changes.RolesBase = e.RoleStore.Published
	}
	changes.Roles = auth.RoleRecord.Advance()
	if err := scope.AcquireJournalRoleDependenciesRelock(changes); err != nil {
		return core.Result{}, err
	}
	fresh, err := e.AuthorizationLocked(scope.Op)
	if err != nil {
		return core.Result{}, err
	}
	if fresh.Revision != auth.Revision || !fresh.RoleRecord.SameAuthority(auth.RoleRecord) || !e.RoleStore.Published.SameAuthority(publishedRoles) {
		return core.Result{}, catalog.Conflict{}
	}
	if err := e.CatalogPreflightLocked(changes); err != nil {
		return core.Result{}, err
	}
	if err := scope.Op.Context().Err(); err != nil {
		return core.Result{}, err
	}
	if err := reserveMixedACLRevisionLocked(e, changes); err != nil {
		return core.Result{}, err
	}
	if err := e.AssignTransactionXIDLocked(scope.TxRef); err != nil {
		return core.Result{}, err
	}
	scope.Catalog = changes
	scope.CatalogAuthority = auth.CatalogAuthorityLocked(ids.ObjectRef{}, nil)
	scope.CatalogAuthority.ACLRoles = auth.RoleRecord
	scope.CatalogAuthority.ACLPublishedRoles = publishedRoles
	return core.Result{}, nil
}
