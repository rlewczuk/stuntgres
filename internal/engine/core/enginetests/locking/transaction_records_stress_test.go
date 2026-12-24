package locking_test

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"

	"stuntgres/internal/engine/enginetest"
)

// value runs a query that returns one row with one column.
func (s recordSession) value(query string) (string, error) {
	op, err := s.Acquire(context.Background())
	if err != nil {
		return "", err
	}
	defer op.Done()
	result, err := s.probe.e.Execute(op, enginetest.LockStatement(query), 0, nil)
	if err != nil {
		return "", fmt.Errorf("%s: %w", query, err)
	}
	rows := enginetest.Tuples(result)
	if err := result.Rows.Close(); err != nil {
		return "", err
	}
	if len(rows) != 1 || len(rows[0]) != 1 {
		return "", fmt.Errorf("%s: %d rows", query, len(rows))
	}
	return fmt.Sprint(rows[0][0]), nil
}

func (s recordSession) all(statements ...string) error {
	for _, statement := range statements {
		if err := s.try(statement); err != nil {
			return fmt.Errorf("%s: %w", statement, err)
		}
	}
	return nil
}

const ownXID = "SELECT pg_current_xact_id()::xid::text"

// xmaxNames requires that the raw xmax of row id is xid, or a MultiXact with xid
// among its members.
func (s recordSession) xmaxNames(id int, xid string) error {
	xmax, err := s.value(fmt.Sprintf("SELECT xmax::text FROM t WHERE id = %d", id))
	if err != nil || xmax == xid {
		return err
	}
	if xmax == "0" {
		return fmt.Errorf("row %d lost its xmax, transaction %s holds it", id, xid)
	}
	members, err := s.value(fmt.Sprintf("SELECT count(*) FROM pg_get_multixact_members('%s') WHERE xid = '%s'", xmax, xid))
	if err != nil || members == "0" {
		return fmt.Errorf("row %d has xmax %s without transaction %s: %w", id, xmax, xid, err)
	}
	return nil
}

// Writers, lockers, savepoints and replaced heaps run against a session that
// keeps vacuuming. Nobody may miss a row record that is still needed, and in the
// end none is left without its row version. The workers pause after each round,
// because VACUUM removes versions only while no other transaction is open.
func TestRowRecordsConcurrentRetirement(t *testing.T) {
	const rounds, steps = 5, 12
	p := newRecordProbe(t)
	p.use(func(s recordSession) {
		s.run(recordTable, "INSERT INTO t SELECT i, 0 FROM generate_series(1, 9) i", "CREATE TABLE u(id INT, v INT)")
	})
	lock := func(s recordSession, id int, strength, end string) error {
		if err := s.all("BEGIN", fmt.Sprintf("SELECT 1 FROM t WHERE id = %d FOR %s", id, strength)); err != nil {
			return err
		}
		xid, err := s.value(ownXID)
		if err != nil {
			return err
		}
		if err := s.xmaxNames(id, xid); err != nil {
			return fmt.Errorf("FOR %s: %w", strength, err)
		}
		return s.all(end)
	}
	workers := map[string]func(s, helper recordSession, step int) error{
		"committing writer": func(s, _ recordSession, step int) error {
			return s.all(fmt.Sprintf("UPDATE t SET v = v + 1 WHERE id = %d", step%4+1))
		},
		// The writer locks its own new version, which is in no heap yet.
		"rolling writer": func(s, _ recordSession, step int) error {
			id := step%4 + 1
			if err := s.all("BEGIN", fmt.Sprintf("UPDATE t SET v = v + 1 WHERE id = %d", id),
				fmt.Sprintf("SELECT 1 FROM t WHERE id = %d FOR UPDATE", id)); err != nil {
				return err
			}
			xid, err := s.value(ownXID)
			for range 3 {
				if err == nil {
					err = s.xmaxNames(id, xid)
				}
			}
			return errors.Join(err, s.all("ROLLBACK"))
		},
		"savepoint writer": func(s, _ recordSession, step int) error {
			update := fmt.Sprintf("UPDATE t SET v = v + 1 WHERE id = %d", step%4+1)
			end := []string{"RELEASE a", "ROLLBACK TO a"}[step%2]
			return s.all("BEGIN", "SAVEPOINT a", update, update, end, update, "COMMIT")
		},
		// The updater ends its savepoint and must still hold the row it locked before.
		"locking writer": func(s, _ recordSession, step int) error {
			id := step%4 + 1
			if err := s.all("BEGIN", fmt.Sprintf("SELECT 1 FROM t WHERE id = %d FOR UPDATE", id), "SAVEPOINT a",
				fmt.Sprintf("UPDATE t SET v = v + 1 WHERE id = %d", id), "ROLLBACK TO a"); err != nil {
				return err
			}
			xid, err := s.value(ownXID)
			if err == nil {
				err = s.xmaxNames(id, xid)
			}
			return errors.Join(err, s.all("COMMIT"))
		},
		// Row 9 is only locked, so its xmax names every holder.
		"key share locker": func(s, _ recordSession, step int) error {
			return lock(s, 9, "KEY SHARE", "COMMIT")
		},
		"other key share locker": func(s, _ recordSession, step int) error {
			return lock(s, 9, "KEY SHARE", "ROLLBACK")
		},
		"update locker": func(s, _ recordSession, step int) error {
			return lock(s, []int{1, 9}[step%2], "UPDATE", "ROLLBACK")
		},
		// The locker commits while the successor of its row is still private.
		"inheriting writer": func(s, locker recordSession, step int) error {
			id := step%4 + 5
			if err := locker.all("BEGIN", fmt.Sprintf("SELECT 1 FROM t WHERE id = %d FOR KEY SHARE", id)); err != nil {
				return err
			}
			xid, err := locker.value(ownXID)
			if err != nil {
				return err
			}
			if err := s.all("BEGIN", fmt.Sprintf("UPDATE t SET v = v + 1 WHERE id = %d", id)); err != nil {
				return err
			}
			before := s.xmaxNames(id, xid)
			if err := locker.all("COMMIT", "SELECT 1"); err != nil {
				return err
			}
			for range 3 {
				if err := errors.Join(before, s.xmaxNames(id, xid)); err != nil {
					return fmt.Errorf("private successor: %w", err)
				}
			}
			return s.all("COMMIT")
		},
		"heap replacer": func(s, _ recordSession, step int) error {
			err := s.all("INSERT INTO u VALUES (1, 1), (2, 2)", "UPDATE u SET v = v + 1", "VACUUM u", "UPDATE u SET v = v + 1 WHERE id = 1")
			for replaced := false; err == nil && !replaced; {
				// VACUUM of t publishes a catalog too, and one of two concurrent
				// catalog publications can fail.
				err = s.all([]string{"TRUNCATE u", "VACUUM FULL u"}[step%2])
				if replaced = err == nil; !replaced && (strings.Contains(err.Error(), "catalog publication conflict") || strings.Contains(err.Error(), "catalog replaced before publication")) {
					err = nil
				}
			}
			return errors.Join(err, s.all("UPDATE u SET v = v + 1"))
		},
		"snapshot reader": func(s, _ recordSession, step int) error {
			if err := s.all("BEGIN ISOLATION LEVEL REPEATABLE READ"); err != nil {
				return err
			}
			// Row 9 is only locked and row 1 is updated all the time: the raw
			// xmax of the visible version may change, but must not get lost.
			const query = "SELECT (SELECT sum(v) FROM t)::text || ' ' || (SELECT xmax FROM t WHERE id = 1)::text || ' ' || (SELECT xmax FROM t WHERE id = 9)::text"
			first, err := s.value(query)
			last := strings.Fields(first)
			for range 3 {
				again, readErr := s.value(query)
				if err = errors.Join(err, readErr); err != nil {
					break
				}
				now := strings.Fields(again)
				if now[0] != last[0] || last[1] != "0" && now[1] == "0" || last[2] != "0" && now[2] == "0" {
					err = fmt.Errorf("stable snapshot changed from %v to %v (sum, xmax of rows 1 and 9)", last, now)
					break
				}
				last = now
			}
			return errors.Join(err, s.all("COMMIT"))
		},
	}
	p.use(func(vacuum recordSession) {
		for round := range rounds {
			// Sessions are opened and ended here, on the test goroutine.
			var running sync.WaitGroup
			var failed sync.Map
			var open func(names []string)
			open = func(names []string) {
				if len(names) != 0 {
					p.use(func(s recordSession) {
						p.use(func(helper recordSession) {
							running.Add(1)
							go func() {
								defer running.Done()
								for step := range steps {
									if err := workers[names[0]](s, helper, round+step); err != nil {
										failed.Store(names[0], err)
										return
									}
								}
							}()
							open(names[1:])
						})
					})
					return
				}
				done := make(chan struct{})
				go func() { running.Wait(); close(done) }()
				for finished := false; !finished; {
					if err := vacuum.all("VACUUM t"); err != nil {
						failed.Store("vacuum", err)
						<-done
					}
					select {
					case <-done:
						finished = true
					default:
					}
				}
			}
			var names []string
			for name := range workers {
				names = append(names, name)
			}
			open(names)
			failed.Range(func(name, err any) bool {
				t.Errorf("round %d, %s: %v", round, name, err)
				return true
			})
			if t.Failed() {
				return
			}
			vacuum.run("VACUUM t", "VACUUM u")
		}
	})
	p.check("after all rounds")
	runtime.KeepAlive(p)
}
