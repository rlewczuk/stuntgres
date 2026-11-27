package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceFTSTsvectorArrayIndexConstraints(t *testing.T) {
	ftsTypesScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		run := func(s fixture.Step) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s)
		}
		indexDDL := func(query string) fixture.Step {
			if b.PG {
				return fixture.Exec(query, 0)
			}
			step := fixture.ImplicitError(query, fixture.Diagnostic{Code: "0A000", Message: "index operator class is unsupported"})
			step.ErrorStage = "execute"
			return step
		}
		type relation struct{ oid, locator int64 }
		const classRows = `FROM pg_catalog.pg_class WHERE relnamespace = 'public'::regnamespace AND relname = $1`
		readRelation := func(name, kind string) relation {
			t.Helper()
			var r relation
			var gotKind string
			err := b.DB.QueryRowContext(p.Ctx, `SELECT oid::bigint, relfilenode::bigint, relkind::text `+classRows, name).Scan(&r.oid, &r.locator, &gotKind)
			if err != nil || r.oid <= 0 || r.locator <= 0 || gotKind != kind {
				t.Fatalf("%s: relation=%+v kind=%q, want live kind %q: %v", name, r, gotKind, kind, err)
			}
			return r
		}
		checkIndexes := func(parent int64, rows [][]any) {
			t.Helper()
			run(fixture.Select(`SELECT indexrelid::bigint AS index_oid, indisunique, indisvalid, indisready, indislive
FROM pg_catalog.pg_index WHERE indrelid = $1::oid`,
				[]string{"index_oid", "indisunique", "indisvalid", "indisready", "indislive"}, []string{"INT8", "BOOL", "BOOL", "BOOL", "BOOL"}, rows, parent))
		}
		checkType := func(rel, typeOID int64) {
			t.Helper()
			run(fixture.Select(`SELECT atttypid::bigint AS type_oid FROM pg_catalog.pg_attribute
WHERE attrelid = $1::oid AND attnum = 1 AND NOT attisdropped`,
				[]string{"type_oid"}, []string{"INT8"}, [][]any{{typeOID}}, rel))
		}

		// Empty tables distinguish admission from failures during key comparison.
		const uniqueName = "fts_array_unique_key"
		run(fixture.Exec(`CREATE TABLE public.fts_array_unique (vectors tsvector[])`, 0))
		uniqueTable := readRelation("fts_array_unique", "r")
		run(fixture.Prepared(indexDDL(`ALTER TABLE public.fts_array_unique ADD CONSTRAINT fts_array_unique_key UNIQUE (vectors)`)))
		var constraints, indexes [][]any
		if b.PG {
			backing := readRelation(uniqueName, "i")
			constraints = [][]any{{uniqueName, "u", backing.oid}}
			indexes = [][]any{{backing.oid, true, true, true, true}}
		} else {
			run(fixture.Select(`SELECT oid::bigint AS relation_oid `+classRows,
				[]string{"relation_oid"}, []string{"INT8"}, nil, uniqueName))
			if got := readRelation("fts_array_unique", "r"); got != uniqueTable {
				t.Fatalf("UNIQUE refusal changed table: before=%+v after=%+v", uniqueTable, got)
			}
		}
		run(fixture.Select(`SELECT conname::text AS name, contype::text AS kind, conindid::bigint AS index_oid
FROM pg_catalog.pg_constraint WHERE conrelid = $1::oid`,
			[]string{"name", "kind", "index_oid"}, []string{"TEXT", "TEXT", "INT8"}, constraints, uniqueTable.oid))
		checkIndexes(uniqueTable.oid, indexes)

		const rewriteTable, rewriteIndex = "fts_array_rewrite", "fts_array_rewrite_idx"
		run(fixture.Exec(`CREATE TABLE public.fts_array_rewrite (vectors integer)`, 0))
		run(fixture.Exec(`CREATE INDEX fts_array_rewrite_idx ON public.fts_array_rewrite (vectors)`, 0))
		beforeTable, beforeIndex := readRelation(rewriteTable, "r"), readRelation(rewriteIndex, "i")
		checkType(beforeTable.oid, 23)
		checkType(beforeIndex.oid, 23)
		checkIndexes(beforeTable.oid, [][]any{{beforeIndex.oid, false, true, true, true}})

		run(indexDDL(`ALTER TABLE public.fts_array_rewrite ALTER COLUMN vectors TYPE tsvector[] USING '{}'::tsvector[]`))
		afterTable, afterIndex := readRelation(rewriteTable, "r"), readRelation(rewriteIndex, "i")
		wantType := int64(23)
		if b.PG {
			wantType = 3643
			if afterTable.oid != beforeTable.oid || afterIndex.oid == beforeIndex.oid {
				t.Fatalf("TYPE must retain the table and replace its index: table %d -> %d, index %d -> %d",
					beforeTable.oid, afterTable.oid, beforeIndex.oid, afterIndex.oid)
			}
			run(fixture.Select(`SELECT oid::bigint AS relation_oid FROM pg_catalog.pg_class WHERE oid = $1::oid`,
				[]string{"relation_oid"}, []string{"INT8"}, nil, beforeIndex.oid))
		} else if afterTable != beforeTable || afterIndex != beforeIndex {
			t.Fatalf("TYPE refusal changed table or index: table %+v -> %+v, index %+v -> %+v",
				beforeTable, afterTable, beforeIndex, afterIndex)
		}
		checkType(afterTable.oid, wantType)
		checkType(afterIndex.oid, wantType)
		checkIndexes(afterTable.oid, [][]any{{afterIndex.oid, false, true, true, true}})
	})
}
