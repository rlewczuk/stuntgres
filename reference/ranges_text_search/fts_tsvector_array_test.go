package reference_test

import (
	"bytes"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

const ftsTsvectorArrayDDL = `CREATE TABLE public.fts_vector_arrays (id integer, vectors tsvector[])`

func TestReferenceFTSTsvectorArrayStorage(t *testing.T) {
	ftsTypesScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		run := func(s fixture.Step) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s)
		}
		run(fixture.Exec(ftsTsvectorArrayDDL, 0))
		identities := fixture.Select(`SELECT typname::text AS name, oid::bigint AS type_oid,
       typelem::bigint AS element_oid, typarray::bigint AS array_oid, typlen
FROM pg_catalog.pg_type
WHERE typnamespace = 'pg_catalog'::regnamespace::oid AND typname IN ('tsvector', '_tsvector')
ORDER BY oid`,
			[]string{"name", "type_oid", "element_oid", "array_oid", "typlen"}, []string{"TEXT", "INT8", "INT8", "INT8", "INT2"}, [][]any{
				{"tsvector", int64(3614), int64(0), int64(3643), int64(-1)},
				{"_tsvector", int64(3643), int64(3614), int64(0), int64(-1)},
			})
		attributes := ftsTsvectorArrayAttribute("fts_vector_arrays", 2, 1)
		run(identities)
		run(attributes)

		run(fixture.Exec(`INSERT INTO public.fts_vector_arrays VALUES
(1, '{"''zulu'':4b ''alpha'':3D,1A",NULL,"''old oak'':2C"}'::tsvector[]), (2, '{}'), (3, NULL)`, 3))
		run(fixture.Prepared(fixture.Exec(`INSERT INTO public.fts_vector_arrays VALUES (4, $1), (5, $2), (6, $3)`, 3,
			`{"'river bank':6C 'delta':9b,2D",NULL}`, "{}", nil)))
		// The released tsvector codec sorts lexemes and positions, renders
		// explicit weights in uppercase, and elides the default D weight.
		stored := ftsTsvectorArraySelect(b.PG, `SELECT id, vectors FROM public.fts_vector_arrays ORDER BY id`,
			[]string{"id", "vectors"}, []string{"INT4", "_TSVECTOR"}, [][]any{
				{int64(1), `{"'alpha':1A,3 'zulu':4B",NULL,"'old oak':2C"}`},
				{int64(2), "{}"},
				{int64(3), nil},
				{int64(4), `{"'delta':2,9B 'river bank':6C",NULL}`},
				{int64(5), "{}"},
				{int64(6), nil},
			})
		run(stored)
		run(fixture.Prepared(stored))

		run(fixture.Exec(`CREATE TABLE public.fts_vector_array_required (vectors tsvector[] NOT NULL)`, 0))
		duplicate := fixture.ImplicitError(`CREATE TABLE public.fts_vector_array_rejected (vectors tsvector[], vectors tsvector[])`,
			fixture.Diagnostic{Code: "42701", Message: `column "vectors" specified more than once`})
		const rejectedInsert = `INSERT INTO public.fts_vector_array_required VALUES ('{}'::tsvector[]), `
		required := fixture.Diagnostic{Code: "23502", Message: `null value in column "vectors" of relation "fts_vector_array_required" violates not-null constraint`,
			Detail: "Failing row contains (null).", Schema: "public", Table: "fts_vector_array_required", Column: "vectors"}
		empty := ftsTsvectorArraySelect(b.PG, `SELECT vectors FROM public.fts_vector_array_required`,
			[]string{"vectors"}, []string{"_TSVECTOR"}, nil)
		for _, prepared := range []bool{false, true} {
			duplicate.Prepared = prepared
			run(duplicate)
			run(ftsTsvectorArrayAbsent("fts_vector_array_rejected"))
			rejected := fixture.ImplicitError(rejectedInsert+`(NULL)`, required)
			if prepared {
				rejected = fixture.Prepared(fixture.ImplicitError(rejectedInsert+`($1)`, required, nil))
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
			replay(ftsTsvectorArrayAbsent("fts_vector_arrays"))
			if err := stuntgres.Restore(p.Ctx, target.Native, bytes.NewReader(dump)); err != nil {
				t.Fatal(err)
			}
			replay(identities)
			replay(attributes)
			replay(stored)
			replay(fixture.Prepared(stored))
		}
	})
}

func ftsTsvectorArraySelect(pg bool, query string, names, types []string, rows [][]any) fixture.Step {
	s := fixture.ArrayReferenceSelect(query, names, types, types, rows, pg)
	s.CheckRaw = func(t *testing.T, column, row int, value any) bool {
		t.Helper()
		if types[column] != "_TSVECTOR" {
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
	return s
}

func ftsTsvectorArrayAttribute(relation string, number, dimensions int64) fixture.Step {
	return fixture.Select(`SELECT attname::text AS name, attnum, atttypid::bigint AS type_oid, attndims, attlen, atttypmod
FROM pg_catalog.pg_attribute
WHERE attrelid = $1::regclass::oid AND attname = 'vectors' AND NOT attisdropped`,
		[]string{"name", "attnum", "type_oid", "attndims", "attlen", "atttypmod"}, []string{"TEXT", "INT2", "INT8", "INT2", "INT2", "INT4"},
		[][]any{{"vectors", number, int64(3643), dimensions, int64(-1), int64(-1)}}, "public."+relation)
}

func ftsTsvectorArrayAbsent(name string) fixture.Step {
	return fixture.Select(`SELECT to_regclass($1) IS NULL AS no_relation,
       to_regtype($1) IS NULL AS no_type, to_regtype($2) IS NULL AS no_companion`,
		[]string{"no_relation", "no_type", "no_companion"}, []string{"BOOL", "BOOL", "BOOL"},
		[][]any{{true, true, true}}, "public."+name, "public._"+name)
}
