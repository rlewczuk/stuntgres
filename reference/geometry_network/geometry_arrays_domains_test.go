package reference_test

import (
	"errors"
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceGeometryCompanionArraysDomains(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			for _, typ := range geometryArrayTypes {
				t.Run(typ.scalar, func(t *testing.T) {
					run := func(s fixture.Step) {
						t.Helper()
						fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s)
					}
					bracket := "geom_domain_bracket_" + typ.scalar
					run(fixture.Exec("CREATE DOMAIN public."+bracket+" AS "+typ.scalar+"[]", 0))
					assertGeometryArrayDomain(run, bracket, typ.arrayOID, 1)

					direct := "geom_domain_direct_" + typ.scalar
					base := "_" + typ.scalar
					prefix := "CREATE DOMAIN public." + direct + " AS "
					if b.PG {
						run(fixture.Exec(prefix+base, 0))
						assertGeometryArrayDomain(run, direct, typ.arrayOID, 0)
						return
					}

					run(fixture.ImplicitError(prefix+base, fixture.Diagnostic{
						Code: "42804", Message: fmt.Sprintf(`"%s" is not a valid base type for a domain`, base),
						Position: fixture.Position(len(prefix) + 1),
					}))
					run(fixture.Select(`SELECT to_regtype($1) IS NULL AS no_domain, to_regtype($2) IS NULL AS no_companion`,
						[]string{"no_domain", "no_companion"}, []string{"BOOL", "BOOL"}, [][]any{{true, true}},
						"public."+direct, "public._"+direct))

					// Native publishes both bracket-domain identities for lookup, not storage.
					for _, tc := range []struct{ suffix, declaration string }{
						{"_value", bracket}, {"_elements", bracket + "[]"}, {"_alias", "_" + bracket},
					} {
						table := bracket + tc.suffix
						prefix := "CREATE TABLE public." + table + " (v "
						run(fixture.ImplicitError(prefix+tc.declaration+")", fixture.Diagnostic{
							Code: "0A000", Message: "unsupported column type", Position: fixture.Position(len(prefix) + 1),
						}))
						run(geometryArrayMissingTable(table))
					}
				})
			}
		})
	}
}

func TestReferenceGeometryCompanionArraysDomainRecipes(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			const (
				value        = `'{"(1,2)"}'`
				createName   = "geom_recipe_create"
				alterName    = "geom_recipe_alter"
				alter        = "ALTER DOMAIN public." + alterName
				domainOID    = "'public." + alterName + "'::regtype::oid"
				companionOID = "'public._" + alterName + "'::regtype::oid"
			)
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
			apply := func(query, nativeError string) {
				t.Helper()
				if b.PG {
					run(fixture.Exec(query, 0))
					return
				}
				_, err := b.DB.ExecContext(p.Ctx, query)
				var state interface{ SQLState() string }
				if err == nil || err.Error() != nativeError || errors.As(err, &state) {
					t.Fatalf("%s: got %T %v, want ordinary error %q", query, err, err, nativeError)
				}
			}
			recipe := func(name string, hasDefault, notNull bool) {
				t.Helper()
				run(fixture.Select(`SELECT typdefault IS NOT NULL AS has_default, typdefaultbin IS NOT NULL AS has_recipe, typnotnull
FROM pg_catalog.pg_type WHERE oid = 'public.`+name+`'::regtype::oid`,
					[]string{"has_default", "has_recipe", "typnotnull"}, []string{"BOOL", "BOOL", "BOOL"},
					[][]any{{hasDefault, hasDefault, notNull}}))
			}

			apply("CREATE DOMAIN public."+createName+" AS point[] DEFAULT "+value, "invalid input usage")
			if b.PG {
				assertGeometryArrayDomain(run, createName, 1017, 1)
				recipe(createName, true, false)
			} else {
				run(fixture.Select(`SELECT to_regtype($1) IS NULL AS no_domain, to_regtype($2) IS NULL AS no_companion`,
					[]string{"no_domain", "no_companion"}, []string{"BOOL", "BOOL"}, [][]any{{true, true}},
					"public."+createName, "public._"+createName))
			}

			run(fixture.Exec("CREATE DOMAIN public."+alterName+" AS point[]", 0))
			run(fixture.Exec(`CREATE TABLE public.geom_recipe_rows (p point[])`, 0))
			run(fixture.Exec(`INSERT INTO public.geom_recipe_rows VALUES (`+value+`)`, 1))
			types := []string{"_POINT"}
			stored := fixture.ArrayReferenceSelect(`SELECT p FROM public.geom_recipe_rows`,
				[]string{"p"}, types, types, [][]any{{`{"(1,2)"}`}}, b.PG)
			const pair = `SELECT ` + domainOID + `::bigint AS domain_id, ` + companionOID + `::bigint AS companion_id`
			var domainID, companionID int64
			if err := b.DB.QueryRowContext(p.Ctx, pair).Scan(&domainID, &companionID); err != nil {
				t.Fatal(err)
			}
			recipe(alterName, false, false)
			assertState := func(notNull bool, constraints [][]any) {
				t.Helper()
				run(fixture.Select(pair, []string{"domain_id", "companion_id"}, []string{"INT8", "INT8"}, [][]any{{domainID, companionID}}))
				recipe(alterName, b.PG, notNull)
				run(fixture.Select(`SELECT contype::text AS kind, convalidated, conbin IS NOT NULL AS has_check
FROM pg_catalog.pg_constraint WHERE contypid = `+domainOID+` ORDER BY contype`,
					[]string{"kind", "convalidated", "has_check"}, []string{"TEXT", "BOOL", "BOOL"}, constraints))
				run(stored)
			}

			apply(alter+" SET DEFAULT "+value, "invalid input usage")
			assertState(false, nil)
			apply(alter+" ADD CONSTRAINT geom_recipe_check CHECK (true)", "invalid domain descriptor")
			var constraints [][]any
			if b.PG {
				constraints = append(constraints, []any{"c", true, true})
			}
			assertState(false, constraints)
			apply(alter+" SET NOT NULL", "invalid domain descriptor")
			if b.PG {
				constraints = append(constraints, []any{"n", true, false})
			}
			assertState(b.PG, constraints)
			assertGeometryArrayDomain(run, alterName, 1017, 1)
			if !b.PG {
				const prefix = "CREATE TABLE public.geom_recipe_rejected (p "
				for _, declaration := range []string{alterName, "_" + alterName} {
					run(fixture.ImplicitError(prefix+declaration+")", fixture.Diagnostic{
						Code: "0A000", Message: "unsupported column type", Position: fixture.Position(len(prefix) + 1),
					}))
					run(geometryArrayMissingTable("geom_recipe_rejected"))
				}
			}
		})
	}
}

func TestReferenceGeometryCompanionArraysDeclarationBoundaries(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
			ordinaryError := func(query, want string) {
				t.Helper()
				_, err := b.DB.ExecContext(p.Ctx, query)
				var state interface{ SQLState() string }
				if err == nil || err.Error() != want || errors.As(err, &state) {
					t.Fatalf("%s: got %T %v, want ordinary error %q", query, err, err, want)
				}
			}

			for _, tc := range []struct {
				name, declaration     string
				memberOID, dimensions int64
			}{
				{"geom_composite_point", "point[]", 1017, 1},
				{"geom_composite_circle", "circle[]", 719, 1},
				{"geom_composite_direct", "_point", 1017, 0},
			} {
				name, companion := "public."+tc.name, "public._"+tc.name
				query := "CREATE TYPE " + name + " AS (v " + tc.declaration + ")"
				if !b.PG {
					if tc.declaration == "point[]" {
						ordinaryError(query, "invalid composite member")
					} else {
						run(fixture.ImplicitError(query, fixture.Diagnostic{
							Code: "0A000", Message: "unsupported column type",
						}))
					}
					run(geometryArrayMissingTable(tc.name))
					continue
				}

				run(fixture.Exec(query, 0))
				run(fixture.Select(`SELECT a.attname::text AS member_name, a.atttypid::bigint AS member_oid, a.attndims,
       c.relkind::text AS relation_kind, t.typtype::text AS type_kind,
       t.typrelid = c.oid AS owns_relation, ca.typelem = t.oid AND ca.oid <> t.oid AS owns_element
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid
JOIN pg_catalog.pg_type t ON t.oid = c.reltype
JOIN pg_catalog.pg_type ca ON ca.oid = t.typarray
WHERE c.oid = $1::regclass::oid AND t.oid = $2::regtype::oid AND ca.oid = $3::regtype::oid
  AND a.attnum > 0 AND NOT a.attisdropped`,
					[]string{"member_name", "member_oid", "attndims", "relation_kind", "type_kind", "owns_relation", "owns_element"},
					[]string{"TEXT", "INT8", "INT2", "TEXT", "TEXT", "BOOL", "BOOL"},
					[][]any{{"v", tc.memberOID, tc.dimensions, "c", "c", true, true}}, name, name, companion))
			}

			for _, tc := range []struct{ name, check string }{
				{"geom_domain_value", "VALUE IS NOT NULL"},
				{"geom_domain_true", "true"},
			} {
				domain, companion := "public."+tc.name, "public._"+tc.name
				constraint := tc.name + "_check"
				query := "CREATE DOMAIN " + domain + " AS point[] CONSTRAINT " + constraint + " CHECK (" + tc.check + ")"
				if !b.PG && tc.check == "VALUE IS NOT NULL" {
					ordinaryError(query, "stuntgres: invalid stored default properties")
					run(fixture.Select(`SELECT to_regtype($1) IS NULL AS no_domain, to_regtype($2) IS NULL AS no_companion`,
						[]string{"no_domain", "no_companion"}, []string{"BOOL", "BOOL"},
						[][]any{{true, true}}, domain, companion))
					continue
				}

				run(fixture.Exec(query, 0))
				assertGeometryArrayDomain(run, tc.name, 1017, 1)
				run(fixture.Select(`SELECT conname::text AS name, contype::text AS kind, convalidated, conbin IS NOT NULL AS has_check
FROM pg_catalog.pg_constraint WHERE contypid = `+fixture.ArrayReferenceQuote(domain)+`::regtype::oid`,
					[]string{"name", "kind", "convalidated", "has_check"}, []string{"TEXT", "TEXT", "BOOL", "BOOL"},
					[][]any{{constraint, "c", true, true}}))
			}
		})
	}
}

func assertGeometryArrayDomain(run func(fixture.Step), name string, baseOID uint32, dimensions int64) {
	domain := fixture.ArrayReferenceQuote("public." + name) + "::regtype::oid"
	companion := fixture.ArrayReferenceQuote("public._" + name) + "::regtype::oid"
	run(fixture.Select(`SELECT typname::text AS name, typtype::text AS kind, typbasetype::bigint AS base_oid, typndims,
       typarray = `+companion+` AS reciprocal
FROM pg_catalog.pg_type WHERE oid = `+domain,
		[]string{"name", "kind", "base_oid", "typndims", "reciprocal"},
		[]string{"TEXT", "TEXT", "INT8", "INT4", "BOOL"}, [][]any{{name, "d", int64(baseOID), dimensions, true}}))
	run(fixture.Select(`SELECT typname::text AS name, typtype::text AS kind,
       typelem = `+domain+` AS reciprocal, oid <> `+domain+` AS distinct_oid
FROM pg_catalog.pg_type WHERE oid = `+companion,
		[]string{"name", "kind", "reciprocal", "distinct_oid"}, []string{"TEXT", "TEXT", "BOOL", "BOOL"},
		[][]any{{"_" + name, "b", true, true}}))
}
