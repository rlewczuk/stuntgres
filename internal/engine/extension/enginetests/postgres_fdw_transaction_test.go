package enginetests

import (
	"context"
	"errors"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/remote"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

const (
	settlementStart            = "START TRANSACTION ISOLATION LEVEL REPEATABLE READ"
	settlementCommit           = "COMMIT TRANSACTION"
	settlementAbort            = "ABORT TRANSACTION"
	settlementStatement        = "SAVEPOINT pgfdw_statement"
	settlementUndoStatement    = "ROLLBACK TO SAVEPOINT pgfdw_statement"
	settlementReleaseStatement = "RELEASE SAVEPOINT pgfdw_statement"
	settlementSelect           = "SELECT id FROM public.held"
	settlementDeclare          = "DECLARE c1 CURSOR FOR\n" + settlementSelect
	settlementFetch            = "FETCH 100 FROM c1"
)

func TestPostgresFDWSettlementResult(t *testing.T) {
	e := engine.New()
	start := settlementCommand(settlementStart, "START TRANSACTION")
	commit := settlementCommand(settlementCommit, "COMMIT")
	abort := settlementCommand(settlementAbort, "ROLLBACK")
	statement := settlementCommand(settlementStatement, "SAVEPOINT")
	undoStatement := settlementCommand(settlementUndoStatement, "ROLLBACK")
	releaseStatement := settlementCommand(settlementReleaseStatement, "RELEASE")
	transportFailure := errors.New("wire failed without a transaction result")
	closeFailure := errors.New("wire close failed after settlement")

	t.Run("confirmed_commit", func(t *testing.T) {
		ctx, source, wire := newSettlementSource(t, e, true, start, commit)
		tx := source.begin(t, ctx)
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		assertNoRetry(t, ctx, tx)
		source.assertDisposition(t, wire, true)
	})
	t.Run("confirmed_rollback_ignores_cancel", func(t *testing.T) {
		ctx, source, wire := newSettlementSource(t, e, true, start, abort)
		tx := source.begin(t, ctx)
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		if err := tx.Rollback(canceled); err != nil {
			t.Fatal(err)
		}
		assertNoRetry(t, ctx, tx)
		source.assertDisposition(t, wire, true)
	})
	t.Run("confirmed_commit_with_close_failure", func(t *testing.T) {
		ctx, source, wire := newSettlementSource(t, e, false, start, commit)
		wire.closeError = closeFailure
		tx := source.begin(t, ctx)
		if err := tx.Commit(ctx); err != closeFailure {
			t.Fatalf("confirmed command must report the original close failure, got %v", err)
		}
		assertNoRetry(t, ctx, tx)
		source.assertDisposition(t, wire, false)
	})

	for _, test := range []struct {
		name    string
		results []catalog.ExternalSQLResult
	}{
		{"missing_result", nil},
		{"missing_tag", []catalog.ExternalSQLResult{{}}},
		{"multiple", []catalog.ExternalSQLResult{{CommandTag: "COMMIT"}, {CommandTag: "COMMIT"}}},
		{"tuple", []catalog.ExternalSQLResult{{Tuple: true, CommandTag: "COMMIT"}}},
		{"wrong_tag", []catalog.ExternalSQLResult{{CommandTag: "commit"}}},
		{"rolled_back_instead", []catalog.ExternalSQLResult{{CommandTag: "ROLLBACK"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, source, wire := newSettlementSource(t, e, true, start, settlementStep{query: settlementCommit, results: test.results})
			tx := source.begin(t, ctx)
			assertOrdinarySettlementError(t, tx.Commit(ctx))
			assertNoRetry(t, ctx, tx)
			source.assertDisposition(t, wire, false)
		})
	}

	t.Run("failed_begin_discards", func(t *testing.T) {
		ctx, source, wire := newSettlementSource(t, e, true, settlementCommand(settlementStart, "BEGIN"))
		wire.closeError = closeFailure
		tx, err := extension.StockPostgresFDW.BeginForeignTransaction(ctx, catalog.ForeignRequest{ExternalSQL: source})
		if tx != nil || !errors.Is(err, closeFailure) || err == closeFailure {
			t.Fatalf("unconfirmed START must report failure and cleanup without a transaction: %v, %v", tx, err)
		}
		assertOrdinarySettlementError(t, err)
		source.assertDisposition(t, wire, false)
	})
	t.Run("failed_rollback_discards", func(t *testing.T) {
		failedAbort := abort
		failedAbort.err = transportFailure
		ctx, source, wire := newSettlementSource(t, e, true, start, failedAbort)
		tx := source.begin(t, ctx)
		if err := tx.Rollback(ctx); err != transportFailure {
			t.Fatalf("abort lost ordinary cause: %v", err)
		}
		assertNoRetry(t, ctx, tx)
		source.assertDisposition(t, wire, false)
	})
	t.Run("fatal_rollback_keeps_close_failure", func(t *testing.T) {
		fatal := &sqlstate.Error{
			Severity: "FATAL", SeverityUnlocalized: "FATAL",
			Code: "57P01", Message: "terminating connection due to administrator command",
		}
		remote := settlementStep{query: settlementAbort, err: fatal}
		ctx, source, wire := newSettlementSource(t, e, true, start, remote)
		wire.closeError = closeFailure
		tx := source.begin(t, ctx)
		err := tx.Rollback(ctx)
		if !errors.Is(err, fatal) || !errors.Is(err, closeFailure) {
			t.Fatalf("abort lost source or cleanup cause: %v", err)
		}
		var notices []sqlstate.Error
		if got := extension.ReportPostgresFDWAbortWarning(err, func(d sqlstate.Error) { notices = append(notices, d) }); got != closeFailure {
			t.Fatalf("reporting hid the independent Close failure: %v", got)
		}
		want := sqlstate.Error{
			Severity: "WARNING", SeverityUnlocalized: "WARNING", Code: "08006",
			Message: "FATAL:  terminating connection due to administrator command\nserver closed the connection unexpectedly\n\tThis probably means the server terminated abnormally\n\tbefore or while processing the request.",
			Context: "remote SQL command: ABORT TRANSACTION",
		}
		if len(notices) != 1 || notices[0] != want {
			t.Fatalf("abort cleanup notices = %#v; want %#v", notices, want)
		}
		assertNoRetry(t, ctx, tx)
		source.assertDisposition(t, wire, false)
	})
	t.Run("commit_canceled_after_admission", func(t *testing.T) {
		ctx, source, wire := newSettlementSource(t, e, true, start, commit)
		tx := source.begin(t, ctx)
		commandCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		wire.steps[0].beforeResult = cancel // Withhold the confirmation from the caller's canceled operation.
		err := tx.Commit(commandCtx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled COMMIT returned %v", err)
		}
		assertOrdinarySettlementError(t, err)
		assertNoRetry(t, ctx, tx)
		source.assertDisposition(t, wire, false)
	})
	t.Run("remote_diagnostic_and_cleanup", func(t *testing.T) {
		const sourceContext = `PL/pgSQL function "pf source ""quoted".tx_completion_reject() line 3 at RAISE`
		cause := &sqlstate.Error{
			Severity: "localized fatal", SeverityUnlocalized: "FATAL",
			Code: "23514", Message: "deferred stock effect rejected",
			Detail: "The source rejected marker 104 at transaction completion.", Hint: "Use a different marker.",
			Context: sourceContext, Position: "2", InternalPosition: "4", InternalQuery: "internal statement",
			Schema: "source", Table: "target", Column: "id", DataType: "integer", Constraint: "guard",
			File: "remote.c", Line: "1", Routine: "remote_error",
		}
		ctx, source, wire := newSettlementSource(t, e, true, start, settlementStep{query: settlementCommit, err: cause})
		wire.closeError = closeFailure
		tx := source.begin(t, ctx)
		err := tx.Commit(ctx)
		if !errors.Is(err, cause) || !errors.Is(err, closeFailure) {
			t.Fatalf("settlement lost original remote or cleanup error: %v", err)
		}
		want := sqlstate.Error{
			Severity: "ERROR", SeverityUnlocalized: "ERROR",
			Code: "23514", Message: "deferred stock effect rejected",
			Detail: "The source rejected marker 104 at transaction completion.", Hint: "Use a different marker.",
			Context: sourceContext + "\nremote SQL command: COMMIT TRANSACTION",
		}
		var diagnostic *sqlstate.Error
		if !errors.As(err, &diagnostic) || *diagnostic != want {
			t.Fatalf("stock diagnostic = %#v; want %#v", diagnostic, want)
		}
		assertNoRetry(t, ctx, tx)
		source.assertDisposition(t, wire, false)
	})

	t.Run("confirmed_marks_and_recoverable_scan", func(t *testing.T) {
		const mark = `owner"3`
		scanFailure := sqlstate.New("22012", "division by zero")
		ctx, source, wire := newSettlementSource(t, e, true, start,
			settlementCommand(`SAVEPOINT "owner""3"`, "SAVEPOINT"),
			statement, settlementCommand(settlementDeclare, "DECLARE CURSOR"),
			settlementStep{query: settlementFetch, err: scanFailure}, undoStatement, releaseStatement,
			settlementCommand(`ROLLBACK TO SAVEPOINT "owner""3"`, "ROLLBACK"),
			settlementCommand(`RELEASE SAVEPOINT "owner""3"`, "RELEASE"), commit)
		tx := source.begin(t, ctx)
		marks := tx.(catalog.ForeignTransactionSavepoints)
		if err := marks.Savepoint(ctx, mark); err != nil {
			t.Fatal(err)
		}
		if err := tx.BeginStatement(ctx); err != nil {
			t.Fatal(err)
		}
		scan := source.scan(t, ctx, tx)
		if row, ok, err := scan.IterateForeignScan(ctx); row != nil || ok || !errors.Is(err, scanFailure) {
			t.Fatalf("scan failure = %v, %t, %v", row, ok, err)
		} else {
			var diagnostic *sqlstate.Error
			if !errors.As(err, &diagnostic) || diagnostic.Context != "remote SQL command: SELECT id FROM public.held" {
				t.Fatalf("stock scan diagnostic = %#v", diagnostic)
			}
		}
		if err := scan.EndForeignScan(ctx); err != nil {
			t.Fatal(err)
		}
		if err := tx.EndStatement(ctx, false); err != nil {
			t.Fatal(err)
		}
		if err := marks.RollbackTo(ctx, mark); err != nil {
			t.Fatal(err)
		}
		if err := marks.Release(ctx, mark); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		source.assertDisposition(t, wire, true)
	})
	t.Run("failed_statement_rollback_stops_cleanup_commands", func(t *testing.T) {
		ctx, source, wire := newSettlementSource(t, e, true, start, statement, settlementCommand(settlementUndoStatement, "SAVEPOINT"))
		tx := source.begin(t, ctx)
		if err := tx.BeginStatement(ctx); err != nil {
			t.Fatal(err)
		}
		assertOrdinarySettlementError(t, tx.EndStatement(ctx, false))
		assertNoRetry(t, ctx, tx)
		source.assertDisposition(t, wire, false)
	})
	t.Run("discard_retires_retained_scan", func(t *testing.T) {
		fetch := settlementStep{query: settlementFetch, results: []catalog.ExternalSQLResult{{
			Tuple: true, Columns: []catalog.ExternalSQLColumn{{Name: "id", TypeOID: 23}},
			RowCount: 2, Cells: []catalog.ExternalSQLCell{{Text: "7"}, {Text: "11"}}, CommandTag: "FETCH 2",
		}}}
		ctx, source, wire := newSettlementSource(t, e, true, start, settlementCommand(settlementDeclare, "DECLARE CURSOR"), fetch,
			settlementCommand(`SAVEPOINT "owner3"`, "ROLLBACK"))
		tx := source.begin(t, ctx)
		scan := source.scan(t, ctx, tx)
		if row, ok, err := scan.IterateForeignScan(ctx); err != nil || !ok || len(row) != 1 || row[0] != "7" {
			t.Fatalf("expected an open scan with a second buffered row, first row %v, %t, %v", row, ok, err)
		}
		assertOrdinarySettlementError(t, tx.(catalog.ForeignTransactionSavepoints).Savepoint(ctx, "owner3"))
		if row, ok, err := scan.IterateForeignScan(ctx); err == nil || row != nil || ok {
			t.Fatalf("discarded scan emitted a buffered row: %v, %t, %v", row, ok, err)
		}
		assertOrdinarySettlementError(t, scan.ReScanForeignScan(ctx, catalog.ForeignScanParameters{}))
		if err := scan.EndForeignScan(ctx); err != nil {
			t.Fatalf("discarded scan cleanup must not use its detached lease: %v", err)
		}
		assertNoRetry(t, ctx, tx)
		source.assertDisposition(t, wire, false)
	})
}

func TestPostgresFDWScanCursor(t *testing.T) {
	type batchScan interface {
		catalog.ForeignScan
		IterateForeignBatch(context.Context, func(catalog.ForeignRow) error) error
		ReScanForeignBatch(context.Context, catalog.ForeignScanParameters) (bool, error)
	}
	e := engine.New()
	const fetchTwo = "FETCH 2 FROM c1"
	const closeCursor = "CLOSE c1"
	start := settlementCommand(settlementStart, "START TRANSACTION")
	declare := settlementCommand(settlementDeclare, "DECLARE CURSOR")
	closeStep := settlementCommand(closeCursor, "CLOSE CURSOR")
	abort := settlementCommand(settlementAbort, "ROLLBACK")
	fetchSize := catalog.ForeignOption{Name: "fetch_size", Value: "2"}
	fetch := func(query string, cells ...catalog.ExternalSQLCell) settlementStep {
		return settlementStep{query: query, results: []catalog.ExternalSQLResult{{
			Tuple: true, Columns: []catalog.ExternalSQLColumn{{Name: "id", TypeOID: 23}},
			RowCount: len(cells), Cells: cells,
		}}}
	}
	twoRows := fetch(fetchTwo, catalog.ExternalSQLCell{Text: "7"}, catalog.ExternalSQLCell{Text: "11"})
	checkBatch := func(t *testing.T, ctx context.Context, scan batchScan, want ...string) {
		t.Helper()
		n := 0
		err := scan.IterateForeignBatch(ctx, func(row catalog.ForeignRow) error {
			if n >= len(want) || len(row) != 1 || row[0] != want[n] {
				t.Fatalf("unexpected batch row %d: %v (want %v)", n, row, want)
			}
			n++
			return nil
		})
		if err != nil || n != len(want) {
			t.Fatalf("batch visited %d rows, want %d, error = %v", n, len(want), err)
		}
	}
	checkRescan := func(t *testing.T, ctx context.Context, scan batchScan, want bool) {
		t.Helper()
		if reuse, err := scan.ReScanForeignBatch(ctx, catalog.ForeignScanParameters{}); err != nil || reuse != want {
			t.Fatalf("rescan reuse = %t, want %t, error = %v", reuse, want, err)
		}
	}
	checkCanceledRescan := func(t *testing.T, ctx context.Context, scan batchScan) {
		t.Helper()
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		if reuse, err := scan.ReScanForeignBatch(canceled, catalog.ForeignScanParameters{}); reuse || !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled rescan reuse = %t, error = %v", reuse, err)
		}
	}
	finish := func(t *testing.T, ctx context.Context, scan batchScan, tx catalog.ForeignTransaction) {
		t.Helper()
		if err := scan.EndForeignScan(ctx); err != nil {
			t.Fatal(err)
		}
		if err := tx.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("retain_first_batch_at_eof", func(t *testing.T) {
		ctx, source, _ := newSettlementSource(t, e, false, start, declare,
			fetch(settlementFetch, catalog.ExternalSQLCell{Text: "7"}, catalog.ExternalSQLCell{Text: "11"}), closeStep, abort)
		tx := source.begin(t, ctx)
		scan := source.scan(t, ctx, tx).(batchScan)
		checkCanceledRescan(t, ctx, scan)
		checkRescan(t, ctx, scan, true) // No physical fetch yet.
		checkBatch(t, ctx, scan, "7", "11")
		checkBatch(t, ctx, scan) // Short FETCH already reached EOF.
		checkCanceledRescan(t, ctx, scan)
		checkRescan(t, ctx, scan, true)
		finish(t, ctx, scan, tx)
	})
	t.Run("exact_boundary_redeclares_on_demand", func(t *testing.T) {
		ctx, source, wire := newSettlementSource(t, e, false, start, declare, twoRows, fetch(fetchTwo),
			closeStep, declare, twoRows, closeStep, abort)
		tx := source.begin(t, ctx)
		scan := source.scan(t, ctx, tx, fetchSize).(batchScan)
		checkBatch(t, ctx, scan, "7", "11")
		checkRescan(t, ctx, scan, true) // A full first batch can also be retained.
		checkBatch(t, ctx, scan)        // The empty FETCH is a second physical fetch.
		checkCanceledRescan(t, ctx, scan)
		checkRescan(t, ctx, scan, false)
		if len(wire.steps) == 0 || wire.steps[0].query != settlementDeclare {
			t.Fatal("rescan did not close without immediately declaring the cursor")
		}
		checkBatch(t, ctx, scan, "7", "11")
		finish(t, ctx, scan, tx)
	})
	t.Run("zero_column_batch_cancellation", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			cancelAfter int
		}{
			{"after_first_row", 1},
			{"after_final_row", 2},
		} {
			t.Run(tc.name, func(t *testing.T) {
				declare := settlementCommand("DECLARE c1 CURSOR FOR\nSELECT NULL FROM public.held", "DECLARE CURSOR")
				fetched := settlementStep{query: settlementFetch, results: []catalog.ExternalSQLResult{{
					Tuple: true, Columns: []catalog.ExternalSQLColumn{{Name: "?column?", TypeOID: 25}},
					RowCount: 2, Cells: []catalog.ExternalSQLCell{{Null: true}, {Null: true}},
				}}}
				ctx, source, _ := newSettlementSource(t, e, false, start, declare, fetched, closeStep, abort)
				tx := source.begin(t, ctx)
				raw, err := extension.StockPostgresFDW.BeginForeignScan(ctx, catalog.ForeignRequest{
					Schema: "public", Table: "held", ExternalSQL: source, Transaction: tx,
				}, catalog.ForeignPlan{})
				if err != nil {
					t.Fatal(err)
				}
				scan := raw.(batchScan)
				demand, cancel := context.WithCancel(ctx)
				defer cancel()
				visited := 0
				err = scan.IterateForeignBatch(demand, func(row catalog.ForeignRow) error {
					if len(row) != 0 {
						t.Fatalf("zero-column batch row = %v", row)
					}
					visited++
					if visited == tc.cancelAfter {
						cancel()
					}
					return nil
				})
				if visited != tc.cancelAfter || !errors.Is(err, context.Canceled) {
					t.Fatalf("batch visited %d rows, want %d, error = %v", visited, tc.cancelAfter, err)
				}
				finish(t, ctx, scan, tx)
			})
		}
	})
	t.Run("canceled_fallback_preserves_first_batch", func(t *testing.T) {
		ctx, source, _ := newSettlementSource(t, e, false, start, declare, twoRows, closeStep, abort)
		tx := source.begin(t, ctx)
		scan := source.scan(t, ctx, tx, fetchSize).(batchScan)
		next := func(want string) catalog.ForeignRow {
			t.Helper()
			row, ok, err := scan.IterateForeignScan(ctx)
			if err != nil || !ok || len(row) != 1 || row[0] != want {
				t.Fatalf("fallback row = %v, present = %t, error = %v; want %q", row, ok, err, want)
			}
			return row
		}
		first := next("7")
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		params := catalog.ForeignScanParameters{}
		if err := scan.ReScanForeignScan(canceled, params); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled fallback rescan error = %v", err)
		}
		if first[0] != "7" {
			t.Fatalf("canceled fallback rescan changed the borrowed row: %v", first)
		}
		next("11")
		if err := scan.ReScanForeignScan(ctx, params); err != nil {
			t.Fatal(err)
		}
		next("7")
		finish(t, ctx, scan, tx)
	})
	t.Run("close_error_context", func(t *testing.T) {
		for _, phase := range []string{"rescan", "end"} {
			t.Run(phase, func(t *testing.T) {
				failure := sqlstate.New("34000", "cursor does not exist")
				steps := []settlementStep{start, declare}
				if phase == "rescan" {
					steps = append(steps, twoRows, fetch(fetchTwo))
				}
				steps = append(steps, settlementStep{query: closeCursor, err: failure}, abort)
				ctx, source, _ := newSettlementSource(t, e, false, steps...)
				tx := source.begin(t, ctx)
				scan := source.scan(t, ctx, tx, fetchSize).(batchScan)
				var err error
				if phase == "rescan" {
					checkBatch(t, ctx, scan, "7", "11")
					checkBatch(t, ctx, scan)
					var reuse bool
					reuse, err = scan.ReScanForeignBatch(ctx, catalog.ForeignScanParameters{})
					if reuse {
						t.Fatal("failed rescan reported a reusable batch")
					}
				} else {
					err = scan.EndForeignScan(ctx)
				}
				var diagnostic *sqlstate.Error
				if !errors.Is(err, failure) || !errors.As(err, &diagnostic) || diagnostic.Context != "remote SQL command: CLOSE c1" {
					t.Fatalf("CLOSE error = %v, diagnostic = %#v", err, diagnostic)
				}
				finish(t, ctx, scan, tx) // No second CLOSE, even after failure.
			})
		}
	})
}

func assertOrdinarySettlementError(t *testing.T, err error) {
	t.Helper()
	var state interface{ SQLState() string }
	if err == nil || errors.As(err, &state) {
		t.Fatalf("want ordinary settlement failure, got %v", err)
	}
}

func assertNoRetry(t *testing.T, ctx context.Context, tx catalog.ForeignTransaction) {
	t.Helper()
	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("settled transaction cleanup was not a no-op: %v", err)
	}
	assertOrdinarySettlementError(t, tx.BeginStatement(ctx))
	assertOrdinarySettlementError(t, tx.Commit(ctx))
}

type settlementStep struct {
	query        string
	results      []catalog.ExternalSQLResult
	err          error
	beforeResult func()
}

func settlementCommand(query, tag string) settlementStep {
	return settlementStep{query: query, results: []catalog.ExternalSQLResult{{CommandTag: tag}}}
}

// Only the host returns scripted results. The stock adapter drives the actual
// managed connection and holder lease, which independently own retention.
type settlementWire struct {
	t          *testing.T
	steps      []settlementStep
	closes     int
	closeError error
}

func (w *settlementWire) Open(context.Context, catalog.ExternalSQLConnectRequest) (catalog.ExternalSQLConnection, error) {
	return w, nil
}

func (w *settlementWire) Execute(_ context.Context, query string) ([]catalog.ExternalSQLResult, error) {
	if w.closes != 0 || len(w.steps) == 0 || w.steps[0].query != query {
		w.t.Errorf("unexpected remote command %q", query)
		return nil, errors.New("unexpected remote settlement command")
	}
	step := w.steps[0]
	w.steps = w.steps[1:]
	if step.beforeResult != nil {
		step.beforeResult()
	}
	return step.results, step.err
}

func (w *settlementWire) Cancel(context.Context) error {
	w.t.Error("unexpected Cancel on drained test wire")
	return nil
}

func (*settlementWire) DrainNotifications(context.Context) ([]catalog.ExternalSQLNotification, error) {
	return nil, errors.New("notifications are not part of settlement")
}

func (*settlementWire) Info() catalog.ExternalSQLConnectionInfo {
	return catalog.ExternalSQLConnectionInfo{BackendPID: 719}
}

func (w *settlementWire) Close(ctx context.Context) error {
	if ctx.Err() != nil {
		w.t.Errorf("close used canceled context: %v", ctx.Err())
	}
	w.closes++
	if w.closes > 1 {
		w.t.Error("physical connection closed more than once")
	}
	return w.closeError
}

type settlementSource struct {
	op       *session.Operation
	holder   *remote.Holder
	identity remote.PostgresIdentity
	bytea    *sqltype.Descriptor
}

func newSettlementSource(t *testing.T, e *core.Engine, keep bool, steps ...settlementStep) (context.Context, *settlementSource, *settlementWire) {
	t.Helper()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	t.Cleanup(done)
	holder := remote.NewHolder(op.Session)
	if _, err := op.Attach(session.ExternalSQL, holder); err != nil {
		t.Fatal(err)
	}
	read := e.CatalogRead()
	bytea, ok := read.LookupType(sqltype.Bytea)
	if !ok {
		t.Fatal("missing builtin bytea")
	}
	wire := &settlementWire{t: t, steps: steps}
	provider := &catalog.ExternalSQLProviderDefinition{Name: "settlement-unit", Version: "1", Provider: wire}
	source := &settlementSource{op: op, holder: holder, bytea: bytea, identity: remote.PostgresIdentity{
		Key:    remote.PostgresKey{Database: read.CatalogOwner(), Epoch: read.Epoch(), Provider: provider, Mapping: 64102},
		Server: 64101, ServerRevision: 1, MappingRevision: 1, Keep: keep,
	}}
	t.Cleanup(func() {
		if len(wire.steps) > 0 {
			t.Errorf("expected remote command %q was not reached", wire.steps[0].query)
		}
	})
	return op.Context(), source, wire
}

func (*settlementSource) Open(context.Context, catalog.ExternalSQLConnectRequest) (catalog.ExternalSQLConnection, error) {
	return nil, errors.New("stock settlement requires a managed lease")
}

func (s *settlementSource) AcquirePostgresFDW(ctx context.Context) (catalog.PostgresFDWLease, error) {
	pending, lease, err := s.holder.BeginPostgres(ctx, s.op, s.identity, catalog.ExternalSQLConnectRequest{}, s.bytea)
	if err != nil {
		return nil, err
	}
	if lease != nil {
		return lease, nil
	}
	defer pending.Finish()
	if _, err := pending.Open(); err != nil {
		return nil, err
	}
	return pending.Publish()
}

func (*settlementSource) LocalColumnBaseType(int32) (sqltype.ID, error) { return sqltype.Int4, nil }

func (s *settlementSource) begin(t *testing.T, ctx context.Context) catalog.ForeignTransaction {
	t.Helper()
	tx, err := extension.StockPostgresFDW.BeginForeignTransaction(ctx, catalog.ForeignRequest{ExternalSQL: s})
	if err != nil || tx == nil {
		t.Fatalf("confirmed remote START failed: %v", err)
	}
	return tx
}

func (s *settlementSource) scan(t *testing.T, ctx context.Context, tx catalog.ForeignTransaction, options ...catalog.ForeignOption) catalog.ForeignScan {
	t.Helper()
	scan, err := extension.StockPostgresFDW.BeginForeignScan(ctx, catalog.ForeignRequest{
		Schema: "public", Table: "held", Columns: []catalog.ForeignColumn{{Name: "id", Attribute: 1}},
		TableOptions: options,
		ExternalSQL:  s, Transaction: tx,
	}, catalog.ForeignPlan{Attributes: []int32{1}})
	if err != nil {
		t.Fatal(err)
	}
	return scan
}

func (s *settlementSource) assertDisposition(t *testing.T, wire *settlementWire, keep bool) {
	t.Helper()
	info, cached := s.holder.PostgresInfo(s.identity.Key)
	if keep {
		if !cached || info.BackendPID != 719 || wire.closes != 0 {
			t.Fatalf("confirmed settlement did not retain the original wire: cached=%t, info=%+v, closes=%d", cached, info, wire.closes)
		}
		lease, err := s.AcquirePostgresFDW(s.op.Context())
		if err != nil || lease.Connection().Info() != info {
			t.Fatalf("confirmed wire was not immediately leasable: %v", err)
		}
		if err := lease.Release(s.op.Context(), true); err != nil {
			t.Fatal(err)
		}
	} else if cached || wire.closes != 1 {
		t.Fatalf("settled wire remained eligible for reuse or was not closed: cached=%t, closes=%d", cached, wire.closes)
	}
}
