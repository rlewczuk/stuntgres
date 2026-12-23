package reference_test

import (
	"context"
	"database/sql"
	"slices"
	"testing"

	"stuntgres/reference/fixture"
)

// The worker finds row 1 by its key, waits for the holder and rechecks the row's
// latest version. A row that gets the key only through the holder is not found.
func TestReferenceIndexLookupWaits(t *testing.T) {
	const (
		concurrentUpdate = "could not serialize access due to concurrent update"
		concurrentDelete = "could not serialize access due to concurrent delete"
	)
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			holder, worker := analyzeConn(t, p, b), analyzeConn(t, p, b)
			run := func(c *sql.Conn, q string, count int64) {
				t.Helper()
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, count))
			}
			holderPID, workerPID := 0, 0
			if b.PG {
				holderPID, workerPID = fixture.LockPID(t, p.Ctx, holder), fixture.LockPID(t, p.Ctx, worker)
			}
			run(holder, "CREATE TABLE look (id integer PRIMARY KEY, k varchar(9), n integer)", 0)
			run(holder, "INSERT INTO look VALUES (1, 'a', 10), (2, 'b', 20), (3, 'c', 30)", 3)
			run(holder, "CREATE INDEX ON look (k)", 0)
			indexLookupPrefer(t, p, b, worker, true)
			unchanged := []string{"(1,a,10)", "(2,b,20)", "(3,c,30)"}
			for _, statement := range []struct {
				name, query string
			}{
				{"UPDATE", "UPDATE look SET n = n + 1 WHERE k = 'a'"},
				{"DELETE", "DELETE FROM look WHERE k = 'a'"},
			} {
				// The rows after the worker has changed row 1 with this value of n.
				done := func(n string) []string {
					if statement.name == "DELETE" {
						return unchanged[1:]
					}
					return append([]string{"(1,a," + n + ")"}, unchanged[1:]...)
				}
				moved, swapped := []string{"(1,z,10)", "(2,b,20)", "(3,c,30)"}, []string{"(1,b,10)", "(2,a,20)", "(3,c,30)"}
				for _, change := range []struct {
					name, query string
					held        []string // the rows after the holder's commit
					affected    int64    // by the worker under READ COMMITTED
					rows        []string // then
					stale       string   // the error under REPEATABLE READ
				}{
					{"other column", "UPDATE look SET n = 15 WHERE id = 1", []string{"(1,a,15)", "(2,b,20)", "(3,c,30)"}, 1, done("16"), concurrentUpdate},
					{"key", "UPDATE look SET k = 'z' WHERE id = 1", moved, 0, moved, concurrentUpdate},
					{"key of another row too", "UPDATE look SET k = CASE id WHEN 1 THEN 'b' ELSE 'a' END WHERE id < 3", swapped, 0, swapped, concurrentUpdate},
					{"delete", "DELETE FROM look WHERE id = 1", unchanged[1:], 0, unchanged[1:], concurrentDelete},
				} {
					for _, isolation := range []string{"READ COMMITTED", "REPEATABLE READ"} {
						for _, end := range []string{"COMMIT", "ROLLBACK"} {
							t.Run(statement.name+"/"+change.name+"/"+isolation+"/"+end, func(t *testing.T) {
								affected, rows, message := change.affected, change.rows, ""
								if end == "ROLLBACK" {
									affected, rows = 1, done("11")
								} else if isolation == "REPEATABLE READ" {
									message, rows = change.stale, change.held // The worker changed nothing.
								}
								indexLookupWait(t, p, b, holder, worker, indexLookupWaiting{
									holderPID: holderPID, workerPID: workerPID, statement: statement.query, change: change.query,
									isolation: isolation, end: end, update: statement.name == "UPDATE", affected: affected, message: message,
								})
								got, err := indexLookupStrings(p, holder, "SELECT q::text FROM look AS q ORDER BY id")
								if err != nil || !slices.Equal(got, rows) {
									t.Fatalf("rows %v, %v; want %v", got, err, rows)
								}
								if _, err := holder.ExecContext(p.Ctx, "DELETE FROM look"); err != nil {
									t.Fatal(err)
								}
								run(holder, "INSERT INTO look VALUES (1, 'a', 10), (2, 'b', 20), (3, 'c', 30)", 3)
							})
						}
					}
				}
			}
		})
	}
}

type indexLookupWaiting struct {
	holderPID, workerPID int // Of PostgreSQL.
	statement, change    string
	isolation, end       string
	update               bool
	affected             int64
	message              string // The serialization failure, if any.
}

func indexLookupWait(t *testing.T, p *fixture.Pair, b fixture.Backend, holder, worker *sql.Conn, w indexLookupWaiting) {
	t.Helper()
	run := func(c *sql.Conn, q string) {
		t.Helper()
		if _, err := c.ExecContext(p.Ctx, q); err != nil {
			t.Fatal(q, err)
		}
	}
	defer func() {
		for _, c := range []*sql.Conn{holder, worker} {
			if _, err := c.ExecContext(p.Ctx, "ROLLBACK"); err != nil {
				t.Error(err)
			}
		}
	}()
	run(worker, "BEGIN ISOLATION LEVEL "+w.isolation)
	indexLookupUses(t, p, b, worker, "look_k_idx", w.statement)
	run(holder, "BEGIN")
	run(holder, w.change)
	ctx, cancel := context.WithTimeout(p.Ctx, fixture.Liveness)
	defer cancel()
	completed := make(chan struct{})
	await := fixture.LockOperation(t, ctx, func(ctx context.Context) fixture.RelationOutcome {
		defer close(completed)
		result, err := worker.ExecContext(ctx, w.statement)
		return fixture.RelationOutcome{Result: result, Err: err}
	})
	switch {
	case b.PG:
		fixture.RowWait(t, ctx, w.workerPID, w.holderPID)
	case w.update:
		fixture.NativeUpdateRowWait(t, ctx, completed)
	default:
		fixture.NativeDeleteRowWait(t, ctx, completed)
	}
	run(holder, w.end)
	outcome := await()
	if w.message != "" {
		if outcome.Err == nil {
			t.Fatal("no serialization failure")
		}
		if got := fixture.ExtractDiagnostic(t, outcome.Err); got.Code != "40001" || got.Message != w.message {
			t.Fatalf("failure %+v, want %s", got, w.message)
		}
		return
	}
	if outcome.Err != nil {
		t.Fatal(outcome.Err)
	}
	fixture.LockAffected(t, outcome.Result, w.affected)
	run(worker, "COMMIT")
}
