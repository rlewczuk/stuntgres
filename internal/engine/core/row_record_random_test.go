package core_test

import (
	"context"
	"flag"
	"fmt"
	"math/rand/v2"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
)

var (
	rowRecordSeed  = flag.Uint64("rowrecord.seed", 1, "first seed of TestRowRecordsRandomly")
	rowRecordSeeds = flag.Uint64("rowrecord.seeds", 60, "number of seeds of TestRowRecordsRandomly")
)

// randomRecords runs random statements of several sessions, one after another. A
// seed fixes the statements; only the ticket ends beside them vary.
type randomRecords struct {
	t        *testing.T
	e        *core.Engine
	rng      *rand.Rand
	sessions []*randomSession
	prepared []string
	names    int
	flat     bool // no subtransactions in this round
	log      []string
}

type randomSession struct {
	*session.Session
	name       string
	open       bool // in a transaction block
	failed     bool // it takes only ROLLBACK, ROLLBACK TO and the like
	savepoints int
	temporary  []string // ON COMMIT DROP tables of the open transaction
}

// TestRowRecordsRandomly checks the rules for row records at quiet points, when no
// transaction is open: a relation that is not installed has no records, no note
// is left, and after VACUUM each record has its row version. Between two quiet
// points several sessions create, change, lock and drop tables at random, while
// lock tickets of other sessions end and claim the notes that look ready.
//
// A subtransaction that is rolled back releases its table locks but keeps its
// records, so another session can replace the heap below them, and they can stay
// until VACUUM. In every second round there are none, and the records must have
// their versions without VACUUM too.
func TestRowRecordsRandomly(t *testing.T) {
	for seed := *rowRecordSeed; seed < *rowRecordSeed+*rowRecordSeeds; seed++ {
		t.Run(fmt.Sprint("seed_", seed), func(t *testing.T) {
			t.Parallel()
			r := &randomRecords{t: t, e: engine.New(), rng: rand.New(rand.NewPCG(seed, 0))}
			defer func() {
				if t.Failed() {
					t.Logf("repeat with -run 'TestRowRecordsRandomly' -args -rowrecord.seed=%d -rowrecord.seeds=1; statements:\n%s", seed, strings.Join(r.log, "\n"))
				}
			}()
			for range 4 {
				r.sessions = append(r.sessions, r.newSession())
			}
			for round := 0; round < 12 && !t.Failed(); round++ {
				r.flat = round%2 == 1
				r.besideTicketEnds(func() {
					for range 40 {
						r.step(r.sessions[r.rng.IntN(len(r.sessions))])
					}
					r.finish()
				})
				r.check(round)
			}
			for _, s := range r.sessions {
				r.endSession(s)
			}
		})
	}
}

func (r *randomRecords) newSession() *randomSession {
	r.t.Helper()
	r.names++
	s, err := enginetest.OpenSession(context.Background(), r.e, session.SessionStart{ID: enginetest.NextSessionID()})
	if err != nil {
		r.t.Fatal(err)
	}
	opened := &randomSession{Session: s, name: fmt.Sprint("s", r.names)}
	// Statements run one after another, so nobody ends a lock that one waits for.
	r.must(opened, "SET lock_timeout = '1ms'")
	return opened
}

func (r *randomRecords) endSession(s *randomSession) {
	r.t.Helper()
	r.log = append(r.log, s.name+": session ends")
	s.RequestEnd(session.CleanClose)
	if err := s.WaitEnd(context.Background()); err != nil {
		r.t.Error(err)
	}
}

func (r *randomRecords) run(s *randomSession, statement string) error {
	op, _, err := s.AcquireCommand(context.Background())
	if err != nil {
		r.t.Fatal(err)
	}
	defer op.Done()
	result, err := r.e.Execute(op, enginetest.LockStatement(statement), 0, nil)
	if err == nil && result.Rows != nil {
		err = result.Rows.Close()
	}
	line := s.name + ": " + statement
	if err != nil {
		line += "  -- " + err.Error()
		s.failed = s.open
		if s.Transactions.Ticket == nil {
			s.savepoints = 0 // a catalog conflict in a routine ends the whole transaction
		}
	}
	r.log = append(r.log, line)
	return err
}

func (r *randomRecords) must(s *randomSession, statement string) {
	r.t.Helper()
	if err := r.run(s, statement); err != nil {
		r.t.Fatalf("%s: %v", statement, err)
	}
}

func (r *randomRecords) pick(choices ...string) string { return choices[r.rng.IntN(len(choices))] }

// change is a random statement on a random table. Three tables are few enough for
// sessions to meet, and enough for several to vanish in one transaction.
func (r *randomRecords) change(s *randomSession) string {
	table := r.pick("a", "b", "c")
	if len(s.temporary) != 0 && r.rng.IntN(3) == 0 {
		table = r.pick(s.temporary...)
	}
	switch n := r.rng.IntN(20); {
	case n < 3:
		return "CREATE TABLE IF NOT EXISTS " + table + "(v INT)"
	case n < 6:
		return "INSERT INTO " + table + " VALUES (1), (2)"
	case n < 11:
		return "UPDATE " + table + " SET v = v + 1" + r.pick("", " WHERE v < 3")
	case n < 15:
		return "SELECT * FROM " + table + " FOR " + r.pick("UPDATE", "NO KEY UPDATE", "SHARE", "KEY SHARE")
	case n < 16:
		return "DELETE FROM " + table + " WHERE v > 2"
	case n < 17:
		return "TRUNCATE " + table
	case n < 18:
		return "ALTER TABLE " + table + " ALTER v TYPE " + r.pick("INT", "BIGINT")
	default:
		return "DROP TABLE " + table
	}
}

func (r *randomRecords) step(s *randomSession) {
	if s.failed {
		if s.savepoints != 0 && r.rng.IntN(4) != 0 {
			r.rollbackTo(s)
		} else {
			r.must(s, r.pick("COMMIT", "ROLLBACK", "PREPARE TRANSACTION 'failed'"))
			r.closed(s)
		}
		return
	}
	switch n := r.rng.IntN(100); {
	case n < 6 && s.open:
		// Both are rare by chance alone. A subtransaction that is rolled back
		// leaves records without a lock. Or, in a flat round, a private heap
		// with records replaces the heap of an installed table.
		table := r.pick("a", "b", "c")
		if !r.flat {
			r.must(s, "SAVEPOINT p")
			s.savepoints++
			_ = r.run(s, r.pick("UPDATE "+table+" SET v = v + 1", "SELECT * FROM "+table+" FOR UPDATE"))
			if s.savepoints != 0 {
				r.rollbackTo(s)
			}
			return
		}
		for _, statement := range []string{"TRUNCATE " + table, "INSERT INTO " + table + " VALUES (1), (2)", "UPDATE " + table + " SET v = v + 1"} {
			if r.run(s, statement) != nil {
				return
			}
		}
	case n < 60:
		_ = r.run(s, r.change(s))
	case n < 70 && !r.flat:
		body := r.change(s) + "; " + r.change(s) + ";" + r.pick("", " RAISE 'no';")
		body = strings.ReplaceAll(body, "SELECT *", "PERFORM *")
		_ = r.run(s, "DO $$ BEGIN "+body+" EXCEPTION WHEN OTHERS THEN NULL; END $$")
	case !s.open && n < 74:
		_ = r.run(s, r.pick("VACUUM", "VACUUM FULL a", "VACUUM FULL b"))
	case !s.open && n < 76 && len(r.prepared) != 0:
		r.endPrepared(s, r.pick("COMMIT", "ROLLBACK"))
	case !s.open:
		r.must(s, r.pick("BEGIN", "BEGIN", "BEGIN ISOLATION LEVEL REPEATABLE READ"))
		s.open = true
	case n < 76 && !r.flat:
		r.must(s, "SAVEPOINT p")
		s.savepoints++
	case n < 82 && s.savepoints != 0:
		r.rollbackTo(s)
	case n < 84 && s.savepoints != 0:
		r.must(s, "RELEASE p")
		s.savepoints--
	case n < 88:
		r.names++
		name := fmt.Sprint("temporary", r.names)
		if r.run(s, "CREATE TEMP TABLE "+name+"(v INT) ON COMMIT DROP") == nil {
			s.temporary = append(s.temporary, name)
			_ = r.run(s, "INSERT INTO "+name+" VALUES (1), (2)")
		}
	case n < 90:
		r.names++
		name := fmt.Sprint("g", r.names)
		if r.run(s, "PREPARE TRANSACTION '"+name+"'") == nil {
			r.prepared = append(r.prepared, name)
		}
		r.closed(s)
	case n < 92:
		i := slices.Index(r.sessions, s)
		r.endSession(s)
		r.sessions[i] = r.newSession()
	default:
		_ = r.run(s, r.pick("COMMIT", "COMMIT", "ROLLBACK"))
		r.closed(s)
	}
}

// closed notes that COMMIT, ROLLBACK or PREPARE has ended the transaction of s,
// also when it reported an error.
func (r *randomRecords) closed(s *randomSession) {
	r.t.Helper()
	if s.Transactions.Ticket != nil {
		r.t.Fatal("the transaction is still open")
	}
	s.open, s.failed, s.savepoints, s.temporary = false, false, 0, nil
}

func (r *randomRecords) rollbackTo(s *randomSession) {
	r.must(s, "ROLLBACK TO p")
	s.failed = false
}

func (r *randomRecords) endPrepared(s *randomSession, end string) {
	i := r.rng.IntN(len(r.prepared))
	// A COMMIT that fails leaves the transaction prepared.
	if err := r.run(s, end+" PREPARED '"+r.prepared[i]+"'"); err == nil {
		r.prepared = slices.Delete(r.prepared, i, i+1)
	} else if end == "ROLLBACK" {
		r.t.Fatal(err)
	}
}

// finish ends all transactions in random order.
func (r *randomRecords) finish() {
	for _, i := range r.rng.Perm(len(r.sessions)) {
		if s := r.sessions[i]; s.open {
			_ = r.run(s, r.pick("COMMIT", "ROLLBACK"))
			r.closed(s)
		}
	}
	for len(r.prepared) != 0 {
		r.endPrepared(r.sessions[0], "ROLLBACK")
	}
}

func (r *randomRecords) besideTicketEnds(body func()) {
	var stopped atomic.Bool
	var running sync.WaitGroup
	for range 2 {
		running.Go(func() {
			for !stopped.Load() {
				ticket, err := r.e.Locks.RegisterSession(r.e.Catalog.Domain.Session(enginetest.NextSessionID()))
				if err != nil {
					r.t.Error(err)
					return
				}
				r.e.EndLockOwner(ticket)
				runtime.Gosched()
			}
		})
	}
	defer func() {
		stopped.Store(true)
		running.Wait()
	}()
	body()
}

func (r *randomRecords) check(round int) {
	r.t.Helper()
	if notes := core.EngineRowRecordNotes(r.e); notes != 0 {
		r.t.Errorf("round %d: %d notes are left", round, notes)
	}
	r.checkRecords(round, r.flat)
	r.must(r.sessions[0], "VACUUM")
	r.checkRecords(round, true)
}

// checkRecords requires that the relation of each record is installed, and with
// versions that its row version exists too.
func (r *randomRecords) checkRecords(round int, versions bool) {
	r.t.Helper()
	for tuple := range r.e.Locks.Inspect().MultiRows {
		if have := r.versions(tuple.Address); have == nil || versions && !have[tuple.Version] {
			r.t.Errorf("round %d: a record of version %d of relation %d is left, relation installed: %t", round, tuple.Version, tuple.Address.ObjectID, have != nil)
		}
	}
}

// versions is the set of row versions of an installed relation, nil for no relation.
func (r *randomRecords) versions(address ids.ObjectAddress) map[ids.VersionID]bool {
	r.e.Mu.Lock()
	defer r.e.Mu.Unlock()
	heap := r.e.Storage.Relations[address]
	if heap == nil {
		return nil
	}
	versions := make(map[ids.VersionID]bool)
	for version := range heap.PhysicalVersions() {
		versions[version] = true
	}
	return versions
}
