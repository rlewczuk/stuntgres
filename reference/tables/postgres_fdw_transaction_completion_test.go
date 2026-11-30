package reference_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

func TestReferencePostgresFDWTransactionCompletion(t *testing.T) {
	p, _ := postgresFDWPhysicalScenario(t)
	const table = "tx_completion"
	ids := []int{100, 101, 102, 103, 104, 105, 106}
	source := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, p.Postgres, p.PostgresRecord, s) }
	postgresFDWTxCreateEffects(source, table, 104, ids)
	source(fixture.Exec(`CREATE FUNCTION `+postgresFDWTxSource+`.tx_completion_reject() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='deferred stock effect rejected',
    DETAIL='The source rejected marker 104 at transaction completion.',
    HINT='Use a different marker.', SCHEMA='pf source "quoted', TABLE='tx_completion',
    COLUMN='id', DATATYPE='integer', CONSTRAINT='tx_completion_guard';
END;
$$`, 0))
	source(fixture.Exec(`CREATE CONSTRAINT TRIGGER tx_completion_guard AFTER INSERT ON `+postgresFDWTxSource+`.tx_completion
		DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.id = 104)
		EXECUTE FUNCTION `+postgresFDWTxSource+`.tx_completion_reject()`, 0))

	// REL_18_6 connection.c:984–1028 preserves these logical fields and appends
	// the remote command, but intentionally drops the source object identifiers.
	deferred := fdwDiagnostic("23514", "deferred stock effect rejected")
	deferred.Detail = "The source rejected marker 104 at transaction completion."
	deferred.Hint = "Use a different marker."
	deferred.Context = `PL/pgSQL function "pf source ""quoted".tx_completion_reject() line 3 at RAISE`
	postgresFDWTxCheckSourceDiagnostic(t, p, deferred)
	deferred.Context += "\nremote SQL command: COMMIT TRANSACTION"

	postgresFDWEach(t, p, func(t *testing.T, b fixture.Backend, c *sql.Conn, prepared bool, run func(fixture.Step)) {
		postgresFDWPhysicalInstall(t, b, run)
		defer postgresFDWRemoteCleanup(t, p, c, "DELETE FROM "+postgresFDWTxSource+"."+table)
		postgresFDWTxMapEffects(run, table, ids)
		run(fixture.Exec("CREATE TABLE pf_local(v integer PRIMARY KEY)", 0))
		check := func(rows ...[]any) {
			postgresFDWTxObserveEffects(t, p, table, rows...)
		}
		own := func(rows ...[]any) {
			run(postgresFDWTxEffectRows("SELECT id,label FROM "+table+" ORDER BY id", rows...))
		}
		local := func(values ...int64) {
			postgresFDWTxObserveLocal(t, p, b, values...)
		}
		pid := func() int32 { return postgresFDWPID(t, p, c) }

		run(fixture.Exec("BEGIN", 0))
		retained := pid()
		run(postgresFDWTxWriteEffect(table, 100, ""))
		own([]any{int64(100), ""})
		check()
		run(fixture.Exec("ROLLBACK", 0))
		check()
		if got := pid(); got != retained {
			t.Fatalf("healthy rollback replaced remote PID %d with %d", retained, got)
		}

		postgresFDWTxPhysicalClose(t, p, b, prepared, table)
		check()
		local()

		run(fixture.Exec("ALTER SERVER pf_server OPTIONS (ADD keep_connections 'false')", 0))
		run(fixture.Exec("BEGIN", 0))
		abortedPID := pid()
		run(postgresFDWTxWriteEffect(table, 101, ""))
		own([]any{int64(101), ""})
		check()
		run(fixture.Exec("ROLLBACK", 0))
		postgresFDWObserveGone(t, p, abortedPID)
		check()

		run(fixture.Exec("BEGIN", 0))
		committedPID := pid()
		if committedPID == abortedPID {
			t.Fatalf("keep_connections=false reused aborted remote PID %d", abortedPID)
		}
		r102 := []any{int64(102), ""}
		run(postgresFDWTxWriteEffect(table, 102, ""))
		own(r102)
		check()
		run(fixture.Exec("COMMIT", 0))
		postgresFDWObserveGone(t, p, committedPID)
		check(r102)
		run(fixture.Exec("BEGIN", 0))
		nextPID := pid()
		if nextPID == committedPID || nextPID == abortedPID {
			t.Fatalf("keep_connections=false reused settled remote PID %d", nextPID)
		}
		run(fixture.Exec("ROLLBACK", 0))
		postgresFDWObserveGone(t, p, nextPID)

		run(fixture.Exec("ALTER SERVER pf_server OPTIONS (DROP keep_connections, ADD parallel_commit 'true')", 0))
		const gid = "pf_stock_completion_forbidden"
		// Clean even if a regression unexpectedly performs the PREPARE. Drop the
		// GID before the scenario tries to drop relations it could still lock.
		defer postgresFDWTxRollbackPrepared(t, b, gid)
		for _, conflict := range []string{"", "temporary", "snapshot", "overlength GID"} {
			trialGID := gid
			run(fixture.Exec("BEGIN", 0))
			run(fixture.Exec("INSERT INTO pf_local VALUES(103)", 1))
			run(postgresFDWTxWriteEffect(table, 103, ""))
			own(r102, []any{int64(103), ""})
			switch conflict {
			case "temporary":
				run(fixture.Exec("CREATE TEMP TABLE pf_prepare_temp(id integer)", 0))
				run(fixture.Exec("INSERT INTO pf_prepare_temp VALUES (1)", 1))
			case "snapshot":
				run(fixture.Select("SELECT pg_export_snapshot() IS NOT NULL AS exported", []string{"exported"}, []string{"BOOL"}, [][]any{{true}}))
			case "overlength GID":
				trialGID = gid + strings.Repeat("x", 200-len(gid))
			}
			check(r102)
			local()
			s := fixture.ErrorDiagnostic("PREPARE TRANSACTION '"+trialGID+"'", fdwDiagnostic("0A000", "cannot PREPARE a transaction that has operated on postgres_fdw foreign tables"))
			s.ErrorStage = "execute"
			run(s)
			fixture.PreparedReferenceAbsent(t, p, b.DB, trialGID)
			check(r102)
			local()
			own(r102) // PREPARE refusal must leave the same session usable.
		}

		run(fixture.Exec("BEGIN", 0))
		failedPID := pid()
		run(fixture.Exec("INSERT INTO pf_local VALUES(104)", 1))
		run(postgresFDWTxWriteEffect(table, 104, nil))
		own(r102, []any{int64(104), nil})
		check(r102)
		local()
		s := fixture.ErrorDiagnostic("COMMIT", deferred)
		s.ErrorStage = "execute"
		run(s)
		postgresFDWObserveGone(t, p, failedPID)
		check(r102)
		local()

		// No intervening rollback or new local connection: failed COMMIT is
		// terminal and this same owner can begin work on a fresh physical link.
		run(fixture.Exec("BEGIN", 0))
		freshPID := pid()
		if freshPID == failedPID {
			t.Fatalf("failed COMMIT reused remote PID %d", freshPID)
		}
		r105 := []any{int64(105), ""}
		run(fixture.Exec("INSERT INTO pf_local VALUES(105)", 1))
		run(postgresFDWTxWriteEffect(table, 105, ""))
		own(r102, r105)
		check(r102)
		local()
		run(fixture.Exec("COMMIT", 0))
		check(r102, r105)
		local(105)
		if got := pid(); got != freshPID {
			t.Fatalf("healthy COMMIT replaced remote PID %d with %d", freshPID, got)
		}
	})
}

func postgresFDWTxCheckSourceDiagnostic(t *testing.T, p *fixture.Pair, deferred fixture.Diagnostic) {
	t.Helper()
	c, err := p.Postgres.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	defer postgresFDWRemoteCleanup(t, p, c)
	run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, p.PostgresRecord, s) }
	run(fixture.Exec("BEGIN", 0))
	run(fixture.Exec("SET LOCAL search_path TO pg_catalog", 0)) // Match the stock source session.
	run(fixture.Exec("INSERT INTO "+postgresFDWTxSource+".tx_completion VALUES(104,NULL)", 1))
	deferred.Schema = `pf source "quoted`
	deferred.Table, deferred.Column, deferred.DataType = "tx_completion", "id", "integer"
	deferred.Constraint = "tx_completion_guard"
	s := fixture.ErrorDiagnostic("COMMIT", deferred)
	s.ErrorStage = "execute"
	run(s)
}

func postgresFDWTxRollbackPrepared(t *testing.T, b fixture.Backend, gid string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := b.DB.ExecContext(ctx, "ROLLBACK PREPARED "+fixture.PreparedReferenceLiteral(gid))
	if err != nil && fixture.ExtractDiagnostic(t, err).Code != "42704" {
		t.Errorf("prepared cleanup %q: %v", gid, err)
	}
}

func postgresFDWTxPhysicalClose(t *testing.T, p *fixture.Pair, b fixture.Backend, prepared bool, table string) {
	t.Helper()
	var db *sql.DB
	var recorder *fixture.Recorder
	if b.PG {
		var err error
		db, err = sql.Open("stuntgres_reference_postgres", fixture.DSN)
		if err != nil {
			t.Fatal(err)
		}
		recorder = &fixture.Recorder{}
	} else {
		db, recorder = fixture.RecordedNativePool(t, p.NativeConnector)
	}
	defer db.Close()
	db.SetMaxIdleConns(0)
	owner, err := db.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	run := func(s fixture.Step) {
		s.Prepared = prepared
		fixture.RunStep(t, p.Ctx, owner, recorder, s)
	}
	run(fixture.Exec("BEGIN", 0))
	pid := postgresFDWPID(t, p, owner)
	run(fixture.Exec("INSERT INTO pf_local VALUES(106)", 1))
	run(postgresFDWTxWriteEffect(table, 106, ""))
	run(postgresFDWTxEffectRows("SELECT id,label FROM "+table+" ORDER BY id", []any{int64(106), ""}))
	postgresFDWTxObserveEffects(t, p, table)
	postgresFDWTxObserveLocal(t, p, b)
	// This borrower cannot return to an idle pool; no transaction-end SQL is
	// submitted by the test. Independently observe its real source backend exit.
	if err := owner.Close(); err != nil {
		t.Fatal(err)
	}
	postgresFDWObserveGone(t, p, pid)
}
