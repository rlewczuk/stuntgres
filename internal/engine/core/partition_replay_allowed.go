package core

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
)

// Callers hold Engine.mu, as do the existing hierarchy admission guards.
func PartitionConstraintReplayImport(e *Engine, op *session.Operation, auth AuthorizationView) bool {
	if e == nil ||
		op == nil ||
		op.Self != op ||
		op.Session == nil ||
		EngineOf(op.Session) != e ||
		e.Import.Targets == nil ||
		auth.CatalogOwner != &e.Catalog.Owner ||
		auth.Session != op.Session ||
		auth.RoleRecord != e.RoleStore.Published ||
		auth.Catalog.CatalogOwner() == nil ||
		auth.Catalog.CatalogOwner().Domain != e.Catalog.Domain ||
		auth.Catalog.State() != e.Catalog.State ||
		auth.Catalog.Epoch() != e.Catalog.State.Epoch() {
		return false
	}
	if err := e.validateOperation(op); err != nil {
		return false
	}
	bootstrap, err := auth.Roles.Descriptor(auth.State.Authenticated)
	return err == nil && bootstrap.Superuser
}

// PartitionIndexReplayAllowed checks the current private importer under Engine.Mu.
func PartitionIndexReplayAllowed(op *session.Operation, auth AuthorizationView, raw parser.Statement, d *catalog.Relation) bool {
	if op == nil || op.Session == nil || !auth.live() {
		return false
	}
	e, replay := EngineOf(op.Session), OperationReplayOrZero(op)
	if !PartitionConstraintReplayImport(e, op, auth) || auth.inputs != &e.Authority ||
		op.Session.SessionToken.Private() != op.Session ||
		!replay.Run.StagingEffects || raw == nil || replay.Execution.PartitionIndex != raw || d == nil ||
		auth.Catalog.CatalogOwner() != auth.CatalogOwner || auth.PairedCatalog != auth.Catalog ||
		auth.Roles != e.RoleStore.PublishedRead(&e.Catalog.Owner, auth.Catalog) ||
		session.TransactionAuthority(e.Catalog.Domain, op) != nil {
		return false
	}
	current, exists := auth.Catalog.Relation(d.Address())
	if !exists || current != d {
		return false
	}
	op.Session.Mu.Lock()
	identity := op.Session.Authorization
	paired := identity != nil && auth.SessionRoleState == identity.State && auth.Revision == identity.Revision
	op.Session.Mu.Unlock()
	expected := auth.SessionRoleState
	var name parser.ObjectName
	var method *catalog.AccessMethod
	var ok bool
	switch s := raw.(type) {
	case *parser.CreateIndex:
		if s == nil || !replay.Ambient.TableDestination || !s.Only || s.Unique || s.IfNotExists ||
			s.Concurrent.Character != 0 || s.NullsNotDistinct || len(s.Keys) == 0 || s.Name.Text == "" || d.Partition == nil {
			return false
		}
		name, expected.CurrentUser = s.Table, expected.Authenticated
		method, ok = auth.Catalog.LookupAccessMethod(s.Method)
	case *parser.AlterIndex:
		if s == nil || s.IfExists || s.Action != parser.AlterIndexActionAttach || len(s.Partition.Parts) != 2 ||
			len(s.Options) != 0 || s.Target.Text != "" ||
			d.RelationKind != catalog.IndexRelation || d.SQLIndex == nil || d.SQLIndex.Unique ||
			d.SQLIndex.IsExclusion() || d.SQLIndex.Constraint != nil {
			return false
		}
		parent, exists := auth.Catalog.Relation(d.SQLIndex.Parent)
		if !exists || parent.Partition == nil {
			return false
		}
		name = s.Name
		method, ok = auth.Catalog.AccessMethod(d.SQLIndex.MethodIdentity())
	default:
		return false
	}
	if !paired || auth.State != expected || len(name.Parts) != 2 || !ok ||
		(method.Native != catalog.BtreeAccessMethod && method.Native != catalog.HashAccessMethod) {
		return false
	}
	ref, err := e.ResolveRelationReference(auth, name, true)
	return err == nil && ref.Address == d.Address()
}

func partitionCheckReplayAllowed(op *session.Operation, auth AuthorizationView, raw *parser.AlterTable, d *catalog.Relation) bool {
	return op != nil &&
		OperationReplayOrZero(op).Execution.PartitionCheck == d &&
		partition.CheckReplayTarget(auth.Catalog, d) &&
		partition.CheckReplayActions(raw) &&
		PartitionConstraintReplayImport(operationEngine(op), op, auth)
}

func PartitionUniqueReplayAllowed(op *session.Operation, auth AuthorizationView, raw *parser.AlterTable, table *catalog.Relation) bool {
	if op == nil || raw == nil || OperationReplayOrZero(op).Execution.PartitionUnique == nil || !PartitionConstraintReplayImport(operationEngine(op), op, auth) {
		return false
	}
	return OperationReplayOrZero(op).Execution.PartitionUnique.Matches(auth.Catalog, raw, table)
}

func partitionUsingIndexReplayAllowed(op *session.Operation, auth AuthorizationView, raw *parser.AlterTable, table *catalog.Relation) bool {
	if op == nil || raw == nil || OperationReplayOrZero(op).Execution.PartitionUsingIndex == nil {
		return false
	}
	return OperationReplayOrZero(op).Execution.PartitionUsingIndex.Matches(auth.Catalog, raw, table) &&
		PartitionConstraintReplayImport(operationEngine(op), op, auth)
}
