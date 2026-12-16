package restore

import (
	"slices"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/control"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/partitioncmds"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/parser"
)

// Restore hook entries owned by inheritance: inherited foreign keys,
// generation recipes, historical constraint facts and inherited owners.
// Each calls its partitioncmds repair on the restore stage.

// beforeRestoreInheritedForeignKey captures an inherited foreign key ALTER
// for binding at finish, consuming the statement.
func (r *restoreRun) beforeRestoreInheritedForeignKey(op *session.Operation, stmt parser.Statement) (bool, error) {
	alteration, ok := stmt.(*parser.AlterTable)
	if !ok || r.cur.physicalConstructor != nil {
		return false, nil
	}
	declaration, admitted, err := partitioncmds.CaptureInheritedForeignKey(r.stage, op, alteration, r.history.refs)
	if err != nil || !admitted {
		return false, err
	}
	delete(r.attributes.pairs.Constraints, alteration)
	r.physical.pendingForeignKeys = append(r.physical.pendingForeignKeys, declaration)
	r.physical.foreignKeyProvider = nil
	return true, nil
}

// prepareRestoreRecipeData closes the generation recipes an INSERT's rows
// complete.
func (r *restoreRun) prepareRestoreRecipeData(op *session.Operation, stmt parser.Statement) error {
	insertion, ok := stmt.(*parser.Insert)
	if !ok || len(r.history.generationRepairs) == 0 {
		return nil
	}
	var err error
	r.history.generationRepairs, err = partitioncmds.CloseRestoredRecipesForData(r.stage, op, insertion, r.history.generationRepairs)
	return err
}

// prepareRestoreGenerationPair pairs a SET EXPRESSION with its restored
// placeholder.
func (r *restoreRun) prepareRestoreGenerationPair(op *session.Operation, stmt parser.Statement) error {
	if alteration, ok := restoreSetExpression(stmt); ok {
		return partitioncmds.PairRestoredGeneration(r.stage, op, alteration, r.history.placeholderOrigins)
	}
	return nil
}

// afterRestoreHistoricalRelation records a created table and its historical
// constraint facts.
func (r *restoreRun) afterRestoreHistoricalRelation(_ *session.Operation, stmt parser.Statement, outcome control.Outcome) error {
	if _, ok := stmt.(*parser.CreateTable); ok && outcome.Created != (ids.ObjectRef{}) {
		r.history.refs[outcome.Created.Address] = outcome.Created
		table.CaptureHistoricalRelation(r.stage.CatalogRead(), outcome.Created, r.history.authority.Facts)
	}
	return nil
}

// afterRestoreGenerationPlaceholders records a created table's generation
// placeholders.
func (r *restoreRun) afterRestoreGenerationPlaceholders(_ *session.Operation, stmt parser.Statement, outcome control.Outcome) error {
	if creation, ok := stmt.(*parser.CreateTable); ok && outcome.Created != (ids.ObjectRef{}) {
		table.CaptureRestoredPlaceholders(r.stage.CatalogRead(), outcome.Created, creation, r.history.placeholderOrigins)
	}
	return nil
}

// afterRestoreInheritedOwner pairs an ordinary table created under an
// owner directive with the ALTER OWNER that follows it.
func (r *restoreRun) afterRestoreInheritedOwner(op *session.Operation, stmt parser.Statement, outcome control.Outcome) error {
	creation, ok := stmt.(*parser.CreateTable)
	if !ok ||
		creation.PartitionBy != nil ||
		creation.PartitionOf != nil ||
		outcome.Created == (ids.ObjectRef{}) ||
		r.cur.ownerForCreate == (authorization.PrincipalRef{}) {
		return nil
	}
	var err error
	r.owners.paired, err = partitioncmds.CaptureInheritedOwner(r.stage, op, outcome.Created, r.cur.ownerForCreate)
	return err
}

// afterRestoreHistoricalFacts refreshes the historical facts after an ALTER
// TABLE that adds constraints or changes NN inheritability.
func (r *restoreRun) afterRestoreHistoricalFacts(_ *session.Operation, stmt parser.Statement, _ control.Outcome) error {
	if alteration, altered := stmt.(*parser.AlterTable); altered && slices.ContainsFunc(alteration.Actions, func(a parser.AlterTableAction) bool {
		return a.Action == parser.AddCheck ||
			a.Action == parser.AddNotNull ||
			a.Action == parser.SetNotNull ||
			parser.IsAlterConstraint(a.Action) && a.InheritabilitySet
	}) {
		table.CaptureHistoricalFacts(r.stage.CatalogRead(), r.history.refs, r.history.authority.Facts)
	}
	return nil
}

// afterRestoreGeneration captures the recipe a SET EXPRESSION restored; the
// rows that follow close it.
func (r *restoreRun) afterRestoreGeneration(op *session.Operation, stmt parser.Statement, _ control.Outcome) error {
	alteration, ok := restoreSetExpression(stmt)
	if !ok {
		return nil
	}
	record, err := partitioncmds.CaptureRestoredGeneration(r.stage, op, alteration)
	if err != nil {
		return err
	}
	r.history.generationRepairs = append(r.history.generationRepairs, record)
	delete(r.history.placeholderOrigins, table.RestoredGenerationKey{Relation: record.Ref.Address, Attribute: record.Attribute})
	return nil
}

// restoreSetExpression reports whether stmt is a single-action ALTER TABLE
// SET EXPRESSION.
func restoreSetExpression(stmt parser.Statement) (*parser.AlterTable, bool) {
	alteration, ok := stmt.(*parser.AlterTable)
	if !ok || len(alteration.Actions) != 1 || alteration.Actions[0].Action != parser.SetExpression {
		return nil, false
	}
	return alteration, true
}
