package reference_test

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

const (
	relationDeadlockGuard = 5 * time.Second
	relationDeadlockLong  = "30s"
)

type relationDeadlockGrant struct {
	pid                int
	relation, database int64
	virtual            string
}

func readRelationDeadlockGrant(t *testing.T, ctx context.Context, conn *sql.Conn, name string) relationDeadlockGrant {
	t.Helper()
	var g relationDeadlockGrant
	err := conn.QueryRowContext(ctx, `SELECT pid, relation::bigint, database::bigint, virtualtransaction
		FROM pg_locks WHERE locktype='relation' AND relation=$1::regclass AND mode='AccessExclusiveLock' AND granted`, name).
		Scan(&g.pid, &g.relation, &g.database, &g.virtual)
	if err != nil || g.pid <= 0 || g.relation <= 0 || g.database <= 0 || g.virtual == "" {
		t.Fatalf("granted AccessExclusiveLock on %s: %+v (%v)", name, g, err)
	}
	return g
}

func waitRelationDeadlockEdge(t *testing.T, parent context.Context, db *sql.DB, waiter int, holder relationDeadlockGrant, mode string, completed <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithTimeout(parent, relationDeadlockGuard)
	defer cancel()
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	for {
		var pending bool
		err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_locks
			WHERE locktype='relation' AND pid=$1 AND relation=$2::oid AND mode=$3 AND NOT granted)
			AND $4=ANY(pg_blocking_pids($1))`, waiter, holder.relation, mode, holder.pid).Scan(&pending)
		if err != nil {
			t.Fatalf("waiting pid %d for %s on relation %d behind %d: %v", waiter, mode, holder.relation, holder.pid, err)
		}
		if pending {
			return
		}
		select {
		case <-completed:
			t.Fatalf("pid %d finished before its required wait on relation %d behind %d was observed", waiter, holder.relation, holder.pid)
		case <-ctx.Done():
			t.Fatalf("pid %d did not wait for %s on relation %d behind %d: %v", waiter, mode, holder.relation, holder.pid, ctx.Err())
		case <-poll.C:
		}
	}
}

func relationDeadlockLock(t *testing.T, ctx context.Context, conn *sql.Conn, name string) (func() fixture.RelationOutcome, <-chan struct{}) {
	t.Helper()
	return relationDeadlockExec(t, ctx, conn, "LOCK TABLE "+name+" IN ACCESS EXCLUSIVE MODE")
}

func relationDeadlockExec(t *testing.T, ctx context.Context, conn *sql.Conn, command string) (func() fixture.RelationOutcome, <-chan struct{}) {
	t.Helper()
	done := make(chan struct{})
	await := fixture.LockOperation(t, ctx, func(ctx context.Context) fixture.RelationOutcome {
		defer close(done)
		r, err := conn.ExecContext(ctx, command)
		return fixture.RelationOutcome{Result: r, Err: err}
	}, relationDeadlockGuard)
	return await, done
}

func relationDeadlockDiagnostic(t *testing.T, pg bool, err error, position string, first, second relationDeadlockGrant, secondMode string) {
	t.Helper()
	if pg {
		d := fixture.ExtractDiagnostic(t, err)
		if d.Code != "40P01" || d.Message != "deadlock detected" || d.Position != position {
			t.Fatalf("relation deadlock diagnostic %#v, want position %q", d, position)
		}
		referenceDeadlockAnalysisPhysical(t, d, []int{first.pid, second.pid}, first.relation, second.relation, first.database, secondMode)
		fixture.State(t, err, "40P01")
		return
	}
	d := fixture.DeadlockPublicError(t, err, position)
	// Native pg_locks exposes the session/transaction pair, but not the epoch.
	// DeadlockPublicError already checks the epoch correlations in both edges.
	edge := func(waiter, holder relationDeadlockGrant, mode string) *regexp.Regexp {
		ws, wt, wok := strings.Cut(waiter.virtual, "/")
		hs, ht, hok := strings.Cut(holder.virtual, "/")
		if !wok || !hok {
			t.Fatalf("virtual transaction identities %q / %q", waiter.virtual, holder.virtual)
		}
		return regexp.MustCompile(fmt.Sprintf(`^Transaction %s \(session %s, epoch [1-9][0-9]*\) waits for %s on relation %d \(class 1259, sub-ID 0, epoch [1-9][0-9]*\); blocked by transaction %s \(session %s, epoch [1-9][0-9]*\)\.$`,
			regexp.QuoteMeta(wt), regexp.QuoteMeta(ws), mode, holder.relation, regexp.QuoteMeta(ht), regexp.QuoteMeta(hs)))
	}
	lines := strings.Split(d.Detail, "\n")
	a := edge(first, second, "AccessExclusiveLock")
	b := edge(second, first, secondMode)
	if len(lines) != 2 || !(a.MatchString(lines[0]) && b.MatchString(lines[1]) || a.MatchString(lines[1]) && b.MatchString(lines[0])) {
		t.Fatalf("deadlock did not identify the observed participants and targets: %s", d.Detail)
	}
}

var relationDeadlockTimeoutTables = [2]string{"deadlock_timeout_a", "deadlock_timeout_b"}

const relationDeadlockExceptionWait = `DO $$BEGIN BEGIN PERFORM set_config('deadlock_timeout','40ms',true); RAISE EXCEPTION 'undo the setting'; EXCEPTION WHEN raise_exception THEN NULL; END; LOCK TABLE deadlock_timeout_a IN ACCESS EXCLUSIVE MODE; END$$`

type relationDeadlockTimeoutCycle struct {
	conns        [2]*sql.Conn
	grants       [2]relationDeadlockGrant
	await        [2]func() fixture.RelationOutcome
	closingDone  <-chan struct{}
	errorContext string
}

func startRelationDeadlockTimeoutCycle(t *testing.T, p *fixture.Pair, b fixture.Backend, firstDelay string, before, during []fixture.Step, procedural bool) relationDeadlockTimeoutCycle {
	t.Helper()
	// A caught exception leaves the command running, unlike rollback between
	// commands. The later lock must still see the restored invocation setting.
	ctx := p.Ctx
	a, peer := fixture.LockConnections(t, ctx, b.DB)
	c := relationDeadlockTimeoutCycle{conns: [2]*sql.Conn{a, peer}}
	for _, name := range relationDeadlockTimeoutTables {
		fixture.LockExec(t, ctx, a, "CREATE TABLE "+name+"(v INT)", 0)
	}
	for _, step := range before {
		fixture.RunStep(t, ctx, peer, b.Recorder, step)
	}
	for _, conn := range c.conns {
		fixture.LockExec(t, ctx, conn, "BEGIN", 0)
	}
	for i, conn := range c.conns {
		name := relationDeadlockTimeoutTables[i]
		fixture.LockExec(t, ctx, conn, "LOCK TABLE "+name+" IN ACCESS EXCLUSIVE MODE", 0)
		fixture.LockExec(t, ctx, conn, fmt.Sprintf("INSERT INTO %s VALUES(%d)", name, i+1), 1)
		c.grants[i] = readRelationDeadlockGrant(t, ctx, conn, name)
	}
	// Both transactions already issued lock commands. The next wait must
	// capture any settings changed since those commands, not at BEGIN.
	if firstDelay != "" {
		fixture.LockExec(t, ctx, a, "SET LOCAL deadlock_timeout='"+firstDelay+"'", 0)
	}
	for _, step := range during {
		fixture.RunStep(t, ctx, peer, b.Recorder, step)
	}
	var firstDone <-chan struct{}
	c.await[0], firstDone = relationDeadlockLock(t, ctx, a, relationDeadlockTimeoutTables[1])
	waitRelationDeadlockEdge(t, ctx, b.DB, c.grants[0].pid, c.grants[1], "AccessExclusiveLock", firstDone)
	if procedural {
		c.await[1], c.closingDone = relationDeadlockExec(t, ctx, peer, relationDeadlockExceptionWait)
		c.errorContext = "SQL statement \"LOCK TABLE deadlock_timeout_a IN ACCESS EXCLUSIVE MODE\"\nPL/pgSQL function inline_code_block line 1 at SQL statement"
	} else {
		c.await[1], c.closingDone = relationDeadlockLock(t, ctx, peer, relationDeadlockTimeoutTables[0])
	}
	return c
}

func (c relationDeadlockTimeoutCycle) observeClosing(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	waitRelationDeadlockEdge(t, ctx, db, c.grants[1].pid, c.grants[0], "AccessExclusiveLock", c.closingDone)
}

func (c relationDeadlockTimeoutCycle) check(t *testing.T, p *fixture.Pair, b fixture.Backend, wantVictim int, code, message string) {
	t.Helper()
	ctx := p.Ctx
	// Join both before explicitly rolling anything back: the survivor must be
	// granted its lock just from the victim's transaction failure.
	outcomes := [2]fixture.RelationOutcome{c.await[0](), c.await[1]()}
	victim := -1
	for i, o := range outcomes {
		if o.Err == nil {
			fixture.LockAffected(t, o.Result, 0)
			continue
		}
		if victim >= 0 || o.Result != nil {
			t.Fatalf("want one failed acquisition with no result, got %+v", outcomes)
		}
		victim = i
	}
	if victim < 0 || (wantVictim >= 0 && victim != wantVictim) {
		t.Fatalf("failed acquisition index %d, want %d (-1 permits either participant)", victim, wantVictim)
	}
	if code == "40P01" {
		relationDeadlockDiagnostic(t, b.PG, outcomes[victim].Err, "", c.grants[0], c.grants[1], "AccessExclusiveLock")
	} else {
		fixture.AssertDiagnostic(t, outcomes[victim].Err, &fixture.Diagnostic{
			Severity: "ERROR", SeverityUnlocalized: "ERROR",
			Code: code, Message: message, Context: c.errorContext,
		})
		fixture.State(t, outcomes[victim].Err, code)
	}
	survivor := 1 - victim
	deadlockPublicAborted(t, ctx, c.conns[victim], "SELECT 1")
	fixture.LockExec(t, ctx, c.conns[survivor], "INSERT INTO "+relationDeadlockTimeoutTables[survivor]+" VALUES(3)", 1)
	fixture.LockExec(t, ctx, c.conns[survivor], "COMMIT", 0)
	fixture.LockExec(t, ctx, c.conns[victim], "ROLLBACK", 0)

	observer := deadlockPublicConn(t, ctx, b.DB)
	fixture.LockExec(t, ctx, observer, "BEGIN", 0)
	for i, name := range relationDeadlockTimeoutTables {
		fixture.LockExec(t, ctx, observer, "LOCK TABLE "+name+" IN ACCESS EXCLUSIVE MODE NOWAIT", 0)
		var want [][]int64
		if i == survivor {
			want = [][]int64{{int64(i + 1)}, {3}}
		}
		deadlockPublicRows(t, ctx, observer, b.PG, "SELECT v FROM "+name+" ORDER BY v", want)
	}
	fixture.LockExec(t, ctx, observer, "COMMIT", 0)
}

func TestReferenceRelationDeadlockTimeoutPersistent(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c := startRelationDeadlockTimeoutCycle(t, p, b, "", nil, nil, false)
			c.observeClosing(t, p.Ctx, b.DB)
			c.check(t, p, b, -1, "40P01", "")
		})
	}
}

func TestReferenceRelationDeadlockTimeoutEarlierTerminal(t *testing.T) {
	for _, tc := range []struct{ name, code, message string }{
		{"statement_timeout", "57014", "canceling statement due to statement timeout"},
		{"cancel", "57014", "canceling statement due to user request"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					during := []fixture.Step{fixture.Exec("SET LOCAL deadlock_timeout='"+relationDeadlockLong+"'", 0)}
					if tc.name == "statement_timeout" {
						during = append(during, fixture.Exec("SET LOCAL statement_timeout='250ms'", 0))
					}
					c := startRelationDeadlockTimeoutCycle(t, p, b, relationDeadlockLong, nil, during, false)
					c.observeClosing(t, p.Ctx, b.DB)
					if tc.name == "cancel" {
						var canceled bool
						if err := b.DB.QueryRowContext(p.Ctx, "SELECT pg_cancel_backend($1)", c.grants[1].pid).Scan(&canceled); err != nil || !canceled {
							t.Fatalf("canceling closing waiter: %t (%v)", canceled, err)
						}
					}
					c.check(t, p, b, 1, tc.code, tc.message)
				})
			}
		})
	}
}

func TestReferenceRelationDeadlockTimeoutAcyclic(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			ctx := p.Ctx
			a, waiter := fixture.LockConnections(t, ctx, b.DB)
			probe := deadlockPublicConn(t, ctx, b.DB)
			waiterPID := fixture.OutputGatePID(t, ctx, waiter)
			const name = "deadlock_timeout_acyclic"
			fixture.LockExec(t, ctx, a, "CREATE TABLE "+name+"(v INT)", 0)
			fixture.LockExec(t, ctx, a, "BEGIN", 0)
			fixture.LockExec(t, ctx, a, "LOCK TABLE "+name+" IN ACCESS EXCLUSIVE MODE", 0)
			grant := readRelationDeadlockGrant(t, ctx, a, name)
			fixture.LockExec(t, ctx, waiter, "BEGIN", 0)
			fixture.LockExec(t, ctx, waiter, "SET LOCAL deadlock_timeout='10ms'", 0)
			await, done := relationDeadlockLock(t, ctx, waiter, name)
			waitRelationDeadlockEdge(t, ctx, b.DB, waiterPID, grant, "AccessExclusiveLock", done)

			// A later, independent lock timeout is an ordering witness, not a
			// sleep: the original acyclic wait must survive its earlier check.
			fixture.LockExec(t, ctx, probe, "BEGIN", 0)
			fixture.LockExec(t, ctx, probe, "SET LOCAL lock_timeout='100ms'", 0)
			probeWait, _ := relationDeadlockLock(t, ctx, probe, name)
			failed := probeWait()
			fixture.WaitsDiagnostic(t, failed.Err, "55P03", "canceling statement due to lock timeout")
			if failed.Result != nil {
				t.Fatal("timed-out probe returned a result")
			}
			fixture.LockExec(t, ctx, probe, "ROLLBACK", 0)
			waitRelationDeadlockEdge(t, ctx, b.DB, waiterPID, grant, "AccessExclusiveLock", done)
			fixture.LockExec(t, ctx, a, "COMMIT", 0)
			out := await()
			fixture.State(t, out.Err, "")
			fixture.LockAffected(t, out.Result, 0)
			fixture.LockExec(t, ctx, waiter, "INSERT INTO "+name+" VALUES(7)", 1)
			fixture.LockExec(t, ctx, waiter, "COMMIT", 0)
			deadlockPublicRows(t, ctx, probe, b.PG, "SELECT v FROM "+name, [][]int64{{7}})
		})
	}
}

func TestReferenceRelationDeadlockTimeoutCapture(t *testing.T) {
	set := fixture.Exec("SET deadlock_timeout='40ms'", 0)
	local := fixture.Exec("SET LOCAL deadlock_timeout='40ms'", 0)
	show := func(want string) fixture.Step {
		return fixture.Select("SHOW deadlock_timeout", []string{"deadlock_timeout"}, []string{"TEXT"}, [][]any{{want}})
	}
	for _, tc := range []struct {
		name           string
		before, during []fixture.Step
		lowered        bool
		procedural     bool
	}{
		{name: "set", during: []fixture.Step{set}, lowered: true},
		{name: "set_local", during: []fixture.Step{local}, lowered: true},
		{name: "set_config", during: []fixture.Step{fixture.Prepared(fixture.Select("SELECT set_config('deadlock_timeout',$1,false)", []string{"set_config"}, []string{"TEXT"}, [][]any{{"40ms"}}, "40ms"))}, lowered: true},
		{name: "set_config_local", during: []fixture.Step{fixture.Select("SELECT set_config('deadlock_timeout','40ms',true)", []string{"set_config"}, []string{"TEXT"}, [][]any{{"40ms"}})}, lowered: true},
		{name: "reset", before: []fixture.Step{set, show("40ms")}, during: []fixture.Step{fixture.Exec("RESET deadlock_timeout", 0), show("1s")}},
		{name: "commit", before: []fixture.Step{fixture.Exec("BEGIN", 0), local, show("40ms"), fixture.Exec("COMMIT", 0), show("1s")}},
		{name: "rollback", before: []fixture.Step{fixture.Exec("BEGIN", 0), set, show("40ms"), fixture.Exec("ROLLBACK", 0), show("1s")}},
		{name: "caught_exception", procedural: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					// Put the competing deadline between the lowered and default
					// values. The first wait cannot elect a victim before either.
					during := append(tc.during, fixture.Exec("SET LOCAL lock_timeout='250ms'", 0))
					c := startRelationDeadlockTimeoutCycle(t, p, b, relationDeadlockLong, tc.before, during, tc.procedural)
					if tc.lowered {
						c.check(t, p, b, 1, "40P01", "")
					} else {
						c.check(t, p, b, 1, "55P03", "canceling statement due to lock timeout")
					}
				})
			}
		})
	}
	t.Run("unauthorized", func(t *testing.T) {
		p := fixture.NewScenario(t)
		for _, b := range p.Backends() {
			t.Run(b.Name, func(t *testing.T) {
				conn := deadlockPublicConn(t, p.Ctx, b.DB)
				fixture.LockExec(t, p.Ctx, conn, "SET ROLE pg_read_all_data", 0)
				r, err := conn.ExecContext(p.Ctx, set.Query)
				fixture.WaitsDiagnostic(t, err, "42501", `permission denied to set parameter "deadlock_timeout"`)
				if r != nil {
					t.Fatal("denied SET returned a result")
				}
				fixture.LockExec(t, p.Ctx, conn, "RESET ROLE", 0)
				fixture.RunStep(t, p.Ctx, conn, b.Recorder, show("1s"))
			})
		}
	})
}
