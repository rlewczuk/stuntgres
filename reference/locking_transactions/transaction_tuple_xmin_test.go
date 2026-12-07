package reference_test

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

func TestReferenceTransactionTupleXminRiverGrouping(t *testing.T) {
	identityScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, writer, peer *sql.Conn) {
		f := tupleXminChecks{t, p, b}
		const frame = "SELECT id,xmin::text AS creator FROM tuple_xid ORDER BY id"
		const undone = "SELECT id,xmin::text AS creator FROM tuple_xid WHERE id=6"
		f.run(writer,
			fixture.Exec("CREATE TABLE tuple_xid (id INT PRIMARY KEY)", 0),
			fixture.Exec("BEGIN", 0),
		)
		top := identityLow(t, identityID(t, p, writer))
		f.run(writer,
			fixture.Exec("INSERT INTO tuple_xid VALUES (1)", 1),
			fixture.Exec("SAVEPOINT first", 0),
			fixture.Exec("INSERT INTO tuple_xid VALUES (2)", 1),
			fixture.Exec("RELEASE first", 0),
			fixture.Exec("SAVEPOINT second", 0),
			fixture.Exec("INSERT INTO tuple_xid VALUES (3)", 1),
			fixture.Exec("SAVEPOINT nested", 0),
			fixture.Exec("INSERT INTO tuple_xid VALUES (4)", 1),
			fixture.Exec("RELEASE nested", 0),
			fixture.Exec("INSERT INTO tuple_xid VALUES (5)", 1),
			fixture.Exec("RELEASE second", 0),
			fixture.Exec("SAVEPOINT undone", 0),
			fixture.Exec("INSERT INTO tuple_xid VALUES (6)", 1),
		)
		aborted := f.oneCreator(writer, tupleXminIDs(undone, nil), 6)
		f.run(writer,
			fixture.Exec("ROLLBACK TO undone", 0),
			tupleXminIDs(undone, nil),
			fixture.Exec("INSERT INTO tuple_xid VALUES (7)", 1),
			fixture.Exec("RELEASE undone", 0),
			fixture.Exec("INSERT INTO tuple_xid VALUES (8)", 1),
		)

		ids := [...]int64{1, 2, 3, 4, 5, 7, 8}
		before := f.capture(writer, tupleXminIDs(frame, nil))
		if len(before) != len(ids) {
			t.Fatalf("writer rows = %v, want IDs %v", before, ids)
		}
		for i, id := range ids {
			if before[i][0] != id {
				t.Fatalf("writer rows = %v, want IDs %v", before, ids)
			}
			creator := tupleXminNormal(t, before[i][1])
			if (creator == top) != (id == 1 || id == 8) {
				t.Errorf("id %d creator %s: only IDs 1 and 8 should match top %s", id, creator, top)
			}
			if id == 7 && (creator == aborted || aborted == top) {
				t.Errorf("rollback-to creator %s, aborted creator %s, top %s: want distinct identities", creator, aborted, top)
			}
		}
		f.run(writer,
			fixture.Select(`SELECT string_agg(id::text, ',' ORDER BY id) AS xmin_rows
				FROM tuple_xid GROUP BY xmin::text ORDER BY min(id)`,
				[]string{"xmin_rows"}, []string{"TEXT"}, [][]any{{"1,8"}, {"2"}, {"3,5"}, {"4"}, {"7"}}),
			fixture.Select("SELECT count(*) AS top_xmin_rows FROM tuple_xid WHERE xmin::text = $1",
				[]string{"top_xmin_rows"}, []string{"INT8"}, [][]any{{int64(2)}}, top),
		)
		f.run(peer, tupleXminIDs(frame, nil))
		f.run(writer, fixture.Exec("COMMIT", 0))
		f.run(peer, tupleXminCounts("tuple_xid", 7, 5), tupleXminIDs(frame, before))
	})
}

func TestReferenceTransactionTupleXminHeldWrites(t *testing.T) {
	identityScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, writer, peer *sql.Conn) {
		f := tupleXminChecks{t, p, b}
		const frame = "SELECT id,v,xmin::text AS creator FROM tuple_held ORDER BY id"
		const insert = "INSERT INTO tuple_held VALUES ($1,$2) RETURNING id,v,xmin::text AS creator"
		const update = "UPDATE tuple_held SET v=$2 WHERE id=$1 RETURNING id,v,xmin::text AS creator"
		f.run(writer,
			fixture.Exec("CREATE TABLE tuple_held (id INT PRIMARY KEY,v INT)", 0),
			fixture.Exec("INSERT INTO tuple_held VALUES (1,0)", 1),
		)
		old := f.oneCreator(peer, tupleXminValues(frame, nil), 1, 0)
		seed := [][]any{tupleXminVersion(1, 0, old)}

		f.run(writer, fixture.Exec("BEGIN READ ONLY", 0), fixture.Exec("SAVEPOINT ro", 0))
		identityUnassigned(t, p, writer)
		f.run(writer, tupleXminValues(frame, seed))
		identityUnassigned(t, p, writer)
		f.run(writer, fixture.Exec("RELEASE ro", 0))
		identityUnassigned(t, p, writer)
		f.run(writer, fixture.Exec("ROLLBACK", 0))

		heldInsert := f.prepare(writer, insert)
		heldUpdate := f.prepare(writer, update)
		f.run(writer, fixture.Exec("BEGIN", 0))
		fullTop := identityID(t, p, writer)
		top := identityLow(t, fullTop)
		f.run(writer, fixture.Exec("SAVEPOINT parent", 0), fixture.Exec("SAVEPOINT child", 0))

		child := f.oneCreator(writer, tupleXminValues(insert, nil, 2, 10), 2, 10)
		if child == top || child == old {
			t.Errorf("writing child creator %s must differ from top %s and seed %s", child, top, old)
		}
		f.run(heldInsert, tupleXminValues(insert, [][]any{tupleXminVersion(4, 12, child)}, 4, 12))
		f.run(heldUpdate, tupleXminValues(update, [][]any{tupleXminVersion(1, 11, child)}, 1, 11))
		if got := identityID(t, p, writer); got != fullTop {
			t.Fatalf("pg_current_xact_id() in writing child = %s, want full top %s", got, fullTop)
		}
		f.run(writer,
			fixture.Exec("RELEASE child", 0),
			tupleXminValues(frame, [][]any{
				tupleXminVersion(1, 11, child), tupleXminVersion(2, 10, child), tupleXminVersion(4, 12, child),
			}),
		)
		f.run(peer, tupleXminValues(frame, seed))
		f.run(writer, fixture.Exec("ROLLBACK TO parent", 0), tupleXminValues(frame, seed))

		fresh := f.oneCreator(heldInsert, tupleXminValues(insert, nil, 3, 20), 3, 20)
		if fresh == top || fresh == child || fresh == old {
			t.Errorf("reused parent creator %s must differ from top %s, aborted child %s and seed %s", fresh, top, child, old)
		}
		f.run(writer, tupleXminValues(update, [][]any{tupleXminVersion(1, 21, fresh)}, 1, 21))
		f.run(heldUpdate, tupleXminValues(update, [][]any{tupleXminVersion(1, 22, fresh)}, 1, 22))
		if got := identityID(t, p, writer); got != fullTop {
			t.Fatalf("pg_current_xact_id() in reused parent = %s, want full top %s", got, fullTop)
		}
		final := [][]any{tupleXminVersion(1, 22, fresh), tupleXminVersion(3, 20, fresh)}
		f.run(writer, fixture.Exec("RELEASE parent", 0), tupleXminValues(frame, final))
		f.run(peer, tupleXminValues(frame, seed))
		f.run(writer, fixture.Exec("COMMIT", 0))
		f.run(peer, tupleXminValues(frame, final))
	})
}

func TestReferenceTransactionTupleXminSequentialChildren(t *testing.T) {
	identityScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, writer, peer *sql.Conn) {
		f := tupleXminChecks{t, p, b}
		f.run(writer,
			fixture.Exec("CREATE TABLE tuple_legacy (id INT PRIMARY KEY)", 0),
			fixture.Exec("CREATE TABLE tuple_default (id INT PRIMARY KEY)", 0),
		)
		f.sequentialBlock(writer, peer, "tuple_legacy", true)
		f.sequentialBlock(writer, peer, "tuple_default", false)
	})
}

func (f tupleXminChecks) sequentialBlock(writer, peer *sql.Conn, table string, legacy bool) {
	f.t.Helper()
	const jobs = 81
	insert := "INSERT INTO " + table + " VALUES ($1) RETURNING id,xmin::text AS creator"
	frame := "SELECT id,xmin::text AS creator FROM " + table + " ORDER BY id"
	f.run(writer, fixture.Exec("BEGIN", 0))
	top := identityLow(f.t, identityID(f.t, f.p, writer))
	returned := make([][]any, 0, jobs)
	seen := make(map[string]int64)
	for id := int64(1); id <= jobs; id++ {
		// Legacy River wraps each of the 80 writes in two WithTx calls. Each
		// pair releases before the next iteration reuses the same names.
		child := legacy && id > 1
		if child {
			f.run(writer, fixture.Exec("SAVEPOINT outer_write", 0), fixture.Exec("SAVEPOINT inner_write", 0))
		}
		creator := f.oneCreator(writer, tupleXminIDs(insert, nil, id), id)
		if child {
			if earlier, duplicate := seen[creator]; duplicate {
				f.t.Fatalf("%s IDs %d and %d share creator %s, want distinct writing children and top", table, earlier, id, creator)
			}
			f.run(writer, fixture.Exec("RELEASE inner_write", 0), fixture.Exec("RELEASE outer_write", 0))
		} else if creator != top {
			f.t.Fatalf("%s ID %d creator = %s, want top %s", table, id, creator, top)
		}
		seen[creator] = id
		returned = append(returned, []any{id, creator})
	}
	var distinct int64 = 1
	if legacy {
		distinct = jobs
	}
	counts := tupleXminCounts(table, jobs, distinct)
	mapping := tupleXminIDs(frame, returned)
	f.run(writer, counts, mapping)
	f.run(peer, tupleXminCounts(table, 0, 0))
	f.run(writer, fixture.Exec("COMMIT", 0))
	f.run(peer, counts, mapping)
}

func TestReferenceTransactionTupleXminProducerRoutes(t *testing.T) {
	identityScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, writer, peer *sql.Conn) {
		f := tupleXminChecks{t, p, b}
		const source = "SELECT id,v,xmin::text AS creator FROM tuple_source ORDER BY id"
		const copied = "SELECT id,v,xmin::text AS creator FROM tuple_copy ORDER BY id"
		const upsert = `INSERT INTO tuple_source VALUES ($1,$2) ON CONFLICT (id) DO UPDATE
			SET v=EXCLUDED.v RETURNING id,v,xmin::text AS creator`
		f.run(writer,
			fixture.Exec("CREATE TABLE tuple_source (id INT PRIMARY KEY,v INT)", 0),
			fixture.Exec("INSERT INTO tuple_source VALUES (1,0)", 1),
		)
		old := f.oneCreator(peer, tupleXminValues(source, nil), 1, 0)
		seed := [][]any{tupleXminVersion(1, 0, old)}
		f.run(writer, fixture.Exec("BEGIN", 0))
		top := identityLow(t, identityID(t, p, writer))
		f.run(writer, fixture.Exec("SAVEPOINT producer", 0), fixture.Exec("INSERT INTO tuple_source VALUES (2,20)", 1))
		child := f.oneCreator(writer, tupleXminValues("SELECT id,v,xmin::text AS creator FROM tuple_source WHERE id=2", nil), 2, 20)
		if child == top || child == old {
			t.Errorf("plain INSERT creator %s must differ from top %s and seed %s", child, top, old)
		}
		f.run(writer,
			tupleXminValues(upsert, [][]any{tupleXminVersion(3, 30, child)}, 3, 30),
			tupleXminValues(upsert, [][]any{tupleXminVersion(3, 31, child)}, 3, 31),
		)
		f.run(peer, tupleXminValues(source, seed))

		sourceRows := [][]any{seed[0], tupleXminVersion(2, 20, child), tupleXminVersion(3, 31, child)}
		copyRows := [][]any{tupleXminVersion(1, 0, child), tupleXminVersion(3, 31, child)}
		f.run(writer,
			fixture.Exec("CREATE TABLE tuple_copy AS SELECT id,v FROM tuple_source WHERE id IN (1,3)", 2),
			tupleXminValues(copied, copyRows),
			fixture.Exec("RELEASE producer", 0),
			tupleXminValues(source, sourceRows),
			tupleXminValues(copied, copyRows),
		)
		f.run(peer, tupleXminValues(source, seed))
		f.run(writer, fixture.Exec("COMMIT", 0))
		f.run(peer, tupleXminValues(source, sourceRows), tupleXminValues(copied, copyRows))
	})
}

func TestReferenceTransactionTupleXminTerminalCallbacks(t *testing.T) {
	identityScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, writer, peer *sql.Conn) {
		for _, terminal := range []string{"commit", "prepare"} {
			t.Run(terminal, func(t *testing.T) {
				f := tupleXminChecks{t, p, b}
				prefix := "tuple_terminal_" + terminal
				source, audit, body := prefix+"_source", prefix+"_audit", prefix+"_body"
				sourceRows := "SELECT id,xmin::text AS creator FROM " + source + " ORDER BY id"
				auditRows := "SELECT id,xmin::text AS creator FROM " + audit + " ORDER BY id"
				f.run(writer,
					fixture.Exec("CREATE TABLE "+source+" (id INT PRIMARY KEY)", 0),
					fixture.Exec("CREATE TABLE "+audit+" (id INT PRIMARY KEY)", 0),
					fixture.Exec(fmt.Sprintf(`CREATE FUNCTION %[1]s() RETURNS trigger LANGUAGE plpgsql AS $$
						BEGIN
							INSERT INTO %[2]s VALUES (10);
							BEGIN
								INSERT INTO %[2]s VALUES (20);
							EXCEPTION WHEN division_by_zero THEN NULL;
							END;
							BEGIN
								INSERT INTO %[2]s VALUES (30);
								PERFORM 1/0;
							EXCEPTION WHEN division_by_zero THEN
								INSERT INTO %[2]s VALUES (40);
							END;
							INSERT INTO %[2]s VALUES (50);
							RETURN NULL;
						END;
					$$`, body, audit), 0),
					fixture.Exec("CREATE CONSTRAINT TRIGGER tuple_terminal_trigger AFTER INSERT ON "+source+
						" DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.id = 1) EXECUTE FUNCTION "+body+"()", 0),
					fixture.Exec("BEGIN", 0),
				)
				writerOpen := true
				defer func() {
					if writerOpen {
						ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
						defer cancel()
						writer.ExecContext(ctx, "ROLLBACK")
					}
				}()

				top := identityLow(t, identityID(t, p, writer))
				f.run(writer,
					fixture.Exec("INSERT INTO "+source+" VALUES (1)", 1),
					fixture.Exec("SAVEPOINT terminal_write", 0),
					fixture.Exec("INSERT INTO "+source+" VALUES (2)", 1),
					fixture.Exec("SAVEPOINT terminal_read", 0),
				)
				oldChild := f.oneCreator(writer, tupleXminIDs(
					"SELECT id,xmin::text AS creator FROM "+source+" WHERE id=2", nil), 2)
				if oldChild == top {
					t.Errorf("writing savepoint creator %s must differ from top", oldChild)
				}
				sourceFrame := tupleXminIDs(sourceRows, [][]any{{int64(1), top}, {int64(2), oldChild}})
				f.run(writer, sourceFrame, tupleXminIDs(auditRows, nil))
				f.run(peer, tupleXminIDs(sourceRows, nil), tupleXminIDs(auditRows, nil))

				if terminal == "prepare" {
					gid := prefix
					fixture.PreparedReferencePrepare(t, p, b, writer, gid)
					writerOpen = false
					entry := fixture.PreparedReferenceOne(t, p, peer, gid)
					if strconv.FormatUint(entry.Xid, 10) != top {
						t.Errorf("prepared xid = %d, want top %s", entry.Xid, top)
					}
					f.run(peer, tupleXminIDs(sourceRows, nil), tupleXminIDs(auditRows, nil))
					f.run(peer, fixture.Exec("COMMIT PREPARED "+fixture.PreparedReferenceLiteral(gid), 0))
					fixture.PreparedReferenceAbsent(t, p, peer, gid)
				} else {
					f.run(writer, fixture.Exec("COMMIT", 0))
					writerOpen = false
				}

				child := f.oneCreator(peer, tupleXminIDs(
					"SELECT id,xmin::text AS creator FROM "+audit+" WHERE id=20", nil), 20)
				if child == top || child == oldChild {
					t.Errorf("callback guard creator %s must differ from top %s and preterminal child %s", child, top, oldChild)
				}
				f.run(peer, sourceFrame, tupleXminIDs(auditRows, [][]any{
					{int64(10), top}, {int64(20), child}, {int64(40), top}, {int64(50), top},
				}))
			})
		}
	})
}

type tupleXminChecks struct {
	t *testing.T
	p *fixture.Pair
	b fixture.Backend
}

func (f tupleXminChecks) run(x fixture.Executor, steps ...fixture.Step) {
	f.t.Helper()
	for _, s := range steps {
		fixture.RunStep(f.t, f.p.Ctx, x, f.b.Recorder, s)
	}
}

func (f tupleXminChecks) prepare(writer *sql.Conn, query string) fixture.HeldStatement {
	f.t.Helper()
	stmt, err := writer.PrepareContext(f.p.Ctx, query)
	if err != nil {
		f.t.Fatalf("prepare %q: %v", query, err)
	}
	f.t.Cleanup(func() {
		if err := stmt.Close(); err != nil {
			f.t.Errorf("close %q: %v", query, err)
		}
	})
	return fixture.HeldStatement{Executor: writer, Statement: stmt, SQL: query}
}

func (f tupleXminChecks) capture(x fixture.Executor, s fixture.Step) [][]any {
	f.t.Helper()
	ctx := context.WithValue(f.p.Ctx, fixture.RecorderKey{}, f.b.Recorder)
	rows, err := x.QueryContext(ctx, s.Query, s.Args...)
	if err != nil {
		f.t.Fatalf("query %q with %v: %v", s.Query, s.Args, err)
	}
	return fixture.AnyValueConsume(f.t, rows, f.b.Recorder, s.Query, s.Columns, s.Types)
}

func (f tupleXminChecks) oneCreator(x fixture.Executor, s fixture.Step, payload ...int64) string {
	f.t.Helper()
	rows := f.capture(x, s)
	if len(rows) != 1 || len(rows[0]) != len(payload)+1 {
		f.t.Fatalf("%q rows = %v, want exactly one row with %v and its creator", s.Query, rows, payload)
	}
	for i, want := range payload {
		if rows[0][i] != want {
			f.t.Fatalf("%q row = %v, want payload %v and its creator", s.Query, rows[0], payload)
		}
	}
	return tupleXminNormal(f.t, rows[0][len(payload)])
}

func tupleXminNormal(t *testing.T, value any) string {
	t.Helper()
	creator, _ := value.(string)
	n, err := strconv.ParseUint(creator, 10, 32)
	if err != nil || n < 3 || strconv.FormatUint(n, 10) != creator {
		t.Fatalf("creator = %#v, want decimal normal 32-bit XID", value)
	}
	return creator
}

func tupleXminIDs(query string, rows [][]any, args ...any) fixture.Step {
	return fixture.Select(query, []string{"id", "creator"}, []string{"INT4", "TEXT"}, rows, args...)
}

func tupleXminValues(query string, rows [][]any, args ...any) fixture.Step {
	return fixture.Select(query, []string{"id", "v", "creator"}, []string{"INT4", "INT4", "TEXT"}, rows, args...)
}

func tupleXminVersion(id, v int64, creator string) []any {
	return []any{id, v, creator}
}

func tupleXminCounts(table string, rows, creators int64) fixture.Step {
	return fixture.Select("SELECT count(*) AS surviving_rows,count(DISTINCT xmin::text) AS distinct_xmins FROM "+table,
		[]string{"surviving_rows", "distinct_xmins"}, []string{"INT8", "INT8"}, [][]any{{rows, creators}})
}
