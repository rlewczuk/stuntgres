package reference_test

import (
	"context"
	"testing"

	"stuntgres/reference/fixture"
)

// Each command in a DO block takes its own READ COMMITTED snapshot. The body
// waits for an advisory lock while another session changes, adds and removes
// rows and commits, so every later command must see that commit.
func TestReferenceDOSeesConcurrentCommit(t *testing.T) {
	const (
		lock  = "PERFORM pg_advisory_lock(4294967298::bigint); PERFORM pg_advisory_unlock(4294967298::bigint); "
		rows  = "(SELECT string_agg(id||':'||bal, ' ' ORDER BY id) FROM do_acc)"
		read  = "INSERT INTO do_log (v) VALUES (" + rows + "); "
		final = "SELECT concat_ws(' / ', " + rows + ", (SELECT string_agg(v, ' / ' ORDER BY n) FROM do_log))"

		before, after = "1:100 2:100 4:100", "1:200 2:100 3:300"
	)
	snapshotScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		actor, writer, observer := snapshotConn(t, p, b), snapshotConn(t, p, b), snapshotConn(t, p, b)
		exec := func(c fixture.Executor, queries ...string) {
			t.Helper()
			for _, q := range queries {
				if _, err := c.ExecContext(p.Ctx, q); err != nil {
					t.Fatalf("%s: %v", q, err)
				}
			}
		}
		exec(writer, "CREATE TABLE do_acc (id int, bal int)", "CREATE TABLE do_log (n serial, v text)",
			"CREATE FUNCTION do_rows() RETURNS text STABLE LANGUAGE sql AS $f$SELECT "+rows+"$f$")
		actorPID, writerPID := fixture.LockPID(t, p.Ctx, actor), fixture.LockPID(t, p.Ctx, writer)
		for _, tc := range []struct{ name, begin, block, want string }{
			{"read", "", "BEGIN " + lock + read + "END", after + " / " + after},
			{"read_before", "", "BEGIN " + read + lock + read + "END", after + " / " + before + " / " + after},
			{"stable_function", "", "BEGIN " + lock + "INSERT INTO do_log (v) VALUES (do_rows()); END", after + " / " + after},
			{"expression", "", "DECLARE x text; BEGIN " + lock + "x := " + rows + "; INSERT INTO do_log (v) VALUES (x); END", after + " / " + after},
			{"loop", "", "DECLARE r record; BEGIN " + lock + "FOR r IN SELECT id FROM do_acc ORDER BY id LOOP INSERT INTO do_log (v) VALUES (r.id); END LOOP; END", after + " / 1 / 2 / 3"},
			{"update", "", "BEGIN " + lock + "UPDATE do_acc SET bal = bal + 1; END", "1:201 2:101 3:301"},
			{"delete", "", "BEGIN " + lock + "DELETE FROM do_acc WHERE id <> 2; END", "2:100"},
			{"execute", "", "BEGIN " + lock + "EXECUTE 'UPDATE do_acc SET bal = bal + 1'; END", "1:201 2:101 3:301"},
			{"insert_missing", "", "BEGIN " + lock + "IF NOT EXISTS (SELECT 1 FROM do_acc WHERE id = 1) THEN INSERT INTO do_acc VALUES (1, 0); END IF; END", after},
			{"exception", "", "BEGIN BEGIN " + lock + "UPDATE do_acc SET bal = bal + 1; EXCEPTION WHEN division_by_zero THEN NULL; END; END", "1:201 2:101 3:301"},
			{"nested", "", "BEGIN DO $in$BEGIN " + lock + "UPDATE do_acc SET bal = bal + 1; END$in$; END", "1:201 2:101 3:301"},
			{"after_commit", "", "BEGIN COMMIT; DO $in$BEGIN " + lock + "UPDATE do_acc SET bal = bal + 1; END$in$; END", "1:201 2:101 3:301"},
			{"block", "BEGIN", "BEGIN " + lock + "UPDATE do_acc SET bal = bal + 1; END", "1:201 2:101 3:301"},
			// A stable snapshot is the transaction's, not the command's.
			{"repeatable_read", "BEGIN ISOLATION LEVEL REPEATABLE READ", "BEGIN " + lock + read + "END", after + " / " + before},
		} {
			t.Run(tc.name, func(t *testing.T) {
				exec(writer, "TRUNCATE do_acc, do_log RESTART IDENTITY",
					"INSERT INTO do_acc VALUES (1, 100), (2, 100), (4, 100)", "SELECT pg_advisory_lock(4294967298::bigint)")
				if tc.begin != "" {
					exec(actor, tc.begin)
				}
				join := fixture.LockOperation(t, p.Ctx, func(ctx context.Context) fixture.RelationOutcome {
					_, err := actor.ExecContext(ctx, "DO $do$"+tc.block+"$do$")
					return fixture.RelationOutcome{Err: err}
				})
				advisoryXactWait(t, p, observer, actorPID, writerPID, advisorySessionKeys[0], false)
				exec(writer, "BEGIN", "UPDATE do_acc SET bal = 200 WHERE id = 1", "INSERT INTO do_acc VALUES (3, 300)",
					"DELETE FROM do_acc WHERE id = 4", "COMMIT", "SELECT pg_advisory_unlock(4294967298::bigint)")
				if out := join(); out.Err != nil {
					t.Fatal(out.Err)
				}
				if tc.begin != "" {
					exec(actor, "COMMIT")
				}
				var got string
				if err := observer.QueryRowContext(p.Ctx, final).Scan(&got); err != nil {
					t.Fatal(err)
				}
				if got != tc.want {
					t.Errorf("got %q want %q", got, tc.want)
				}
			})
		}
	})
}
