package reference_test

import (
	"bytes"
	"database/sql"
	"errors"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

const refcursorArrayDDL = `CREATE TABLE public.refcursor_array_values (id integer, names refcursor[])`

func TestReferenceRefcursorArrayStorage(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			run := func(s fixture.Step) {
				t.Helper()
				fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s)
			}
			run(fixture.Exec(refcursorArrayDDL, 0))
			catalog := []fixture.Step{
				fixture.Select(`SELECT attname::text AS name, attnum, atttypid::bigint AS type_oid, attndims, atttypmod
FROM pg_catalog.pg_attribute
WHERE attrelid = 'public.refcursor_array_values'::regclass::oid AND attnum > 0 AND NOT attisdropped
ORDER BY attnum`,
					[]string{"name", "attnum", "type_oid", "attndims", "atttypmod"},
					[]string{"TEXT", "INT2", "INT8", "INT2", "INT4"},
					[][]any{{"id", int64(1), int64(23), int64(0), int64(-1)}, {"names", int64(2), int64(2201), int64(1), int64(-1)}}),
				fixture.Select(`SELECT s.typname::text AS scalar_name, s.oid::bigint AS scalar_oid,
       s.typcategory::text AS category, s.typcollation::bigint AS collation_oid, s.typlen,
       a.typname::text AS array_name, a.oid::bigint AS array_oid, a.typelem::bigint AS element_oid
FROM pg_catalog.pg_type s JOIN pg_catalog.pg_type a ON a.oid = s.typarray
WHERE s.oid = 1790 AND s.typnamespace = 'pg_catalog'::regnamespace::oid AND a.typnamespace = s.typnamespace`,
					[]string{"scalar_name", "scalar_oid", "category", "collation_oid", "typlen", "array_name", "array_oid", "element_oid"},
					[]string{"TEXT", "INT8", "TEXT", "INT8", "INT2", "TEXT", "INT8", "INT8"},
					[][]any{{"refcursor", int64(1790), "U", int64(0), int64(-1), "_refcursor", int64(2201), int64(1790)}}),
			}
			for _, s := range catalog {
				run(s)
			}
			run(fixture.Select(`SELECT 'name,with comma'::refcursor AS name`,
				[]string{"name"}, []string{"REFCURSOR"}, [][]any{{"name,with comma"}}))

			// These are names only; none names an opened SQL cursor.
			run(fixture.Exec(`INSERT INTO public.refcursor_array_values VALUES
(1, '{direct_name,"name,with comma","","NULL",NULL}'::refcursor[]), (2, '{}'), (3, NULL)`, 3))
			run(fixture.Prepared(fixture.Exec(`INSERT INTO public.refcursor_array_values VALUES (4, $1), (5, $2), (6, $3)`, 3,
				`{"prepared name","another,comma","",NULL,"NULL"}`, "{}", nil)))
			stored := fixture.ArrayReferenceSelect(`SELECT id, names FROM public.refcursor_array_values ORDER BY id`,
				[]string{"id", "names"}, []string{"INT4", "_REFCURSOR"}, []string{"INT4", "_REFCURSOR"}, [][]any{
					{int64(1), `{direct_name,"name,with comma","","NULL",NULL}`},
					{int64(2), "{}"},
					{int64(3), nil},
					{int64(4), `{"prepared name","another,comma","",NULL,"NULL"}`},
					{int64(5), "{}"},
					{int64(6), nil},
				}, b.PG)
			run(stored)
			run(fixture.Prepared(stored))

			run(fixture.Exec(`CREATE TABLE public.refcursor_array_required (names refcursor[] NOT NULL)`, 0))
			duplicate := fixture.ImplicitError(`CREATE TABLE public.refcursor_array_rejected (names refcursor[], names refcursor[])`,
				fixture.Diagnostic{Code: "42701", Message: `column "names" specified more than once`})
			const requiredInsert = `INSERT INTO public.refcursor_array_required VALUES ('{"name,with comma",NULL}'::refcursor[]), `
			required := fixture.Diagnostic{Code: "23502", Message: `null value in column "names" of relation "refcursor_array_required" violates not-null constraint`,
				Detail: "Failing row contains (null).", Schema: "public", Table: "refcursor_array_required", Column: "names"}
			for _, prepared := range []bool{false, true} {
				duplicate.Prepared = prepared
				run(duplicate)
				run(refcursorArrayMissingRelation("refcursor_array_rejected"))
				rejected := fixture.ImplicitError(requiredInsert+`(NULL)`, required)
				if prepared {
					rejected = fixture.Prepared(fixture.ImplicitError(requiredInsert+`($1)`, required, nil))
				}
				rejected.ErrorStage = "execute"
				run(rejected)
				run(fixture.ArrayReferenceSelect(`SELECT names FROM public.refcursor_array_required`,
					[]string{"names"}, []string{"_REFCURSOR"}, []string{"_REFCURSOR"}, nil, b.PG))
			}

			if !b.PG {
				var dump bytes.Buffer
				if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
					t.Fatal(err)
				}
				driver := &stuntgres.Driver{}
				connector, err := driver.OpenConnector(t.Name())
				if err != nil {
					t.Fatal(err)
				}
				target := sql.OpenDB(connector)
				defer target.Close()
				if err := stuntgres.Restore(p.Ctx, target, &dump); err != nil {
					t.Fatal(err)
				}
				read, recorder := fixture.RecordedNativePool(t, connector)
				for _, s := range catalog {
					fixture.RunStep(t, p.Ctx, read, recorder, s)
				}
				fixture.RunStep(t, p.Ctx, read, recorder, stored)
				fixture.RunStep(t, p.Ctx, read, recorder, fixture.Prepared(stored))
			}
		})
	}
}

func TestReferenceRefcursorArrayDeclarationBoundaries(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			run := func(s fixture.Step) {
				t.Helper()
				fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s)
			}
			const domain = "refcursor_array_domain"
			run(fixture.Exec(`CREATE DOMAIN public.refcursor_array_domain AS refcursor[] CONSTRAINT keep_names CHECK (true)`, 0))
			run(refcursorArrayDomainCatalog(domain, 1))
			run(fixture.Select(`SELECT conname::text AS name, contype::text AS kind, convalidated, conbin IS NOT NULL AS has_check
FROM pg_catalog.pg_constraint WHERE contypid = 'public.refcursor_array_domain'::regtype::oid`,
				[]string{"name", "kind", "convalidated", "has_check"}, []string{"TEXT", "TEXT", "BOOL", "BOOL"},
				[][]any{{"keep_names", "c", true, true}}))

			badDefault := fixture.ImplicitError(
				`ALTER DOMAIN public.refcursor_array_domain SET DEFAULT (SELECT 1)`,
				fixture.Diagnostic{Code: "0A000", Message: "cannot use subquery in DEFAULT expression"})
			badDefault.ErrorStage = "execute"
			for _, prepared := range []bool{false, true} {
				badDefault.Prepared = prepared
				run(badDefault)
				run(fixture.Select(`SELECT typdefault IS NULL AS no_default, typdefaultbin IS NULL AS no_recipe
FROM pg_catalog.pg_type WHERE oid = 'public.refcursor_array_domain'::regtype::oid`,
					[]string{"no_default", "no_recipe"}, []string{"BOOL", "BOOL"}, [][]any{{true, true}}))
			}

			const explicitDefault = `ALTER DOMAIN public.refcursor_array_domain SET DEFAULT '{}'::pg_catalog._refcursor`
			defaultState := func(present bool) fixture.Step {
				return fixture.Select(`SELECT typdefault IS NOT NULL AS has_default, typdefaultbin IS NOT NULL AS has_recipe
FROM pg_catalog.pg_type WHERE oid = 'public.refcursor_array_domain'::regtype::oid`,
					[]string{"has_default", "has_recipe"}, []string{"BOOL", "BOOL"}, [][]any{{present, present}})
			}
			for _, prepared := range []bool{false, true} {
				s := fixture.ImplicitError(explicitDefault, fixture.Diagnostic{Code: "0A000", Message: "unsupported column type"})
				if b.PG {
					s = fixture.Exec(explicitDefault, 0)
				}
				s.Prepared, s.ErrorStage = prepared, "execute"
				run(s)
				run(defaultState(b.PG))
				if b.PG {
					run(fixture.Exec(`ALTER DOMAIN public.refcursor_array_domain DROP DEFAULT`, 0))
					run(defaultState(false))
				}
			}

			const castCheck = `CREATE DOMAIN public.refcursor_array_cast_check AS refcursor[]
CONSTRAINT cast_check CHECK ('{}'::pg_catalog._refcursor IS NOT NULL)`
			if b.PG {
				run(fixture.Exec(castCheck, 0))
				run(refcursorArrayDomainCatalog("refcursor_array_cast_check", 1))
			} else {
				run(fixture.ImplicitError(castCheck, fixture.Diagnostic{Code: "0A000", Message: "unsupported column type"}))
				run(refcursorArrayMissingRelation("refcursor_array_cast_check"))
			}

			for _, tc := range []struct {
				suffix, declaration, typeName string
			}{
				{"value", domain, domain},
				{"elements", domain + "[]", "_" + domain},
				{"companion", "_" + domain, "_" + domain},
			} {
				table := "refcursor_domain_" + tc.suffix
				prefix := "CREATE TABLE public." + table + " (v "
				query := prefix + "public." + tc.declaration + ")"
				if b.PG {
					run(fixture.Exec(query, 0))
					run(fixture.Select(`SELECT atttypid = $2::regtype::oid AS uses_domain_type FROM pg_catalog.pg_attribute
WHERE attrelid = $1::regclass::oid AND attnum = 1 AND NOT attisdropped`,
						[]string{"uses_domain_type"}, []string{"BOOL"}, [][]any{{true}}, "public."+table, "public."+tc.typeName))
				} else {
					run(fixture.ImplicitError(query, fixture.Diagnostic{Code: "0A000", Message: "unsupported column type", Position: fixture.Position(len(prefix) + 1)}))
					run(refcursorArrayMissingRelation(table))
				}
			}

			const explicit = "CREATE DOMAIN public.refcursor_domain_explicit AS "
			if b.PG {
				run(fixture.Exec(explicit+"pg_catalog._refcursor", 0))
				run(refcursorArrayDomainCatalog("refcursor_domain_explicit", 0))
			} else {
				run(fixture.ImplicitError(explicit+"pg_catalog._refcursor", fixture.Diagnostic{
					Code: "42804", Message: `"_refcursor" is not a valid base type for a domain`, Position: fixture.Position(len(explicit) + 1),
				}))
				run(fixture.Select(`SELECT to_regtype('public.refcursor_domain_explicit') IS NULL AS no_domain,
       to_regtype('public._refcursor_domain_explicit') IS NULL AS no_companion`,
					[]string{"no_domain", "no_companion"}, []string{"BOOL", "BOOL"}, [][]any{{true, true}}))
			}

			const bracket = `CREATE TYPE public.refcursor_composite_bracket AS (v refcursor[])`
			const companion = `CREATE TYPE public.refcursor_composite_companion AS (v pg_catalog._refcursor)`
			if b.PG {
				run(fixture.Exec(bracket, 0))
				run(refcursorCompositeMembers("refcursor_composite_bracket", [][]any{{"v", int64(2201), int64(1)}}))
				run(fixture.Exec(companion, 0))
				run(refcursorCompositeMembers("refcursor_composite_companion", [][]any{{"v", int64(2201), int64(0)}}))
			} else {
				_, err := b.DB.ExecContext(p.Ctx, bracket)
				var state interface{ SQLState() string }
				if err == nil || err.Error() != "invalid composite member" || errors.As(err, &state) {
					t.Fatalf("%s: got %T %v, want ordinary invalid composite member error", bracket, err, err)
				}
				run(refcursorArrayMissingRelation("refcursor_composite_bracket"))
				run(fixture.ImplicitError(companion, fixture.Diagnostic{Code: "0A000", Message: "unsupported column type"}))
				run(refcursorArrayMissingRelation("refcursor_composite_companion"))
			}

			const edited = "refcursor_composite_edit"
			run(fixture.Exec(`CREATE TYPE public.refcursor_composite_edit AS (id integer)`, 0))
			unchanged := [][]any{{"id", int64(23), int64(0)}}

			const collatedAdd = `ALTER TYPE public.refcursor_composite_edit ADD ATTRIBUTE collated `
			const noncollatableType = `pg_catalog._refcursor `
			wantCollation := fixture.Diagnostic{
				Code: "0A000", Message: "unsupported column type", Position: fixture.Position(len(collatedAdd) + 1),
			}
			if b.PG {
				wantCollation = fixture.Diagnostic{
					Code: "42804", Message: "collations are not supported by type refcursor[]",
					Position: fixture.Position(len(collatedAdd+noncollatableType) + 1),
				}
			}
			badCollation := fixture.ImplicitError(collatedAdd+noncollatableType+`COLLATE "C"`, wantCollation)
			badCollation.ErrorStage = "execute"
			for _, prepared := range []bool{false, true} {
				badCollation.Prepared = prepared
				run(badCollation)
				run(refcursorCompositeMembers(edited, unchanged))
			}

			const bracketRetype = `ALTER TYPE public.refcursor_composite_edit ALTER ATTRIBUTE id TYPE refcursor[]`
			retypeCollation := fixture.ImplicitError(bracketRetype+` COLLATE "C"`, fixture.Diagnostic{
				Code: "42804", Message: "collations are not supported by type refcursor[]", Position: fixture.Position(len(bracketRetype) + 2),
			})
			retypeCollation.ErrorStage = "execute"
			for _, prepared := range []bool{false, true} {
				retypeCollation.Prepared = prepared
				run(retypeCollation)
				run(refcursorCompositeMembers(edited, unchanged))
			}

			const bracketEdited = "refcursor_composite_bracket_edit"
			run(fixture.Exec(`CREATE TYPE public.refcursor_composite_bracket_edit AS (id integer)`, 0))
			const bareRetype = `ALTER TYPE public.refcursor_composite_bracket_edit ALTER ATTRIBUTE id TYPE refcursor[]`
			if b.PG {
				run(fixture.Prepared(fixture.Exec(bareRetype, 0)))
				run(refcursorCompositeMembers(bracketEdited, [][]any{{"id", int64(2201), int64(1)}}))
			} else {
				stmt, err := b.DB.PrepareContext(p.Ctx, bareRetype)
				if err != nil {
					t.Fatal(err)
				}
				defer stmt.Close()
				_, err = stmt.ExecContext(p.Ctx)
				var state interface{ SQLState() string }
				if err == nil || err.Error() != "invalid composite member" || errors.As(err, &state) {
					t.Fatalf("%s: got %T %v, want ordinary invalid composite member error", bareRetype, err, err)
				}
				run(refcursorCompositeMembers(bracketEdited, unchanged))
			}

			for _, tc := range []struct {
				prefix string
				rows   [][]any
			}{
				{"ALTER TYPE public.refcursor_composite_edit ADD ATTRIBUTE extra ", [][]any{{"id", int64(23), int64(0)}, {"extra", int64(2201), int64(0)}}},
				{"ALTER TYPE public.refcursor_composite_edit ALTER ATTRIBUTE id TYPE ", [][]any{{"id", int64(2201), int64(0)}, {"extra", int64(2201), int64(0)}}},
			} {
				query := tc.prefix + "pg_catalog._refcursor"
				if b.PG {
					run(fixture.Exec(query, 0))
					run(refcursorCompositeMembers(edited, tc.rows))
				} else {
					run(fixture.ImplicitError(query, fixture.Diagnostic{Code: "0A000", Message: "unsupported column type", Position: fixture.Position(len(tc.prefix) + 1)}))
					run(refcursorCompositeMembers(edited, unchanged))
				}
			}
		})
	}
}

func refcursorArrayMissingRelation(name string) fixture.Step {
	return fixture.Select(`SELECT to_regclass($1) IS NULL AS no_relation,
       to_regtype($1) IS NULL AS no_row_type, to_regtype($2) IS NULL AS no_array_type`,
		[]string{"no_relation", "no_row_type", "no_array_type"}, []string{"BOOL", "BOOL", "BOOL"},
		[][]any{{true, true, true}}, "public."+name, "public._"+name)
}

func refcursorArrayDomainCatalog(name string, dimensions int64) fixture.Step {
	return fixture.Select(`SELECT d.typname::text AS name, d.typtype::text AS kind,
       d.typbasetype::bigint AS base_oid, d.typndims, a.typname::text AS companion,
       a.typelem = d.oid AND a.oid <> d.oid AS reciprocal
FROM pg_catalog.pg_type d JOIN pg_catalog.pg_type a ON a.oid = d.typarray
WHERE d.oid = $1::regtype::oid AND a.oid = $2::regtype::oid`,
		[]string{"name", "kind", "base_oid", "typndims", "companion", "reciprocal"},
		[]string{"TEXT", "TEXT", "INT8", "INT4", "TEXT", "BOOL"},
		[][]any{{name, "d", int64(2201), dimensions, "_" + name, true}}, "public."+name, "public._"+name)
}

func refcursorCompositeMembers(name string, rows [][]any) fixture.Step {
	return fixture.Select(`SELECT a.attname::text AS name, a.atttypid::bigint AS type_oid, a.attndims
FROM pg_catalog.pg_attribute a JOIN pg_catalog.pg_class c ON c.oid = a.attrelid
WHERE c.oid = $1::regclass::oid AND c.relkind = 'c' AND a.attnum > 0 AND NOT a.attisdropped
ORDER BY a.attnum`,
		[]string{"name", "type_oid", "attndims"}, []string{"TEXT", "INT8", "INT2"}, rows, "public."+name)
}
