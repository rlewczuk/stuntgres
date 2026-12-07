package reference_test

import (
	"context"
	"database/sql"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"

	"stuntgres/reference/fixture"
)

func publicationDisjointCommit(t *testing.T, ctx context.Context, b fixture.Backend) {
	schemas := [...]string{"publication_river_a", "publication_river_b"}
	a, c := fixture.LockConnections(t, ctx, b.DB)
	conns := [...]*sql.Conn{a, c}
	peer, err := b.DB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()

	for _, schema := range schemas {
		fixture.LockExec(t, ctx, a, "CREATE SCHEMA "+schema, 0)
	}
	for i, schema := range schemas {
		for _, q := range []string{
			"CREATE TYPE @.job_state AS ENUM ('ready', 'done')",
			"CREATE TABLE @.job (id int PRIMARY KEY, state @.job_state NOT NULL, metadata jsonb, CONSTRAINT state_check CHECK (state = 'ready' OR state = 'done'))",
			"CREATE FUNCTION @.notify() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$",
			"CREATE TRIGGER notify AFTER INSERT ON @.job FOR EACH ROW EXECUTE FUNCTION @.notify()",
		} {
			fixture.LockExec(t, ctx, conns[i], strings.ReplaceAll(q, "@", schema), 0)
		}
	}
	fixture.LockExec(t, ctx, a, `INSERT INTO publication_river_a.job VALUES (1, 'ready', '{"schema":"a"}'), (2, 'done', NULL)`, 2)
	fixture.LockExec(t, ctx, c, `INSERT INTO publication_river_b.job VALUES (3, 'ready', '{"schema":"b"}'), (4, 'done', NULL)`, 2)

	// The River repro submits each step to both sessions before collecting
	// either acknowledgment. Join both before moving on or reporting failure.
	paired := func(step string, run func(int) error) {
		t.Helper()
		start := make(chan struct{})
		var wg sync.WaitGroup
		var errs [len(schemas)]error
		for i := range schemas {
			wg.Go(func() {
				<-start
				errs[i] = run(i)
			})
		}
		close(start)
		wg.Wait()
		failed := false
		for i, err := range errs {
			if err != nil {
				t.Errorf("%s: %s: %v", schemas[i], step, err)
				failed = true
			}
		}
		if failed {
			t.FailNow()
		}
	}

	var txs [len(schemas)]*sql.Tx
	defer func() {
		for _, tx := range txs {
			if tx != nil {
				tx.Rollback()
			}
		}
	}()
	paired("BEGIN", func(i int) error {
		tx, err := conns[i].BeginTx(ctx, nil)
		txs[i] = tx
		return err
	})
	for _, q := range []string{
		"ALTER TABLE @.job ALTER COLUMN metadata SET DEFAULT '{}'",
		"ALTER TYPE @.job_state ADD VALUE 'pending' AFTER 'done'",
		"ALTER TABLE @.job DROP CONSTRAINT state_check",
		"ALTER TABLE @.job ADD CONSTRAINT state_check CHECK (state = 'ready' OR state = 'done')",
		"DROP TRIGGER notify ON @.job",
		"DROP FUNCTION @.notify",
		"CREATE TABLE @.queue (name text PRIMARY KEY)",
	} {
		paired(q, func(i int) error {
			_, err := txs[i].ExecContext(ctx, strings.ReplaceAll(q, "@", schemas[i]))
			return err
		})
	}

	selectRows := func(x fixture.Executor, q string, cols, types []string, want [][]any) {
		t.Helper()
		fixture.RunStep(t, ctx, x, b.Recorder, fixture.Select(q, cols, types, want))
	}
	inventory := func(x fixture.Executor, want [][]any) {
		t.Helper()
		selectRows(x, `SELECT table_schema::text, table_name::text
			FROM information_schema.tables
			WHERE table_schema IN ('publication_river_a', 'publication_river_b')
			ORDER BY 1, 2`, []string{"table_schema", "table_name"}, []string{"TEXT", "TEXT"}, want)
	}
	checkCatalog := func(x fixture.Executor, schema string, migrated bool) {
		t.Helper()
		labels := [][]any{{"ready"}, {"done"}}
		var routines int64 = 1
		if migrated {
			labels = append(labels, []any{"pending"})
			routines = 0
		}
		q := func(query string) string { return strings.ReplaceAll(query, "@", schema) }
		selectRows(x, q(`SELECT enumlabel FROM pg_enum WHERE enumtypid='@.job_state'::regtype ORDER BY enumsortorder`),
			[]string{"enumlabel"}, []string{"NAME"}, labels)
		selectRows(x, q(`SELECT column_default IS NOT NULL AS has_default FROM information_schema.columns
			WHERE table_schema='@' AND table_name='job' AND column_name='metadata'`),
			[]string{"has_default"}, []string{"BOOL"}, [][]any{{migrated}})
		selectRows(x, q(`SELECT conname, convalidated FROM pg_constraint WHERE conrelid='@.job'::regclass AND contype='c'`),
			[]string{"conname", "convalidated"}, []string{"NAME", "BOOL"}, [][]any{{"state_check", true}})
		selectRows(x, q(`SELECT
			(SELECT count(*) FROM pg_trigger WHERE tgrelid='@.job'::regclass AND tgname='notify') AS triggers,
			(SELECT count(*) FROM pg_proc WHERE pronamespace='@'::regnamespace AND proname='notify') AS functions`),
			[]string{"triggers", "functions"}, []string{"INT8", "INT8"}, [][]any{{routines, routines}})
	}
	seedRows := [...][][]any{
		{{int64(1), "ready", `{"schema": "a"}`}, {int64(2), "done", nil}},
		{{int64(3), "ready", `{"schema": "b"}`}, {int64(4), "done", nil}},
	}
	checkSeed := func(x fixture.Executor, i int) {
		t.Helper()
		selectRows(x, "SELECT id, state::text AS state, metadata::text AS metadata FROM "+schemas[i]+".job ORDER BY id",
			[]string{"id", "state", "metadata"}, []string{"INT4", "TEXT", "TEXT"}, seedRows[i])
	}

	inventory(txs[0], [][]any{{"publication_river_a", "job"}, {"publication_river_a", "queue"}, {"publication_river_b", "job"}})
	inventory(txs[1], [][]any{{"publication_river_a", "job"}, {"publication_river_b", "job"}, {"publication_river_b", "queue"}})
	inventory(peer, [][]any{{"publication_river_a", "job"}, {"publication_river_b", "job"}})
	for i, schema := range schemas {
		checkCatalog(txs[i], schema, true)
		checkSeed(txs[i], i)
		// The peer reads catalogs only here: the writers still hold the job table locks.
		checkCatalog(peer, schema, false)
	}

	paired("COMMIT", func(i int) error { return txs[i].Commit() })
	inventory(peer, [][]any{{"publication_river_a", "job"}, {"publication_river_a", "queue"}, {"publication_river_b", "job"}, {"publication_river_b", "queue"}})
	for i, schema := range schemas {
		checkCatalog(peer, schema, true)
		// Now that the new enum value is usable, it must be rejected by the
		// reinstalled CHECK, not by enum input. Omitted metadata takes the default.
		d := fixture.CheckViolation("job", "state_check", "97, pending, {}")
		d.Schema = schema
		fixture.RunStep(t, ctx, peer, b.Recorder, fixture.ImplicitError("INSERT INTO "+schema+".job (id, state) VALUES (97, 'pending')", d))
		checkSeed(peer, i)
		insert := fixture.Select(fmt.Sprintf(`INSERT INTO %s.job (id, state) VALUES (98, 'ready'), (99, 'done')
			RETURNING id, metadata::text AS metadata`, schema), []string{"id", "metadata"}, []string{"INT4", "TEXT"},
			[][]any{{int64(98), "{}"}, {int64(99), "{}"}})
		insert.Bag = true
		fixture.RunStep(t, ctx, peer, b.Recorder, fixture.Prepared(insert))
	}
}

func publicationEnumTriggerOverlap(t *testing.T, ctx context.Context, b fixture.Backend) {
	editType, editTrigger := fixture.LockConnections(t, ctx, b.DB)
	peer := publicationConn(t, ctx, b.DB)
	for _, q := range []string{
		"CREATE SCHEMA publication_enum", "CREATE SCHEMA publication_consumer",
		"CREATE TYPE publication_enum.job_state AS ENUM ('ready', 'done')",
		"CREATE TABLE publication_consumer.job (state text)",
		"CREATE TABLE publication_consumer.audit (state text)",
		`CREATE FUNCTION publication_consumer.audit_job() RETURNS trigger LANGUAGE plpgsql AS $$
		 BEGIN INSERT INTO publication_consumer.audit VALUES (NEW.state); RETURN NEW; END $$`,
		`CREATE TRIGGER predicate AFTER INSERT ON publication_consumer.job FOR EACH ROW
		 WHEN (NEW.state::publication_enum.job_state = 'ready'::publication_enum.job_state)
		 EXECUTE FUNCTION publication_consumer.audit_job()`,
	} {
		publicationExec(t, ctx, peer, q)
	}
	mode := func(x fixture.Executor, want string) {
		publicationRows(t, ctx, x, `SELECT tgenabled::text FROM pg_trigger
			WHERE tgrelid='publication_consumer.job'::regclass AND tgname='predicate'`, []string{want})
	}
	pid, holder := fixture.LockPID(t, ctx, editType), fixture.LockPID(t, ctx, editTrigger)
	tx := publicationBegin(t, ctx, editTrigger, nil)
	defer tx.Rollback()
	publicationExec(t, ctx, tx, "ALTER TABLE publication_consumer.job DISABLE TRIGGER predicate")
	mode(tx, "D")
	mode(peer, "O")

	workers := publicationLaunch(ctx, publicationOperation(t, ctx, editType,
		"ALTER TYPE publication_enum.job_state ADD VALUE 'queued' AFTER 'done'", false))
	defer workers.stop()
	workers.start(t)
	// Either the enum publication commutes with the private ALTER TABLE or
	// it needs to wait for the consumer's lock. Observe the actual outcome
	// before releasing the trigger transaction, not just worker startup.
wait:
	for {
		select {
		case <-workers.workers[0].done:
			publicationOK(t, workers.join(t, 0), "add enum label")
			break wait
		default:
		}
		var blocked bool
		publicationOK(t, peer.QueryRowContext(workers.ctx, "SELECT $2=ANY(pg_blocking_pids($1))", pid, holder).Scan(&blocked), "observe enum consumer lock")
		if blocked {
			break
		}
		runtime.Gosched()
	}
	publicationOK(t, tx.Commit(), "commit trigger mode")
	publicationOK(t, workers.join(t, 0), "publish enum label")
	mode(peer, "D")
	fixture.LockExec(t, ctx, peer, "INSERT INTO publication_consumer.job VALUES ('ready')", 1)
	publicationRows(t, ctx, peer, "SELECT state FROM publication_consumer.audit", nil)
	publicationExec(t, ctx, peer, "ALTER TABLE publication_consumer.job ENABLE TRIGGER predicate")
	mode(peer, "O")
	// 'queued' must cast using the new enum generation, not merely leave the
	// WHEN unevaluated. Only the matching ready row should reach the audit.
	fixture.LockExec(t, ctx, peer, "INSERT INTO publication_consumer.job VALUES ('queued'), ('ready')", 2)
	publicationRows(t, ctx, peer, "SELECT state FROM publication_consumer.audit", []string{"ready"})
}
