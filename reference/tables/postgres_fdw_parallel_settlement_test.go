package reference_test

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"stuntgres/reference/fixture"
)

const (
	postgresFDWSettlementSchema = `"pf source ""quoted"`
	postgresFDWSettlementWait   = 2 * time.Second
)

type postgresFDWSettlementEffect struct {
	id    int64
	label any
}

type postgresFDWSettlementLink struct {
	table, server string
	key           int64
	effects       [4]postgresFDWSettlementEffect
}

func (l postgresFDWSettlementLink) view(n int) string {
	return l.table + "_write_" + strconv.Itoa(n)
}

func (l postgresFDWSettlementLink) rows(n int) [][]any {
	rows := make([][]any, 0, n)
	for _, effect := range l.effects[:n] {
		rows = append(rows, []any{effect.id, effect.label})
	}
	return rows
}

func postgresFDWSettlementSelect(table string, rows [][]any) fixture.Step {
	return fixture.Select("SELECT id,label FROM "+table+" ORDER BY id", []string{"id", "label"}, []string{"INT4", "TEXT"}, rows)
}

func TestReferencePostgresFDWParallelSettlement(t *testing.T) {
	p, _ := postgresFDWPhysicalScenario(t)
	links := [2]postgresFDWSettlementLink{
		{"pf_settlement_a", "pf_server", 718161, [4]postgresFDWSettlementEffect{{10, nil}, {20, ""}, {30, "released A"}, {40, nil}}},
		{"pf_settlement_b", "pf_settlement_b_server", 718162, [4]postgresFDWSettlementEffect{{110, ""}, {120, nil}, {130, "released B"}, {140, ""}}},
	}
	source := func(q string) { fixture.RunStep(t, p.Ctx, p.Postgres, p.PostgresRecord, fixture.Exec(q, 0)) }
	// The source views perform real writes; the deferred triggers run only at
	// remote COMMIT. Each source table uses a distinct advisory lock key.
	source(`CREATE FUNCTION ` + postgresFDWSettlementSchema + `.pf_settlement_gate() RETURNS trigger LANGUAGE plpgsql AS $$
	BEGIN
		PERFORM pg_catalog.pg_advisory_xact_lock(TG_ARGV[0]::bigint);
		RETURN NEW;
	END $$`)
	for _, link := range links {
		name := postgresFDWSettlementSchema + "." + link.table
		source("CREATE TABLE " + name + "(id integer PRIMARY KEY,label text)")
		source(fmt.Sprintf(`CREATE CONSTRAINT TRIGGER settle_gate AFTER INSERT ON %s DEFERRABLE INITIALLY DEFERRED
			FOR EACH ROW EXECUTE FUNCTION %s.pf_settlement_gate('%d')`, name, postgresFDWSettlementSchema, link.key))
		source(fmt.Sprintf(`CREATE FUNCTION %s_write(mark_id integer,mark_label text) RETURNS integer LANGUAGE plpgsql VOLATILE AS $$
		BEGIN
			INSERT INTO %s VALUES(mark_id,mark_label);
			RETURN mark_id;
		END $$`, name, name))
		for i, effect := range link.effects {
			label := "NULL::text"
			if text, ok := effect.label.(string); ok {
				label = fileFDWLiteral(text) + "::text"
			}
			source(fmt.Sprintf("CREATE VIEW %s.%s AS SELECT %s_write(%d,%s) AS id,%s AS label", postgresFDWSettlementSchema, link.view(i), name, effect.id, label, label))
		}
	}

	postgresFDWEach(t, p, func(t *testing.T, b fixture.Backend, c *sql.Conn, prepared bool, run func(fixture.Step)) {
		defer postgresFDWRemoteCleanup(t, p, c, `TRUNCATE `+postgresFDWSettlementSchema+`.pf_settlement_a,`+postgresFDWSettlementSchema+`.pf_settlement_b`)
		postgresFDWPhysicalInstall(t, b, run)
		postgresFDWInstallSettlementLinks(t, b, links, run)
		run(fixture.Exec("CREATE TABLE pf_local(id integer PRIMARY KEY)", 0))

		sourceObserver, err := p.Postgres.Conn(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer sourceObserver.Close()
		localObserver, err := b.DB.Conn(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer localObserver.Close()

		write := func(n int) {
			for _, link := range links {
				effect := link.effects[n]
				run(postgresFDWSettlementSelect(link.view(n), [][]any{{effect.id, effect.label}}))
			}
		}
		owned := func(n int) {
			for _, link := range links {
				run(postgresFDWSettlementSelect(link.table, link.rows(n)))
			}
		}
		expectSource := func(ctx context.Context, first, second int) {
			for i, n := range [2]int{first, second} {
				link := links[i]
				q := postgresFDWSettlementSelect(postgresFDWSettlementSchema+"."+link.table, link.rows(n))
				fixture.RunStep(t, ctx, sourceObserver, p.PostgresRecord, q)
			}
		}
		expectLocal := func(ctx context.Context, rows [][]any) {
			fixture.RunStep(t, ctx, localObserver, b.Recorder, fixture.Select("SELECT id FROM pf_local ORDER BY id", []string{"id"}, []string{"INT4"}, rows))
		}

		run(fixture.Exec("BEGIN", 0))
		var pids [2]int32
		for i, table := range [2]string{"pf_identity", "pf_settlement_b_identity"} {
			if err := c.QueryRowContext(p.Ctx, "SELECT pid FROM "+table).Scan(&pids[i]); err != nil || pids[i] <= 0 {
				t.Fatalf("remote %s identity: pid=%d err=%v", table, pids[i], err)
			}
		}
		var active int
		if err := sourceObserver.QueryRowContext(p.Ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE pid IN ($1,$2) AND usename=current_user AND datname=current_database()`, pids[0], pids[1]).Scan(&active); err != nil || active != 2 {
			t.Fatalf("want two actual remote backends, pids=%v count=%d err=%v", pids, active, err)
		}
		write(0)
		owned(1)
		run(fixture.Exec("INSERT INTO pf_local VALUES (91)", 1))
		postgresFDWObserveParallelCommit(t, p.Ctx, c, sourceObserver, prepared, links, pids, expectSource, expectLocal)

		// These plain settlement commands prove which source rows survive, not
		// overlap (their commands are not held at the source).
		run(fixture.Exec("BEGIN", 0))
		write(1)
		run(fixture.Exec("SAVEPOINT pf_release", 0))
		write(2)
		run(fixture.Exec("RELEASE SAVEPOINT pf_release", 0))
		run(fixture.Exec("SAVEPOINT pf_discard", 0))
		write(3)
		owned(4)
		run(fixture.Exec("ROLLBACK TO SAVEPOINT pf_discard", 0))
		owned(3)
		run(fixture.Exec("RELEASE SAVEPOINT pf_discard", 0))
		expectSource(p.Ctx, 1, 1)
		run(fixture.Exec("COMMIT", 0))
		expectSource(p.Ctx, 3, 3)

		run(fixture.Exec("BEGIN", 0))
		write(3)
		owned(4)
		run(fixture.Exec("ROLLBACK", 0))
		expectSource(p.Ctx, 3, 3)
	})
}

func postgresFDWInstallSettlementLinks(t *testing.T, b fixture.Backend, links [2]postgresFDWSettlementLink, run func(fixture.Step)) {
	t.Helper()
	config, err := pgconn.ParseConfig(fixture.DSN)
	if err != nil {
		t.Fatal(err)
	}
	host, port := config.Host, strconv.Itoa(int(config.Port))
	if b.PG {
		host, port = "127.0.0.1", "5432"
	}
	const schema = ` OPTIONS(schema_name 'pf source "quoted',table_name `
	run(fixture.Exec("ALTER SERVER "+links[0].server+" OPTIONS (ADD parallel_commit 'true', ADD parallel_abort 'true')", 0))
	run(fixture.Exec("CREATE SERVER "+links[1].server+" FOREIGN DATA WRAPPER postgres_fdw OPTIONS (host "+fileFDWLiteral(host)+",port "+fileFDWLiteral(port)+",dbname 'stuntgres_reference', application_name 'pf_settlement_b', parallel_commit 'true', parallel_abort 'true')", 0))
	run(fixture.Exec("CREATE USER MAPPING FOR CURRENT_USER SERVER "+links[1].server+" OPTIONS (user "+fileFDWLiteral(config.User)+",password "+fileFDWLiteral(config.Password)+")", 0))
	run(fixture.Exec("CREATE FOREIGN TABLE pf_settlement_b_identity(pid integer) SERVER "+links[1].server+schema+"'identity')", 0))
	for _, link := range links {
		tables := []string{link.table}
		for i := range link.effects {
			tables = append(tables, link.view(i))
		}
		for _, table := range tables {
			run(fixture.Exec("CREATE FOREIGN TABLE "+table+"(id integer,label text) SERVER "+link.server+schema+fileFDWLiteral(table)+")", 0))
		}
	}
}

type postgresFDWSettlementGate struct {
	owner *sql.Conn
	pid   int32
	key   int64
	held  bool
}

func (g *postgresFDWSettlementGate) unlock(ctx context.Context) error {
	if !g.held {
		return nil
	}
	var released bool
	if err := g.owner.QueryRowContext(ctx, "SELECT pg_advisory_unlock($1)", g.key).Scan(&released); err != nil {
		return err
	}
	if !released {
		return fmt.Errorf("owner %d did not hold advisory key %d", g.pid, g.key)
	}
	g.held = false
	return nil
}

// The lock row and its blocking PID tie each active COMMIT to its own gate.
// Read both from a single observer query; separate waits cannot prove overlap.
func postgresFDWSettlementWaiters(ctx context.Context, observer *sql.Conn, pids [2]int32, gates [2]postgresFDWSettlementGate) ([2]string, error) {
	const q = `SELECT coalesce(max(a.query) FILTER (WHERE gate.pid=$1),''),
		coalesce(max(a.query) FILTER (WHERE gate.pid=$4),'')
		FROM (VALUES ($1::int4,$2::int4,$3::bigint),($4::int4,$5::int4,$6::bigint)) AS gate(pid,holder,key)
		JOIN pg_stat_activity a ON a.pid=gate.pid JOIN pg_locks l ON l.pid=a.pid
		WHERE a.state='active' AND a.wait_event_type='Lock' AND a.query IN ('COMMIT TRANSACTION','COMMIT')
		AND l.locktype='advisory' AND NOT l.granted AND l.classid=0 AND l.objid::bigint=gate.key AND l.objsubid=1
		AND gate.holder=ANY(pg_blocking_pids(a.pid))`
	var waiting [2]string
	err := observer.QueryRowContext(ctx, q, pids[0], gates[0].pid, gates[0].key, pids[1], gates[1].pid, gates[1].key).Scan(&waiting[0], &waiting[1])
	return waiting, err
}

func postgresFDWObserveParallelCommit(t *testing.T, ctx context.Context, c, observer *sql.Conn, prepared bool, links [2]postgresFDWSettlementLink, pids [2]int32, expectSource func(context.Context, int, int), expectLocal func(context.Context, [][]any)) {
	t.Helper()
	holders, err := sql.Open("postgres", fixture.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer holders.Close()
	holders.SetMaxOpenConns(2)
	holders.SetMaxIdleConns(0) // Closing a holder must drop its session locks even if unlock failed.

	commit := func(ctx context.Context) (sql.Result, error) { return c.ExecContext(ctx, "COMMIT") }
	if prepared {
		stmt, err := c.PrepareContext(ctx, "COMMIT")
		if err != nil {
			t.Fatal("prepare COMMIT:", err)
		}
		defer stmt.Close()
		commit = func(ctx context.Context) (sql.Result, error) { return stmt.ExecContext(ctx) }
	}

	var gates [2]postgresFDWSettlementGate
	var done chan struct{}
	var stop context.CancelFunc
	defer func() {
		// Free both gates before joining; the broken serial implementation can
		// only reach the second remote COMMIT after the first is released.
		for i := range gates {
			gate := &gates[i]
			if gate.owner == nil {
				continue
			}
			cleanup, cancel := context.WithTimeout(context.Background(), postgresFDWSettlementWait)
			if err := gate.unlock(cleanup); err != nil {
				t.Error("cleanup advisory unlock:", err)
			}
			cancel()
			if err := gate.owner.Close(); err != nil {
				t.Error("close advisory owner:", err)
			}
		}
		if done != nil {
			cleanup, cancel := context.WithTimeout(context.Background(), postgresFDWSettlementWait)
			defer cancel()
			defer stop()
			select {
			case <-done:
			case <-cleanup.Done():
				stop()
				forced, cancel := context.WithTimeout(context.Background(), postgresFDWSettlementWait)
				defer cancel()
				select {
				case <-done:
				case <-forced.Done():
					t.Error("COMMIT worker did not join after both gates were released and its context canceled")
				}
			}
		}
	}()
	for i, link := range links {
		gate := &gates[i]
		gate.key = link.key
		gate.owner, err = holders.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := gate.owner.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&gate.pid); err != nil {
			t.Fatal(err)
		}
		if _, err := gate.owner.ExecContext(ctx, "SELECT pg_advisory_lock($1)", gate.key); err != nil {
			t.Fatal(err)
		}
		gate.held = true
	}
	if gates[0].pid == gates[1].pid {
		t.Fatal("advisory gates share a physical owner", gates[0].pid)
	}

	workerCtx, cancelWorker := context.WithTimeout(ctx, 10*time.Second)
	stop = cancelWorker
	done = make(chan struct{})
	var result sql.Result
	var commitErr error
	go func() {
		defer close(done)
		result, commitErr = commit(workerCtx)
	}()
	pending := func() {
		select {
		case <-done:
			t.Fatalf("local COMMIT returned before both remote commits completed: %v", commitErr)
		default:
		}
	}
	waiters := func(ctx context.Context) [2]string {
		waiting, err := postgresFDWSettlementWaiters(ctx, observer, pids, gates)
		if err != nil {
			t.Fatalf("observe gated COMMIT for PIDs %v: %v", pids, err)
		}
		return waiting
	}

	poll, cancel := context.WithTimeout(ctx, postgresFDWSettlementWait)
	defer cancel()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	const remoteCommit = "COMMIT TRANSACTION"
	var waiting [2]string
	for {
		pending()
		got, err := postgresFDWSettlementWaiters(poll, observer, pids, gates)
		if err != nil {
			t.Fatalf("wanted both remote PIDs %v waiting inside COMMIT before either unlock; last queries %q: %v", pids, waiting, err)
		}
		waiting = got
		if waiting[0] != "" && waiting[1] != "" {
			break
		}
		select {
		case <-poll.Done():
			t.Fatalf("wanted both remote PIDs %v waiting inside COMMIT before either unlock; last queries %q: %v", pids, waiting, poll.Err())
		case <-tick.C:
		}
	}
	if waiting != [2]string{remoteCommit, remoteCommit} {
		t.Fatalf("remote completion queries %q, want two %q", waiting, remoteCommit)
	}
	expectSource(poll, 0, 0)
	expectLocal(poll, nil)
	pending()
	cancel()

	// Release the second-enlisted source first. It must publish its real row
	// while the first source and the local transaction are still unresolved.
	one, cancelOne := context.WithTimeout(ctx, postgresFDWSettlementWait)
	defer cancelOne()
	if err := gates[1].unlock(one); err != nil {
		t.Fatal("unlock second source:", err)
	}
	for {
		pending()
		var visible bool
		q := "SELECT EXISTS(SELECT 1 FROM " + postgresFDWSettlementSchema + "." + links[1].table + " WHERE id=$1)"
		if err := observer.QueryRowContext(one, q, links[1].effects[0].id).Scan(&visible); err != nil {
			t.Fatal("second source row did not publish while first COMMIT was held:", err)
		}
		if visible {
			break
		}
		select {
		case <-one.Done():
			t.Fatal("second source row did not publish while first COMMIT was held:", one.Err())
		case <-tick.C:
		}
	}
	if got := waiters(one); got != [2]string{remoteCommit, ""} {
		t.Fatalf("after second source published, want only first PID %d still waiting, got %q", pids[0], got)
	}
	expectSource(one, 0, 1)
	expectLocal(one, nil)
	pending()
	if err := gates[0].unlock(one); err != nil {
		t.Fatal("unlock first source:", err)
	}
	cancelOne()

	joined, cancelJoin := context.WithTimeout(ctx, postgresFDWSettlementWait)
	defer cancelJoin()
	select {
	case <-done:
	case <-joined.Done():
		t.Fatal("local COMMIT did not return after both unlocks:", joined.Err())
	}
	if commitErr != nil {
		t.Fatal("execute COMMIT:", commitErr)
	}
	fixture.LockAffected(t, result, 0)
	expectSource(joined, 1, 1)
	expectLocal(joined, [][]any{{int64(91)}})
}
