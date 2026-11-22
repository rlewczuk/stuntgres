package reference_test

import (
	"bytes"
	"context"
	"database/sql"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func expandArrayBoth(t *testing.T, ctx context.Context, c *sql.Conn, rec *fixture.Recorder, s fixture.Step) {
	t.Helper()
	analysisFailure := s.Diagnostic != nil && s.ErrorStage == ""
	if analysisFailure {
		s.ErrorStage = "execute"
	}
	fixture.RunStep(t, ctx, c, rec, s)
	if analysisFailure {
		s.ErrorStage = "prepare"
	}
	fixture.RunStep(t, ctx, c, rec, fixture.Prepared(s))
}

func TestReferencePGExpandArray(t *testing.T) {
	for _, group := range []string{"values", "types", "catalog", "resolution", "diagnostics"} {
		t.Run(group, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					c, err := b.DB.Conn(p.Ctx)
					if err != nil {
						t.Fatal(err)
					}
					defer c.Close()
					run := func(s fixture.Step) { expandArrayBoth(t, p.Ctx, c, b.Recorder, s) }
					exec := func(q string) { fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0)) }
					switch group {
					case "values":
						for _, tc := range []struct {
							input, typ    string
							rows, records [][]any
						}{
							{"ARRAY[7,8]::smallint[]", "INT2", [][]any{{int64(7), int64(1)}, {int64(8), int64(2)}}, [][]any{{"(7,1)"}, {"(8,2)"}}},
							{"ARRAY[7,8]", "INT4", [][]any{{int64(7), int64(1)}, {int64(8), int64(2)}}, [][]any{{"(7,1)"}, {"(8,2)"}}},
							{"ARRAY['a','b']", "TEXT", [][]any{{"a", int64(1)}, {"b", int64(2)}}, [][]any{{"(a,1)"}, {"(b,2)"}}},
							{"ARRAY[7,NULL,8]", "INT4", [][]any{{int64(7), int64(1)}, {nil, int64(2)}, {int64(8), int64(3)}}, [][]any{{"(7,1)"}, {"(,2)"}, {"(8,3)"}}},
							{"'[-2:-1]={7,8}'::int[]", "INT4", [][]any{{int64(7), int64(1)}, {int64(8), int64(2)}}, [][]any{{"(7,1)"}, {"(8,2)"}}},
							{"'[-1:0][5:6]={{7,8},{9,10}}'::int[]", "INT4", [][]any{{int64(7), int64(1)}, {int64(8), int64(2)}, {int64(9), int64(3)}, {int64(10), int64(4)}}, [][]any{{"(7,1)"}, {"(8,2)"}, {"(9,3)"}, {"(10,4)"}}},
							{"'7 8'::int2vector", "INT2", [][]any{{int64(7), int64(1)}, {int64(8), int64(2)}}, [][]any{{"(7,1)"}, {"(8,2)"}}},
							{"'7 8'::oidvector", "OID", [][]any{{"7", int64(1)}, {"8", int64(2)}}, [][]any{{"(7,1)"}, {"(8,2)"}}},
							{"ARRAY['7 8'::int2vector]", "INT2VECTOR", [][]any{{"7 8", int64(1)}}, [][]any{{"(\"7 8\",1)"}}},
						} {
							// lib/pq exposes OID as decimal text; the native driver exposes int64.
							if tc.typ == "OID" && !b.PG {
								tc.rows = [][]any{{int64(7), int64(1)}, {int64(8), int64(2)}}
							}
							f := "information_schema._pg_expandarray(" + tc.input + ")"
							run(fixture.Select("SELECT * FROM "+f+" ORDER BY n", []string{"x", "n"}, []string{tc.typ, "INT4"}, tc.rows))
							s := fixture.Select("SELECT ("+f+").x AS x,("+f+").n AS n", []string{"x", "n"}, []string{tc.typ, "INT4"}, tc.rows)
							s.Bag = true
							run(s)
							s = fixture.Select("SELECT "+f+" AS r", []string{"r"}, []string{"RECORD"}, tc.records)
							s.Bag = true
							run(s)
						}
						for _, tc := range []struct{ input, typ string }{
							{"ARRAY[]::int[]", "INT4"}, {"NULL::int[]", "INT4"}, {"''::int2vector", "INT2"}, {"NULL::int2vector", "INT2"}, {"''::oidvector", "OID"}, {"NULL::oidvector", "OID"},
						} {
							f := "information_schema._pg_expandarray(" + tc.input + ")"
							run(fixture.Select("SELECT * FROM "+f, []string{"x", "n"}, []string{tc.typ, "INT4"}, [][]any{}))
							run(fixture.Select("SELECT "+f+" AS r", []string{"r"}, []string{"RECORD"}, [][]any{}))
							run(fixture.Select("SELECT ("+f+").x AS x,("+f+").n AS n", []string{"x", "n"}, []string{tc.typ, "INT4"}, [][]any{}))
						}
						run(fixture.Select("SELECT * FROM information_schema._pg_expandarray(ARRAY[7,8]) WITH ORDINALITY AS e(v,pos,ord) ORDER BY ord", []string{"v", "pos", "ord"}, []string{"INT4", "INT4", "INT8"}, [][]any{{int64(7), int64(1), int64(1)}, {int64(8), int64(2), int64(2)}}))
						run(fixture.Select("SELECT id,x,n FROM (VALUES (1,ARRAY[7,8]),(2,ARRAY[]::int[])) AS t(id,a) LEFT JOIN LATERAL information_schema._pg_expandarray(t.a) e ON true ORDER BY id,n", []string{"id", "x", "n"}, []string{"INT4", "INT4", "INT4"}, [][]any{{int64(1), int64(7), int64(1)}, {int64(1), int64(8), int64(2)}, {int64(2), nil, nil}}))
						stmt, err := c.PrepareContext(p.Ctx, "SELECT x,n FROM information_schema._pg_expandarray($1::int[]) ORDER BY n")
						if err != nil {
							t.Fatal(err)
						}
						defer stmt.Close()
						textSQL := "SELECT x,n FROM information_schema._pg_expandarray($1::text[]) ORDER BY n"
						textStmt, err := c.PrepareContext(p.Ctx, textSQL)
						if err != nil {
							t.Fatal(err)
						}
						defer textStmt.Close()
						textHeld := fixture.HeldStatement{Executor: c, Statement: textStmt, SQL: textSQL}
						exec("SET search_path=pg_catalog")
						for _, tc := range []struct {
							arg  any
							rows [][]any
						}{{"{7,8}", [][]any{{int64(7), int64(1)}, {int64(8), int64(2)}}}, {"{9}", [][]any{{int64(9), int64(1)}}}, {nil, [][]any{}}} {
							h := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: "SELECT x,n FROM information_schema._pg_expandarray($1::int[]) ORDER BY n"}
							fixture.RunStep(t, p.Ctx, h, b.Recorder, fixture.Select(h.SQL, []string{"x", "n"}, []string{"INT4", "INT4"}, tc.rows, tc.arg))
						}
						for _, tc := range []struct {
							arg  any
							rows [][]any
						}{{"{a,b}", [][]any{{"a", int64(1)}, {"b", int64(2)}}}, {"{z}", [][]any{{"z", int64(1)}}}, {nil, [][]any{}}} {
							fixture.RunStep(t, p.Ctx, textHeld, b.Recorder, fixture.Select(textSQL, []string{"x", "n"}, []string{"TEXT", "INT4"}, tc.rows, tc.arg))
							h := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: "SELECT x,n FROM information_schema._pg_expandarray($1::int[]) ORDER BY n"}
							fixture.RunStep(t, p.Ctx, h, b.Recorder, fixture.Select(h.SQL, []string{"x", "n"}, []string{"INT4", "INT4"}, [][]any{{int64(9), int64(1)}}, "{9}"))
						}
					case "types":
						for _, q := range []string{"CREATE DOMAIN ea_array AS integer[]", "CREATE DOMAIN ea_element AS integer", "CREATE TYPE ea_pair AS (id integer,label text)", "CREATE TYPE ea_color AS ENUM ('red','blue')"} {
							exec(q)
						}
						for _, tc := range []struct {
							input string
							rows  [][]any
						}{
							{"ARRAY[7,8]::ea_array", [][]any{{"7", "integer", int64(1)}, {"8", "integer", int64(2)}}},
							{"ARRAY[7::ea_element,NULL::ea_element]", [][]any{{"7", "ea_element", int64(1)}, {nil, "ea_element", int64(2)}}},
							{"ARRAY['red'::ea_color,'blue'::ea_color]", [][]any{{"red", "ea_color", int64(1)}, {"blue", "ea_color", int64(2)}}},
						} {
							run(fixture.Select("SELECT x::text,pg_typeof(x)::text AS typ,n FROM information_schema._pg_expandarray("+tc.input+") ORDER BY n", []string{"x", "typ", "n"}, []string{"TEXT", "TEXT", "INT4"}, tc.rows))
						}
						d := fixture.ControlsReferenceDiagnostic("42P13", "return type mismatch in function declared to return record")
						d.Detail = "Final statement returns integer instead of ea_pair at column 1."
						d.Context = `SQL function "_pg_expandarray" statement 1`
						s := fixture.ErrorDiagnostic("SELECT (x).id,(x).label,n FROM information_schema._pg_expandarray(ARRAY[ROW(7,'a')::ea_pair,NULL::ea_pair,ROW(8,NULL)::ea_pair]) ORDER BY n", d)
						s.SelectRows, s.ErrorStage = true, "execute"
						run(s)
						query := "SELECT * FROM information_schema._pg_expandarray($1::ea_pair[])"
						stmt, err := c.PrepareContext(p.Ctx, query)
						if err != nil {
							t.Fatal(err)
						}
						defer stmt.Close()
						held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: query}
						for _, arg := range []any{nil, "{}", nil} {
							step := fixture.Select(query, []string{"x", "n"}, []string{"", "INT4"}, [][]any{}, arg)
							if arg != nil {
								step = fixture.ErrorDiagnostic(query, d, arg)
								step.SelectRows, step.ErrorStage = true, "execute"
							}
							fixture.RunStep(t, p.Ctx, held, b.Recorder, step)
						}
						expandArraySimple(run, "information_schema._pg_expandarray")
					case "catalog":
						// This fresh scenario retains its bootstrap/admin session, including across Restore.
						s := fixture.Select(`SELECT n.nspname::text,p.proname::text,p.pronargs::int,p.proargtypes::text,p.prorettype::int,p.proretset,p.proisstrict,p.provolatile::text,p.proparallel::text,p.prolang::int,p.procost,p.prorows,p.prosupport::oid::int,p.proallargtypes::text,p.proargmodes::text,p.proargnames::text,p.prosrc,p.provariadic::int,p.pronargdefaults::int,p.prosecdef,p.proleakproof,p.proacl IS NULL AND p.probin IS NULL AND p.prosqlbody IS NULL AND p.proconfig IS NULL AND p.protrftypes IS NULL AND p.proargdefaults IS NULL AS absent,pg_get_function_arguments(p.oid) AS args,pg_get_function_identity_arguments(p.oid) AS identity_args,p.prokind::text,p.oid>0 AND p.oid='information_schema._pg_expandarray(anyarray)'::regprocedure::oid AS identity_ok,p.proowner=(SELECT oid FROM pg_roles WHERE rolname=current_user) AS owner_ok FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid=p.pronamespace WHERE n.nspname='information_schema' AND p.proname='_pg_expandarray'`,
							[]string{"nspname", "proname", "pronargs", "proargtypes", "prorettype", "proretset", "proisstrict", "provolatile", "proparallel", "prolang", "procost", "prorows", "prosupport", "proallargtypes", "proargmodes", "proargnames", "prosrc", "provariadic", "pronargdefaults", "prosecdef", "proleakproof", "absent", "args", "identity_args", "prokind", "identity_ok", "owner_ok"},
							[]string{"TEXT", "TEXT", "INT4", "TEXT", "INT4", "BOOL", "BOOL", "TEXT", "TEXT", "INT4", "FLOAT4", "FLOAT4", "INT4", "TEXT", "TEXT", "TEXT", "TEXT", "INT4", "INT4", "BOOL", "BOOL", "BOOL", "TEXT", "TEXT", "TEXT", "BOOL", "BOOL"},
							[][]any{{"information_schema", "_pg_expandarray", int64(1), "2277", int64(2249), true, true, "i", "s", int64(14), float64(100), float64(100), int64(3996), "{2277,2283,23}", "{i,o,o}", `{"",x,n}`, "SELECT * FROM pg_catalog.unnest($1) WITH ORDINALITY", int64(0), int64(0), false, false, true, "anyarray, OUT x anyelement, OUT n integer", "anyarray, OUT x anyelement, OUT n integer", "f", true, true}})
						run(s)
						if !b.PG { // Native logical replacement has no PostgreSQL control API equivalent.
							t.Run("native_controls", func(t *testing.T) {
								run := func(s fixture.Step) { expandArrayBoth(t, p.Ctx, c, b.Recorder, s) }
								fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("CREATE TABLE ea_replay(a integer[])", 0))
								fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("INSERT INTO ea_replay VALUES (ARRAY[7,8])", 1))
								var image bytes.Buffer
								if err := stuntgres.Dump(p.Ctx, p.Native, &image); err != nil {
									t.Fatal(err)
								}
								if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
									t.Fatal(err)
								}
								run(fixture.Select("SELECT to_regclass('public.ea_replay') IS NULL AS absent", []string{"absent"}, []string{"BOOL"}, [][]any{{true}}))
								if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(image.Bytes())); err != nil {
									t.Fatal(err)
								}
								run(s)
								run(fixture.Select("SELECT e.* FROM ea_replay t,information_schema._pg_expandarray(t.a) e ORDER BY n", []string{"x", "n"}, []string{"INT4", "INT4"}, [][]any{{int64(7), int64(1)}, {int64(8), int64(2)}}))
							})
						}
					case "resolution":
						exec("SET search_path=public")
						expandArraySimple(run, "information_schema._pg_expandarray")
						exec("SET search_path=information_schema,public")
						expandArraySimple(run, "_pg_expandarray")
						exec("CREATE FUNCTION public._pg_expandarray(anyarray) RETURNS TABLE(x integer,n integer) LANGUAGE SQL AS 'SELECT 99,9'")
						exec("SET search_path=public,information_schema")
						run(fixture.Select("SELECT * FROM _pg_expandarray(ARRAY[7,8])", []string{"x", "n"}, []string{"INT4", "INT4"}, [][]any{{int64(99), int64(9)}}))
						expandArraySimple(run, "information_schema._pg_expandarray")
						exec("SET search_path=information_schema,public")
						expandArraySimple(run, "_pg_expandarray")
						exec("DROP FUNCTION public._pg_expandarray(anyarray)")
						exec("CREATE FUNCTION public._pg_expandarray(integer[]) RETURNS TABLE(x integer,n integer) LANGUAGE SQL AS 'SELECT 99,9'")
						run(fixture.Select("SELECT * FROM _pg_expandarray(ARRAY[7,8])", []string{"x", "n"}, []string{"INT4", "INT4"}, [][]any{{int64(99), int64(9)}}))
						expandArraySimple(run, "information_schema._pg_expandarray")
					case "diagnostics":
						exec("SET search_path=public")
						for _, tc := range []struct {
							q, code, message, hint string
							pos                    int
						}{
							{"SELECT information_schema._pg_expandarray(NULL)", "42804", "could not determine polymorphic type because input has type unknown", "", 0},
							{"SELECT information_schema._pg_expandarray('{}')", "42804", "could not determine polymorphic type because input has type unknown", "", 0},
							{"SELECT information_schema._pg_expandarray(7)", "42883", "function information_schema._pg_expandarray(integer) does not exist", expandArrayHint, 8},
							{"SELECT * FROM information_schema._pg_expandarray(7)", "42883", "function information_schema._pg_expandarray(integer) does not exist", expandArrayHint, 15},
							{"SELECT * FROM information_schema._pg_expandarray(NULL)", "42804", "could not determine polymorphic type because input has type unknown", "", 0},
							{"SELECT * FROM information_schema._pg_expandarray('{}')", "42804", "could not determine polymorphic type because input has type unknown", "", 0},
							{"SELECT information_schema._pg_expandarray()", "42883", "function information_schema._pg_expandarray() does not exist", expandArrayHint, 8},
							{"SELECT information_schema._pg_expandarray(ARRAY[7],ARRAY[8])", "42883", "function information_schema._pg_expandarray(integer[], integer[]) does not exist", expandArrayHint, 8},
							{"SELECT _pg_expandarray(ARRAY[7])", "42883", "function _pg_expandarray(integer[]) does not exist", expandArrayHint, 8},
							{"SELECT pg_catalog._pg_expandarray(ARRAY[7])", "42883", "function pg_catalog._pg_expandarray(integer[]) does not exist", expandArrayHint, 8},
							{`SELECT information_schema."_PG_EXPANDARRAY"(ARRAY[7])`, "42883", `function information_schema._PG_EXPANDARRAY(integer[]) does not exist`, expandArrayHint, 8},
							{"SELECT information_schema._pg_expandarray(ARRAY[])", "42P18", "cannot determine type of empty array", "Explicitly cast to the desired type, for example ARRAY[]::integer[].", 43},
							{"SELECT * FROM information_schema._pg_expandarray(ARRAY[7]) AS e(x integer,n integer)", "42601", "a column definition list is redundant for a function with OUT parameters", "", 65},
							{"SELECT (information_schema._pg_expandarray(ARRAY[7])).missing", "42703", `could not identify column "missing" in record data type`, "", 9},
							{"SELECT information_schema._pg_expandarray(x=>ARRAY[7])", "42883", "function information_schema._pg_expandarray(x => integer[]) does not exist", expandArrayHint, 8},
						} {
							d := fixture.ControlsReferenceDiagnostic(tc.code, tc.message)
							d.Hint = tc.hint
							d.Position = fixture.Position(tc.pos)
							s := fixture.ErrorDiagnostic(tc.q, d)
							s.SelectRows = true
							run(s)
						}
					}
				})
			}
		})
	}
	t.Run("wire", func(t *testing.T) {
		f := fixture.NewServerFixture(t)
		for _, b := range f.Backends() {
			t.Run(b.Name, func(t *testing.T) {
				c, err := b.DB.Conn(f.Ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				run := func(s fixture.Step) { expandArrayBoth(t, f.Ctx, c, b.Recorder, s) }
				expandArraySimple(run, "information_schema._pg_expandarray")
				for _, q := range []string{"CREATE TABLE ea_keys(first integer,second integer)", "CREATE UNIQUE INDEX ea_keys_idx ON ea_keys(second,first)"} {
					fixture.RunStep(t, f.Ctx, c, b.Recorder, fixture.Exec(q, 0))
				}
				run(fixture.Select("SELECT i.indkey[0]::int,i.indkey[1]::int FROM pg_catalog.pg_index i WHERE i.indexrelid='ea_keys_idx'::regclass", []string{"indkey", "indkey"}, []string{"INT4", "INT4"}, [][]any{{int64(2), int64(1)}}))
				run(fixture.Select("SELECT e.* FROM pg_catalog.pg_index i,information_schema._pg_expandarray(i.indkey) e WHERE i.indexrelid='ea_keys_idx'::regclass ORDER BY n", []string{"x", "n"}, []string{"INT2", "INT4"}, [][]any{{int64(2), int64(1)}, {int64(1), int64(2)}}))
				run(fixture.Select(`SELECT a.attname::text,s.pos FROM (SELECT i.indrelid,(information_schema._pg_expandarray(i.indkey)).x AS attnum,(information_schema._pg_expandarray(i.indkey)).n AS pos FROM pg_catalog.pg_index i WHERE i.indexrelid='ea_keys_idx'::regclass) s JOIN pg_catalog.pg_attribute a ON a.attrelid=s.indrelid AND a.attnum=s.attnum ORDER BY s.pos`, []string{"attname", "pos"}, []string{"TEXT", "INT4"}, [][]any{{"second", int64(1)}, {"first", int64(2)}}))
			})
		}
	})
}

const expandArrayHint = "No function matches the given name and argument types. You might need to add explicit type casts."

func expandArraySimple(run func(fixture.Step), name string) {
	run(fixture.Select("SELECT * FROM "+name+"(ARRAY[7,8]) ORDER BY n", []string{"x", "n"}, []string{"INT4", "INT4"}, [][]any{{int64(7), int64(1)}, {int64(8), int64(2)}}))
	s := fixture.Select("SELECT ("+name+"(ARRAY[7,8]::smallint[])).x AS x,("+name+"(ARRAY[7,8]::smallint[])).n AS n", []string{"x", "n"}, []string{"INT2", "INT4"}, [][]any{{int64(7), int64(1)}, {int64(8), int64(2)}})
	s.Bag = true
	run(s)
	s = fixture.Select("SELECT "+name+"(ARRAY[7,8]) AS r", []string{"r"}, []string{"RECORD"}, [][]any{{"(7,1)"}, {"(8,2)"}})
	s.Bag = true
	run(s)
}
