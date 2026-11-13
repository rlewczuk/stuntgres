package rolecmds

import (
	"fmt"
	"strings"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/role"
	"stuntgres/internal/parser"

	"stuntgres/internal/sqlstate"
)

// ExecuteOwnership runs ALTER ... OWNER TO for types, domains, statistics, databases and large objects,
// and hands the relation kinds to core.ExecuteRelationOwnership.
func ExecuteOwnership(e *core.Engine, scope *core.StatementScope, s *parser.AlterOwner, count int) (core.Result, error) {
	name, identity := access.OwnershipRoleOperand(s.Target)
	if s.Kind == parser.AlterOwnerKindStatistics {
		return executeStatisticsOwnership(e, scope, s, name, identity, count)
	}
	if s.Kind == parser.AlterOwnerKindDatabase || s.Kind == parser.AlterOwnerKindLargeObject || s.Kind == parser.AlterOwnerKindTablespace {
		return executeUnqualifiedOwnership(e, scope, s, name, identity, count)
	}
	if s.Kind != parser.AlterOwnerKindType && s.Kind != parser.AlterOwnerKindDomain {
		return core.ExecuteRelationOwnership(e, scope, s.Name, name, identity, string(s.Kind), s.IfExists, count)
	}
	if count != 0 {
		return core.Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	e.Mu.Lock()
	fail := func(err error) (core.Result, error) { e.Mu.Unlock(); return core.Result{}, err }
	auth, err := e.AuthorizationLocked(scope.Op)
	if err != nil {
		return fail(err)
	}
	change, err := role.PlanTypeOwnership(RoleHost{core.DDLHost{E: e, Op: scope.Op}}, auth, s, name, identity)
	if err != nil {
		return fail(err)
	}
	if change.Object == nil {
		scope.RecordDDLCommand("ALTER "+strings.ToUpper(string(s.Kind)), change.Address)
		e.Mu.Unlock()
		scope.CompleteUtility()
		return core.Result{}, scope.Op.Context().Err()
	}
	stage := core.OwnershipStage(e, auth, scope.Op)
	err = role.StageOwnership(stage, change.Object, change.Target)
	e.Mu.Unlock()
	if err == nil {
		for _, a := range access.OwnershipRelationLocks(stage.Base, []ids.ObjectAddress{change.Object.Address()}, nil) {
			if err = scope.AcquireSequence(e.Catalog.Domain.Ref(stage.Base.Epoch(), a), lock.AccessExclusive, true); err != nil {
				break
			}
		}
	}
	if scope.ReplacementRead {
		e.ReplacementMu.RUnlock()
		scope.ReplacementRead = false
	}
	if err != nil {
		e.DiscardCatalogStage(stage)
		return core.Result{}, err
	}
	stage.RecordDDLCommand("ALTER "+strings.ToUpper(string(s.Kind)), change.Object.Address())
	return core.PublishOwnership(e, scope, stage)
}

// These families have no namespace or relation identity to lock.
func executeUnqualifiedOwnership(e *core.Engine, scope *core.StatementScope, s *parser.AlterOwner, name string, identity bool, count int) (core.Result, error) {
	if count != 0 {
		return core.Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	e.Mu.Lock()
	fail := func(err error) (core.Result, error) { e.Mu.Unlock(); return core.Result{}, err }
	auth, err := e.AuthorizationLocked(scope.Op)
	if err != nil {
		return fail(err)
	}
	var change role.OwnerChange
	if s.Kind == parser.AlterOwnerKindLargeObject {
		change, err = role.PlanLargeObjectOwnership(RoleHost{core.DDLHost{E: e, Op: scope.Op}}, auth, s, name, identity)
	} else if s.Kind == parser.AlterOwnerKindTablespace {
		change, err = role.PlanTablespaceOwnership(auth.View, auth, s, name, identity)
	} else {
		change, err = role.PlanDatabaseOwnership(auth.View, auth, s, name, identity)
	}
	if err != nil {
		return fail(err)
	}
	if s.Kind == parser.AlterOwnerKindDatabase && change.Object != nil {
		address := change.Object.Address()
		e.Mu.Unlock()
		if err := scope.AcquireDatabase(address); err != nil {
			return core.Result{}, err
		}
		e.Mu.Lock()
		auth, err = e.AuthorizationLocked(scope.Op)
		if err != nil {
			return fail(err)
		}
		change, err = role.PlanDatabaseOwnership(auth.View, auth, s, name, identity)
		if err != nil {
			return fail(err)
		}
		if change.Object != nil && change.Object.Address() != address {
			return fail(sqlstate.New("3D000", fmt.Sprintf(`database "%s" does not exist`, s.Name.Parts[0].Text)))
		}
	}
	if change.Object == nil {
		if s.Kind != parser.AlterOwnerKindDatabase {
			scope.RecordDDLCommand("ALTER "+strings.ToUpper(string(s.Kind)), change.Address)
		}
		e.Mu.Unlock()
		scope.CompleteUtility()
		return core.Result{}, scope.Op.Context().Err()
	}
	stage := core.OwnershipStage(e, auth, scope.Op)
	err = role.StageOwnership(stage, change.Object, change.Target)
	e.Mu.Unlock()
	if err != nil {
		e.DiscardCatalogStage(stage)
		return core.Result{}, err
	}
	if scope.ReplacementRead {
		e.ReplacementMu.RUnlock()
		scope.ReplacementRead = false
	}
	if s.Kind != parser.AlterOwnerKindDatabase {
		stage.RecordDDLCommand("ALTER "+strings.ToUpper(string(s.Kind)), change.Object.Address())
	}
	return core.PublishOwnership(e, scope, stage)
}
