package restore

import (
	"context"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
)

// beforeRestoreDeferredConstraintComment defers COMMENT ON CONSTRAINT for a
// foreign key this script stripped from CREATE TABLE: foreign keys bind only
// in finishRestoreForeignKeys, so the constraint does not exist yet at the
// comment's script position. Matching uses the captured pending declaration,
// not a catalog lookup, so an ordinary constraint comment still executes in
// place.
func (r *restoreRun) beforeRestoreDeferredConstraintComment(_ *session.Operation, stmt parser.Statement) (bool, error) {
	comment, ok := stmt.(*parser.Comment)
	if !ok || comment.Kind != parser.CommentConstraint {
		return false, nil
	}
	read := r.stage.CatalogRead()
	for _, pending := range r.physical.pendingForeignKeys {
		relation, ok := read.Relation(pending.Child.Address)
		if !ok || !restoreCommentNamesRelation(read, relation, comment.Table) {
			continue
		}
		for _, definition := range pending.Definitions {
			if definition.Raw.Name.Text == comment.Name.Parts[0].Text {
				r.physical.deferredConstraintComments = append(r.physical.deferredConstraintComments, comment)
				return true, nil
			}
		}
	}
	return false, nil
}

// restoreCommentNamesRelation reports whether a comment's relation name
// addresses relation. A qualified name must match the relation's namespace;
// an unqualified one is matched by name alone, as Restore's emitted scripts
// always qualify.
func restoreCommentNamesRelation(read catalog.Read, relation *catalog.Relation, name parser.ObjectName) bool {
	if len(name.Parts) == 0 || relation.Name() != name.Parts[len(name.Parts)-1].Text {
		return false
	}
	if len(name.Parts) == 1 {
		return true
	}
	namespace, ok := read.Namespace(relation.Namespace())
	return ok && namespace.Name() == name.Parts[0].Text
}

// finishRestoreConstraintComments replays the comments deferred until the
// foreign keys they address have bound. It runs directly after
// finishRestoreForeignKeys.
func (r *restoreRun) finishRestoreConstraintComments(_ context.Context, op *session.Operation) error {
	comments := r.physical.deferredConstraintComments
	r.physical.deferredConstraintComments = nil
	for _, comment := range comments {
		if err := r.prepareRestoreReplayFlags(op, comment); err != nil {
			return err
		}
		if _, err := r.execute(op, comment); err != nil {
			return err
		}
	}
	return nil
}
