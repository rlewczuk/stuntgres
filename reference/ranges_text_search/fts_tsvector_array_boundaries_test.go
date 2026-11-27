package reference_test

import (
	"database/sql"
	"errors"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceFTSTsvectorArrayDeclarationBoundaries(t *testing.T) {
	ftsTypesScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		run := func(s fixture.Step) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s)
		}
		const domain = "fts_vector_array_domain"
		const constantCheck = "fts_vector_array_constant_check"
		run(fixture.Exec(`CREATE DOMAIN public.`+domain+` AS tsvector[] CONSTRAINT `+constantCheck+` CHECK (true)`, 0))
		for _, step := range ftsTsvectorArrayDomainCatalog(domain, 1) {
			run(step)
		}
		run(ftsTsvectorArrayDomainCheck(domain, constantCheck, true))

		const domainTable = `CREATE TABLE public.fts_vector_array_domain_column (vectors `
		const domainColumn = domainTable + `public.fts_vector_array_domain)`
		const directDomain = `CREATE DOMAIN public.fts_vector_array_direct_domain AS `
		const directDomainDDL = directDomain + `pg_catalog._tsvector`
		if b.PG {
			run(fixture.Exec(domainColumn, 0))
			run(fixture.Select(`SELECT atttypid = 'public.fts_vector_array_domain'::regtype::oid AS uses_domain
FROM pg_catalog.pg_attribute
WHERE attrelid = 'public.fts_vector_array_domain_column'::regclass::oid AND attnum = 1 AND NOT attisdropped`,
				[]string{"uses_domain"}, []string{"BOOL"}, [][]any{{true}}))
			run(fixture.Exec(directDomainDDL, 0))
			for _, step := range ftsTsvectorArrayDomainCatalog("fts_vector_array_direct_domain", 0) {
				run(step)
			}
		} else {
			// The bracket domain remains a catalog identity, not an executable column type.
			run(fixture.ImplicitError(domainColumn, fixture.Diagnostic{
				Code: "0A000", Message: "unsupported column type", Position: fixture.Position(len(domainTable) + 1),
			}))
			run(ftsTsvectorArrayAbsent("fts_vector_array_domain_column"))
			run(fixture.ImplicitError(directDomainDDL, fixture.Diagnostic{
				Code: "42804", Message: `"_tsvector" is not a valid base type for a domain`, Position: fixture.Position(len(directDomain) + 1),
			}))
			run(ftsTsvectorArrayAbsent("fts_vector_array_direct_domain"))
		}

		defaultDDL := `ALTER DOMAIN public.fts_vector_array_domain SET DEFAULT '{}'::pg_catalog._tsvector`
		defaultStep := fixture.ImplicitError(defaultDDL, fixture.Diagnostic{Code: "0A000", Message: "unsupported column type"})
		if b.PG {
			defaultStep = fixture.Exec(defaultDDL, 0)
		}
		run(fixture.Prepared(defaultStep))
		run(fixture.Select(`SELECT typdefault IS NOT NULL AS has_default, typdefaultbin IS NOT NULL AS has_recipe
FROM pg_catalog.pg_type WHERE oid = 'public.fts_vector_array_domain'::regtype::oid`,
			[]string{"has_default", "has_recipe"}, []string{"BOOL", "BOOL"}, [][]any{{b.PG, b.PG}}))

		const castDomain = "fts_vector_array_cast_domain"
		const castCheck = "fts_vector_array_cast_check"
		const castDDL = `CREATE DOMAIN public.` + castDomain + ` AS tsvector[]
CONSTRAINT ` + castCheck + ` CHECK ('{}'::pg_catalog._tsvector IS NOT NULL)`
		if b.PG {
			run(fixture.Exec(castDDL, 0))
			for _, step := range ftsTsvectorArrayDomainCatalog(castDomain, 1) {
				run(step)
			}
		} else {
			run(fixture.ImplicitError(castDDL, fixture.Diagnostic{Code: "0A000", Message: "unsupported column type"}))
			run(ftsTsvectorArrayAbsent(castDomain))
		}
		run(ftsTsvectorArrayDomainCheck(castDomain, castCheck, b.PG))

		for _, tc := range []struct {
			name, typ  string
			dimensions int64
		}{
			{"fts_vector_array_bracket_member", "tsvector[]", 1},
			{"fts_vector_array_direct_member", "pg_catalog._tsvector", 0},
		} {
			ddl := "CREATE TYPE public." + tc.name + " AS (vectors " + tc.typ + ")"
			if b.PG {
				run(fixture.Exec(ddl, 0))
				run(ftsTsvectorArrayAttribute(tc.name, 1, tc.dimensions))
			} else if tc.dimensions == 1 {
				// Bracket spelling used to reach the private row-type check.
				ftsTsvectorArrayInvalidMember(t, p, b, ddl, false)
				run(ftsTsvectorArrayAbsent(tc.name))
			} else {
				// Direct spelling is rejected by CREATE TYPE's type lookup.
				run(fixture.ImplicitError(ddl, fixture.Diagnostic{Code: "0A000", Message: "unsupported column type"}))
				run(ftsTsvectorArrayAbsent(tc.name))
			}
		}

		const composite = `public.fts_vector_array_edit_member`
		run(fixture.Exec(`CREATE TYPE `+composite+` AS (vectors integer)`, 0))
		attributes := func(rows ...[]any) fixture.Step {
			return fixture.Select(`SELECT attname::text AS name, attnum, atttypid::bigint AS type_oid,
       attndims, attlen, atttypmod, attisdropped
FROM pg_catalog.pg_attribute WHERE attrelid = $1::regclass::oid AND attnum > 0 ORDER BY attnum`,
				[]string{"name", "attnum", "type_oid", "attndims", "attlen", "atttypmod", "attisdropped"},
				[]string{"TEXT", "INT2", "INT8", "INT2", "INT2", "INT4", "BOOL"}, rows, composite)
		}
		original := []any{"vectors", int64(1), int64(23), int64(0), int64(4), int64(-1), false}
		run(attributes(original))
		const retype = `ALTER TYPE ` + composite + ` ALTER ATTRIBUTE vectors TYPE tsvector[]`
		retyped := []any{"vectors", int64(1), int64(3643), int64(1), int64(-1), int64(-1), false}
		if b.PG {
			run(fixture.Prepared(fixture.Exec(retype, 0)))
			run(attributes(retyped))
		} else {
			for _, prepared := range []bool{false, true} {
				ftsTsvectorArrayInvalidMember(t, p, b, retype, prepared)
				run(attributes(original))
			}
		}

		const directAdd = `ALTER TYPE ` + composite + ` ADD ATTRIBUTE direct_vectors `
		const bracketAdd = `ALTER TYPE ` + composite + ` ADD ATTRIBUTE bracket_vectors tsvector[]`
		if b.PG {
			run(fixture.Exec(directAdd+`_tsvector`, 0))
			direct := []any{"direct_vectors", int64(2), int64(3643), int64(0), int64(-1), int64(-1), false}
			run(attributes(retyped, direct))
			run(fixture.Exec(bracketAdd, 0))
			bracket := []any{"bracket_vectors", int64(3), int64(3643), int64(1), int64(-1), int64(-1), false}
			run(attributes(retyped, direct, bracket))
		} else {
			run(fixture.ImplicitError(directAdd+`_tsvector`, fixture.Diagnostic{
				Code: "0A000", Message: "unsupported column type", Position: fixture.Position(len(directAdd) + 1),
			}))
			run(attributes(original))
			ftsTsvectorArrayInvalidMember(t, p, b, bracketAdd, false)
			run(attributes(original))
		}
	})
}

func ftsTsvectorArrayInvalidMember(t *testing.T, p *fixture.Pair, b fixture.Backend, query string, prepared bool) {
	t.Helper()
	var result sql.Result
	var err error
	if prepared {
		stmt, prepareErr := b.DB.PrepareContext(p.Ctx, query)
		if prepareErr != nil {
			t.Fatalf("prepare %s: %v", query, prepareErr)
		}
		defer stmt.Close()
		result, err = stmt.ExecContext(p.Ctx)
	} else {
		result, err = b.DB.ExecContext(p.Ctx, query)
	}
	var state interface{ SQLState() string }
	if result != nil || err == nil || err.Error() != "invalid composite member" || errors.As(err, &state) {
		t.Fatalf("execute %s (prepared=%t): result=%v, got %T %v, want ordinary invalid composite member error", query, prepared, result, err, err)
	}
}

func ftsTsvectorArrayDomainCatalog(name string, dimensions int64) []fixture.Step {
	domain, companion := "public."+name, "public._"+name
	return []fixture.Step{
		fixture.Select(`SELECT typtype::text AS kind, typbasetype::bigint AS base_oid, typndims,
       typarray = $2::regtype::oid AND typarray <> oid AS companion
FROM pg_catalog.pg_type WHERE oid = $1::regtype::oid`,
			[]string{"kind", "base_oid", "typndims", "companion"}, []string{"TEXT", "INT8", "INT4", "BOOL"},
			[][]any{{"d", int64(3643), dimensions, true}}, domain, companion),
		fixture.Select(`SELECT typelem = $1::regtype::oid AS reciprocal
FROM pg_catalog.pg_type WHERE oid = $2::regtype::oid`,
			[]string{"reciprocal"}, []string{"BOOL"}, [][]any{{true}}, domain, companion),
	}
}

func ftsTsvectorArrayDomainCheck(domain, name string, published bool) fixture.Step {
	var rows [][]any
	if published {
		rows = [][]any{{true, name, true, "c", false, false, true, true, int64(0), true,
			int64(0), int64(0), int64(0), " ", " ", " ", true, int64(0), false, false,
			nil, nil, nil, nil, nil, nil, nil, true}}
	}
	// Look up by name alone so a rejected recipe cannot hide under a different owner.
	return fixture.Select(`SELECT oid::bigint > 0 AS has_oid, conname::text AS name,
       connamespace = 'public'::regnamespace::oid AS in_public, contype,
       condeferrable, condeferred, conenforced, convalidated, conrelid::bigint AS relation_oid,
       contypid = to_regtype($1)::oid AS on_domain, conindid::bigint AS index_oid,
       conparentid::bigint AS parent_oid, confrelid::bigint AS referenced_relation_oid,
       confupdtype, confdeltype, confmatchtype, conislocal, coninhcount, connoinherit,
       conperiod, conkey, confkey, conpfeqop, conppeqop, conffeqop, confdelsetcols, conexclop,
       conbin IS NOT NULL AS has_recipe
FROM pg_catalog.pg_constraint WHERE conname::text = $2`,
		[]string{"has_oid", "name", "in_public", "contype", "condeferrable", "condeferred", "conenforced", "convalidated", "relation_oid",
			"on_domain", "index_oid", "parent_oid", "referenced_relation_oid", "confupdtype", "confdeltype", "confmatchtype",
			"conislocal", "coninhcount", "connoinherit", "conperiod", "conkey", "confkey", "conpfeqop", "conppeqop", "conffeqop",
			"confdelsetcols", "conexclop", "has_recipe"},
		[]string{"BOOL", "TEXT", "BOOL", "CHAR", "BOOL", "BOOL", "BOOL", "BOOL", "INT8", "BOOL", "INT8", "INT8", "INT8",
			"CHAR", "CHAR", "CHAR", "BOOL", "INT2", "BOOL", "BOOL", "_INT2", "_INT2", "_OID", "_OID", "_OID", "_INT2", "_OID", "BOOL"},
		rows, "public."+domain, name)
}

func TestReferenceFTSTsvectorArrayIndexBoundaries(t *testing.T) {
	ftsTypesScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		run := func(s fixture.Step) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s)
		}
		run(fixture.Exec(ftsTsvectorArrayDDL, 0))
		for _, tc := range []struct{ name, method string }{
			{"fts_vector_array_btree", ""},
			{"fts_vector_array_gin", " USING gin"},
		} {
			ddl := "CREATE INDEX " + tc.name + " ON public.fts_vector_arrays" + tc.method + " (vectors)"
			qualified := "public." + tc.name
			if b.PG {
				run(fixture.Exec(ddl, 0))
				run(fixture.Select(`SELECT indisvalid FROM pg_catalog.pg_index
WHERE indrelid = 'public.fts_vector_arrays'::regclass::oid AND indexrelid = $1::regclass::oid`,
					[]string{"indisvalid"}, []string{"BOOL"}, [][]any{{true}}, qualified))
				run(fixture.Exec("DROP INDEX "+qualified, 0))
			} else {
				run(fixture.ImplicitError(ddl, fixture.Diagnostic{Code: "0A000", Message: "index operator class is unsupported"}))
			}
			run(fixture.Select(`SELECT to_regclass($1) IS NULL AS no_index`,
				[]string{"no_index"}, []string{"BOOL"}, [][]any{{true}}, qualified))
			run(fixture.Select(`SELECT indexrelid::bigint AS index_oid FROM pg_catalog.pg_index
WHERE indrelid = 'public.fts_vector_arrays'::regclass::oid`, []string{"index_oid"}, []string{"INT8"}, nil))
		}
	})
}
