package reference_test

import (
	"database/sql"
	"fmt"
	"math"
	"testing"

	"stuntgres/reference/fixture"
)

const (
	notifyDefault = "SELECT * FROM dbc_ext.dblink_get_notify()"
	notifyNamed   = "SELECT * FROM dbc_ext.dblink_get_notify($1::text)"
	notifyHint    = "No function matches the given name and argument types. You might need to add explicit type casts."
)

var (
	notifyColumns = []string{"notify_name", "be_pid", "extra"}
	notifyTypes   = []string{"TEXT", "INT4", "TEXT"}
)

func TestReferenceDblinkNotifySignatures(t *testing.T) {
	connectionCase(t, false, func(s *connectionScenario) {
		before := s.provider.OpenCalls()
		const signatures = `SELECT p.proargtypes::text AS args,p.proallargtypes::text AS allargs,p.proargmodes::text AS modes,p.proargnames::text AS names,
	p.proretset AS retset,p.prokind::text AS kind,p.prorettype::bigint AS result,p.proisstrict AS strict,p.provolatile::text AS volatility,p.proparallel::text AS parallel,
	p.prosecdef AS definer,l.lanname::text AS language,p.prosrc AS symbol,p.probin AS library,p.procost=1 AS cost,p.prorows=1000 AS rows
FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid=p.pronamespace JOIN pg_catalog.pg_language l ON l.oid=p.prolang
WHERE n.nspname='dbc_ext' AND p.proname='dblink_get_notify' ORDER BY p.pronargs`
		s.run(fixture.Select(signatures,
			[]string{"args", "allargs", "modes", "names", "retset", "kind", "result", "strict", "volatility", "parallel", "definer", "language", "symbol", "library", "cost", "rows"},
			[]string{"TEXT", "TEXT", "TEXT", "TEXT", "BOOL", "TEXT", "INT8", "BOOL", "TEXT", "TEXT", "BOOL", "TEXT", "TEXT", "TEXT", "BOOL", "BOOL"}, [][]any{
				{"", "{25,23,25}", "{o,o,o}", "{notify_name,be_pid,extra}", true, "f", int64(2249), true, "v", "r", false, "c", "dblink_get_notify", "$libdir/dblink", true, true},
				{"25", "{25,25,23,25}", "{i,o,o,o}", "{conname,notify_name,be_pid,extra}", true, "f", int64(2249), true, "v", "r", false, "c", "dblink_get_notify", "$libdir/dblink", true, true},
			}))
		const dependencies = `SELECT p.proargtypes::text AS args FROM pg_catalog.pg_depend d
JOIN pg_catalog.pg_proc p ON p.oid=d.objid JOIN pg_catalog.pg_namespace n ON n.oid=p.pronamespace JOIN pg_catalog.pg_extension e ON e.oid=d.refobjid
WHERE d.classid=1255 AND d.refclassid=3079 AND d.deptype='e' AND d.objsubid=0 AND d.refobjsubid=0
AND n.nspname='dbc_ext' AND e.extname='dblink' AND p.proname='dblink_get_notify' ORDER BY p.pronargs`
		s.run(fixture.Select(dependencies, []string{"args"}, []string{"TEXT"}, [][]any{{""}, {"25"}}))
		const types = `SELECT t.typname::text AS name FROM pg_catalog.pg_type t JOIN pg_catalog.pg_namespace n ON n.oid=t.typnamespace WHERE n.nspname='dbc_ext' ORDER BY name`
		s.run(fixture.Select(types, []string{"name"}, []string{"TEXT"}, [][]any{{"_dblink_pkey_results"}, {"dblink_pkey_results"}}))

		s.run(notifyStep(s, notifyDefault, nil))
		s.run(notifyStep(s, "SELECT * FROM dbc_ext.dblink_get_notify(NULL::text)", nil))
		s.run(notifyStep(s, notifyNamed, nil, nil))
		// Observe cardinality without asking the driver to decode an anonymous record.
		s.run(fixture.Select("SELECT count(*) AS n FROM (SELECT dbc_ext.dblink_get_notify(NULL::text)) AS x", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
		aliases := []string{"ch", "pid", "body"}
		s.run(notifyStepColumns(s, notifyDefault+" AS n(ch,pid,body)", aliases, nil))
		for _, name := range []string{"missing", "", "dbname=missing"} {
			s.notifyError(notifyMissing(notifyNamed, name, name))
		}
		s.notifyError(notifyMissing("SELECT * FROM dbc_ext.dblink_get_notify(conname => 'missing')", "missing"))
		for _, tc := range []struct{ suffix, args string }{
			{"(1)", "integer"},
			{"('a','b')", "unknown, unknown"},
			{"(connname => 'missing')", "connname => unknown"},
		} {
			s.run(notifyAnalysisError("SELECT * FROM dbc_ext.dblink_get_notify"+tc.suffix, fixture.Diagnostic{
				Code: "42883", Message: "function dbc_ext.dblink_get_notify(" + tc.args + ") does not exist", Hint: notifyHint, Position: "15",
			}))
		}
		s.run(notifyAnalysisError(notifyDefault+" AS n(x text)", fixture.Diagnostic{
			Code: "42601", Message: "a column definition list is redundant for a function with OUT parameters", Position: "48",
		}))

		s.exec("CREATE SCHEMA dbc_moved")
		s.exec("CREATE FUNCTION dbc_moved.dblink_get_notify(text) RETURNS text LANGUAGE SQL AS 'SELECT ''ordinary''::text'")
		s.exec("SET search_path=dbc_moved,dbc_ext,public")
		s.run(fixture.Select("SELECT dblink_get_notify('missing') AS value", []string{"value"}, []string{"TEXT"}, [][]any{{"ordinary"}}))
		s.exec("RESET search_path")
		checkStar := func(name, decoration string) {
			s.t.Run(name+"(*)"+decoration, func(t *testing.T) {
				step := notifyAnalysisError("SELECT "+name+"(*)"+decoration, fixture.Diagnostic{
					Code: "42809", Message: name + "(*) specified, but " + name + " is not an aggregate function", Position: "8",
				})
				step.Prepared = s.prepared
				fixture.RunStep(t, s.p.Ctx, s.c, s.b.Recorder, step)
			})
		}
		checkStar("dbc_ext.dblink_get_notify", "")
		s.exec("ALTER FUNCTION dbc_ext.dblink_get_notify() RENAME TO read_notify")
		checkStar("dbc_ext.read_notify", "")
		checkStar("dbc_ext.read_notify", " FILTER (WHERE true)")
		notifyReader(s)
		s.exec("CREATE TEMP TABLE dbc_null_input(v text)")
		defer s.exec("DROP TABLE dbc_null_input")
		fixture.RunStep(s.t, s.p.Ctx, s.c, s.b.Recorder, fixture.Exec("INSERT INTO dbc_null_input VALUES(NULL)", 1))
		s.exec("GRANT SELECT ON dbc_null_input TO dbc_reader")
		s.exec("SET SESSION AUTHORIZATION dbc_reader")
		defer s.exec("RESET SESSION AUTHORIZATION")
		s.notifyError(notifyDenied(notifyNamed, "dblink_get_notify", "missing"))
		s.notifyError(notifyDenied("SELECT (dbc_ext.dblink_get_notify(v)).* FROM dbc_null_input", "dblink_get_notify"))
		if s.provider.OpenCalls() != before || len(s.provider.Snapshot()) != 0 {
			s.t.Fatal("catalog, Prepare, absent handles, strict NULL or ordinary routine opened a provider")
		}
	})
}

func notifyStep(s *connectionScenario, q string, rows [][]any, args ...any) fixture.Step {
	return notifyStepColumns(s, q, notifyColumns, rows, args...)
}

func notifyStepColumns(s *connectionScenario, q string, columns []string, rows [][]any, args ...any) fixture.Step {
	step := fixture.Select(q, columns, notifyTypes, rows, args...)
	step.Bag = true
	step.CheckMetadata = func(t *testing.T, r *sql.Rows) { notifyMetadata(t, s.b.PG, r, columns) }
	return step
}

func notifyMetadata(t *testing.T, pg bool, rows *sql.Rows, names []string) {
	t.Helper()
	cols, err := rows.ColumnTypes()
	if err != nil || len(cols) != len(names) {
		t.Fatal("notification descriptor before Next", cols, err)
	}
	for i, c := range cols {
		if c.Name() != names[i] || c.DatabaseTypeName() != notifyTypes[i] {
			t.Fatalf("column %d: got %s %s, want %s %s", i, c.Name(), c.DatabaseTypeName(), names[i], notifyTypes[i])
		}
		length, known := c.Length()
		if i == 1 && (length != 0 || known) || i != 1 && (length != math.MaxInt64 || !known) {
			t.Fatalf("%s length=(%d,%t), want unconstrained %s", c.Name(), length, known, notifyTypes[i])
		}
		if precision, scale, known := c.DecimalSize(); precision != 0 || scale != 0 || known {
			t.Fatalf("%s decimal size=(%d,%d,%t), want unknown", c.Name(), precision, scale, known)
		}
	}
	fixture.ScalarAssertMetadata(t, pg, cols, 0, 1, 2)
}

func notifyMissing(q, name string, args ...any) fixture.Step {
	return connectionError(q, "08003", fmt.Sprintf("connection \"%s\" not available", name), args...)
}

func notifyDenied(q, name string, args ...any) fixture.Step {
	return connectionError(q, "42501", "permission denied for function "+name, args...)
}

func notifyAnalysisError(q string, diagnostic fixture.Diagnostic) fixture.Step {
	step := fixture.ImplicitError(q, diagnostic)
	step.SelectRows = true
	return step
}

func notifyReader(s *connectionScenario) {
	s.t.Helper()
	s.exec("CREATE ROLE dbc_reader")
	s.exec("GRANT USAGE ON SCHEMA dbc_ext TO dbc_reader")
	s.exec("REVOKE EXECUTE ON FUNCTION dbc_ext.dblink_get_notify(text) FROM PUBLIC")
}
