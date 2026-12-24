package reference_test

import (
	"context"
	"flag"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

var (
	rowLockSeed  = flag.Uint64("rowlock.seed", 1, "first seed of TestReferenceRowLockRandomSavepoints")
	rowLockSeeds = flag.Uint64("rowlock.seeds", 40, "number of seeds of TestReferenceRowLockRandomSavepoints")
)

const rowLockRandomRows, rowLockRandomSteps = 4, 40

// randomRowLocks runs random statements of two READ COMMITTED sessions over one
// small table. Only one session can wait: while it does, the other one runs only
// transaction control, so there is no deadlock. Every write stores a value of
// its own, which tells whether a statement may see it.
type randomRowLocks struct {
	t        *testing.T
	ctx      context.Context
	b        fixture.Backend
	rng      *rand.Rand
	sessions [2]*randomRowLockSession
	writes   []randomRowLockWrite // By value; value 0 is the initial one.
	log      []string
}

type randomRowLockSession struct {
	rowLockSession
	name       string
	open       bool // In a transaction block.
	savepoints int  // p1, p2, ... are set.
	merged     int  // The deepest level that holds the work of a released savepoint.
	running    <-chan rowLockOutcome
}

type randomRowLockWrite struct {
	by     *randomRowLockSession // nil once committed
	depth  int                   // Savepoints below the write.
	undone bool
}

// Both backends must also agree on every step when PostgreSQL runs.
func TestReferenceRowLockRandomSavepoints(t *testing.T) {
	for seed := *rowLockSeed; seed < *rowLockSeed+*rowLockSeeds; seed++ {
		t.Run(fmt.Sprint("seed_", seed), func(t *testing.T) {
			var logs [][]string
			defer func() {
				if t.Failed() {
					t.Logf("repeat with: go test -count=1 -tags reference -run '^TestReferenceRowLockRandomSavepoints$' ./reference/cursors -args -reference=true -rowlock.seed=%d -rowlock.seeds=1", seed)
					for _, log := range logs {
						t.Logf("transcript:\n%s", strings.Join(log, "\n"))
					}
				}
			}()
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					r := &randomRowLocks{t: t, ctx: p.Ctx, b: b, rng: rand.New(rand.NewPCG(seed, 0)), writes: make([]randomRowLockWrite, 1)}
					defer func() { logs = append(logs, r.log) }()
					r.run()
				})
			}
			if len(logs) == 2 && !slices.Equal(logs[0], logs[1]) {
				i := 0
				for i < len(logs[0]) && i < len(logs[1]) && logs[0][i] == logs[1][i] {
					i++
				}
				t.Errorf("seed %d: transcripts of stuntgres and PostgreSQL differ from line %d", seed, i+1)
			}
		})
	}
}

func (r *randomRowLocks) run() {
	a, b := rowLockSessions(r.t, &fixture.Pair{Ctx: r.ctx}, r.b)
	r.sessions = [2]*randomRowLockSession{{rowLockSession: a, name: "A"}, {rowLockSession: b, name: "B"}}
	a.exec(r.t, r.ctx,
		"CREATE TABLE s(id int PRIMARY KEY, v int)", "CREATE TABLE r(id int)",
		fmt.Sprintf("INSERT INTO s SELECT i, 0 FROM generate_series(1,%d) g(i)", rowLockRandomRows),
		fmt.Sprintf("INSERT INTO r SELECT i FROM generate_series(1,%d) g(i)", rowLockRandomRows))
	for range rowLockRandomSteps {
		r.step()
	}
	// A session that waits is freed by ending the other one, then ends itself.
	for _, s := range r.sessions {
		if r.other(s).running != nil {
			r.end(s, r.rng.IntN(2) == 0)
		}
	}
	for _, s := range r.sessions {
		if s.open {
			r.end(s, r.rng.IntN(2) == 0)
		}
	}
	table := rowLockTable(r.t, r.ctx, a)
	r.log = append(r.log, "table: "+table)
	r.check(r.sessions[0], table)
}

func (r *randomRowLocks) other(s *randomRowLockSession) *randomRowLockSession {
	if s == r.sessions[0] {
		return r.sessions[1]
	}
	return r.sessions[0]
}

func (r *randomRowLocks) step() {
	s := r.sessions[r.rng.IntN(2)]
	if s.running != nil {
		s = r.other(s)
	}
	switch waited := r.other(s).running != nil; {
	case waited || s.open && r.rng.IntN(3) == 0:
		r.control(s)
	case !s.open && r.rng.IntN(5) < 3:
		r.exec(s, "BEGIN")
		s.open = true
	default:
		r.statement(s)
	}
}

// exec runs a statement that never waits.
func (r *randomRowLocks) exec(s *randomRowLockSession, query string) {
	r.t.Helper()
	r.log = append(r.log, s.name+": "+query)
	s.exec(r.t, r.ctx, query)
}

func (r *randomRowLocks) control(s *randomRowLockSession) {
	switch n := r.rng.IntN(12); {
	case n < 3:
		s.savepoints++
		r.exec(s, fmt.Sprint("SAVEPOINT p", s.savepoints))
	case n < 7 && s.savepoints > 0:
		target := 1 + r.rng.IntN(s.savepoints)
		if target <= s.merged && r.other(s).running != nil {
			// A PostgreSQL waiter for a row that a released savepoint locked waits
			// for the whole transaction, also when an outer savepoint is undone;
			// stuntgres wakes it then. Only the length of the wait differs. Found by
			// GRIND/STALE-ROW-AFTER-ROLLBACK, whose undone rows do not cause it.
			r.end(s, false)
			return
		}
		r.exec(s, fmt.Sprint("ROLLBACK TO p", target))
		s.savepoints, s.merged = target, min(s.merged, target-1)
		r.undo(s, target)
	case n < 8 && s.savepoints > 0:
		target := 1 + r.rng.IntN(s.savepoints)
		r.exec(s, fmt.Sprint("RELEASE p", target))
		s.savepoints, s.merged = target-1, target-1
		for i := range r.writes {
			if w := &r.writes[i]; w.by == s {
				w.depth = min(w.depth, s.savepoints)
			}
		}
	default:
		r.end(s, n < 10)
		return
	}
	r.settle(r.other(s))
}

func (r *randomRowLocks) end(s *randomRowLockSession, commit bool) {
	if commit {
		r.exec(s, "COMMIT")
		r.commit(s)
	} else {
		r.exec(s, "ROLLBACK")
		r.undo(s, 0)
	}
	s.open, s.savepoints, s.merged = false, 0, 0
	r.settle(r.other(s))
}

func (r *randomRowLocks) commit(s *randomRowLockSession) {
	for i := range r.writes {
		if r.writes[i].by == s {
			r.writes[i].by = nil
		}
	}
}

func (r *randomRowLocks) undo(s *randomRowLockSession, depth int) {
	for i := range r.writes {
		if w := &r.writes[i]; w.by == s && w.depth >= depth {
			w.by, w.undone = nil, true
		}
	}
}

func (r *randomRowLocks) value(s *randomRowLockSession, undone bool) int {
	w := randomRowLockWrite{by: s, depth: s.savepoints}
	if undone {
		w = randomRowLockWrite{undone: true}
	}
	r.writes = append(r.writes, w)
	return len(r.writes) - 1
}

// statement runs on one row or on the whole table. Its RETURNING list also gives
// the number of rows it changed.
func (r *randomRowLocks) statement(s *randomRowLockSession) {
	id := 1 + r.rng.IntN(rowLockRandomRows)
	where, and := fmt.Sprint(" WHERE id=", id), fmt.Sprint(" AND s.id=", id)
	if r.rng.IntN(5) < 2 {
		where, and = "", ""
	}
	merge := "MERGE INTO s USING r ON r.id=s.id" + and + " WHEN MATCHED THEN "
	var query string
	switch n := r.rng.IntN(16); n {
	case 0, 1, 2, 3:
		// PostgreSQL returns the snapshot's version of a row to FOR KEY SHARE when
		// another session updates it outside the key and commits while the
		// statement waits; stuntgres returns the new version. Not compared here:
		// found by GRIND/STALE-ROW-AFTER-ROLLBACK, whose undone rows do not cause it.
		if n == 3 && slices.ContainsFunc(r.writes, func(w randomRowLockWrite) bool { return w.by == r.other(s) }) {
			n = 2
		}
		query = "SELECT id, v FROM s" + where + " FOR " + []string{"UPDATE", "NO KEY UPDATE", "SHARE", "KEY SHARE"}[n]
	case 4, 5:
		query = fmt.Sprintf("UPDATE s SET v=%d%s RETURNING id, v", r.value(s, false), where)
	case 6, 7, 8:
		query = "DELETE FROM s" + where + " RETURNING id, v"
	case 9:
		query = fmt.Sprintf("%sUPDATE SET v=%d RETURNING s.id, s.v", merge, r.value(s, false))
	case 10:
		query = merge + "DELETE RETURNING s.id, s.v"
	case 11, 12:
		query = fmt.Sprintf("INSERT INTO s VALUES (%d,%d) ON CONFLICT (id) DO UPDATE SET v=%d RETURNING id, v", id, r.value(s, false), r.value(s, false))
	case 13, 14:
		query = fmt.Sprintf("DO $$ BEGIN UPDATE s SET v=%d%s; RAISE EXCEPTION 'x'; EXCEPTION WHEN raise_exception THEN NULL; END $$", r.value(s, true), where)
	default:
		query = "SELECT id, v FROM s" + where
	}
	r.log = append(r.log, s.name+": "+query)
	s.running = s.start(r.t, r.ctx, query, false)
	r.settle(s)
}

// settle records whether the running statement of s, if any, ended or waits.
func (r *randomRowLocks) settle(s *randomRowLockSession) {
	r.t.Helper()
	if s.running == nil {
		return
	}
	got, waits := rowLockSettle(r.t, r.ctx, r.b, s.rowLockSession, r.other(s).rowLockSession, s.running)
	if waits {
		r.log = append(r.log, "   "+s.name+" waits")
		return
	}
	s.running = nil
	r.log = append(r.log, "   "+s.name+" = "+got.rows)
	if got.err != nil {
		r.t.Fatalf("%s: %v", s.name, got.err)
	}
	r.check(s, got.rows)
	if !s.open {
		r.commit(s)
	}
}

// check allows only values that are committed or that s wrote itself.
func (r *randomRowLocks) check(s *randomRowLockSession, rows string) {
	r.t.Helper()
	for _, row := range strings.Fields(rows) {
		_, text, _ := strings.Cut(row, ":")
		value, err := strconv.Atoi(text)
		if err != nil {
			r.t.Fatal(err)
		}
		if w := r.writes[value]; w.undone || w.by != nil && w.by != s {
			r.t.Fatalf("%s sees %s, which was undone or is not committed", s.name, row)
		}
	}
}
