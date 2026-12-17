package core_test

import (
	"errors"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func wantErrorText(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || err.Error() != want {
		t.Fatalf("got %v, want %q", err, want)
	}
}

// Each latest-row read keeps its own gate: UPDATE and MERGE need the
// reference's epoch, DELETE only the candidate's storage identity, and a
// conflict update the probed parent's row shape. Missing rows report the
// kind's own predecessor error.
func TestStatementHostLatestRowGates(t *testing.T) {
	e := engine.New()
	s := enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, s, "CREATE TABLE t(v INT)")
	enginetest.SessionSQL(t, s, "INSERT INTO t VALUES(1),(2)")
	scope, b, source := deleteProbeScope(t, s)
	h := scope.WriteHost()
	version := source.Heap.Committed[0]
	deletion := visibility.DeleteCandidate{Ref: b.Ref, Storage: b.Storage, Row: version.Row, Version: version.Version}
	update := dml.UpdateCandidate{RowVersion: version}
	stale := b.Ref
	stale.Epoch++

	for _, tc := range []struct {
		name string
		read func() (dml.LatestRow, error)
	}{
		{"update", func() (dml.LatestRow, error) { return h.LatestUpdateRow(dml.NewUpdateRowRequest(b.Ref, update)) }},
		{"merge", func() (dml.LatestRow, error) { return h.LatestMergeRow(dml.NewMergeRowRequest(b.Ref, update)) }},
		{"delete", func() (dml.LatestRow, error) { return h.LatestDeleteRow(dml.NewDeleteRowRequest(deletion)) }},
	} {
		latest, err := tc.read()
		if err != nil || !latest.Live || latest.Version.Row != version.Row || latest.Version.Version != version.Version {
			t.Fatal(tc.name, latest, err)
		}
	}
	for _, tc := range []struct {
		name string
		read func() (dml.LatestRow, error)
	}{
		{"update", func() (dml.LatestRow, error) { return h.LatestUpdateRow(dml.NewUpdateRowRequest(stale, update)) }},
		{"merge", func() (dml.LatestRow, error) { return h.LatestMergeRow(dml.NewMergeRowRequest(stale, update)) }},
	} {
		if _, err := tc.read(); !errors.Is(err, ids.ErrCatalogReplaced) {
			t.Fatal(tc.name, "stale epoch admitted", err)
		}
	}
	staleDeletion := deletion
	staleDeletion.Ref = stale
	if latest, err := h.LatestDeleteRow(dml.NewDeleteRowRequest(staleDeletion)); err != nil || latest.Version.Row != version.Row {
		t.Fatal("deletion gates on storage identity, not the epoch", latest, err)
	}
	copied := *b.Storage
	moved := deletion
	moved.Storage = &copied
	if _, err := h.LatestDeleteRow(dml.NewDeleteRowRequest(moved)); !errors.Is(err, ids.ErrCatalogReplaced) {
		t.Fatal("copied storage admitted", err)
	}

	missing := update
	missing.Row = version.Row + 1000
	missingDeletion := deletion
	missingDeletion.Row = missing.Row
	_, err := h.LatestUpdateRow(dml.NewUpdateRowRequest(b.Ref, missing))
	wantErrorText(t, err, "stuntgres: invalid update predecessor")
	_, err = h.LatestMergeRow(dml.NewMergeRowRequest(b.Ref, missing))
	wantErrorText(t, err, "stuntgres: invalid MERGE predecessor")
	_, err = h.LatestDeleteRow(dml.NewDeleteRowRequest(missingDeletion))
	wantErrorText(t, err, "stuntgres: invalid deletion predecessor")

	reshaped := *b.Relation
	reshaped.Columns = append(slices.Clone(reshaped.Columns), catalog.Column{Name: "extra"})
	reshaped.Attributes = append(slices.Clone(reshaped.Attributes), int32(len(reshaped.Columns)))
	conflict := dml.ConflictUpdateRowRequest{RowLookup: dml.RowLookup{Ref: b.Ref, Row: version.Row}, Parent: &reshaped}
	if _, err := h.LatestConflictUpdateRow(conflict); !errors.Is(err, ids.ErrCatalogReplaced) {
		t.Fatal("changed parent shape admitted", err)
	}
	if err := scope.Finish(nil); err != nil {
		t.Fatal(err)
	}
	enginetest.LockEmpty(t, e)
}

// Under a retained snapshot, UPDATE, DELETE and MERGE reject later
// committed changes rather than following a successor outside the snapshot.
func TestStatementHostLatestRowIsolation(t *testing.T) {
	e := engine.New()
	reader := enginetest.StartSession(t, e, nil)
	writer := enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, writer, "CREATE TABLE t(v INT)")
	enginetest.SessionSQL(t, writer, "INSERT INTO t VALUES(1),(2)")
	enginetest.SessionSQL(t, reader, "BEGIN ISOLATION LEVEL REPEATABLE READ")
	enginetest.SessionSQL(t, reader, "SELECT v FROM t")
	enginetest.SessionSQL(t, writer, "UPDATE t SET v = 10 WHERE v = 1")
	enginetest.SessionSQL(t, writer, "DELETE FROM t WHERE v = 2")
	scope, b, source := deleteProbeScope(t, reader)
	h := scope.WriteHost()
	if len(source.Heap.Committed) != 2 {
		t.Fatal("snapshot rows", len(source.Heap.Committed))
	}
	var updated, deleted dml.UpdateCandidate
	for _, version := range source.Heap.Committed {
		if v, _ := version.Values[0].Integer(); v == 1 {
			updated.RowVersion = version
		} else {
			deleted.RowVersion = version
		}
	}
	_, err := h.LatestUpdateRow(dml.NewUpdateRowRequest(b.Ref, updated))
	wantSerialization(t, err, "could not serialize access due to concurrent update")
	_, err = h.LatestUpdateRow(dml.NewUpdateRowRequest(b.Ref, deleted))
	wantSerialization(t, err, "could not serialize access due to concurrent delete")
	_, err = h.LatestDeleteRow(dml.NewDeleteRowRequest(visibility.DeleteCandidate{Ref: b.Ref, Storage: b.Storage, Row: deleted.Row, Version: deleted.Version}))
	wantSerialization(t, err, "could not serialize access due to concurrent delete")
	_, err = h.LatestMergeRow(dml.NewMergeRowRequest(b.Ref, updated))
	wantSerialization(t, err, "could not serialize access due to concurrent update")
	_, err = h.LatestMergeRow(dml.NewMergeRowRequest(b.Ref, deleted))
	wantSerialization(t, err, "could not serialize access due to concurrent delete")
	_ = scope.Finish(err)
}

func wantSerialization(t *testing.T, err error, message string) {
	t.Helper()
	var diagnostic *sqlstate.Error
	if !errors.As(err, &diagnostic) || diagnostic.Code != "40001" || diagnostic.Message != message {
		t.Fatalf("got %v, want 40001 %q", err, message)
	}
}

// StageReplacement leaves the batch unstaged when the unique binding is
// stale, drops queued physical events on failure and flushes them after a
// successful window.
func TestStatementHostStageReplacement(t *testing.T) {
	e := engine.New()
	s := enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, s, "CREATE TABLE t(v INT)")
	enginetest.SessionSQL(t, s, "INSERT INTO t VALUES(1)")
	scope, b, source := deleteProbeScope(t, s)
	h := scope.WriteHost()
	old := source.Heap.Committed[:1]
	var accepted [1]storage.RowVersion
	batch := index.WriteBatch{Values: [][]sqltype.Value{old[0].Values}, ActionMode: lock.MultiNoKeyAction, Accepted: accepted[:]}
	if err := h.AcquireUpdateRow(b.Ref, old[0], lock.ForNoKeyUpdate, dml.TupleWait{}); err != nil {
		t.Fatal(err)
	}

	scope.IndexBindings = map[ids.ObjectAddress]*index.UniqueWriteBinding{b.Ref.Address: {}}
	stale, err := h.StageReplacement(b.Ref, old, batch, nil, dml.ReplaceMerge)
	if err != nil || !stale.IndexStale || len(scope.Stage.Rows[b.Ref.Address]) != 0 || accepted[0].Version != 0 {
		t.Fatal("stale binding staged", stale, err)
	}
	delete(scope.IndexBindings, b.Ref.Address)

	core.SetScopeMultiEvents(scope, []lock.MultiEvent{{}})
	_, err = h.StageReplacement(b.Ref, old, index.WriteBatch{ActionMode: lock.MultiNoKeyAction}, nil, dml.ReplaceMerge)
	wantErrorText(t, err, "stuntgres: invalid update stage")
	if core.ScopeMultiEvents(scope) != nil {
		t.Fatal("failed window kept its physical events")
	}

	stale, err = h.StageReplacement(b.Ref, old, batch, nil, dml.ReplaceMerge)
	staged := scope.Stage.Rows[b.Ref.Address]
	if err != nil || stale.IndexStale || stale.RecheckIndex >= 0 || len(staged) != 1 || staged[0].Row != old[0].Row || staged[0].Version == old[0].Version {
		t.Fatal("replacement not staged", stale, err, staged)
	}
	if accepted[0].Version != staged[0].Version || accepted[0].Row != old[0].Row || accepted[0].InsertFullXID == 0 || accepted[0].InsertFullXID != staged[0].InsertFullXID {
		t.Fatal("RETURNING did not capture the admitted physical successor", accepted[0], staged[0])
	}
	if len(core.ScopeMultiEvents(scope)) != 0 {
		t.Fatal("physical events not flushed")
	}
	_ = scope.Finish(errors.New("rollback"))
	enginetest.LockEmpty(t, e)
}

// PrepareReplacement checks the stage authority before the statement, and
// the statement before an internal FK action's admission.
func TestStatementHostPrepareReplacement(t *testing.T) {
	e := engine.New()
	s := enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, s, "CREATE TABLE t(v INT)")
	enginetest.SessionSQL(t, s, "INSERT INTO t VALUES(1)")
	scope, b, source := deleteProbeScope(t, s)
	old := source.Heap.Committed[:1]
	if err := scope.WriteHost().PrepareReplacement(b.Ref, old); err != nil {
		t.Fatal(err)
	}
	scope.ForeignKeyActionAuth = &core.AuthorizationView{}
	wantErrorText(t, scope.WriteHost().PrepareReplacement(b.Ref, old), "stuntgres: missing writable internal action admission")
	scope.ForeignKeyActionAuth = nil
	if err := scope.Finish(nil); err != nil {
		t.Fatal(err)
	}
	copied := core.StatementScope{Owner: scope.Owner, Op: scope.Op, TxRef: scope.TxRef, CommandID: scope.CommandID, LockTicket: scope.LockTicket}
	wantErrorText(t, copied.WriteHost().PrepareReplacement(b.Ref, old), "stuntgres: foreign or missing write stage")
	scope.ForeignKeyActionAuth = &core.AuthorizationView{}
	wantErrorText(t, scope.WriteHost().PrepareReplacement(b.Ref, old), "stuntgres: inactive statement scope")
	scope.ForeignKeyActionAuth = nil
	enginetest.LockEmpty(t, e)
}

// The statement slots read without allocating until a writer allocates them,
// and the statement's ticket, catalog reads and activity follow the scope.
func TestStatementHostStatementSlots(t *testing.T) {
	e := engine.New()
	s := enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, s, "CREATE TABLE t(v INT)")
	scope, _, _ := deleteProbeScope(t, s)
	h := scope.WriteHost()
	if h.IndexScope(false) != nil || h.ForeignKeyActions(false) != nil {
		t.Fatal("slot read allocated")
	}
	indexes, actions := h.IndexScope(true), h.ForeignKeyActions(true)
	if indexes == nil || actions == nil || h.IndexScope(false) != indexes || h.ForeignKeyActions(false) != actions {
		t.Fatal("allocated slot not retained", indexes, actions)
	}
	if h.Ticket() == nil || h.Ticket() != scope.LockTicket {
		t.Fatal("ticket", h.Ticket())
	}
	if h.Operation() == nil || h.Operation() != scope.Op {
		t.Fatal("operation of another statement", h.Operation())
	}
	state := e.Catalog.State
	if read := h.CatalogRead(state); read.State() != state {
		t.Fatal("catalog read of another state")
	}
	if err := h.Active(); err != nil {
		t.Fatal(err)
	}
	if err := scope.Finish(nil); err != nil {
		t.Fatal(err)
	}
	wantErrorText(t, h.Active(), "stuntgres: inactive statement scope")
	enginetest.LockEmpty(t, e)
}

// ReadmitRevalidation readmits under the current authority and releases
// Engine.mu on both its success and its capture failure.
func TestStatementHostReadmitRevalidation(t *testing.T) {
	e := engine.New()
	s := enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, s, "CREATE TABLE t(v INT UNIQUE)")
	scope, b, _ := deleteProbeScope(t, s)
	h := scope.WriteHost()
	binding, err := dml.BindUniqueWrite(scope.WriteHost(), b.Ref)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.ReadmitRevalidation(binding, binding); err != nil {
		t.Fatal(err)
	}
	if !e.Mu.TryLock() {
		t.Fatal("Engine.mu held after readmission")
	}
	e.Mu.Unlock()
	scope.ForeignKeyActionAuth = &core.AuthorizationView{}
	if err := h.ReadmitRevalidation(binding, binding); err == nil {
		t.Fatal("unknown acting principal admitted")
	}
	scope.ForeignKeyActionAuth = nil
	if !e.Mu.TryLock() {
		t.Fatal("Engine.mu held after a failed capture")
	}
	e.Mu.Unlock()
	_ = scope.Finish(errors.New("rollback"))
	enginetest.LockEmpty(t, e)
}
