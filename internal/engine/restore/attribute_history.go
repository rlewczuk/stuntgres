package restore

import (
	"context"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/control"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/tablecmds"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/sqlstate"
)

func attributeRestoreBoundary() error {
	return sqlstate.New("0A000", "restore accepts only paired generated attribute constructors")
}

// The caller holds stage.Mu. Literal names supplement, never replace, the fresh
// constructor's destination-owned reference and current catalog lifetime.
func (r *restoreRun) attributeRelationLocked(auth core.AuthorizationView, target control.AttributeDropTarget) (*catalog.Relation, error) {
	ref, ok := r.attributes.constructors[target]
	if !ok || ref.Domain() != r.stage.Catalog.Domain || ref.Epoch != auth.Catalog.Epoch() {
		return nil, attributeRestoreBoundary()
	}
	d, ok := auth.Catalog.Relation(ref.Address)
	if !ok || d.Name() != target.Table || auth.Catalog.Get(d.Namespace()).Name() != target.Schema {
		return nil, attributeRestoreBoundary()
	}
	return d, nil
}

func attributeMemberMatches(d *catalog.Relation, m control.AttributeMember, name string) bool {
	i := d.IndexForAttribute(m.Number)
	if i < 0 || d.Columns[i].Name != name {
		return false
	}
	metadata := pgcatalog.AttributeMetadata(d, i)
	return metadata.Local == m.Local && int(metadata.Inheritance) == m.Inheritance
}

func (r *restoreRun) admitAttributeRetirement(op *session.Operation, s *parser.AlterTable) error {
	pair, ok := r.attributes.pairs.Drops[s]
	if !ok || len(s.Actions) != 1 || s.Actions[0].Column.Text != pair.Column || s.Only == pair.Recursive {
		return attributeRestoreBoundary()
	}
	e := r.stage
	e.Mu.Lock()
	defer e.Mu.Unlock()
	auth, err := e.AuthorizationLocked(op)
	if err != nil {
		return err
	}
	if err := op.Context().Err(); err != nil {
		return err
	}
	root, err := r.attributeRelationLocked(auth, pair.Target)
	if err != nil {
		return err
	}
	addresses := []ids.ObjectAddress{root.Address()}
	if pair.Recursive || root.RelationKind == catalog.TableRelation {
		addresses, err = attributeRetirementClosure(op.Context(), auth.Catalog, root.Address())
		if err != nil {
			return err
		}
	}
	var seen []control.AttributeDropTarget
	for _, address := range addresses {
		d := auth.Catalog.MustRelation(address)
		slot, exists := d.Index[pair.Column]
		if !exists {
			continue
		}
		target := control.AttributeDropTarget{Schema: auth.Catalog.Get(d.Namespace()).Name(), Table: d.Name()}
		at := slices.IndexFunc(pair.Participants, func(m control.AttributeMember) bool { return m.Target == target })
		if at < 0 {
			return attributeRestoreBoundary()
		}
		if _, err := r.attributeRelationLocked(auth, target); err != nil {
			return err
		}
		if !attributeMemberMatches(d, pair.Participants[at], pair.Column) {
			return attributeRestoreBoundary()
		}
		column := d.Columns[slot]
		number := d.Attributes[slot]
		// Policy-bearing tombstones use an inert text constructor so ordinary
		// storage/compression completions can run before retirement. Pairing
		// still requires the exact fresh qualified placeholder and closure.
		if column.Usage.Type == nil || !column.Nullable || column.Usage != column.Usage.Type.Usage() {
			return attributeRestoreBoundary()
		}
		if typ := column.Usage.Type.ID(); typ != sqltype.Int4 && typ != sqltype.Text {
			return attributeRestoreBoundary()
		}
		if _, exists := d.ColumnMeta.Defaults[number]; exists {
			return attributeRestoreBoundary()
		}
		if _, exists := d.ColumnMeta.Generations[number]; exists {
			return attributeRestoreBoundary()
		}
		if _, exists := d.ColumnMeta.Identities[number]; exists {
			return attributeRestoreBoundary()
		}
		if d.Foreign != nil && len(d.Foreign.Columns[number]) != 0 {
			return attributeRestoreBoundary()
		}
		if d.Security.ColumnACL[number].Explicit {
			return attributeRestoreBoundary()
		}
		for _, constraint := range d.Constraints.NotNull {
			if constraint.Attribute == number {
				return attributeRestoreBoundary()
			}
		}
		seen = append(seen, target)
	}
	if len(seen) != len(pair.Participants) {
		return attributeRestoreBoundary()
	}
	// The exact fresh constructor and inert retirement closure above grant
	// destination lookup only; ordinary ALTER still enforces ownership.
	r.cur.attributeConstruction = true
	delete(r.attributes.pairs.Drops, s)
	return nil // Ordinary isolated DDL owns all dependency checks and publication.
}

func (r *restoreRun) admitAttributeDefinition(op *session.Operation, s *parser.AlterTable) error {
	add, adding := r.attributes.pairs.Adds[s]
	target, constraint := r.attributes.pairs.Constraints[s]
	if adding {
		target = add.Target
	}
	if !adding && !constraint {
		return attributeRestoreBoundary()
	}
	if err := control.CheckAttributeDefinition(s); err != nil {
		return err
	}
	if s.Name.Parts[0].Text != target.Schema || s.Name.Parts[1].Text != target.Table {
		return attributeRestoreBoundary()
	}
	e := r.stage
	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(op)
	if err != nil {
		e.Mu.Unlock()
		return err
	}
	d, err := r.attributeRelationLocked(auth, target)
	if err == nil && adding && (d.ColumnMeta.HighWater+1 != add.Number || d.IndexForAttribute(add.Number) >= 0) {
		err = attributeRestoreBoundary()
	}
	e.Mu.Unlock()
	if err != nil {
		return err
	}
	// A paired staged declaration has its own fresh-constructor authority.
	// CHECKs may legitimately merge inherited definitions here; generation
	// recipes authorize a different replay path, not these constructors.
	r.cur.attributeConstruction = true
	if adding {
		r.cur.attributeAdd = &add
		delete(r.attributes.pairs.Adds, s)
	} else {
		delete(r.attributes.pairs.Constraints, s)
	}
	return nil
}

// Valid foreign keys use the incumbent deferred-target/finish binder. Their
// portable SQL runs after rows; native capture preserves that same final state.
func (r *restoreRun) beforeRestoreAttributeForeignKey(op *session.Operation, stmt parser.Statement) (bool, error) {
	s, ok := stmt.(*parser.AlterTable)
	if !ok || len(s.Actions) != 1 || s.Actions[0].Action != parser.AddForeignKey {
		return false, nil
	}
	target, paired := r.attributes.pairs.Constraints[s]
	if !paired {
		return false, nil
	}
	if r.physical.foreignKeyProvider != nil || r.cur.physicalConstructor != nil {
		return false, nil
	}
	if err := control.CheckAttributeDefinition(s); err != nil {
		return false, err
	}
	e := r.stage
	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(op)
	var d *catalog.Relation
	if err == nil {
		d, err = r.attributeRelationLocked(auth, target)
	}
	var ref ids.ObjectRef
	if err == nil {
		ref = auth.View.Ref(d.Address())
	}
	e.Mu.Unlock()
	if err != nil {
		return false, err
	}
	creation := &parser.CreateTable{Name: s.Name, Elements: []parser.TableElement{{ForeignKey: s.Actions[0].ForeignKey}}}
	pending, err := tablecmds.CaptureRestoredForeignKeys(e, op, table.ForeignKeyDeclarations(creation))
	if err != nil {
		return false, err
	}
	pending.Child = ref
	if err := tablecmds.ResolveRestoredForeignKeyTargets(e, &pending); err != nil {
		return false, err
	}
	r.physical.pendingForeignKeys = append(r.physical.pendingForeignKeys, pending)
	delete(r.attributes.pairs.Constraints, s)
	return true, nil
}

func (r *restoreRun) afterRestoreAttributeConstructor(_ *session.Operation, stmt parser.Statement, outcome control.Outcome) error {
	if foreign, ok := stmt.(*parser.ForeignDDL); ok && foreign.Action == "create" && foreign.Kind == "table" && foreign.Table != nil {
		stmt = foreign.Table
	}
	creation, ok := stmt.(*parser.CreateTable)
	if !ok {
		return nil
	}
	target, paired := r.attributes.pairs.Creates[creation]
	if !paired {
		return nil
	}
	if outcome.Created == (ids.ObjectRef{}) {
		return attributeRestoreBoundary()
	}
	r.attributes.constructors[target] = outcome.Created
	delete(r.attributes.pairs.Creates, creation)
	return nil
}

func (r *restoreRun) admitForeignAttributeOptions(op *session.Operation, s *parser.ForeignDDL) error {
	boundary := func() error {
		return sqlstate.New("0A000", "restore accepts only paired generated foreign column options")
	}
	pair, paired := r.attributes.pairs.ForeignOptions[s]
	action := control.ForeignAttributeOptions(s)
	if !paired || action == nil || action.Column.Text != pair.Column ||
		s.Name.Parts[0].Text != pair.Target.Schema || s.Name.Parts[1].Text != pair.Target.Table {
		return boundary()
	}
	e := r.stage
	e.Mu.Lock()
	defer e.Mu.Unlock()
	auth, err := e.AuthorizationLocked(op)
	if err != nil {
		return err
	}
	if err := op.Context().Err(); err != nil {
		return err
	}
	d, err := r.attributeRelationLocked(auth, pair.Target)
	if err != nil {
		return boundary()
	}
	if d.RelationKind != catalog.ForeignRelation || d.Foreign == nil {
		return boundary()
	}
	slot := d.IndexForAttribute(pair.Number)
	if slot < 0 || d.Columns[slot].Name != pair.Column || len(d.Foreign.Columns[pair.Number]) != 0 {
		return boundary()
	}
	delete(r.attributes.pairs.ForeignOptions, s)
	// This grants admission only. The original statement still runs ordinary
	// foreign target/owner admission and the actual current provider validator.
	return nil
}

func (r *restoreRun) afterRestoreAttributeDefinition(_ *session.Operation, stmt parser.Statement, _ control.Outcome) error {
	pair := r.cur.attributeAdd
	if pair == nil {
		return nil
	}
	s := stmt.(*parser.AlterTable)
	column := s.Actions[0].Definition
	view := r.stage.CatalogRead()
	for i, member := range pair.Participants {
		ref, ok := r.attributes.constructors[member.Target]
		if !ok {
			return attributeRestoreBoundary()
		}
		d, ok := view.Relation(ref.Address)
		if !ok || !attributeMemberMatches(d, member, column.Name) {
			return attributeRestoreBoundary()
		}
		creation := &parser.CreateTable{}
		if i == 0 {
			creation.Elements = []parser.TableElement{{Column: column}}
		}
		table.CaptureRestoredPlaceholders(view, ref, creation, r.history.placeholderOrigins)
		table.CaptureHistoricalRelation(view, ref, r.history.authority.Facts)
	}
	return nil
}

func (r *restoreRun) finishRestoreAttributeRetirements(_ context.Context, _ *session.Operation) error {
	if len(r.attributes.pairs.Drops)+len(r.attributes.pairs.Adds)+len(r.attributes.pairs.Constraints)+len(r.attributes.pairs.Creates)+len(
		r.attributes.pairs.Detaches,
	)+len(
		r.attributes.pairs.Teardowns,
	)+len(
		r.attributes.pairs.ForeignOptions,
	) != 0 {
		return sqlstate.New("0A000", "restore has unconsumed generated attribute constructors")
	}
	return nil
}
