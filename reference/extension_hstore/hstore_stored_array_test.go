package reference_test

import (
	"bytes"
	"database/sql"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

const hstoreStoredArrayDDL = `CREATE TABLE public.hs_stored_array (id integer, items public.hstore[])`

func TestReferenceHstoreStoredArray(t *testing.T) {
	const moved = "hs_stored_array_owner"
	fixture.SchemaReferenceCleanup(t, moved)
	hstoreScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		run := func(s fixture.Step) { t.Helper(); hstoreRun(t, p, b, c, s) }
		missing := fixture.ImplicitError(hstoreStoredArrayDDL, fixture.Diagnostic{
			Code: "42704", Message: `type "public.hstore[]" does not exist`,
			Position: fixture.Position(strings.Index(hstoreStoredArrayDDL, "public.hstore[]") + 1),
		})
		run(missing)
		run(hstoreStoredArrayAbsent("hs_stored_array"))

		// The dropped table reserves source identities without adding anything to the dump.
		run(fixture.Exec(`CREATE SCHEMA hs_stored_array_owner`, 0))
		run(fixture.Exec(`CREATE TABLE public.hs_stored_array_offset (id integer)`, 0))
		run(fixture.Exec(`DROP TABLE public.hs_stored_array_offset`, 0))
		hstoreInstall(t, p, b, c)
		run(fixture.Exec(hstoreStoredArrayDDL, 0))
		before := hstoreIdentityCheck(t, p, b, c, "public")
		run(hstoreStoredArrayAttribute("hs_stored_array", before.array, 2))

		const directInput = `{"\"a,b\"=>\"c\\\\d\"","n=>NULL","q=>\"NULL\"",NULL}`
		const directOutput = `{"\"a,b\"=>\"c\\\\d\"","\"n\"=>NULL","\"q\"=>\"NULL\"",NULL}`
		const preparedValue = `{"\"a\\\"b\"=>\"x,y\"",NULL}`
		run(fixture.Exec(`INSERT INTO public.hs_stored_array VALUES (1, `+hstoreLiteral(directInput)+`::public.hstore[]), (2, '{}'), (3, NULL)`, 3))
		run(fixture.Prepared(fixture.Exec(`INSERT INTO public.hs_stored_array VALUES (4, $1), (5, $2), (6, $3)`, 3, preparedValue, "{}", nil)))
		stored := hstoreStoredArraySelect(b, `SELECT id, items FROM public.hs_stored_array ORDER BY id`,
			[]string{"id", "items"}, [][]any{
				{int64(1), directOutput}, {int64(2), "{}"}, {int64(3), nil},
				{int64(4), preparedValue}, {int64(5), "{}"}, {int64(6), nil},
			})
		run(stored)
		run(fixture.Prepared(stored))

		const requiredDDL = `CREATE TABLE public.hs_stored_array_required (id integer, items public.hstore[] NOT NULL)`
		run(fixture.Prepared(fixture.Exec(requiredDDL, 0)))
		duplicate := fixture.ImplicitError(`CREATE TABLE public.hs_stored_array_rejected (items hstore[], items hstore[])`,
			fixture.Diagnostic{Code: "42701", Message: `column "items" specified more than once`})
		required := fixture.Diagnostic{
			Code: "23502", Message: `null value in column "items" of relation "hs_stored_array_required" violates not-null constraint`,
			Detail: "Failing row contains (8, null).", Schema: "public", Table: "hs_stored_array_required", Column: "items",
		}
		for _, prepared := range []bool{false, true} {
			duplicate.Prepared = prepared
			run(duplicate)
			run(hstoreStoredArrayAbsent("hs_stored_array_rejected"))
			const insert = `INSERT INTO public.hs_stored_array_required VALUES (7, '{}'), (8, `
			rejected := fixture.ImplicitError(insert+`NULL)`, required)
			if prepared {
				rejected = fixture.Prepared(fixture.ImplicitError(insert+`$1)`, required, nil))
			}
			rejected.ErrorStage = "execute"
			run(rejected)
			run(hstoreStoredArraySelect(b, `SELECT items FROM public.hs_stored_array_required`, []string{"items"}, nil))
		}
		run(fixture.Exec(`DROP TABLE public.hs_stored_array_required`, 0))

		run(fixture.Exec(`ALTER EXTENSION hstore SET SCHEMA hs_stored_array_owner`, 0))
		after := hstoreIdentityCheck(t, p, b, c, moved)
		if before.scalar != after.scalar || before.array != after.array || before.namespace == after.namespace {
			t.Fatalf("move changed the type identities or retained the namespace: before=%+v after=%+v", before, after)
		}
		run(hstoreStoredArrayAttribute("hs_stored_array", after.array, 2))
		run(fixture.Prepared(stored))
		if !b.PG {
			hstoreStoredArrayRestore(t, p, moved, after, stored)
		}

		restrict := hstoreDropRestrict("column items of table hs_stored_array depends on type hs_stored_array_owner.hstore[]")
		for _, prepared := range []bool{false, true} {
			s := fixture.ImplicitError(`DROP EXTENSION hstore RESTRICT`, restrict)
			s.Prepared = prepared
			run(s)
			run(hstoreStoredArrayAttribute("hs_stored_array", after.array, 2))
			run(stored)
		}
		run(fixture.Exec(`DROP EXTENSION hstore CASCADE`, 0))
		run(fixture.Select(`SELECT id FROM public.hs_stored_array ORDER BY id`, []string{"id"}, []string{"INT4"},
			[][]any{{int64(1)}, {int64(2)}, {int64(3)}, {int64(4)}, {int64(5)}, {int64(6)}}))
		run(fixture.Select(`SELECT to_regtype('hs_stored_array_owner.hstore') IS NULL AS no_scalar,
       to_regtype('hs_stored_array_owner._hstore') IS NULL AS no_array`,
			[]string{"no_scalar", "no_array"}, []string{"BOOL", "BOOL"}, [][]any{{true, true}}))
		hstoreInstall(t, p, b, c)
		fresh := hstoreIdentityCheck(t, p, b, c, "public")
		if fresh.scalar == before.scalar || fresh.array == before.array {
			t.Fatalf("reinstall reused retired identities: before=%+v fresh=%+v", before, fresh)
		}
		run(fixture.Prepared(fixture.Exec(`ALTER TABLE public.hs_stored_array ADD COLUMN items public.hstore[]`, 0)))
		run(hstoreStoredArrayAttribute("hs_stored_array", fresh.array, 3))
		run(fixture.Prepared(fixture.Exec(`UPDATE public.hs_stored_array SET items = $1 WHERE id = 1`, 1, preparedValue)))
		run(hstoreStoredArraySelect(b, `SELECT items FROM public.hs_stored_array WHERE id <= 2 ORDER BY id`,
			[]string{"items"}, [][]any{{preparedValue}, {nil}}))
	})
}

func hstoreStoredArrayRestore(t *testing.T, p *fixture.Pair, schema string, source hstoreIdentity, stored fixture.Step) {
	t.Helper()
	dump := hstoreDump(t, p, p.Native)
	dst := fixture.NewFixture(t, false, true)
	b := fixture.Backend{DB: dst.Memory, Recorder: dst.MemoryRecord}
	if err := stuntgres.Restore(p.Ctx, dst.Native, bytes.NewReader(dump)); err != nil {
		t.Fatal(err)
	}
	conn, err := dst.Memory.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	identity := hstoreIdentityCheck(t, p, b, conn, schema)
	if identity.scalar == source.scalar || identity.array == source.array {
		t.Fatalf("restore did not independently allocate both provider identities: source=%+v destination=%+v", source, identity)
	}
	hstoreRun(t, p, b, conn, hstoreStoredArrayAttribute("hs_stored_array", identity.array, 2))
	hstoreRun(t, p, b, conn, stored)
	hstoreRun(t, p, b, conn, fixture.Prepared(stored))
}

func hstoreStoredArraySelect(b fixture.Backend, query string, names []string, rows [][]any) fixture.Step {
	types, raw := make([]string, len(names)), make([]string, len(names))
	for i, name := range names {
		if name == "id" {
			types[i], raw[i] = "INT4", "INT4"
		} else {
			raw[i] = "_HSTORE"
			if !b.PG {
				types[i] = raw[i]
			}
		}
	}
	s := fixture.ArrayReferenceSelect(query, names, types, raw, rows, b.PG)
	s.CheckRaw = func(t *testing.T, column, row int, value any) bool {
		if names[column] == "id" {
			return false
		}
		if value != nil {
			if b.PG {
				if _, ok := value.([]byte); !ok {
					t.Fatalf("raw items row %d = %T, want []byte", row, value)
				}
			} else if _, ok := value.(string); !ok {
				t.Fatalf("raw items row %d = %T, want string", row, value)
			}
		}
		return true
	}
	return s
}

func hstoreStoredArrayAttribute(name string, arrayOID, attnum int64) fixture.Step {
	return fixture.Select(`SELECT attname::text AS name, attnum, atttypid::bigint AS type_oid, attndims, attlen, atttypmod
FROM pg_catalog.pg_attribute WHERE attrelid = $1::regclass::oid AND attname = 'items' AND NOT attisdropped`,
		[]string{"name", "attnum", "type_oid", "attndims", "attlen", "atttypmod"}, []string{"TEXT", "INT2", "INT8", "INT2", "INT2", "INT4"},
		[][]any{{"items", attnum, arrayOID, int64(1), int64(-1), int64(-1)}}, "public."+name)
}

func hstoreStoredArrayAbsent(name string) fixture.Step {
	return fixture.Select(`SELECT to_regclass($1) IS NULL AS no_relation,
       to_regtype($1) IS NULL AS no_row_type, to_regtype($2) IS NULL AS no_companion`,
		[]string{"no_relation", "no_row_type", "no_companion"}, []string{"BOOL", "BOOL", "BOOL"},
		[][]any{{true, true, true}}, "public."+name, "public._"+name)
}

func TestReferenceHstoreStoredArrayDeclarationBoundaries(t *testing.T) {
	hstoreScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		run := func(s fixture.Step) { t.Helper(); hstoreRun(t, p, b, c, s) }
		hstoreInstall(t, p, b, c)
		identity := hstoreIdentityCheck(t, p, b, c, "public")
		run(fixture.Exec(`CREATE DOMAIN public.hs_array_domain AS hstore[] CHECK (true)`, 0))
		run(fixture.Select(`SELECT typbasetype::bigint AS base, typndims, typarray <> 0 AS has_companion
FROM pg_catalog.pg_type WHERE oid = 'public.hs_array_domain'::regtype::oid`,
			[]string{"base", "typndims", "has_companion"}, []string{"INT8", "INT4", "BOOL"},
			[][]any{{identity.array, int64(1), true}}))
		run(fixture.Exec(`CREATE DOMAIN public.hs_scalar_domain AS hstore`, 0))
		for _, tc := range []struct{ name, typ string }{
			{"hs_array_domain_column", "hs_array_domain"},
			{"hs_scalar_domain_array_column", "hs_scalar_domain[]"},
		} {
			prefix := "CREATE TABLE public." + tc.name + " (v "
			decl := prefix + tc.typ + ")"
			if b.PG {
				run(fixture.Exec(decl, 0))
				run(fixture.Select(`SELECT atttypid = $2::regtype::oid AS same_type
FROM pg_catalog.pg_attribute WHERE attrelid = $1::regclass::oid AND attnum = 1 AND NOT attisdropped`,
					[]string{"same_type"}, []string{"BOOL"}, [][]any{{true}}, "public."+tc.name, tc.typ))
			} else {
				run(fixture.ImplicitError(decl, fixture.Diagnostic{
					Code: "0A000", Message: "unsupported column type", Position: fixture.Position(len(prefix) + 1),
				}))
				run(hstoreStoredArrayAbsent(tc.name))
			}
		}
		const explicit = `CREATE DOMAIN public.hs_array_explicit AS `
		if b.PG {
			run(fixture.Exec(explicit+`public._hstore`, 0))
			run(fixture.Select(`SELECT typbasetype::bigint AS base, typndims FROM pg_catalog.pg_type
WHERE oid = 'public.hs_array_explicit'::regtype::oid`,
				[]string{"base", "typndims"}, []string{"INT8", "INT4"}, [][]any{{identity.array, int64(0)}}))
		} else {
			run(fixture.ImplicitError(explicit+`public._hstore`, fixture.Diagnostic{
				Code: "42804", Message: `"_hstore" is not a valid base type for a domain`, Position: fixture.Position(len(explicit) + 1),
			}))
			run(hstoreStoredArrayAbsent("hs_array_explicit"))
		}

		const changeDefault = `ALTER DOMAIN public.hs_array_domain SET DEFAULT '{}'::public._hstore`
		s := fixture.Prepared(fixture.ImplicitError(changeDefault, fixture.Diagnostic{Code: "0A000", Message: "unsupported column type"}))
		if b.PG {
			s = fixture.Prepared(fixture.Exec(changeDefault, 0))
		}
		run(s)
		run(fixture.Select(`SELECT typdefault IS NOT NULL AS has_default, typdefaultbin IS NOT NULL AS has_recipe
FROM pg_catalog.pg_type WHERE oid = 'public.hs_array_domain'::regtype::oid`,
			[]string{"has_default", "has_recipe"}, []string{"BOOL", "BOOL"}, [][]any{{b.PG, b.PG}}))

		const composite = `CREATE TYPE public.hs_array_composite AS (items hstore[])`
		if b.PG {
			run(fixture.Exec(composite, 0))
			run(hstoreStoredArrayAttribute("hs_array_composite", identity.array, 1))
		} else {
			run(fixture.ImplicitError(composite, fixture.Diagnostic{Code: "0A000", Message: "unsupported column type"}))
			run(hstoreStoredArrayAbsent("hs_array_composite"))
		}
		run(fixture.Exec(`CREATE TYPE public.hs_array_composite_edit AS (id integer)`, 0))
		for _, tc := range []struct {
			prefix, typ string
			attnum      int64
		}{
			{`ALTER TYPE public.hs_array_composite_edit ADD ATTRIBUTE items `, `public._hstore`, 2},
			{`ALTER TYPE public.hs_array_composite_edit ALTER ATTRIBUTE id TYPE `, `hstore[]`, 1},
		} {
			decl := tc.prefix + tc.typ
			if b.PG {
				run(fixture.Prepared(fixture.Exec(decl, 0)))
				run(fixture.Select(`SELECT atttypid::bigint AS type_oid, attnum FROM pg_catalog.pg_attribute
WHERE attrelid = 'public.hs_array_composite_edit'::regclass::oid AND attnum = $1 AND NOT attisdropped`,
					[]string{"type_oid", "attnum"}, []string{"INT8", "INT2"}, [][]any{{identity.array, tc.attnum}}, tc.attnum))
			} else {
				run(fixture.Prepared(fixture.ImplicitError(decl, fixture.Diagnostic{
					Code: "0A000", Message: "unsupported column type", Position: fixture.Position(len(tc.prefix) + 1),
				})))
				run(fixture.Select(`SELECT attname::text AS name, atttypid::bigint AS type_oid FROM pg_catalog.pg_attribute
WHERE attrelid = 'public.hs_array_composite_edit'::regclass::oid AND attnum > 0 AND NOT attisdropped`,
					[]string{"name", "type_oid"}, []string{"TEXT", "INT8"}, [][]any{{"id", int64(23)}}))
			}
		}

		// This domain name displaces the real companion before its recipe is
		// bound. Native must still see the predecessor as lookup-only in CHECK.
		const displaced = `CREATE DOMAIN public._hstore AS public.hstore[] CHECK ('{}'::public._hstore IS NOT NULL)`
		checkDisplacement := func(want [][]any) {
			t.Helper()
			run(fixture.Select(`SELECT typname::text AS name, typtype::text AS kind,
       typelem = $2::oid AS has_hstore_element, typbasetype = $1::oid AS has_array_base
FROM pg_catalog.pg_type WHERE oid IN ($1::oid, 'public._hstore'::regtype::oid) ORDER BY typname::text`,
				[]string{"name", "kind", "has_hstore_element", "has_array_base"}, []string{"TEXT", "TEXT", "BOOL", "BOOL"},
				want, identity.array, identity.scalar))
		}
		wantCast := fixture.Diagnostic{Code: "0A000", Message: "unsupported column type"}
		if b.PG {
			wantCast = fixture.Diagnostic{Code: "42704", Message: `type "public._hstore" does not exist`}
		}
		for _, prepared := range []bool{false, true} {
			s := fixture.ImplicitError(displaced, wantCast)
			s.Prepared = prepared
			run(s)
			checkDisplacement([][]any{{"_hstore", "b", true, false}})
		}
		run(fixture.Exec(`CREATE DOMAIN public._hstore AS public.hstore[] CHECK (true)`, 0))
		checkDisplacement([][]any{{"__hstore", "b", true, false}, {"_hstore", "d", false, true}})
	})
}
