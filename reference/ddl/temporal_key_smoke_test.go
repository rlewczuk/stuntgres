package reference_test

import (
	"bytes"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceTemporalKeyFeatureSmoke(t *testing.T) {
	fixture.ExclusionReferenceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		run := func(s fixture.Step) { fixture.ExclusionReferenceRun(t, p, b, b.DB, s) }
		run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
		run(fixture.Exec("CREATE TABLE tp(id int4, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
		run(fixture.Exec("CREATE TABLE tu(id int4, valid_at int4multirange, UNIQUE(id, valid_at WITHOUT OVERLAPS))", 0))

		// Adjacent periods coexist; different id overlaps freely; overlapping same id fails 23P01 atomically.
		run(fixture.Exec("INSERT INTO tp VALUES (1, '[1,3)'), (1, '[3,5)'), (2, '[2,4)')", 3))
		overlapPK := fixture.ExclusionReferenceConflict("tp", "tp_pkey", "id, valid_at", "1, [2,4)", "1, [1,3)")
		run(fixture.ErrorDiagnostic("INSERT INTO tp VALUES (9, '[1,2)'), (1, '[2,4)')", overlapPK))

		// Empty period fails 23514; NULL PK fails 23502.
		emptyPK := temporalKeyEmptyDiagnostic("valid_at", "tp")
		run(fixture.ErrorDiagnostic("INSERT INTO tp VALUES (1, 'empty')", emptyPK))
		run(fixture.ErrorDiagnostic("INSERT INTO tp VALUES (NULL, '[6,8)')", fixture.PrimaryKeyReferenceNull("tp", "id", "null, [6,8)")))

		// Multirange temporal UNIQUE.
		run(fixture.Exec("INSERT INTO tu VALUES (1, '{[1,3),[5,7)}'), (1, '{[3,5)}')", 2))
		run(fixture.ErrorDiagnostic("INSERT INTO tu VALUES (1, '{[4,6)}')",
			fixture.ExclusionReferenceConflict("tu", "tu_id_valid_at_key", "id, valid_at", "1, {[4,6)}", "1, {[1,3),[5,7)}")))
		run(fixture.ErrorDiagnostic("INSERT INTO tu VALUES (1, '{}')", temporalKeyEmptyDiagnostic("valid_at", "tu")))

		// Catalog metadata & deparsing.
		metaStep := fixture.Select(
			`SELECT c.conname, c.conperiod, pg_get_constraintdef(c.oid) AS def,
			        i.indisunique, i.indisprimary, i.indisexclusion,
			        (SELECT array_agg(o.oprname ORDER BY u.ord)::text FROM unnest(c.conexclop) WITH ORDINALITY AS u(opoid, ord) JOIN pg_operator o ON o.oid = u.opoid) AS ops
			 FROM pg_constraint c
			 JOIN pg_index i ON i.indexrelid = c.conindid
			 WHERE c.conname IN ('tp_pkey', 'tu_id_valid_at_key')
			 ORDER BY c.conname`,
			[]string{"conname", "conperiod", "def", "indisunique", "indisprimary", "indisexclusion", "ops"},
			[]string{"NAME", "BOOL", "TEXT", "BOOL", "BOOL", "BOOL", "TEXT"},
			[][]any{
				{"tp_pkey", true, "PRIMARY KEY (id, valid_at WITHOUT OVERLAPS)", true, true, true, "{=,&&}"},
				{"tu_id_valid_at_key", true, "UNIQUE (id, valid_at WITHOUT OVERLAPS)", true, false, true, "{=,&&}"},
			},
		)
		tpRows := fixture.Select(
			"SELECT id, valid_at FROM tp ORDER BY id, lower(valid_at)",
			[]string{"id", "valid_at"},
			[]string{"INT4", "INT4RANGE"},
			[][]any{{int64(1), "[1,3)"}, {int64(1), "[3,5)"}, {int64(2), "[2,4)"}},
		)
		run(metaStep)
		run(tpRows)

		if !b.PG {
			var dump bytes.Buffer
			if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
				t.Fatal(err)
			}
			if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
				t.Fatal(err)
			}
			if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump.Bytes())); err != nil {
				t.Fatal(err)
			}
			run(metaStep)
			run(tpRows)
			run(fixture.ErrorDiagnostic("INSERT INTO tp VALUES (1, '[2,4)')", overlapPK))
			run(fixture.ErrorDiagnostic("INSERT INTO tp VALUES (1, 'empty')", emptyPK))
		}
	})
}
