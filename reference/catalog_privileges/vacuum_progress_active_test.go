package reference_test

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"stuntgres"
	"stuntgres/reference/fixture"
)

const vacuumProgressQuery = "SELECT * FROM pg_catalog.pg_stat_progress_vacuum WHERE pid=$1"
const vacuumProgressVersions = 65536

type vacuumProgressSnapshot struct {
	pid, datid int64
	database   string
	relid      sql.NullInt64
	phase      sql.NullString
	counters   [9]sql.NullInt64
	delay      sql.NullFloat64
}

func vacuumProgressScan(t *testing.T, row interface{ Scan(...any) error }) (vacuumProgressSnapshot, bool) {
	t.Helper()
	var s vacuumProgressSnapshot
	args := []any{&s.pid, &s.datid, &s.database, &s.relid, &s.phase}
	for i := range s.counters {
		args = append(args, &s.counters[i])
	}
	args = append(args, &s.delay)
	if err := row.Scan(args...); err != nil {
		if err == sql.ErrNoRows {
			return s, false
		}
		t.Fatal(err)
	}
	return s, true
}

func vacuumProgressVisible(t *testing.T, s vacuumProgressSnapshot, id copyProgressIdentity, pg bool) {
	t.Helper()
	if s.pid != id.pid || s.datid != id.datid || s.database != id.database || !s.relid.Valid || s.relid.Int64 != id.relid || !s.phase.Valid {
		t.Fatalf("progress=%+v identity=%+v", s, id)
	}
	switch s.phase.String {
	case "initializing", "scanning heap", "vacuuming indexes", "vacuuming heap", "cleaning up indexes", "truncating heap", "performing final cleanup":
	default:
		t.Fatalf("unknown phase %+v", s)
	}
	for _, n := range s.counters {
		if !n.Valid || n.Int64 < 0 {
			t.Fatalf("authorized numeric NULL/negative: %+v", s)
		}
	}
	for _, pair := range [][2]int{{0, 1}, {0, 2}, {4, 5}, {7, 8}} {
		if s.counters[pair[1]].Int64 > s.counters[pair[0]].Int64 {
			t.Fatalf("completed work exceeds total: %+v", s)
		}
	}
	if !s.delay.Valid || math.IsNaN(s.delay.Float64) || math.IsInf(s.delay.Float64, 0) || s.delay.Float64 < 0 || (!pg && s.delay.Float64 != 0) {
		t.Fatalf("delay %+v", s)
	}
}

func vacuumProgressMasked(t *testing.T, s vacuumProgressSnapshot, id copyProgressIdentity) {
	t.Helper()
	if s.pid != id.pid || s.datid != id.datid || s.database != id.database || s.relid.Valid || s.phase.Valid || s.delay.Valid {
		t.Fatalf("restricted row %+v", s)
	}
	for _, n := range s.counters {
		if n.Valid {
			t.Fatalf("restricted numeric leaked: %+v", s)
		}
	}
}

func vacuumProgressWorkload(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, table string) {
	t.Helper()
	copyProgressExec(t, p.Ctx, c, "CREATE TABLE "+table+"(id INT, payload TEXT)")
	if b.PG {
		copyProgressExec(t, p.Ctx, c, "ALTER TABLE "+table+" SET (autovacuum_enabled=false)")
	}
	payload := "v"
	var input strings.Builder
	input.Grow(vacuumProgressVersions * (6 + 1 + len(payload) + 1))
	var digits [20]byte
	for i := range vacuumProgressVersions {
		input.Write(strconv.AppendInt(digits[:0], int64(i), 10))
		input.WriteByte('\t')
		input.WriteString(payload)
		input.WriteByte('\n')
	}
	stream := copyProgressConn(t, p, fixture.CopyScenarioPool(t, p, b.PG, "", ""))
	result, err := fixture.CopyFrom(p.Ctx, stream, b.PG, "COPY "+table+"(id,payload) FROM STDIN", strings.NewReader(input.String()))
	if err != nil {
		t.Fatal(err)
	}
	if result.Count != vacuumProgressVersions || result.CommandTag != "COPY "+strconv.Itoa(vacuumProgressVersions) {
		t.Fatalf("seed COPY result %+v", result)
	}
	// Flush the actual COPY writer before returning its stream borrower.
	if b.PG {
		copyProgressExec(t, p.Ctx, stream, "SELECT pg_stat_force_next_flush()")
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	last := int64(vacuumProgressVersions - 1)
	vacuumRun(t, p, b, c, fixture.Select("SELECT count(*) AS n FROM "+table, []string{"n"}, []string{"INT8"}, [][]any{{int64(vacuumProgressVersions)}}))
	vacuumRun(t, p, b, c, fixture.Select(fmt.Sprintf("SELECT id,payload FROM %s WHERE id IN (0,1,%d,%d) ORDER BY id", table, last-1, last),
		[]string{"id", "payload"}, []string{"INT4", "TEXT"}, [][]any{{int64(0), payload}, {int64(1), payload}, {last - 1, payload}, {last, payload}}))
	copyProgressExec(t, p.Ctx, c, "CREATE INDEX "+table+"_id ON "+table+"(id)")
	copyProgressExec(t, p.Ctx, c, "CREATE INDEX "+table+"_payload ON "+table+"(payload)")
	// Both real, valid indexes exist before the committed half deletion.
	vacuumRun(t, p, b, c, fixture.Select("SELECT indexrelid='"+table+"_id'::regclass AS id_index,indexrelid='"+table+"_payload'::regclass AS payload_index,indisvalid,indisready FROM pg_index WHERE indrelid='"+table+"'::regclass ORDER BY id_index DESC",
		[]string{"id_index", "payload_index", "indisvalid", "indisready"}, []string{"BOOL", "BOOL", "BOOL", "BOOL"},
		[][]any{{true, false, true, true}, {false, true, true, true}}))
	vacuumRun(t, p, b, c, fixture.Exec("DELETE FROM "+table+" WHERE id % 2 = 0", vacuumProgressVersions/2))
	vacuumRun(t, p, b, c, fixture.Select("SELECT count(*) AS n FROM "+table, []string{"n"}, []string{"INT8"}, [][]any{{int64(vacuumProgressVersions / 2)}}))
	vacuumRun(t, p, b, c, fixture.Select(fmt.Sprintf("SELECT id,payload FROM %s WHERE id IN (0,1,2,3,%d,%d,%d) ORDER BY id", table, last-2, last-1, last),
		[]string{"id", "payload"}, []string{"INT4", "TEXT"}, [][]any{{int64(1), payload}, {int64(3), payload}, {last - 2, payload}, {last, payload}}))
	if b.PG {
		copyProgressExec(t, p.Ctx, c, "SELECT pg_stat_force_next_flush()")
	}
	vacuumCount(t, p.Ctx, c, table, 0)
	// Supplemental cumulative estimates; exact COPY/delete/survivors above are
	// the primary real-work witness. Oracle discovery must confirm these.
	vacuumStatistic(t, p.Ctx, c, table, "n_tup_ins", vacuumProgressVersions)
	vacuumStatistic(t, p.Ctx, c, table, "n_tup_del", vacuumProgressVersions/2)
	vacuumStatistic(t, p.Ctx, c, table, "n_dead_tup", vacuumProgressVersions/2)
}

type vacuumProgressRunning struct {
	cancel      context.CancelFunc
	done        chan error
	finished    chan struct{}
	joined      bool
	workerStack string
	pg          bool
}

type vacuumProgressLaunchControl struct {
	statement *sql.Stmt
	pause     *stuntgres.ExecutionPause
}

func vacuumProgressLaunch(t *testing.T, p *fixture.Pair, b fixture.Backend, worker *sql.Conn, table string, controls ...vacuumProgressLaunchControl) *vacuumProgressRunning {
	t.Helper()
	var control vacuumProgressLaunchControl
	if len(controls) != 0 {
		control = controls[0]
	}
	if b.PG && len(controls) == 0 {
		copyProgressExec(t, p.Ctx, worker, "SET vacuum_cost_limit=20")
		copyProgressExec(t, p.Ctx, worker, "SET vacuum_cost_delay='4ms'")
	}
	ctx, cancel := context.WithCancel(p.Ctx)
	if control.pause != nil {
		ctx = stuntgres.WithExecutionPause(ctx, control.pause)
	}
	r := &vacuumProgressRunning{cancel: cancel, done: make(chan error, 1), finished: make(chan struct{})}
	r.pg = b.PG
	identity := make(chan string, 1)
	t.Cleanup(func() {
		cancel()
		if control.pause != nil {
			control.pause.Resume()
		}
		if !r.joined {
			<-r.done
			r.joined = true
		}
	})
	go func() {
		var own [256]byte
		n := runtime.Stack(own[:], false)
		header := strings.Fields(string(own[:n]))
		identity <- header[0] + " " + header[1] + " "
		var err error
		if control.statement != nil {
			_, err = control.statement.ExecContext(ctx)
		} else {
			_, err = worker.ExecContext(ctx, "VACUUM (PROCESS_TOAST false) "+table)
		}
		r.done <- err
		close(r.finished)
	}()
	r.workerStack = <-identity
	return r
}

// vacuumProgressHeld waits until native VACUUM parks at its vacuum.inspect
// pause inside storage.InspectVacuum. Native VACUUM has no cost pacing, so an
// unheld finite run can finish before any observer is scheduled.
func vacuumProgressHeld(t *testing.T, p *fixture.Pair, pause *stuntgres.ExecutionPause, r *vacuumProgressRunning) {
	t.Helper()
	ctx, cancel := context.WithTimeout(p.Ctx, fixture.Liveness)
	defer cancel()
	admission := make(chan error, 1)
	go func() { admission <- pause.Wait(ctx) }()
	var err error
	select {
	case err = <-admission:
	case <-r.finished:
		cancel()
		<-admission
		t.Fatal("VACUUM completed without vacuum.inspect lifetime admission")
	}
	if err != nil {
		t.Fatal("missing vacuum.inspect lifetime admission", err)
	}
}

// vacuumProgressNativeHold returns the launch controls that hold native VACUUM
// at its first inspection checkpoint. PostgreSQL keeps physical cost pacing.
func vacuumProgressNativeHold(b fixture.Backend) (*stuntgres.ExecutionPause, []vacuumProgressLaunchControl) {
	if b.PG {
		return nil, nil
	}
	pause := stuntgres.NewExecutionPause("vacuum.inspect")
	return pause, []vacuumProgressLaunchControl{{pause: pause}}
}

func vacuumProgressObserve(t *testing.T, p *fixture.Pair, stmt *sql.Stmt, id copyProgressIdentity, r *vacuumProgressRunning) vacuumProgressSnapshot {
	t.Helper()
	ctx, cancel := context.WithTimeout(p.Ctx, 30*time.Second)
	defer cancel()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		vacuumProgressUnfinished(t, r)
		s, ok := vacuumProgressScan(t, stmt.QueryRowContext(ctx, id.pid))
		admitted := r.pg || vacuumProgressNativeStack(r.workerStack)
		vacuumProgressUnfinished(t, r)
		if ok && admitted {
			return s
		}
		select {
		case <-r.finished:
			t.Fatal("VACUUM completed without an observed public progress row")
		case <-ctx.Done():
			t.Fatal("no active SQL progress witness", ctx.Err())
		case <-tick.C:
		}
	}
}

func vacuumProgressUnfinished(t *testing.T, workers ...*vacuumProgressRunning) {
	t.Helper()
	for _, r := range workers {
		select {
		case <-r.finished:
			t.Fatal("VACUUM returned before required live progress observation")
		default:
		}
	}
}

// Require every exact launched worker's live storage frames in one complete
// capture, excluding creation metadata. This observes admission, not a hold.
func vacuumProgressNativeStack(workers ...string) bool {
	stacks := make([]byte, 64<<10)
	n := runtime.Stack(stacks, true)
	for n == len(stacks) {
		stacks = make([]byte, len(stacks)*2)
		n = runtime.Stack(stacks, true)
	}
	captured := strings.Split(string(stacks[:n]), "\n\n")
	for _, worker := range workers {
		found := false
		for _, stack := range captured {
			if !strings.HasPrefix(stack, worker) {
				continue
			}
			live, _, _ := strings.Cut(stack, "\ncreated by ")
			for _, symbol := range []string{"storage.InspectVacuum", "storage.MaterializeVacuum", "storage.RemapVacuumIndex", "index.RebuildBrinVacuumRoot"} {
				if strings.Contains(live, symbol) {
					found = true
					break
				}
			}
			break
		}
		if !found {
			return false
		}
	}
	return true
}

func TestReferenceVacuumProgressActive(t *testing.T) {
	fixture.QuickModeParallel(t)
	for _, cancelWork := range []bool{false, true} {
		name := "success"
		if cancelWork {
			name = "cancel"
		}
		t.Run(name, func(t *testing.T) {
			vacuumScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				setup, worker, observer := vacuumConn(t, p, b), vacuumConn(t, p, b), vacuumConn(t, p, b)
				vacuumProgressWorkload(t, p, b, setup, "vacuum_active")
				id := copyProgressIdentify(t, p, worker, "vacuum_active")
				stmt, err := observer.PrepareContext(p.Ctx, vacuumProgressQuery)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { stmt.Close() })
				vacuumProgressEmpty(t, p, b, observer)
				pause, controls := vacuumProgressNativeHold(b)
				r := vacuumProgressLaunch(t, p, b, worker, "vacuum_active", controls...)
				if pause != nil {
					vacuumProgressHeld(t, p, pause, r)
				}
				first := vacuumProgressObserve(t, p, stmt, id, r)
				vacuumProgressVisible(t, first, id, b.PG)
				previous := first
				if cancelWork {
					vacuumProgressCancel(t, p, b, observer, id.pid, "vacuum_active", r.cancel, func() error { err := <-r.done; r.joined = true; return err })
					vacuumCount(t, p.Ctx, observer, "vacuum_active", 0)
				} else {
					if pause != nil {
						pause.Resume()
					}
					for {
						select {
						case <-r.finished:
							goto complete
						default:
						}
						s, ok := vacuumProgressScan(t, observer.QueryRowContext(p.Ctx, vacuumProgressQuery, id.pid))
						if !ok {
							continue
						}
						vacuumProgressVisible(t, s, id, b.PG)
						for _, i := range []int{0, 1, 2, 3} {
							if s.counters[i].Int64 < previous.counters[i].Int64 {
								t.Fatalf("completed gauge decreased: before=%+v after=%+v", previous, s)
							}
						}
						previous = s
					}
				complete:
					err := <-r.done
					r.joined = true
					if err != nil {
						t.Fatal(err)
					}
					vacuumCount(t, p.Ctx, observer, "vacuum_active", 1)
				}
				vacuumProgressEmpty(t, p, b, observer)
				vacuumRun(t, p, b, observer, fixture.Select("SELECT count(*) AS n FROM vacuum_active", []string{"n"}, []string{"INT8"}, [][]any{{int64(vacuumProgressVersions / 2)}}))
				vacuumRun(t, p, b, observer, fixture.Select("SELECT id FROM vacuum_active WHERE id IN (0,1,2,3) ORDER BY id", []string{"id"}, []string{"INT4"}, [][]any{{int64(1)}, {int64(3)}}))
				// Detached driver snapshots remain ordinary immutable values after cleanup.
				vacuumProgressVisible(t, first, id, b.PG)
				if !b.PG {
					if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
						t.Fatal(err)
					}
					vacuumProgressEmpty(t, p, b, observer)
					if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader("CREATE TABLE vacuum_progress_restored(id INT); INSERT INTO vacuum_progress_restored VALUES(7);")); err != nil {
						t.Fatal(err)
					}
					vacuumProgressEmpty(t, p, b, observer)
					vacuumRows(t, p, b, observer, "vacuum_progress_restored", 7)
					vacuumProgressVisible(t, first, id, false)
				}
			})
		})
	}
}
