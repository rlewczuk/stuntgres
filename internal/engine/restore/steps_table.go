package restore

import (
	"context"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/control"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/partitioncmds"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/tablecmds"
	"stuntgres/internal/parser"

	"stuntgres/internal/sqlstate"
)

// Restore hook entries owned by tables: physical NOT NULL constructors and
// their foreign key providers, foreign keys and deferred
// defaults. Each calls the existing Engine method on the restore stage.

// beforeRestorePhysicalBoundary rejects a statement that interrupts a
// physical NOT NULL repair sequence.
func (r *restoreRun) beforeRestorePhysicalBoundary(_ *session.Operation, stmt parser.Statement) (bool, error) {
	if r.physical.paired != nil && !r.physical.paired.Admits(stmt) {
		return false, sqlstate.New("0A000", table.RestorePhysicalNotNullBoundary)
	}
	return false, nil
}

// beforeRestorePhysicalConstructor recognizes an ALTER TABLE that builds a
// physical NOT NULL constructor, or the deferred primary key that completes
// one.
func (r *restoreRun) beforeRestorePhysicalConstructor(op *session.Operation, stmt parser.Statement) (bool, error) {
	alteration, ok := stmt.(*parser.AlterTable)
	if !ok {
		return false, nil
	}
	var err error
	r.cur.physicalConstructor, err = tablecmds.PreparePhysicalNotNullConstructor(
		r.stage,
		op,
		alteration,
		table.PhysicalNotNullFollowing(r.statements, r.cur.index),
		r.history.refs,
	)
	if err != nil || r.cur.physicalConstructor != nil {
		return false, err
	}
	r.cur.physicalConstructor, err = tablecmds.PrepareDeferredPhysicalPrimary(r.stage, op, alteration, r.physical.deferred, r.history.refs)
	return false, err
}

// beforeRestoreDeferredPhysicalOwner keeps a deferred physical primary key
// across one owner directive and drops it at any other statement.
func (r *restoreRun) beforeRestoreDeferredPhysicalOwner(_ *session.Operation, stmt parser.Statement) (bool, error) {
	if directive, ok := stmt.(*parser.SessionAuthorization); ok &&
		directive.OwnerDirective &&
		!directive.Default &&
		r.physical.deferred != nil &&
		!r.physical.deferred.OwnerDirective {
		r.physical.deferred.OwnerDirective = true
	} else {
		r.physical.deferred = nil
	}
	return false, nil
}

// beforeRestorePhysicalIndexBase keeps the catalog a CREATE INDEX starts
// from, to find the index it creates.
func (r *restoreRun) beforeRestorePhysicalIndexBase(_ *session.Operation, stmt parser.Statement) (bool, error) {
	if _, ok := stmt.(*parser.CreateIndex); ok {
		r.cur.physicalIndexBase = r.stage.CatalogRead()
	}
	return false, nil
}

// beforeRestorePhysicalSelfForeignKey follows a physical foreign key
// provider: it keeps it across one owner directive, captures a
// self-referencing foreign key (consuming the statement), or prepares a
// competing unique constraint. Any other statement drops the provider.
func (r *restoreRun) beforeRestorePhysicalSelfForeignKey(op *session.Operation, stmt parser.Statement) (bool, error) {
	if r.physical.foreignKeyProvider == nil {
		return false, nil
	}
	if directive, ok := stmt.(*parser.SessionAuthorization); ok &&
		directive.OwnerDirective &&
		!directive.Default &&
		!r.physical.foreignKeyProvider.OwnerDirective {
		r.physical.foreignKeyProvider.OwnerDirective = true
		return false, nil
	}
	alteration, ok := stmt.(*parser.AlterTable)
	if !ok {
		r.physical.foreignKeyProvider = nil
		return false, nil
	}
	declaration, admitted, err := tablecmds.CapturePhysicalSelfForeignKey(r.stage, op, alteration, r.physical.foreignKeyProvider, r.history.refs)
	if err != nil {
		return false, err
	}
	if admitted {
		delete(r.attributes.pairs.Constraints, alteration)
		r.physical.pendingForeignKeys = append(r.physical.pendingForeignKeys, declaration)
		return true, nil
	}
	r.cur.physicalConstructor, err = tablecmds.PreparePhysicalCompetingUnique(r.stage, op, alteration, r.physical.foreignKeyProvider, r.history.refs)
	if err != nil {
		return false, err
	}
	if r.cur.physicalConstructor == nil {
		r.physical.foreignKeyProvider = nil
	}
	return false, nil
}

// afterRestorePhysicalConstructor captures the physical NOT NULL repairs
// the constructor's statement started.
func (r *restoreRun) afterRestorePhysicalConstructor(op *session.Operation, _ parser.Statement, _ control.Outcome) error {
	if r.cur.physicalConstructor == nil {
		return nil
	}
	var err error
	r.physical.paired, err = tablecmds.CapturePhysicalNotNullConstructor(r.stage, op, r.cur.physicalConstructor, r.physical.indexes)
	return err
}

// afterRestorePhysicalForeignKeyProvider captures the unique constraint a
// following physical self-referencing foreign key may use.
func (r *restoreRun) afterRestorePhysicalForeignKeyProvider(op *session.Operation, stmt parser.Statement, _ control.Outcome) error {
	alteration, ok := stmt.(*parser.AlterTable)
	if !ok ||
		len(alteration.Actions) != 1 ||
		r.physical.paired != nil ||
		(alteration.Actions[0].Action != parser.AddUnique && alteration.Actions[0].Action != parser.AddUsingIndex) {
		return nil
	}
	var err error
	r.physical.foreignKeyProvider, err = tablecmds.CapturePhysicalForeignKeyProvider(r.stage, op, alteration.Name, r.history.refs)
	if err != nil {
		return err
	}
	if r.physical.foreignKeyProvider != nil && r.cur.physicalConstructor != nil && r.cur.physicalConstructor.Competing {
		r.physical.foreignKeyProvider.Permuted = true
	}
	return nil
}

// afterRestorePhysicalImportIndex records the index a CREATE INDEX made.
func (r *restoreRun) afterRestorePhysicalImportIndex(_ *session.Operation, stmt parser.Statement, _ control.Outcome) error {
	creation, ok := stmt.(*parser.CreateIndex)
	if !ok {
		return nil
	}
	if index := table.CapturePhysicalImportIndex(r.cur.physicalIndexBase, r.stage.CatalogRead(), r.stage.Catalog.Domain, creation, r.history.refs); index != nil {
		r.physical.indexes[index.Address()] = index
	}
	return nil
}

// afterRestoreForeignKeys captures inline declarations for binding at finish,
// retaining the logical declarer of a paired bootstrap CREATE.
func (r *restoreRun) afterRestoreForeignKeys(op *session.Operation, stmt parser.Statement, outcome control.Outcome) error {
	if owner, ok := stmt.(*parser.AlterOwner); ok && owner.Kind == parser.AlterOwnerKindTable && r.cur.ownerPair.PartitionForeignKey() {
		// Admission has matched the immediately preceding CREATE's pair,
		// and that CREATE appended the last pending declaration.
		pending := &r.physical.pendingForeignKeys[len(r.physical.pendingForeignKeys)-1]
		auth := core.DDLAuthorityOf(pending.Auth)
		auth.State.CurrentUser = r.cur.ownerPair.Owner
		pending.Auth = auth
		if !r.triggers.foreignKeySnapshotValid {
			for i := range pending.Definitions {
				pending.Definitions[i].Target = ids.ObjectAddress{}
			}
			return tablecmds.ResolveRestoredForeignKeyTargets(r.stage, pending)
		}
		return nil
	}
	if outcome.Created == (ids.ObjectRef{}) || len(r.cur.pending.Definitions) == 0 {
		return nil
	}
	if creation, ok := stmt.(*parser.CreateTable); ok && creation.PartitionBy != nil &&
		creation.PartitionBy.Strategy == parser.PartitionList && creation.PartitionOf == nil &&
		r.cur.ownerForCreate != (authorization.PrincipalRef{}) {
		var err error
		r.owners.paired, err = partitioncmds.CapturePartitionForeignKeyOwner(r.stage, op, outcome.Created, r.cur.ownerForCreate)
		if err != nil {
			return err
		}
	}
	r.cur.pending.Child = outcome.Created
	if err := tablecmds.ResolveRestoredForeignKeyTargets(r.stage, &r.cur.pending); err != nil {
		return err
	}
	r.physical.pendingForeignKeys = append(r.physical.pendingForeignKeys, r.cur.pending)
	return nil
}

// afterRestoreDefault validates a deferred DEFAULT alteration.
func (r *restoreRun) afterRestoreDefault(op *session.Operation, stmt parser.Statement, _ control.Outcome) error {
	if alteration, ok := stmt.(*parser.AlterTableDefault); ok {
		return tablecmds.ValidateRestoredDefault(r.stage, op, alteration)
	}
	if foreign, ok := stmt.(*parser.ForeignDDL); ok {
		if alteration := restoreForeignDefault(foreign); alteration != nil {
			qualified := *alteration
			qualified.Name = foreign.Name
			return tablecmds.ValidateRestoredDefault(r.stage, op, &qualified)
		}
	}
	return nil
}

// finishRestorePhysicalBoundary rejects a script that ends inside a
// physical NOT NULL repair sequence.
func (r *restoreRun) finishRestorePhysicalBoundary(_ context.Context, _ *session.Operation) error {
	if r.physical.paired != nil {
		return sqlstate.New("0A000", table.RestorePhysicalNotNullBoundary)
	}
	return nil
}

// finishRestoreForeignKeys binds every captured foreign key.
func (r *restoreRun) finishRestoreForeignKeys(ctx context.Context, op *session.Operation) error {
	modes := make([]stored.ForeignKeyModeReplay, 0, len(r.triggers.foreignKeyModes))
	for _, entry := range r.triggers.foreignKeyModes {
		modes = append(modes, entry.Record)
	}
	return tablecmds.BindRestoredForeignKeys(r.stage, ctx, op, r.physical.pendingForeignKeys, modes, r.triggers.foreignKeySnapshotValid)
}
