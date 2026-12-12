package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceDblinkCursorDiagnostics(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		e := newDblinkQueryEndpoint(s)
		seedCursorRows(e)
		e.run(fixture.Exec(`CREATE TABLE public.dc_secret(id integer)`, 0))
		e.run(fixture.Exec(`INSERT INTO public.dc_secret VALUES (42)`, 1))
		e.run(fixture.Exec(`CREATE FUNCTION public.dc_raise() RETURNS text LANGUAGE plpgsql AS $$BEGIN RAISE EXCEPTION USING
			ERRCODE='22023', MESSAGE='dc remote failure', DETAIL='dc remote detail', HINT='dc remote hint',
			SCHEMA='dc_schema', TABLE='dc_table', COLUMN='dc_column', DATATYPE='dc_type', CONSTRAINT='dc_constraint'; END;$$`, 0))

		const named = "dc_diag"
		namedPID := e.open(named)
		defaultPID := e.open("")

		const openNamed = "SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value"
		const openNamedFlag = "SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text,$4::boolean) AS value"
		const openDefFlag = "SELECT dbc_ext.dblink_open($1::text,$2::text,$3::boolean) AS value"
		const fetchNamedFlag = "SELECT * FROM dbc_ext.dblink_fetch($1::text,$2::text,$3::integer,$4::boolean) AS r(v text)"
		const fetchDefFlag = "SELECT * FROM dbc_ext.dblink_fetch($1::text,$2::integer,$3::boolean) AS r(v text)"
		const closeNamedFlag = "SELECT dbc_ext.dblink_close($1::text,$2::text,$3::boolean) AS value"
		const closeDefFlag = "SELECT dbc_ext.dblink_close($1::text,$2::boolean) AS value"

		// Restricted endpoint permission denial is not bypassed by local superuser; succeeds after GRANT.
		denied := fixture.Diagnostic{
			Code: "42501", Message: "permission denied for table dc_secret",
			Context: `while opening cursor "sec_c" on dblink connection named "dc_diag"`,
		}
		dblinkQueryError(s, openNamed, denied, named, "sec_c", "SELECT id FROM public.dc_secret")
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "ROLLBACK", named, "ROLLBACK"))
		dblinkQueryNotice(s, connectionText(openNamedFlag, "ERROR", named, "sec_c", "SELECT id FROM public.dc_secret", false), denied)
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "ROLLBACK", named, "ROLLBACK"))
		e.run(fixture.Exec("GRANT SELECT ON public.dc_secret TO "+dblinkQueryReader, 0))
		s.run(connectionText(openNamed, "OK", named, "sec_c", "SELECT id FROM public.dc_secret"))
		s.run(fixture.Select(
			"SELECT * FROM dbc_ext.dblink_fetch($1::text,$2::text,$3::integer) AS r(id integer)",
			[]string{"id"}, []string{"INT4"}, [][]any{{int64(42)}}, named, "sec_c", int64(1)))
		s.run(connectionText("SELECT dbc_ext.dblink_close($1::text,$2::text) AS value", "OK", named, "sec_c"))

		// OPEN: duplicate cursor (42P03) and remote syntax error (42601 with remote Position dropped).
		s.run(connectionText(openNamed, "OK", named, "dup_c", "SELECT 1"))
		dupDiag := fixture.Diagnostic{
			Code: "42P03", Message: `cursor "dup_c" already exists`,
			Context: `while opening cursor "dup_c" on dblink connection named "dc_diag"`,
		}
		dblinkQueryError(s, openNamedFlag, dupDiag, named, "dup_c", "SELECT 1", true)
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "ROLLBACK", named, "ROLLBACK"))

		synDiag := fixture.Diagnostic{
			Code: "42601", Message: "syntax error at end of input",
			Context: `while opening cursor "syn_c" on unnamed dblink connection`,
		}
		dblinkQueryError(s, openDefFlag, synDiag, "syn_c", "SELECT FROM", true)
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text) AS value", "ROLLBACK", "ROLLBACK"))
		dblinkQueryNotice(s, connectionText(openDefFlag, "ERROR", "syn_c", "SELECT FROM", false), synDiag)
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text) AS value", "ROLLBACK", "ROLLBACK"))

		// FETCH: PL/pgSQL RAISE preserves remote Detail, Hint and stack Context; drops object fields and Position.
		raiseNamed := fixture.Diagnostic{
			Code: "22023", Message: "dc remote failure", Detail: "dc remote detail", Hint: "dc remote hint",
			Context: "PL/pgSQL function dc_raise() line 1 at RAISE\n" + `while fetching from cursor "raise_c" on dblink connection named "dc_diag"`,
		}
		s.run(connectionText(openNamed, "OK", named, "raise_c", "SELECT public.dc_raise()"))
		dblinkQueryError(s, fetchNamedFlag, raiseNamed, named, "raise_c", int64(1), true)
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "ROLLBACK", named, "ROLLBACK"))

		s.run(connectionText(openNamed, "OK", named, "raise_c", "SELECT public.dc_raise()"))
		emptyText := fixture.Select(fetchNamedFlag, []string{"v"}, []string{"TEXT"}, nil, named, "raise_c", int64(1), false)
		emptyText.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
			cols, err := rows.ColumnTypes()
			if err != nil || len(cols) != 1 || cols[0].DatabaseTypeName() != "TEXT" {
				t.Fatal("empty fetch metadata", cols, err)
			}
			fixture.ScalarAssertMetadata(t, s.b.PG, cols)
		}
		dblinkQueryNotice(s, emptyText, raiseNamed)
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "ROLLBACK", named, "ROLLBACK"))

		// CLOSE: missing cursor on named and unnamed links with true/false.
		missCloseNamed := fixture.Diagnostic{
			Code: "34000", Message: `cursor "no_such" does not exist`,
			Context: `while closing cursor "no_such" on dblink connection named "dc_diag"`,
		}
		dblinkQueryError(s, closeNamedFlag, missCloseNamed, named, "no_such", true)
		dblinkQueryNotice(s, connectionText(closeNamedFlag, "ERROR", named, "no_such", false), missCloseNamed)

		missCloseDef := fixture.Diagnostic{
			Code: "34000", Message: `cursor "no_such" does not exist`,
			Context: `while closing cursor "no_such" on unnamed dblink connection`,
		}
		dblinkQueryError(s, closeDefFlag, missCloseDef, "no_such", true)
		dblinkQueryNotice(s, connectionText(closeDefFlag, "ERROR", "no_such", false), missCloseDef)

		// FETCH: missing cursor on unnamed link with false.
		missFetchDef := fixture.Diagnostic{
			Code: "34000", Message: `cursor "no_such" does not exist`,
			Context: `while fetching from cursor "no_such" on unnamed dblink connection`,
		}
		dblinkQueryNotice(s, fixture.Select(fetchDefFlag, []string{"v"}, []string{"TEXT"}, nil, "no_such", int64(1), false), missFetchDef)

		// Local error with multibyte comment retains exact local character Position.
		mbErr := fixture.ImplicitError("SELECT /* αβ */ * FROM dbc_ext.dblink_fetch('no_such',1)", fixture.Diagnostic{
			Code: "42601", Message: `a column definition list is required for functions returning "record"`, Position: "24",
		})
		mbErr.SelectRows = true
		if s.prepared {
			mbErr.ErrorStage = "prepare"
		}
		s.run(mbErr)

		s.disconnect(new(named), namedPID)
		s.disconnect(nil, defaultPID)
	})
}

func TestReferenceDblinkCursorResultBoundaries(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		e := newDblinkQueryEndpoint(s)
		e.run(fixture.Exec("CREATE TABLE public.dc_bound(k integer PRIMARY KEY, v text)", 0))
		e.run(fixture.Exec(`INSERT INTO public.dc_bound VALUES (1,'10'),(2,'bad'),(3,'30'),(4,'abcd'),(5,NULL)`, 5))
		e.run(fixture.Exec("GRANT SELECT ON public.dc_bound TO "+dblinkQueryReader, 0))

		const named = "dc_bound"
		pid := e.open(named)

		s.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value", "OK",
			named, "b_cur", "SELECT k, v FROM public.dc_bound ORDER BY k"))

		// Row 1 consumed by wrong declared width -> local 42804, no Context, no NOTICE even with false.
		widthErr := fixture.Diagnostic{Code: "42804", Message: "remote query result rowtype does not match the specified FROM clause rowtype"}
		dblinkQueryError(s, "SELECT * FROM dbc_ext.dblink_fetch($1::text,$2::text,$3::integer,$4::boolean) AS r(k integer)",
			widthErr, named, "b_cur", int64(1), false)

		// Row 2 consumed by bad integer text conversion -> local 22P02, no Context/NOTICE even with false.
		dblinkQueryError(s, "SELECT * FROM dbc_ext.dblink_fetch($1::text,$2::text,$3::integer,$4::boolean) AS r(k integer, v integer)",
			fixture.Diagnostic{Code: "22P02", Message: `invalid input syntax for type integer: "bad"`},
			named, "b_cur", int64(1), false)

		// Row 3 is the next row fetched, proving rows 1 and 2 were consumed on the endpoint.
		s.run(fixture.Select(
			"SELECT * FROM dbc_ext.dblink_fetch($1::text,$2::text,$3::integer) AS r(k integer, v integer)",
			[]string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{{int64(3), int64(30)}}, named, "b_cur", int64(1)))

		// Row 4 triggers varchar(2) typmod error -> local 22001, no Context/NOTICE.
		dblinkQueryError(s, "SELECT * FROM dbc_ext.dblink_fetch($1::text,$2::text,$3::integer,$4::boolean) AS r(k integer, v varchar(2))",
			fixture.Diagnostic{Code: "22001", Message: "value too long for type character varying(2)"},
			named, "b_cur", int64(1), false)

		// Row 5 triggers local NOT NULL domain error -> local 23502 with Schema/DataType, no Context/NOTICE.
		s.exec("CREATE DOMAIN dbc_ext.dc_required AS integer NOT NULL")
		s.exec("SET search_path TO dbc_ext, public")
		dblinkQueryError(s, "SELECT k FROM dbc_ext.dblink_fetch($1::text,$2::text,$3::integer,$4::boolean) AS r(k integer, v dc_required)",
			fixture.Diagnostic{Code: "23502", Message: "domain dc_required does not allow null values", Schema: "dbc_ext", DataType: "dc_required"},
			named, "b_cur", int64(1), false)
		s.exec("RESET search_path")

		// Wrong width at EOF (0 rows remaining) still raises local 42804 even with false.
		dblinkQueryError(s, "SELECT * FROM dbc_ext.dblink_fetch($1::text,$2::text,$3::integer,$4::boolean) AS r(k integer)",
			widthErr, named, "b_cur", int64(1), false)
		s.run(connectionText("SELECT dbc_ext.dblink_close($1::text,$2::text) AS value", "OK", named, "b_cur"))

		// Late conversion error in a 2-row batch yields no partial rows even under LIMIT 1 or unprojected column.
		s.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value", "OK",
			named, "late_c", "SELECT k, v FROM public.dc_bound WHERE k IN (1,2) ORDER BY k"))
		dblinkQueryError(s, "SELECT k FROM dbc_ext.dblink_fetch($1::text,$2::text,$3::integer,$4::boolean) AS r(k integer, v integer) LIMIT 1",
			fixture.Diagnostic{Code: "22P02", Message: `invalid input syntax for type integer: "bad"`},
			named, "late_c", int64(2), false)
		s.run(connectionText("SELECT dbc_ext.dblink_close($1::text,$2::text) AS value", "OK", named, "late_c"))

		// Genuine terminal FETCH error on 2nd row does not keep 1st row (unlike dblink()).
		s.run(connectionText("SELECT dbc_ext.dblink_open($1::text,$2::text,$3::text) AS value", "OK",
			named, "div_c", "SELECT CASE WHEN k=1 THEN 7 ELSE 1/(k-k) END FROM generate_series(1,2) k"))
		divDiag := fixture.Diagnostic{
			Code: "22012", Message: "division by zero",
			Context: `while fetching from cursor "div_c" on dblink connection named "dc_bound"`,
		}
		dblinkQueryNotice(s, fixture.Select(
			"SELECT * FROM dbc_ext.dblink_fetch($1::text,$2::text,$3::integer,$4::boolean) AS r(n integer)",
			[]string{"n"}, []string{"INT4"}, nil, named, "div_c", int64(2), false), divDiag)
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", "ROLLBACK", named, "ROLLBACK"))

		s.disconnect(new(named), pid)
	})
}
