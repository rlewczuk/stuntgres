package reference_test

import (
	"bytes"
	"database/sql"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceTemporalKeyControls(t *testing.T) {
	fixture.ExclusionReferenceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		run := func(s fixture.Step) { fixture.ExclusionReferenceRun(t, p, b, b.DB, s) }
		run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
		run(fixture.Exec("CREATE TABLE tp(id int4, valid_at int4range, CONSTRAINT tp_pk PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
		run(fixture.Exec("CREATE TABLE tu(id int4, valid_at int4multirange, CONSTRAINT tu_uk UNIQUE(id, valid_at WITHOUT OVERLAPS) DEFERRABLE INITIALLY DEFERRED)", 0))
		run(fixture.Exec("INSERT INTO tp VALUES (1, '[1,3)'), (1, '[3,5)'), (2, '[2,4)')", 3))
		run(fixture.Exec("INSERT INTO tu VALUES (1, '{[1,3),[5,7)}'), (1, '{[3,5)}')", 2))

		metaStep := fixture.Select(
			`SELECT c.conname, c.contype, c.conperiod, pg_get_constraintdef(c.oid) AS def,
			        i.indisunique, i.indisprimary, i.indisexclusion,
			        (SELECT array_agg(o.oprname ORDER BY u.ord)::text FROM unnest(c.conexclop) WITH ORDINALITY AS u(opoid, ord) JOIN pg_operator o ON o.oid = u.opoid) AS ops
			 FROM pg_constraint c
			 JOIN pg_index i ON i.indexrelid = c.conindid
			 WHERE c.conname IN ('tp_pk', 'tu_uk')
			 ORDER BY c.conname`,
			[]string{"conname", "contype", "conperiod", "def", "indisunique", "indisprimary", "indisexclusion", "ops"},
			[]string{"NAME", "CHAR", "BOOL", "TEXT", "BOOL", "BOOL", "BOOL", "TEXT"},
			[][]any{
				{"tp_pk", "p", true, "PRIMARY KEY (id, valid_at WITHOUT OVERLAPS)", true, true, true, "{=,&&}"},
				{"tu_uk", "u", true, "UNIQUE (id, valid_at WITHOUT OVERLAPS) DEFERRABLE INITIALLY DEFERRED", true, false, true, "{=,&&}"},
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

		if b.PG {
			return
		}

		// Native Dump -> Reset -> Restore roundtrip.
		var dump bytes.Buffer
		if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(dump.String(), "WITHOUT OVERLAPS") {
			t.Fatalf("dump missing WITHOUT OVERLAPS: %s", dump.String())
		}
		if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
			t.Fatal(err)
		}
		if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump.Bytes())); err != nil {
			t.Fatal(err)
		}
		var redump bytes.Buffer
		if err := stuntgres.Dump(p.Ctx, p.Native, &redump); err != nil {
			t.Fatal(err)
		}
		if redump.String() != dump.String() {
			t.Fatalf("temporal key redump changed:\n%s\nwant:\n%s", redump.String(), dump.String())
		}

		run(metaStep)
		run(tpRows)
		run(fixture.ErrorDiagnostic("INSERT INTO tp VALUES (1, '[2,4)')",
			fixture.ExclusionReferenceConflict("tp", "tp_pk", "id, valid_at", "1, [2,4)", "1, [1,3)")))
		run(fixture.ErrorDiagnostic("INSERT INTO tp VALUES (1, 'empty')", temporalKeyEmptyDiagnostic("valid_at", "tp")))
		run(fixture.ErrorDiagnostic("INSERT INTO tp VALUES (NULL, '[6,8)')", fixture.PrimaryKeyReferenceNull("tp", "id", "null, [6,8)")))
		run(fixture.ErrorDiagnostic("INSERT INTO tu VALUES (1, '{[4,6)}')",
			fixture.ExclusionReferenceConflict("tu", "tu_uk", "id, valid_at", "1, {[4,6)}", "1, {[1,3),[5,7)}")))
		run(fixture.ErrorDiagnostic("INSERT INTO tu VALUES (1, '{}')", temporalKeyEmptyDiagnostic("valid_at", "tu")))
		run(fixture.Exec("INSERT INTO tp VALUES (1, '[5,7)')", 1))

		// Restore into an independent fresh engine.
		freshDriver := stuntgres.NewDriver()
		freshConn, err := freshDriver.OpenConnector("temporal_fresh")
		if err != nil {
			t.Fatal(err)
		}
		freshDB := sql.OpenDB(freshConn)
		defer freshDB.Close()
		if err := stuntgres.Restore(p.Ctx, freshDB, bytes.NewReader(dump.Bytes())); err != nil {
			t.Fatal(err)
		}
		fixture.ExclusionReferenceRun(t, p, b, freshDB, metaStep)
		fixture.ExclusionReferenceRun(t, p, b, freshDB, tpRows)
		fixture.ExclusionReferenceRun(t, p, b, freshDB, fixture.ErrorDiagnostic("INSERT INTO tp VALUES (1, '[2,4)')",
			fixture.ExclusionReferenceConflict("tp", "tp_pk", "id, valid_at", "1, [2,4)", "1, [1,3)")))

		// Failed Restore (overlapping or empty row injected) must not partially publish.
		var beforeFail bytes.Buffer
		if err := stuntgres.Dump(p.Ctx, p.Native, &beforeFail); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			suffix string
			want   fixture.Diagnostic
		}{
			{
				suffix: "\nINSERT INTO public.tp VALUES (1, '[2,4)');\n",
				want:   fixture.ExclusionReferenceConflict("tp", "tp_pk", "id, valid_at", "1, [2,4)", "1, [1,3)"),
			},
			{
				suffix: "\nINSERT INTO public.tp VALUES (9, 'empty');\n",
				want:   temporalKeyEmptyDiagnostic("valid_at", "tp"),
			},
		} {
			err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(dump.String()+tc.suffix))
			fixture.AssertDiagnostic(t, err, &tc.want)
			var afterFail bytes.Buffer
			if err := stuntgres.Dump(p.Ctx, p.Native, &afterFail); err != nil {
				t.Fatal(err)
			}
			if afterFail.String() != beforeFail.String() {
				t.Fatal("failed Restore mutated destination state")
			}
		}
	})
}
