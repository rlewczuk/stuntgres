package core_test

import (
	"errors"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/sqltype"
)

func plExceptionUnitScope(t *testing.T) (*core.Engine, *core.StatementScope) {
	t.Helper()
	e := engine.New()
	sess := enginetest.StartSession(t, e, nil)
	op := enginetest.TransactionOperation(t, sess)
	ref, err := e.Begin(op, session.TxOptions{})
	if err != nil {
		op.Done()
		t.Fatal(err)
	}
	s, err := e.StartStatement(op)
	if err != nil {
		op.Done()
		t.Fatal(err)
	}
	s.TxRef = ref
	core.SetScopeWorked(s, true)
	t.Cleanup(func() { _ = s.Finish(errors.New("unit cleanup")); op.Done() })
	return e, s
}

func TestPLExceptionCheckpoint(t *testing.T) {
	for _, capacity := range []int{1, 4, 128} {
		t.Run(string(rune('a'+capacity)), func(t *testing.T) {
			e, s := plExceptionUnitScope(t)
			a := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 90001}
			rows := make([]storage.RowVersion, 1, capacity)
			rows[0] = storage.RowVersion{Row: 1, Version: 1}
			s.Stage.Rows = map[ids.ObjectAddress][]storage.RowVersion{a: rows}
			s.Stage.Deletes = map[ids.ObjectAddress]*visibility.PrivateDeletes{a: {Rows: map[ids.RowID]visibility.DeleteCandidate{7: {Row: 7, Version: 7}}}}
			s.OwnWrites = map[ids.ObjectAddress][]storage.RowVersion{a: rows}
			s.OwnDeletes = s.Stage.Deletes
			text, _ := e.CatalogRead().LookupType(sqltype.Text)
			outerValue := sqltype.String(text, "outer")
			core.SetScopeForeignActionsSlot(s, &dml.ForeignKeyActionScope{Admissions: map[ids.ObjectAddress]*dml.ForeignKeyActionAdmission{a: {Jobs: []dml.ForeignKeyJob{{ChildKey: []sqltype.Value{outerValue}}}}}, Transitions: []dml.ForeignKeyActionTransition{{Relation: a, Next: rows[0], Command: 1}}})
			core.SetScopeIndexesSlot(s, &index.Scope{ExistingOutputs: map[ids.ObjectAddress]map[index.RowIdentity]storage.IndexOutput{a: {{Row: 1, Version: 1}: {}}}, ConstraintModes: index.ConstraintModes{ByConstraint: map[ids.OID]bool{1: false}, Events: []index.ConstraintEvent{{Row: 1, Version: 1}}}})
			core.SetScopeNotificationEvents(s, []session.Notification{{}})
			s.Op.Session.Settings.Values["application_name"] = "outer"
			nilToMarkedDrop := &table.DropPreparation{}
			preDrop := &table.DropPreparation{}
			postDrop := &table.DropPreparation{}
			afterRollbackDrop := &table.DropPreparation{}
			if s.DropConsumed(nil) || s.DropConsumed(nilToMarkedDrop) {
				t.Fatal("fresh scope reported consumed drop")
			}
			ref, command, frontier := s.TxRef, s.Owner.Command, e.Visibility.CommitSeq()
			rowFrontier, versionFrontier := e.Storage.RowFrontier(), e.Storage.VersionFrontier()
			mark, err := s.BeginPLException()
			if err != nil {
				t.Fatal(err)
			}
			if len(s.Owner.Savepoints) != 1 || !s.Owner.Savepoints[0].Internal {
				t.Fatal("internal mark not registered")
			}
			s.Stage.Rows[a] = append(s.Stage.Rows[a], storage.RowVersion{Row: 2, Version: 2})
			failedRows := s.Stage.Rows[a]
			s.Stage.Deletes[a].Set(visibility.DeleteCandidate{Row: 8, Version: 8})
			core.ScopeForeignActionsSlot(s).Admissions[a].Mutated = true
			core.ScopeForeignActionsSlot(s).Admissions[a].Jobs[0].ChildKey[0] = sqltype.String(text, "inner")
			core.ScopeForeignActionsSlot(s).Transitions[0].Checked = true
			core.ScopeForeignActionsSlot(s).Transitions = append(core.ScopeForeignActionsSlot(s).Transitions, dml.ForeignKeyActionTransition{Command: 2})
			core.ScopeForeignActionsSlot(s).ExclusionAdded = true
			core.ScopeIndexesSlot(s).ExistingOutputs[a][index.RowIdentity{Row: 2, Version: 2}] = storage.IndexOutput{}
			core.ScopeIndexesSlot(s).ConstraintModes.ByConstraint[1] = true
			core.ScopeIndexesSlot(s).ConstraintModes.Events = append(core.ScopeIndexesSlot(s).ConstraintModes.Events, index.ConstraintEvent{Row: 2})
			core.SetScopeMultiEvents(s, append(core.ScopeMultiEvents(s), lock.MultiEvent{}))
			core.SetScopeNotificationEvents(s, append(core.ScopeNotificationEvents(s), session.Notification{}))
			s.Op.Session.Settings.Values["application_name"] = "inner"
			s.MarkDropConsumed(nil)
			s.MarkDropConsumed(nilToMarkedDrop)
			if s.DropConsumed(nil) || !s.DropConsumed(nilToMarkedDrop) {
				t.Fatal("consumed drop mark not recorded")
			}
			core.SetScopeEffectSerial(s, 9)
			inner, err := s.BeginPLException()
			if err != nil {
				t.Fatal(err)
			}
			s.Stage.Rows[a] = []storage.RowVersion{{Row: 1, Version: 11}, {Row: 3, Version: 3}}
			s.Stage.Replacing = true
			if err := s.EndPLException(inner, false, nil); err != nil {
				t.Fatal(err)
			}
			if !s.Stage.Replacing || s.Stage.Rows[a][0].Version != 11 {
				t.Fatal("successful inner release discarded effects")
			}
			if err := s.EndPLException(mark, true, errors.New("body")); err != nil {
				t.Fatal(err)
			}
			deleted, deletedOK := s.Stage.Deletes[a].Lookup(7, 7)
			if len(s.Stage.Rows[a]) != 1 || s.Stage.Rows[a][0].Version != 1 || s.Stage.Replacing || s.Stage.Deletes[a].Len() != 1 || !deletedOK || deleted.Version != 7 {
				t.Fatal("stage prefix/deletion root not restored")
			}
			s.Stage.Rows[a] = append(s.Stage.Rows[a], storage.RowVersion{Row: 9, Version: 9})
			if len(failedRows) != 2 || failedRows[1].Version != 2 || rows[0].Version != 1 {
				t.Fatal("rollback/reappend overwrote retained roots")
			}
			if core.ScopeForeignActionsSlot(s).Admissions[a].Mutated || len(core.ScopeForeignActionsSlot(s).Transitions) != 1 || core.ScopeForeignActionsSlot(s).Transitions[0].Checked || !sqltype.SameDatum(core.ScopeForeignActionsSlot(s).Admissions[a].Jobs[0].ChildKey[0], outerValue) || core.ScopeForeignActionsSlot(s).ExclusionAdded {
				t.Fatal("mutable FK roots/progress not restored")
			}
			if len(core.ScopeIndexesSlot(s).ExistingOutputs[a]) != 1 || core.ScopeIndexesSlot(s).ConstraintModes.ByConstraint[1] || len(core.ScopeIndexesSlot(s).ConstraintModes.Events) != 1 || len(core.ScopeMultiEvents(s)) != 0 || len(core.ScopeNotificationEvents(s)) != 1 {
				t.Fatal("index/exclusion/notification suffix leaked")
			}
			if s.Op.Session.Settings.Values["application_name"] != "outer" || len(s.OwnWrites[a]) != 1 || s.OwnDeletes[a].Len() != 1 || s.DropConsumed(nilToMarkedDrop) {
				t.Fatal("settings/own read roots or nil drops not restored")
			}
			if s.TxRef != ref || s.Owner.Command != command || e.Visibility.CommitSeq() != frontier || core.ScopeEffectSerial(s) != 9 || e.Storage.RowFrontier() != rowFrontier || e.Storage.VersionFrontier() != versionFrontier {
				t.Fatal("checkpoint rewound/advanced snapshot or identity")
			}
			if err := s.EndPLException(mark, true, nil); err == nil {
				t.Fatal("double disposition accepted")
			}
			next, err := s.BeginPLException()
			if err != nil {
				t.Fatal(err)
			}
			foreign := &core.StatementScope{Owner: s.Owner}
			if err := foreign.EndPLException(next, true, nil); err == nil {
				t.Fatal("foreign statement checkpoint accepted")
			}
			nested, err := s.BeginPLException()
			if err != nil {
				t.Fatal(err)
			}
			if err := s.EndPLException(next, true, nil); err == nil {
				t.Fatal("out-of-order checkpoint accepted")
			}
			if err := s.EndPLException(nested, true, nil); err != nil {
				t.Fatal(err)
			}
			if err := s.EndPLException(next, false, nil); err != nil {
				t.Fatal(err)
			}
			if len(s.Owner.Savepoints) != 0 {
				t.Fatal("internal mark leaked")
			}
			s.MarkDropConsumed(preDrop)
			outerDrops, err := s.BeginPLException()
			if err != nil {
				t.Fatal(err)
			}
			innerDrops, err := s.BeginPLException()
			if err != nil {
				t.Fatal(err)
			}
			s.MarkDropConsumed(postDrop)
			if !s.DropConsumed(preDrop) || !s.DropConsumed(postDrop) {
				t.Fatal("live consumed drops missing before rollback")
			}
			if err := s.EndPLException(innerDrops, true, nil); err != nil {
				t.Fatal(err)
			}
			if !s.DropConsumed(preDrop) || s.DropConsumed(postDrop) {
				t.Fatal("inner rollback did not preserve pre-checkpoint key and undo post-checkpoint key")
			}
			s.MarkDropConsumed(afterRollbackDrop)
			if !s.DropConsumed(afterRollbackDrop) {
				t.Fatal("post-rollback mark not recorded")
			}
			if err := s.EndPLException(outerDrops, true, nil); err != nil {
				t.Fatal(err)
			}
			if !s.DropConsumed(preDrop) || s.DropConsumed(postDrop) || s.DropConsumed(afterRollbackDrop) {
				t.Fatal("outer rollback aliased inner checkpoint/rollback map")
			}
			if len(s.Owner.Savepoints) != 0 {
				t.Fatal("internal mark leaked")
			}
		})
	}
}
