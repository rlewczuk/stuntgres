package reference_test

import (
	"bytes"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

const int4RangeArrayDDL = `CREATE TABLE public.int4range_array_values (id integer, spans int4range[])`

func TestReferenceInt4RangeArrayStorage(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			run := func(s fixture.Step) {
				t.Helper()
				fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s)
			}
			run(fixture.Exec(int4RangeArrayDDL, 0))
			identity := fixture.Select(`SELECT typname::text AS name, oid::bigint AS oid,
       typelem::bigint AS element, typarray::bigint AS companion
FROM pg_catalog.pg_type WHERE typnamespace = 'pg_catalog'::regnamespace::oid AND oid IN (3904, 3905) ORDER BY oid`,
				[]string{"name", "oid", "element", "companion"}, []string{"TEXT", "INT8", "INT8", "INT8"}, [][]any{
					{"int4range", int64(3904), int64(0), int64(3905)},
					{"_int4range", int64(3905), int64(3904), int64(0)},
				})
			attribute := fixture.Select(`SELECT attname::text AS name, attnum, atttypid::bigint AS type_oid, attndims, attlen, atttypmod
FROM pg_catalog.pg_attribute
WHERE attrelid = 'public.int4range_array_values'::regclass::oid AND attname = 'spans' AND NOT attisdropped`,
				[]string{"name", "attnum", "type_oid", "attndims", "attlen", "atttypmod"},
				[]string{"TEXT", "INT2", "INT8", "INT2", "INT2", "INT4"}, [][]any{{"spans", int64(2), int64(3905), int64(1), int64(-1), int64(-1)}})
			run(identity)
			run(attribute)
			run(fixture.Select(`SELECT '[1,4]'::int4range AS scalar`,
				[]string{"scalar"}, []string{"INT4RANGE"}, [][]any{{"[1,5)"}}))

			run(fixture.Exec(`INSERT INTO public.int4range_array_values VALUES
  (1, '{"[1,4]",empty,"(,)",NULL}'::int4range[]), (2, '{}'), (3, NULL)`, 3))
			run(fixture.Prepared(fixture.Exec(`INSERT INTO public.int4range_array_values VALUES
  (4, $1), (5, $2), (6, $3)`, 3, `{"(1,4]",empty,"(,)",NULL}`, "{}", nil)))
			stored := int4RangeArraySelect(b.PG, `SELECT id, spans FROM public.int4range_array_values ORDER BY id`,
				[]string{"id", "spans"}, []string{"INT4", "_INT4RANGE"}, [][]any{
					{int64(1), `{"[1,5)",empty,"(,)",NULL}`},
					{int64(2), "{}"},
					{int64(3), nil},
					{int64(4), `{"[2,5)",empty,"(,)",NULL}`},
					{int64(5), "{}"},
					{int64(6), nil},
				})
			run(stored)
			run(fixture.Prepared(stored))

			// A custom integer range has no builtin discrete canonicalizer.
			run(fixture.Exec(`CREATE TYPE public.int4range_array_control AS RANGE (SUBTYPE = integer)`, 0))
			run(fixture.Exec(`CREATE TABLE public.custom_range_array_values (spans public.int4range_array_control[])`, 0))
			run(fixture.Prepared(fixture.Exec(`INSERT INTO public.custom_range_array_values VALUES ($1)`, 1, `{"[1,4]"}`)))
			custom := fixture.Select(`SELECT spans::text AS spans FROM public.custom_range_array_values`,
				[]string{"spans"}, []string{"TEXT"}, [][]any{{`{"[1,4]"}`}})
			run(custom)

			run(fixture.Exec(`CREATE TABLE public.int4range_array_required (spans int4range[] NOT NULL)`, 0))
			duplicate := fixture.ImplicitError(`CREATE TABLE public.int4range_array_rejected (spans int4range[], spans int4range[])`,
				fixture.Diagnostic{Code: "42701", Message: `column "spans" specified more than once`})
			const insertPrefix = `INSERT INTO public.int4range_array_required VALUES ('{"[1,4]"}'::int4range[]), `
			notNull := fixture.Diagnostic{Code: "23502",
				Message: `null value in column "spans" of relation "int4range_array_required" violates not-null constraint`,
				Detail:  "Failing row contains (null).", Schema: "public", Table: "int4range_array_required", Column: "spans"}
			empty := int4RangeArraySelect(b.PG, `SELECT spans FROM public.int4range_array_required`,
				[]string{"spans"}, []string{"_INT4RANGE"}, nil)
			for _, prepared := range []bool{false, true} {
				duplicate.Prepared = prepared
				run(duplicate)
				run(int4RangeArrayAbsent("int4range_array_rejected"))
				rejected := fixture.ImplicitError(insertPrefix+`(NULL)`, notNull)
				if prepared {
					rejected = fixture.Prepared(fixture.ImplicitError(insertPrefix+`($1)`, notNull, nil))
				}
				rejected.ErrorStage = "execute"
				run(rejected)
				run(empty)
			}

			if !b.PG {
				dump := fixture.CheckDump(t, p)
				target := fixture.NewFixture(t, false, true)
				replay := func(s fixture.Step) {
					t.Helper()
					fixture.RunStep(t, p.Ctx, target.Memory, target.MemoryRecord, s)
				}
				replay(int4RangeArrayAbsent("int4range_array_values"))
				if err := stuntgres.Restore(p.Ctx, target.Native, bytes.NewReader(dump)); err != nil {
					t.Fatal(err)
				}
				replay(identity)
				replay(attribute)
				replay(stored)
				replay(fixture.Prepared(stored))
				replay(custom)
				replay(empty)
				replay(int4RangeArrayAbsent("int4range_array_rejected"))
			}
		})
	}
}

func int4RangeArraySelect(pg bool, query string, names, types []string, rows [][]any) fixture.Step {
	step := fixture.ArrayReferenceSelect(query, names, types, types, rows, pg)
	step.CheckRaw = func(t *testing.T, column, row int, value any) bool {
		t.Helper()
		if types[column] != "_INT4RANGE" {
			return false
		}
		if value != nil {
			if pg {
				if raw, ok := value.([]byte); !ok || raw == nil {
					t.Fatalf("row %d raw %s = %T (%#v), want nonnil []byte", row, names[column], value, value)
				}
			} else if _, ok := value.(string); !ok {
				t.Fatalf("row %d raw %s = %T (%#v), want string", row, names[column], value, value)
			}
		}
		return true
	}
	return step
}

func int4RangeArrayAbsent(relation string) fixture.Step {
	return fixture.Select(`SELECT to_regclass($1) IS NULL AS no_relation,
       to_regtype($1) IS NULL AS no_type, to_regtype($2) IS NULL AS no_companion`,
		[]string{"no_relation", "no_type", "no_companion"}, []string{"BOOL", "BOOL", "BOOL"},
		[][]any{{true, true, true}}, "public."+relation, "public._"+relation)
}
