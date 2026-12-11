package reference_test

import (
	"bytes"
	"database/sql"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceValueSizeFeatureSmoke(t *testing.T) {
	p := fixture.NewScenario(t)

	// 1. Scalar (4, NULL, NULL), UNKNOWN 'abc' -> 4 vs 'abc'::text -> 7, typed NULL metadata.
	for _, tc := range []struct {
		expr string
		size any
	}{
		{"1::integer", int64(4)},
		{"'abc'", int64(4)},
		{"'abc'::text", int64(7)},
		{"NULL::text", nil},
		{"NULL", nil},
	} {
		s := valueSizeTriple(tc.expr, tc.size)
		p.Step(t, s)
		p.Step(t, fixture.Prepared(s))
	}

	// 2. Stored 'abc' -> 4 vs concat -> 7, text/bytea 126/127 -> 127/131, NULL inspectors.
	p.Step(t, fixture.Exec("CREATE TABLE vs_smoke(id integer, t text, b bytea)", 0))
	p.Step(t, fixture.Prepared(fixture.Exec("INSERT INTO vs_smoke VALUES($1::integer, $2::text, $3::bytea)", 1, 1, "abc", []byte("abc"))))
	p.Step(t, fixture.Prepared(fixture.Exec("INSERT INTO vs_smoke VALUES($1::integer, $2::text, $3::bytea)", 1, 2, strings.Repeat("a", 126), []byte(strings.Repeat("a", 126)))))
	p.Step(t, fixture.Prepared(fixture.Exec("INSERT INTO vs_smoke VALUES($1::integer, $2::text, $3::bytea)", 1, 3, strings.Repeat("a", 127), []byte(strings.Repeat("a", 127)))))
	p.Step(t, fixture.Exec("ALTER TABLE vs_smoke ALTER COLUMN t SET STORAGE PLAIN", 0))
	p.Step(t, fixture.Prepared(fixture.Exec("INSERT INTO vs_smoke VALUES($1::integer, $2::text, $3::bytea)", 1, 4, "abc", []byte("abc"))))
	p.Step(t, fixture.Exec("UPDATE vs_smoke SET t = t || '' WHERE id=4", 1))
	p.Step(t, fixture.Exec("ALTER TABLE vs_smoke ALTER COLUMN t SET STORAGE EXTENDED", 0))
	p.Step(t, fixture.Exec("CREATE VIEW vs_smoke_v AS SELECT id, pg_column_size(t) AS ts, pg_column_size(b) AS bs, pg_column_compression(t) AS comp, pg_column_toast_chunk_id(b) AS chunk FROM vs_smoke", 0))

	viewStep := fixture.Select(
		"SELECT id, ts, bs, comp, chunk FROM vs_smoke_v ORDER BY id",
		[]string{"id", "ts", "bs", "comp", "chunk"},
		[]string{"INT4", "INT4", "INT4", "TEXT", "OID"},
		[][]any{
			{int64(1), int64(4), int64(4), nil, nil},
			{int64(2), int64(127), int64(127), nil, nil},
			{int64(3), int64(131), int64(131), nil, nil},
			{int64(4), int64(7), int64(4), nil, nil},
		},
	)
	p.Step(t, viewStep)
	p.Step(t, fixture.Prepared(viewStep))
	p.Step(t, fixture.Select("SELECT pg_column_size(t || '') AS n FROM vs_smoke WHERE id=1", []string{"n"}, []string{"INT4"}, [][]any{{int64(7)}}))

	// 3. Held statement changing inputs (value -> NULL -> value).
	for _, b := range p.Backends() {
		t.Run(b.Name+"/held", func(t *testing.T) {
			q := "SELECT pg_column_size($1::text) AS n, pg_column_compression($1::text) AS c, pg_column_toast_chunk_id($1::text) AS k"
			stmt, err := b.DB.PrepareContext(p.Ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close()
			held := fixture.HeldStatement{Executor: b.DB, Statement: stmt, SQL: q}
			for _, tc := range []struct {
				in   any
				size any
			}{
				{"abc", int64(7)},
				{nil, nil},
				{"", int64(4)},
			} {
				fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Select(q, []string{"n", "c", "k"}, []string{"INT4", "TEXT", "OID"}, [][]any{{tc.size, nil, nil}}, tc.in))
			}
		})
	}

	// 4. Complete 42883 diagnostic.
	diag := fixture.ImplicitError("SELECT pg_column_size()", fixture.Diagnostic{
		Code:     "42883",
		Message:  "function pg_column_size() does not exist",
		Hint:     "No function matches the given name and argument types. You might need to add explicit type casts.",
		Position: fixture.Position(8),
	})
	diag.SelectRows = true
	p.Step(t, diag)
	diagPrep := diag
	diagPrep.Prepared = true
	diagPrep.ErrorStage = "prepare"
	p.Step(t, diagPrep)

	// 5. Native fresh-Driver Dump/Restore retains historical 4 and 7 forms and nonempty view.
	var dump bytes.Buffer
	if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
		t.Fatal("dump", err)
	}
	freshConnector, err := stuntgres.NewDriver().OpenConnector(t.Name() + "-destination")
	if err != nil {
		t.Fatal(err)
	}
	fresh := sql.OpenDB(freshConnector)
	defer fresh.Close()
	freshRecorded, freshRec := fixture.RecordedNativePool(t, freshConnector)
	if err := stuntgres.Restore(p.Ctx, fresh, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal("restore", err)
	}
	fixture.RunStep(t, p.Ctx, freshRecorded, freshRec, viewStep)
	fixture.RunStep(t, p.Ctx, freshRecorded, freshRec, fixture.Prepared(viewStep))
}
