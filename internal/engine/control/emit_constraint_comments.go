package control

import (
	"context"
	"sort"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dump"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/table"
)

// constraintComment is one replayed COMMENT ON CONSTRAINT statement.
type constraintComment struct {
	owner, schema, table, name, text string
}

// emitDumpConstraintComments writes constraint comments after every create
// path has produced the constraint (the trigger section is the precedent).
// Constraints on relations this dump does not recreate, and comments whose
// constraint is no longer live, are skipped.
func emitDumpConstraintComments(_ context.Context, s *dumpScript, w *dumpWriter) error {
	var comments []constraintComment
	if err := catalog.VisitConstraintComments(s.Catalog, func(d *catalog.Relation, oid ids.OID, text string) error {
		relation, ok := s.dumpConstraintRelation(d.Address().ObjectID)
		if !ok {
			return nil
		}
		name, ok := catalog.ConstraintNameByOID(d, oid)
		if !ok {
			return nil
		}
		comments = append(comments, constraintComment{owner: relation.Owner, schema: relation.Schema, table: relation.Name, name: name, text: text})
		return nil
	}); err != nil {
		return err
	}
	sort.Slice(comments, func(i, j int) bool {
		a, b := comments[i], comments[j]
		if a.schema != b.schema {
			return a.schema < b.schema
		}
		if a.table != b.table {
			return a.table < b.table
		}
		return a.name < b.name
	})
	for _, comment := range comments {
		if err := w.setOwner(comment.owner); err != nil {
			return err
		}
		qualified := catalog.QuoteIdentifier(comment.schema) + "." + catalog.QuoteIdentifier(comment.table)
		if err := w.emit("COMMENT ON CONSTRAINT " + catalog.QuoteIdentifier(comment.name) + " ON " + qualified + " IS " + dump.CommentLiteral(comment.text) + ";\n"); err != nil {
			return err
		}
	}
	return nil
}

// dumpConstraintRelation returns the captured declaration of a relation this
// dump recreates; comments on any other relation have no replayed target.
func (s *dumpScript) dumpConstraintRelation(oid ids.OID) (table.DumpRelation, bool) {
	if index, ok := s.TableIndices[oid]; ok {
		return s.Tables[index], true
	}
	relation, ok := s.ForeignTables[oid]
	return relation, ok
}
