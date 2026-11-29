//go:build !noservertests

package reference_test

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"stuntgres/reference/fixture"
)

const preparedCompletionTable = "prepared_completion_extended"

var preparedCompletionWarning = fixture.Diagnostic{
	Severity: "WARNING", SeverityUnlocalized: "WARNING",
	Code: "25P01", Message: "there is no transaction in progress",
}

// preparedCompletionWire is one raw pgx v5 connection that also records the
// notices each command emits, so PREPARE TRANSACTION keeps its exact warning.
type preparedCompletionWire struct {
	t       *testing.T
	ctx     context.Context
	conn    *pgconn.PgConn
	notices []fixture.Diagnostic
}

func newPreparedCompletionWire(t *testing.T, f *fixture.ServerFixture, b fixture.Backend) *preparedCompletionWire {
	t.Helper()
	config, err := pgconn.ParseConfig(f.DSNFor(b))
	if err != nil {
		t.Fatal(err)
	}
	w := &preparedCompletionWire{t: t, ctx: f.Ctx}
	config.OnNotice = func(_ *pgconn.PgConn, notice *pgconn.Notice) {
		w.notices = append(w.notices, fixture.ExtractDiagnostic(t, (*pgconn.PgError)(notice)))
	}
	conn, err := pgconn.ConnectConfig(f.Ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	w.conn = conn
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := conn.Close(ctx); err != nil {
			t.Errorf("close %s: %v", b.Name, err)
		}
	})
	return w
}

func (w *preparedCompletionWire) ready(want byte, notices ...fixture.Diagnostic) {
	w.t.Helper()
	if got := w.conn.TxStatus(); got != want || !reflect.DeepEqual(w.notices, notices) {
		w.t.Fatalf("ready=%c notices=%#v; want %c %#v", got, w.notices, want, notices)
	}
	w.notices = nil
}

// exec sends one simple-protocol Query and expects its single command tag.
func (w *preparedCompletionWire) exec(q, tag string, ready byte, notices ...fixture.Diagnostic) {
	w.t.Helper()
	results, err := w.conn.Exec(w.ctx, q).ReadAll()
	if err != nil || len(results) != 1 || results[0].Err != nil ||
		results[0].CommandTag.String() != tag || len(results[0].Rows) != 0 || len(results[0].FieldDescriptions) != 0 {
		w.t.Fatalf("%q: want %q and no rows/fields, got %+v, %v", q, tag, results, err)
	}
	w.ready(ready, notices...)
}

// extended sends one Parse/Bind/Describe/Execute/Sync cycle and expects its
// single command tag: the first Execute of an ordinary extended cycle.
func (w *preparedCompletionWire) extended(q, tag string, ready byte, notices ...fixture.Diagnostic) {
	w.t.Helper()
	result := w.conn.ExecParams(w.ctx, q, nil, nil, nil, nil).Read()
	if result.Err != nil || result.CommandTag.String() != tag || len(result.Rows) != 0 || len(result.FieldDescriptions) != 0 {
		w.t.Fatalf("extended %q: want %q and no rows/fields, got %+v", q, tag, result)
	}
	w.ready(ready, notices...)
}

// failure sends one simple-protocol Query that must fail with the exact
// diagnostic. Earlier multi-statement results carry no rows or fields.
func (w *preparedCompletionWire) failure(q, code, message string, ready byte) {
	w.t.Helper()
	results, err := w.conn.Exec(w.ctx, q).ReadAll()
	w.diagnostic(err, code, message)
	for _, result := range results {
		if result.Err != nil || len(result.Rows) != 0 || len(result.FieldDescriptions) != 0 {
			w.t.Fatalf("%q: failed statement published rows/fields: %+v", q, result)
		}
	}
	w.ready(ready)
}

func (w *preparedCompletionWire) extendedFailure(q, code, message string, ready byte) {
	w.t.Helper()
	result := w.conn.ExecParams(w.ctx, q, nil, nil, nil, nil).Read()
	w.diagnostic(result.Err, code, message)
	if result.CommandTag.String() != "" || len(result.Rows) != 0 || len(result.FieldDescriptions) != 0 {
		w.t.Fatalf("extended %q: refused statement published %+v", q, result)
	}
	w.ready(ready)
}

func (w *preparedCompletionWire) diagnostic(err error, code, message string) {
	w.t.Helper()
	want := fixture.Diagnostic{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: code, Message: message}
	fixture.AssertDiagnostic(w.t, err, &want)
}

// column reads one integer column and checks its complete result metadata.
func (w *preparedCompletionWire) column(q string, oid uint32) []string {
	w.t.Helper()
	results, err := w.conn.Exec(w.ctx, q).ReadAll()
	if err != nil || len(results) != 1 || results[0].Err != nil || len(results[0].FieldDescriptions) != 1 ||
		results[0].FieldDescriptions[0].DataTypeOID != oid || results[0].FieldDescriptions[0].Format != 0 {
		w.t.Fatalf("%q: %+v, %v", q, results, err)
	}
	w.ready('I')
	column := make([]string, len(results[0].Rows))
	for i, row := range results[0].Rows {
		if len(row) != 1 {
			w.t.Fatalf("%q row %d: %#v", q, i, row)
		}
		column[i] = string(row[0])
	}
	return column
}

func (w *preparedCompletionWire) entryCount(gid string) string {
	w.t.Helper()
	got := w.column("SELECT count(*) FROM pg_prepared_xacts WHERE gid = "+fixture.PreparedReferenceLiteral(gid), 20)
	if len(got) != 1 {
		w.t.Fatalf("prepared entry count for %q: %#v", gid, got)
	}
	return got[0]
}

func TestReferenceServerPreparedCompletionExtended(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, backend := range f.Backends() {
		t.Run(backend.Name, func(t *testing.T) {
			preparedCompletionBackend(t, f, backend)
		})
	}
}

func preparedCompletionBackend(t *testing.T, f *fixture.ServerFixture, b fixture.Backend) {
	actor := newPreparedCompletionWire(t, f, b)
	peer := newPreparedCompletionWire(t, f, b)
	prefix := "xa_ext_" + b.Name + "_"
	gid := func(name string) string { return prefix + name }
	commitRefusal, rollbackRefusal := "COMMIT PREPARED cannot run inside a transaction block", "ROLLBACK PREPARED cannot run inside a transaction block"
	actor.exec("CREATE TABLE "+preparedCompletionTable+"(v INT)", "CREATE TABLE", 'I')
	prepare := func(name string, value int) string {
		g := gid(name)
		fixture.PreparedReferenceCleanup(t, b, g)
		actor.exec("BEGIN", "BEGIN", 'T')
		actor.exec(fmt.Sprintf("INSERT INTO %s VALUES (%d)", preparedCompletionTable, value), "INSERT 0 1", 'T')
		actor.exec("PREPARE TRANSACTION "+fixture.PreparedReferenceLiteral(g), "PREPARE TRANSACTION", 'I')
		if got := peer.entryCount(g); got != "1" {
			t.Fatalf("prepare %q left count %q", g, got)
		}
		return g
	}
	completed := func(g, tag string) {
		if got := peer.entryCount(g); got != "0" {
			t.Fatalf("%s %q left count %q", tag, g, got)
		}
	}
	values := func() []string {
		return peer.column("SELECT v FROM "+preparedCompletionTable+" ORDER BY v", 23)
	}

	// The first Execute of an idle extended cycle completes both controls.
	extendedCommit := prepare("extended_commit", 1)
	actor.extended("COMMIT PREPARED "+fixture.PreparedReferenceLiteral(extendedCommit), "COMMIT PREPARED", 'I')
	completed(extendedCommit, "COMMIT PREPARED")
	if got := values(); !reflect.DeepEqual(got, []string{"1"}) {
		t.Fatalf("extended commit rows %#v", got)
	}
	extendedRollback := prepare("extended_rollback", 2)
	actor.extended("ROLLBACK PREPARED "+fixture.PreparedReferenceLiteral(extendedRollback), "ROLLBACK PREPARED", 'I')
	completed(extendedRollback, "ROLLBACK PREPARED")
	if got := values(); !reflect.DeepEqual(got, []string{"1"}) {
		t.Fatalf("extended rollback rows %#v", got)
	}

	// Admission precedes the GID lookup.
	for _, word := range []string{"COMMIT", "ROLLBACK"} {
		missing := gid("missing_" + word)
		message := `prepared transaction with identifier "` + missing + `" does not exist`
		actor.extendedFailure(word+" PREPARED "+fixture.PreparedReferenceLiteral(missing), "42704", message, 'I')
		if got := peer.entryCount(missing); got != "0" {
			t.Fatalf("missing %s PREPARED left count %q", word, got)
		}
	}

	// The simple single-statement path keeps both success tags.
	simpleCommit := prepare("simple_commit", 3)
	actor.exec("COMMIT PREPARED "+fixture.PreparedReferenceLiteral(simpleCommit), "COMMIT PREPARED", 'I')
	completed(simpleCommit, "COMMIT PREPARED")
	simpleRollback := prepare("simple_rollback", 4)
	actor.exec("ROLLBACK PREPARED "+fixture.PreparedReferenceLiteral(simpleRollback), "ROLLBACK PREPARED", 'I')
	completed(simpleRollback, "ROLLBACK PREPARED")
	if got := values(); !reflect.DeepEqual(got, []string{"1", "3"}) {
		t.Fatalf("simple completion rows %#v", got)
	}

	// A multi-statement simple Query runs in an implicit block: the completion
	// is refused, its INSERT rolls back, and the prepared entry survives until a
	// later single statement resolves it.
	multiCommit := prepare("multi_commit", 5)
	actor.failure(fmt.Sprintf("INSERT INTO %s VALUES (6); COMMIT PREPARED %s", preparedCompletionTable, fixture.PreparedReferenceLiteral(multiCommit)), "25001", commitRefusal, 'I')
	if got := peer.entryCount(multiCommit); got != "1" {
		t.Fatalf("multi-statement COMMIT refusal left count %q", got)
	}
	if got := values(); !reflect.DeepEqual(got, []string{"1", "3"}) {
		t.Fatalf("multi-statement COMMIT rows %#v", got)
	}
	actor.exec("ROLLBACK PREPARED "+fixture.PreparedReferenceLiteral(multiCommit), "ROLLBACK PREPARED", 'I')
	completed(multiCommit, "ROLLBACK PREPARED")
	multiRollback := prepare("multi_rollback", 7)
	actor.failure(fmt.Sprintf("INSERT INTO %s VALUES (8); ROLLBACK PREPARED %s", preparedCompletionTable, fixture.PreparedReferenceLiteral(multiRollback)), "25001", rollbackRefusal, 'I')
	if got := peer.entryCount(multiRollback); got != "1" {
		t.Fatalf("multi-statement ROLLBACK refusal left count %q", got)
	}
	if got := values(); !reflect.DeepEqual(got, []string{"1", "3"}) {
		t.Fatalf("multi-statement ROLLBACK rows %#v", got)
	}
	actor.exec("ROLLBACK PREPARED "+fixture.PreparedReferenceLiteral(multiRollback), "ROLLBACK PREPARED", 'I')
	completed(multiRollback, "ROLLBACK PREPARED")

	// An explicit block refuses both controls in both forms; the prepared entry
	// survives, and ROLLBACK restores the idle state for a later completion.
	blockCommit := prepare("block_commit", 9)
	for _, form := range []string{"extended", "simple"} {
		actor.exec("BEGIN", "BEGIN", 'T')
		if form == "extended" {
			actor.extendedFailure("COMMIT PREPARED "+fixture.PreparedReferenceLiteral(blockCommit), "25001", commitRefusal, 'E')
		} else {
			actor.failure("COMMIT PREPARED "+fixture.PreparedReferenceLiteral(blockCommit), "25001", commitRefusal, 'E')
		}
		if got := peer.entryCount(blockCommit); got != "1" {
			t.Fatalf("blocked %s COMMIT left count %q", form, got)
		}
		actor.exec("ROLLBACK", "ROLLBACK", 'I')
	}
	actor.exec("COMMIT PREPARED "+fixture.PreparedReferenceLiteral(blockCommit), "COMMIT PREPARED", 'I')
	completed(blockCommit, "COMMIT PREPARED")
	blockRollback := prepare("block_rollback", 10)
	for _, form := range []string{"extended", "simple"} {
		actor.exec("BEGIN", "BEGIN", 'T')
		if form == "extended" {
			actor.extendedFailure("ROLLBACK PREPARED "+fixture.PreparedReferenceLiteral(blockRollback), "25001", rollbackRefusal, 'E')
		} else {
			actor.failure("ROLLBACK PREPARED "+fixture.PreparedReferenceLiteral(blockRollback), "25001", rollbackRefusal, 'E')
		}
		if got := peer.entryCount(blockRollback); got != "1" {
			t.Fatalf("blocked %s ROLLBACK left count %q", form, got)
		}
		actor.exec("ROLLBACK", "ROLLBACK", 'I')
	}
	actor.extended("ROLLBACK PREPARED "+fixture.PreparedReferenceLiteral(blockRollback), "ROLLBACK PREPARED", 'I')
	completed(blockRollback, "ROLLBACK PREPARED")
	if got := values(); !reflect.DeepEqual(got, []string{"1", "3", "9"}) {
		t.Fatalf("explicit block rows %#v", got)
	}

	// A later Execute of the same cycle runs in its implicit block and is
	// refused, while the Sync still ends that block with ReadyForQuery I.
	pipelineGID := prepare("pipeline", 11)
	pipeline := actor.conn.StartPipeline(actor.ctx)
	pipeline.SendQueryParams("SELECT 1", nil, nil, nil, nil)
	pipeline.SendQueryParams("COMMIT PREPARED "+fixture.PreparedReferenceLiteral(pipelineGID), nil, nil, nil, nil)
	if err := pipeline.Sync(); err != nil {
		t.Fatal(err)
	}
	results, err := pipeline.GetResults()
	reader, ok := results.(*pgconn.ResultReader)
	if err != nil || !ok {
		t.Fatalf("pipeline first Execute: %T, %v", results, err)
	}
	first := reader.Read()
	if first.Err != nil || first.CommandTag.String() != "SELECT 1" || len(first.Rows) != 1 || len(first.Rows[0]) != 1 || string(first.Rows[0][0]) != "1" ||
		len(first.FieldDescriptions) != 1 || first.FieldDescriptions[0].DataTypeOID != 23 || first.FieldDescriptions[0].Format != 0 {
		t.Fatalf("pipeline first Execute result: %+v", first)
	}
	// GetResults reports a failed Execute as a typed nil *ResultReader plus
	// the error, so only a non-nil reader publishes a completion.
	results, err = pipeline.GetResults()
	if reader, ok := results.(*pgconn.ResultReader); !ok || reader != nil {
		t.Fatalf("pipeline refusal published %T", results)
	}
	want := fixture.Diagnostic{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "25001", Message: commitRefusal}
	fixture.AssertDiagnostic(t, err, &want)
	results, err = pipeline.GetResults()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := results.(*pgconn.PipelineSync); !ok {
		t.Fatalf("pipeline sync result: %T, %v", results, err)
	}
	if err := pipeline.Close(); err != nil {
		t.Fatal(err)
	}
	actor.ready('I')
	if got := peer.entryCount(pipelineGID); got != "1" {
		t.Fatalf("non-first Execute left count %q", got)
	}
	if got := values(); !reflect.DeepEqual(got, []string{"1", "3", "9"}) {
		t.Fatalf("pipeline refusal rows %#v", got)
	}
	actor.extended("COMMIT PREPARED "+fixture.PreparedReferenceLiteral(pipelineGID), "COMMIT PREPARED", 'I')
	completed(pipelineGID, "COMMIT PREPARED")
	if got := values(); !reflect.DeepEqual(got, []string{"1", "3", "9", "11"}) {
		t.Fatalf("pipeline completion rows %#v", got)
	}

	// PREPARE TRANSACTION admission and tags are unchanged.
	idleSimple := gid("idle_simple_prepare")
	actor.exec("PREPARE TRANSACTION "+fixture.PreparedReferenceLiteral(idleSimple), "ROLLBACK", 'I', preparedCompletionWarning)
	if got := peer.entryCount(idleSimple); got != "0" {
		t.Fatalf("idle simple PREPARE left count %q", got)
	}
	idleExtended := gid("idle_extended_prepare")
	actor.extended("PREPARE TRANSACTION "+fixture.PreparedReferenceLiteral(idleExtended), "ROLLBACK", 'I', preparedCompletionWarning)
	if got := peer.entryCount(idleExtended); got != "0" {
		t.Fatalf("idle extended PREPARE left count %q", got)
	}
	blockPrepare := gid("block_prepare")
	fixture.PreparedReferenceCleanup(t, b, blockPrepare)
	actor.exec("BEGIN", "BEGIN", 'T')
	actor.exec(fmt.Sprintf("INSERT INTO %s VALUES (13)", preparedCompletionTable), "INSERT 0 1", 'T')
	actor.extended("PREPARE TRANSACTION "+fixture.PreparedReferenceLiteral(blockPrepare), "PREPARE TRANSACTION", 'I')
	if got := peer.entryCount(blockPrepare); got != "1" {
		t.Fatalf("blocked PREPARE left count %q", got)
	}
	actor.extended("COMMIT PREPARED "+fixture.PreparedReferenceLiteral(blockPrepare), "COMMIT PREPARED", 'I')
	completed(blockPrepare, "COMMIT PREPARED")

	final := values()
	if !reflect.DeepEqual(final, []string{"1", "3", "9", "11", "13"}) {
		t.Fatalf("committed prepared rows %#v", final)
	}
	if got := peer.column("SELECT count(*) FROM pg_prepared_xacts WHERE gid LIKE '"+prefix+"%'", 20); !reflect.DeepEqual(got, []string{"0"}) {
		t.Fatalf("owned prepared entries %#v", got)
	}
}
