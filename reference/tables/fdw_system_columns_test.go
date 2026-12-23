package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

// fdwScannedCTID reads the ctid of a scanned foreign row. PostgreSQL returns the
// remote ctid, which gives the rows. stuntgres has no remote ctid for a scan and
// rejects the read instead of handing out a value that names another remote row.
func fdwScannedCTID(b fixture.Backend, s fixture.Step) fixture.Step {
	if b.PG {
		return s
	}
	return fixture.ErrorDiagnostic(s.Query, fdwDiagnostic("0A000", `system column "ctid" of a scanned foreign table row is not supported`))
}

// PostgreSQL shows no inserting or deleting transaction for a foreign row.
func TestReferenceFDWSystemColumns(t *testing.T) {
	fdwScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, reader *fdwSQLReader, run func(fixture.Step)) {
		fdwLive(t, p, b, reader, run)
		both := func(s fixture.Step) {
			t.Helper()
			run(s)
			run(fixture.Prepared(s))
		}
		query := func(q string, columns, types []string, rows ...[]any) {
			t.Helper()
			both(fixture.Select(q, columns, types, rows))
		}
		ctid := func(q string, columns, types []string, rows ...[]any) {
			t.Helper()
			both(fdwScannedCTID(b, fixture.Select(q, columns, types, rows)))
		}
		row := []any{"0", "0", "fdw_data"}
		query("SELECT xmin::text AS n, xmax::text AS x, tableoid::regclass::text AS t FROM fdw_data ORDER BY id",
			[]string{"n", "x", "t"}, []string{"TEXT", "TEXT", "TEXT"}, row, row, row)
		ctid("SELECT count(DISTINCT ctid) AS v FROM fdw_data", []string{"v"}, []string{"INT8"}, []any{int64(3)})
		ctid("SELECT count(*) AS v, count(*) FILTER (WHERE a.id=b.id) AS w FROM fdw_data a JOIN fdw_data b ON a.ctid=b.ctid",
			[]string{"v", "w"}, []string{"INT8", "INT8"}, []any{int64(3), int64(3)})
		query("SELECT f.ctid IS NULL AS v FROM generate_series(4,4) l(id) LEFT JOIN fdw_data f ON f.id=l.id",
			[]string{"v"}, []string{"BOOL"}, []any{true})

		// Every outer row scans the table again.
		rescans := func(relation string) {
			t.Helper()
			ctid("SELECT count(DISTINCT (SELECT f.ctid FROM "+relation+" f WHERE f.id=1 AND l.id>0)) AS v FROM generate_series(1,3) l(id)",
				[]string{"v"}, []string{"INT8"}, []any{int64(1)})
			ctid("SELECT l.id AS l, (SELECT f.id FROM "+relation+" f WHERE f.ctid=(SELECT g.ctid FROM "+relation+" g WHERE g.id=l.id)) AS v FROM generate_series(1,3) l(id) ORDER BY 1",
				[]string{"l", "v"}, []string{"INT4", "INT4"}, []any{int64(1), int64(1)}, []any{int64(2), int64(2)}, []any{int64(3), int64(3)})
			ctid("SELECT count(*) AS v, count(DISTINCT s.t) AS w FROM generate_series(1,3) l(id), LATERAL (SELECT f.ctid AS t FROM "+relation+" f WHERE f.id>=l.id) s",
				[]string{"v", "w"}, []string{"INT8", "INT8"}, []any{int64(6), int64(3)})
			ctid("SELECT count(*) AS v FROM "+relation+" a WHERE EXISTS (SELECT 1 FROM "+relation+" b WHERE b.ctid=a.ctid AND b.id=a.id)",
				[]string{"v"}, []string{"INT8"}, []any{int64(3)})
		}
		rescans("fdw_data")

		run(fixture.Exec("CREATE TABLE fdw_local(id integer)", 0))
		run(fixture.Exec("INSERT INTO fdw_local VALUES(1)", 1))
		query("SELECT f.xmin::text AS n, l.ctid IS NOT NULL AS w FROM fdw_data f JOIN fdw_local l ON l.id=f.id FOR UPDATE OF l",
			[]string{"n", "w"}, []string{"TEXT", "BOOL"}, []any{"0", true})
		ctid("SELECT f.ctid IS NOT NULL AS v FROM fdw_data f JOIN fdw_local l ON l.id=f.id FOR UPDATE OF l",
			[]string{"v"}, []string{"BOOL"}, []any{true})
		query("UPDATE fdw_local l SET id=l.id FROM fdw_data f WHERE l.id=f.id RETURNING f.xmax::text AS x, l.ctid IS NOT NULL AS w",
			[]string{"x", "w"}, []string{"TEXT", "BOOL"}, []any{"0", true})
		ctid("UPDATE fdw_local l SET id=l.id FROM fdw_data f WHERE l.id=f.id RETURNING f.ctid IS NOT NULL AS v",
			[]string{"v"}, []string{"BOOL"}, []any{true})

		run(fixture.Exec("CREATE TABLE fdw_parent(id integer,label text,flag boolean)", 0))
		run(fixture.Exec("ALTER FOREIGN TABLE fdw_data INHERIT fdw_parent", 0))
		rescans("fdw_parent")
		run(fixture.Exec("INSERT INTO fdw_parent VALUES(10,'local',true)", 1))
		query("SELECT tableoid::regclass::text AS t, count(*) AS c, bool_and(xmin::text='0' AND xmax::text='0') AS n FROM fdw_parent GROUP BY 1 ORDER BY 1",
			[]string{"t", "c", "n"}, []string{"TEXT", "INT8", "BOOL"}, []any{"fdw_data", int64(3), true}, []any{"fdw_parent", int64(1), false})
		ctid("SELECT tableoid::regclass::text AS t, count(DISTINCT ctid) AS c FROM fdw_parent GROUP BY 1 ORDER BY 1",
			[]string{"t", "c"}, []string{"TEXT", "INT8"}, []any{"fdw_data", int64(3)}, []any{"fdw_parent", int64(1)})
	})
}

// The target row of UPDATE and DELETE has its remote ctid. The remote table has
// a gap, so a row's ctid differs from its position in a scan.
func TestReferencePostgresFDWWriteByCTID(t *testing.T) {
	p, _ := postgresFDWPhysicalScenario(t)
	postgresFDWEach(t, p, func(t *testing.T, b fixture.Backend, c *sql.Conn, prepared bool, run func(fixture.Step)) {
		const remote = postgresFDWBatchSchema + ".pfw_by_ctid"
		source := postgresFDWBatchSource(t, p)
		defer postgresFDWRemoteCleanup(t, p, c, "DROP TABLE IF EXISTS "+remote)
		source(fixture.Exec("CREATE TABLE "+remote+"(id integer, v text)", 0))
		source(fixture.Exec("INSERT INTO "+remote+" SELECT i, 'a' FROM generate_series(1,8) i", 8))
		source(fixture.Exec("DELETE FROM "+remote+" WHERE id<3", 2))
		postgresFDWPhysicalInstall(t, b, run)
		run(fixture.Exec(`CREATE FOREIGN TABLE pfw_by_ctid(id integer, v text) SERVER pf_server OPTIONS(schema_name 'pf source "quoted', table_name 'pfw_by_ctid')`, 0))
		ids := func(q string, rows ...[]any) fixture.Step {
			return fixture.Select(q, []string{"id"}, []string{"INT4"}, rows)
		}

		run(ids("UPDATE pfw_by_ctid SET v='b' WHERE ctid='(0,5)' RETURNING id", []any{int64(5)}))
		run(ids("DELETE FROM pfw_by_ctid WHERE ctid='(0,4)' RETURNING id", []any{int64(4)}))
		run(ids("SELECT id FROM pfw_by_ctid ORDER BY id", []any{int64(3)}, []any{int64(5)}, []any{int64(6)}, []any{int64(7)}, []any{int64(8)}))

		// A ctid from a scan of the same table selects that row or nothing.
		for _, s := range []fixture.Step{
			ids("DELETE FROM pfw_by_ctid WHERE ctid=(SELECT ctid FROM pfw_by_ctid WHERE id=6) RETURNING id", []any{int64(6)}),
			ids("UPDATE pfw_by_ctid SET v='c' WHERE ctid=(SELECT ctid FROM pfw_by_ctid WHERE id=6) RETURNING id", []any{int64(6)}),
			ids("DELETE FROM pfw_by_ctid f USING pfw_by_ctid b WHERE f.ctid=b.ctid AND b.id=6 RETURNING f.id", []any{int64(6)}),
			ids("UPDATE pfw_by_ctid f SET v='c' FROM pfw_by_ctid b WHERE f.ctid=b.ctid AND b.id=6 RETURNING f.id", []any{int64(6)}),
		} {
			run(fixture.Exec("BEGIN", 0))
			run(fdwScannedCTID(b, s))
			run(fixture.Exec("ROLLBACK", 0))
		}
		run(fixture.Select("SELECT id, v FROM pfw_by_ctid ORDER BY id", []string{"id", "v"}, []string{"INT4", "TEXT"},
			[][]any{{int64(3), "a"}, {int64(5), "b"}, {int64(6), "a"}, {int64(7), "a"}, {int64(8), "a"}}))
	})
}
