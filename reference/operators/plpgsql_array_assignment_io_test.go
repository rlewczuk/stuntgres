package reference_test

import (
	"context"
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferencePLpgSQLArrayAssignmentIO(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(plpgsqlArrayIO, *testing.T)
	}{
		{"smoke", plpgsqlArrayIO.smoke},
		{"shape", plpgsqlArrayIO.shape},
		{"element_io", plpgsqlArrayIO.elementIO},
		{"atomic_targets", plpgsqlArrayIO.atomicTargets},
		{"selected_leaf", plpgsqlArrayIO.selectedLeaf},
		{"explicit_only_leaf", plpgsqlArrayIO.explicitOnlyLeaf},
		{"sql_admission", plpgsqlArrayIO.sqlAdmission},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				tc.run(plpgsqlArrayIO{pair: p, backend: b, conn: c}, t)
			})
		})
	}
}

type plpgsqlArrayIO struct {
	pair    *fixture.Pair
	backend fixture.Backend
	conn    *sql.Conn
}

func (r plpgsqlArrayIO) run(t *testing.T, steps ...fixture.Step) {
	t.Helper()
	for _, s := range steps {
		fixture.RunStep(t, r.pair.Ctx, r.conn, r.backend.Recorder, s)
	}
}

func (r plpgsqlArrayIO) both(t *testing.T, s fixture.Step) {
	t.Helper()
	r.run(t, s, fixture.Prepared(s))
}

func (r plpgsqlArrayIO) intArray(query string, want any, args ...any) fixture.Step {
	types := []string{"_INT4"}
	return fixture.ArrayReferenceSelect(query, []string{"v"}, types, types, [][]any{{want}}, r.backend.PG, args...)
}

func plpgsqlArrayIOQueryError(query string, want fixture.Diagnostic, args ...any) fixture.Step {
	s := fixture.ErrorDiagnostic(query, want, args...)
	s.SelectRows, s.ErrorStage = true, "execute"
	return s
}

func (r plpgsqlArrayIO) smoke(t *testing.T) {
	r.run(t, fixture.Exec(`CREATE FUNCTION split_integer_array(s text) RETURNS integer[] LANGUAGE plpgsql AS $$
DECLARE nums integer[];
BEGIN
  nums := regexp_split_to_array(s, '-');
  RETURN nums;
END $$`, 0), fixture.Exec(`CREATE FUNCTION split_integer_stride(s text) RETURNS integer[] LANGUAGE plpgsql AS $$
DECLARE nums integer[];
BEGIN
  nums := regexp_split_to_array(s, '/');
  RETURN nums;
END $$`, 0))

	const query = "SELECT split_integer_array($1::text) AS v"
	good := r.intArray(query, "{1,4}", "1-4")
	r.both(t, r.intArray("SELECT split_integer_array('1-4') AS v", "{1,4}"))
	r.both(t, good)

	want := fixture.ControlsReferenceDiagnostic("22P02", `invalid input syntax for type integer: "bad"`)
	want.Context = "PL/pgSQL function split_integer_array(text) line 4 at assignment"
	bad := plpgsqlArrayIOQueryError(query, want, "bad-4")
	r.both(t, plpgsqlArrayIOQueryError("SELECT split_integer_array('bad-4') AS v", want))
	r.both(t, bad)

	stmt, err := r.conn.PrepareContext(r.pair.Ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := stmt.Close(); err != nil {
			t.Error(err)
		}
	}()
	held := fixture.HeldStatement{Executor: r.conn, Statement: stmt, SQL: query}
	for _, s := range []fixture.Step{good, bad, r.intArray(query, "{2,6}", "2-6")} {
		fixture.RunStep(t, r.pair.Ctx, held, r.backend.Recorder, s)
	}

	r.both(t, r.intArray("SELECT split_integer_stride('1/4') AS v", "{1,4}"))
	r.both(t, r.intArray("SELECT regexp_split_to_array('1-4', '-')::integer[] AS v", "{1,4}"))
}

func (r plpgsqlArrayIO) shape(t *testing.T) {
	r.run(t, fixture.Exec(`CREATE FUNCTION pa_io_shape(src text[]) RETURNS integer[] LANGUAGE plpgsql AS $$DECLARE nums integer[]; BEGIN nums := src; RETURN nums; END$$`, 0))
	const bounded = "[-1:0][3:4]={{1,NULL},{3,4}}"
	for _, tc := range []struct {
		literal string
		arg     any
		want    any
	}{
		{"'[-1:0][3:4]={{1,NULL},{3,4}}'", bounded, bounded},
		{"NULL", nil, nil},
		{"'{}'", "{}", "{}"},
	} {
		r.both(t, r.intArray("SELECT pa_io_shape("+tc.literal+"::text[]) AS v", tc.want))
		r.both(t, r.intArray("SELECT pa_io_shape($1::text[]) AS v", tc.want, tc.arg))
	}
	want := plpgsqlRuntimeDiagnostic("22P02", `invalid input syntax for type integer: "NULL"`, "pa_io_shape(text[])", "assignment")
	r.both(t, plpgsqlArrayIOQueryError("SELECT pa_io_shape(ARRAY['NULL'::text]) AS v", want))
}

func (r plpgsqlArrayIO) elementIO(t *testing.T) {
	r.run(t, fixture.Exec(`CREATE FUNCTION pa_io_boxes(src text[]) RETURNS box[] LANGUAGE plpgsql AS $$DECLARE dst box[]; BEGIN dst := src; RETURN dst; END$$`, 0))
	// Whole-array text I/O would separate the two boxes with a comma, not the box[] delimiter.
	plpgsqlValue(t, r.pair, r.backend, r.conn,
		"SELECT pa_io_boxes(ARRAY['(1,2),(3,4)'::text,'(5,6),(7,8)'::text])::text AS v", "TEXT", "{(3,4),(1,2);(7,8),(5,6)}")
}

func (r plpgsqlArrayIO) atomicTargets(t *testing.T) {
	r.run(t, fixture.Exec(`CREATE FUNCTION pa_io_atomic(src text[]) RETURNS integer[] LANGUAGE plpgsql AS $$
DECLARE nums integer[] := '[0:1]={8,9}';
BEGIN
  BEGIN
    nums := src;
  EXCEPTION WHEN invalid_text_representation THEN
    RETURN nums;
  END;
  RETURN nums;
END $$`, 0), fixture.Exec(`CREATE FUNCTION pa_io_atomic_slice(src text[]) RETURNS integer[] LANGUAGE plpgsql AS $$
DECLARE nums integer[] := '[0:2]={8,9,10}';
BEGIN
  BEGIN
    nums[0:1] := src;
  EXCEPTION WHEN invalid_text_representation THEN
    RETURN nums;
  END;
  RETURN nums;
END $$`, 0))
	for _, tc := range []struct {
		function string
		good     string
		old      string
	}{
		{"pa_io_atomic", "{1,4}", "[0:1]={8,9}"},
		{"pa_io_atomic_slice", "[0:2]={1,4,10}", "[0:2]={8,9,10}"},
	} {
		r.both(t, r.intArray("SELECT "+tc.function+"(ARRAY['1','4']::text[]) AS v", tc.good))
		// The second leaf fails after the first has been converted; neither may be published.
		r.both(t, r.intArray("SELECT "+tc.function+"(ARRAY['1','bad']::text[]) AS v", tc.old))
	}
}

func (r plpgsqlArrayIO) dropCast(t *testing.T, source string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), fixture.Liveness)
	defer cancel()
	if _, err := r.conn.ExecContext(ctx, "DROP CAST IF EXISTS ("+source+" AS integer)"); err != nil {
		t.Error(err)
	}
}

func (r plpgsqlArrayIO) selectedLeaf(t *testing.T) {
	r.run(t, fixture.Exec("CREATE TYPE pa_io_num AS ENUM ('7','42')", 0), fixture.Exec(`
CREATE FUNCTION pa_io_selected_element(v pa_io_num) RETURNS integer LANGUAGE plpgsql AS $$
BEGIN
  IF v IS NULL THEN
    RETURN 88;
  ELSIF v = '42'::pa_io_num THEN
    RAISE SQLSTATE '42804' USING MESSAGE = 'selected array cast failed';
  END IF;
  RETURN 99;
END $$`, 0))
	defer r.dropCast(t, "pa_io_num")
	r.run(t, fixture.Exec("CREATE CAST (pa_io_num AS integer) WITH FUNCTION pa_io_selected_element(pa_io_num) AS ASSIGNMENT", 0), fixture.Exec(`
CREATE FUNCTION pa_io_selected(src pa_io_num[]) RETURNS text LANGUAGE plpgsql AS $$
DECLARE nums integer[] := '[0:1]={8,9}'::integer[];
BEGIN
  BEGIN
    nums := src;
  EXCEPTION WHEN SQLSTATE '42804' THEN
    RETURN SQLSTATE || ':' || SQLERRM || ':' || nums::text;
  END;
  RETURN nums::text;
END $$`, 0))
	plpgsqlValue(t, r.pair, r.backend, r.conn,
		"SELECT pa_io_selected(ARRAY['7'::pa_io_num,NULL::pa_io_num]) AS v", "TEXT", "{99,88}")
	// Both labels are valid integer input, so wrongly retrying with I/O would succeed.
	plpgsqlValue(t, r.pair, r.backend, r.conn,
		"SELECT pa_io_selected(ARRAY['7'::pa_io_num,'42'::pa_io_num]) AS v", "TEXT", "42804:selected array cast failed:[0:1]={8,9}")
}

func (r plpgsqlArrayIO) explicitOnlyLeaf(t *testing.T) {
	r.run(t, fixture.Exec("CREATE TYPE pa_io_explicit_num AS ENUM ('7')", 0),
		fixture.Exec("CREATE FUNCTION pa_io_explicit_element(pa_io_explicit_num) RETURNS integer LANGUAGE SQL AS 'SELECT 99'", 0))
	defer r.dropCast(t, "pa_io_explicit_num")
	r.run(t, fixture.Exec("CREATE CAST (pa_io_explicit_num AS integer) WITH FUNCTION pa_io_explicit_element(pa_io_explicit_num)", 0),
		fixture.Exec(`CREATE FUNCTION pa_io_explicit(src pa_io_explicit_num[]) RETURNS integer[] LANGUAGE plpgsql AS $$DECLARE nums integer[]; BEGIN nums := src; RETURN nums; END$$`, 0))
	r.both(t, r.intArray("SELECT pa_io_explicit(ARRAY['7'::pa_io_explicit_num]) AS v", "{7}"))
	r.both(t, r.intArray("SELECT ARRAY['7'::pa_io_explicit_num]::integer[] AS v", "{99}"))
}

func (r plpgsqlArrayIO) sqlAdmission(t *testing.T) {
	r.run(t, fixture.Exec("CREATE TABLE pa_io_sql(a integer[])", 0))
	want := fixture.ControlsReferenceDiagnostic("42804", `column "a" is of type integer[] but expression is of type text[]`)
	want.Hint = "You will need to rewrite or cast the expression."
	want.Position = "31"
	s := fixture.ErrorDiagnostic("INSERT INTO pa_io_sql VALUES (regexp_split_to_array('1-4','-'))", want)
	s.ErrorStage = "execute"
	r.run(t, s)
	s.ErrorStage = "prepare"
	r.run(t, fixture.Prepared(s),
		fixture.Select("SELECT count(*) AS n FROM pa_io_sql", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}),
		fixture.Exec("INSERT INTO pa_io_sql VALUES (regexp_split_to_array('1-4','-')::integer[])", 1),
		r.intArray("SELECT a AS v FROM pa_io_sql", "{1,4}"))
}
