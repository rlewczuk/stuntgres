package reference_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceValueSizeMetadata(t *testing.T) {
	p := fixture.NewScenario(t)
	p.Step(t, fixture.Exec("CREATE TABLE value_size_meta(id integer, t text)", 0))
	p.Step(t, fixture.Exec("INSERT INTO value_size_meta VALUES(1, 'abc')", 1))
	p.Step(t, fixture.Exec("CREATE VIEW value_size_meta_v AS SELECT id, pg_column_size(t) AS n, pg_column_compression(t) AS c, pg_column_toast_chunk_id(t) AS k FROM value_size_meta", 0))

	// Catalog pg_proc identities, formal "any" (2276), results (23/25/26), strict/stable/parallel-safe.
	procStep := fixture.Select(
		"SELECT oid::integer, proname, proargtypes::text, prorettype::integer, proisstrict, provolatile, proparallel FROM pg_proc WHERE oid IN (1269, 2121, 6316) ORDER BY oid",
		[]string{"oid", "proname", "proargtypes", "prorettype", "proisstrict", "provolatile", "proparallel"},
		[]string{"INT4", "NAME", "TEXT", "INT4", "BOOL", "CHAR", "CHAR"},
		[][]any{
			{int64(1269), "pg_column_size", "2276", int64(23), true, "s", "s"},
			{int64(2121), "pg_column_compression", "2276", int64(25), true, "s", "s"},
			{int64(6316), "pg_column_toast_chunk_id", "2276", int64(26), true, "s", "s"},
		},
	)
	p.Step(t, procStep)
	p.Step(t, fixture.Prepared(procStep))

	// Default column names, aliases, qualified calls, NULL/value, WHERE FALSE, LIMIT 0, and stored view.
	for _, s := range []fixture.Step{
		fixture.Select(
			"SELECT pg_column_size(1::integer), pg_column_compression(1::integer), pg_column_toast_chunk_id(1::integer)",
			[]string{"pg_column_size", "pg_column_compression", "pg_column_toast_chunk_id"},
			[]string{"INT4", "TEXT", "OID"},
			[][]any{{int64(4), nil, nil}},
		),
		fixture.Select(
			"SELECT pg_catalog.pg_column_size(NULL::text) AS sz, pg_catalog.pg_column_compression(NULL::text) AS comp, pg_catalog.pg_column_toast_chunk_id(NULL::text) AS chunk",
			[]string{"sz", "comp", "chunk"},
			[]string{"INT4", "TEXT", "OID"},
			[][]any{{nil, nil, nil}},
		),
		fixture.Select(
			"SELECT pg_column_size(t) AS n, pg_column_compression(t) AS c, pg_column_toast_chunk_id(t) AS k FROM value_size_meta WHERE FALSE",
			[]string{"n", "c", "k"},
			[]string{"INT4", "TEXT", "OID"},
			nil,
		),
		fixture.Select(
			"SELECT pg_column_size(t) AS n, pg_column_compression(t) AS c, pg_column_toast_chunk_id(t) AS k FROM value_size_meta LIMIT 0",
			[]string{"n", "c", "k"},
			[]string{"INT4", "TEXT", "OID"},
			nil,
		),
		fixture.Select(
			"SELECT id, n, c, k FROM value_size_meta_v ORDER BY id",
			[]string{"id", "n", "c", "k"},
			[]string{"INT4", "INT4", "TEXT", "OID"},
			[][]any{{int64(1), int64(4), nil, nil}},
		),
		fixture.Select(
			"SELECT id, n, c, k FROM value_size_meta_v WHERE FALSE",
			[]string{"id", "n", "c", "k"},
			[]string{"INT4", "INT4", "TEXT", "OID"},
			nil,
		),
	} {
		p.Step(t, s)
		p.Step(t, fixture.Prepared(s))
	}
}

func TestReferenceValueSizeControls(t *testing.T) {
	p := fixture.NewScenario(t)

	// Historical inline forms:
	// - row 1 inserted under EXTENDED ('abc' -> 4), then column altered to PLAIN (retains 4).
	// - row 2 updated with fresh expression (t || '') under PLAIN ('abc' -> 7),
	//   then column altered to EXTENDED (retains 7).
	p.Step(t, fixture.Exec("CREATE TABLE value_size_hist(id integer, t text)", 0))
	p.Step(t, fixture.Prepared(fixture.Exec("INSERT INTO value_size_hist VALUES($1::integer, $2::text)", 1, 1, "abc")))
	p.Step(t, fixture.Exec("ALTER TABLE value_size_hist ALTER COLUMN t SET STORAGE PLAIN", 0))
	p.Step(t, fixture.Prepared(fixture.Exec("INSERT INTO value_size_hist VALUES($1::integer, $2::text)", 1, 2, "abc")))
	p.Step(t, fixture.Exec("UPDATE value_size_hist SET t = t || '' WHERE id=2", 1))
	p.Step(t, fixture.Exec("ALTER TABLE value_size_hist ALTER COLUMN t SET STORAGE EXTENDED", 0))
	p.Step(t, fixture.Exec("CREATE VIEW value_size_hist_v AS SELECT id, pg_column_size(t) AS sz, pg_column_compression(t) AS comp, pg_column_toast_chunk_id(t) AS chunk FROM value_size_hist", 0))

	wantRows := fixture.Select(
		"SELECT id, sz, comp, chunk FROM value_size_hist_v ORDER BY id",
		[]string{"id", "sz", "comp", "chunk"},
		[]string{"INT4", "INT4", "TEXT", "OID"},
		[][]any{
			{int64(1), int64(4), nil, nil},
			{int64(2), int64(7), nil, nil},
		},
	)
	p.Step(t, wantRows)
	p.Step(t, fixture.Prepared(wantRows))

	// Held statement check on both backends.
	for _, b := range p.Backends() {
		t.Run(b.Name+"/held", func(t *testing.T) {
			q := "SELECT id, sz, comp, chunk FROM value_size_hist_v WHERE id=$1::integer"
			stmt, err := b.DB.PrepareContext(p.Ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close()
			held := fixture.HeldStatement{Executor: b.DB, Statement: stmt, SQL: q}
			fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Select(q, []string{"id", "sz", "comp", "chunk"}, []string{"INT4", "INT4", "TEXT", "OID"}, [][]any{{int64(1), int64(4), nil, nil}}, 1))
			fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Select(q, []string{"id", "sz", "comp", "chunk"}, []string{"INT4", "INT4", "TEXT", "OID"}, [][]any{{int64(2), int64(7), nil, nil}}, 2))
		})
	}

	// Native Dump / Restore / Reset / malformed inline-annotation atomicity.
	var nativeBackend fixture.Backend
	for _, b := range p.Backends() {
		if !b.PG {
			nativeBackend = b
		}
	}
	var dump bytes.Buffer
	if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
		t.Fatal("dump", err)
	}
	emitted := dump.String()
	const replayPrefix = "-- stuntgres-domain-null-v1 "
	var markerLine, markerJSON string
	for _, line := range strings.Split(emitted, "\n") {
		if payload, ok := strings.CutPrefix(line, replayPrefix); ok {
			decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(payload))
			if err != nil {
				t.Fatalf("decode replay marker: %v", err)
			}
			if strings.Contains(string(decoded), `"inline":"long"`) {
				markerLine, markerJSON = line, string(decoded)
				break
			}
		}
	}
	if markerLine == "" {
		t.Fatalf("expected non-reconstructible historical long inline annotation in dump:\n%s", emitted)
	}

	// Fresh destination Driver + Restore preserves rows, view, policy and historical 4/7 forms.
	freshConnector, err := stuntgres.NewDriver().OpenConnector(t.Name() + "-destination")
	if err != nil {
		t.Fatal(err)
	}
	fresh := sql.OpenDB(freshConnector)
	defer fresh.Close()
	freshRecorded, freshRec := fixture.RecordedNativePool(t, freshConnector)
	if err := stuntgres.Restore(p.Ctx, fresh, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal("restore fresh", err)
	}
	fixture.RunStep(t, p.Ctx, freshRecorded, freshRec, wantRows)
	fixture.RunStep(t, p.Ctx, freshRecorded, freshRec, fixture.Prepared(wantRows))

	// Retained snapshot cursor survives Reset on p.Native while new readers see empty DB.
	retained, err := p.Native.QueryContext(p.Ctx, wantRows.Query)
	if err != nil {
		t.Fatal(err)
	}
	defer retained.Close()
	if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
		t.Fatal("reset", err)
	}
	var gotID, gotSize int64
	var gotComp, gotChunk sql.NullString
	if !retained.Next() || retained.Scan(&gotID, &gotSize, &gotComp, &gotChunk) != nil || gotID != 1 || gotSize != 4 || gotComp.Valid || gotChunk.Valid {
		t.Fatal("retained snapshot row 1 lost after reset", gotID, gotSize)
	}
	if !retained.Next() || retained.Scan(&gotID, &gotSize, &gotComp, &gotChunk) != nil || gotID != 2 || gotSize != 7 || gotComp.Valid || gotChunk.Valid {
		t.Fatal("retained snapshot row 2 lost after reset", gotID, gotSize)
	}
	if err := retained.Close(); err != nil {
		t.Fatal(err)
	}

	// Restore back to p.Native.
	if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal("restore native", err)
	}
	fixture.RunStep(t, p.Ctx, nativeBackend.DB, nativeBackend.Recorder, wantRows)

	// Malformed inline annotations must fail atomically without modifying live state.
	encodeMarker := func(raw string) string {
		return replayPrefix + base64.StdEncoding.EncodeToString([]byte(raw))
	}
	longText := strings.Repeat("a", 127)
	for _, bad := range []struct {
		name, script string
	}{
		{"compressed_form", strings.Replace(emitted, markerLine, encodeMarker(strings.Replace(markerJSON, `"inline":"long"`, `"inline":"pglz"`, 1)), 1)},
		{"external_form", strings.Replace(emitted, markerLine, encodeMarker(strings.Replace(markerJSON, `"inline":"long"`, `"inline":"external"`, 1)), 1)},
		{"impossible_short", "CREATE TABLE public.bad_short(t text);\n" + encodeMarker(`{"schema":"public","table":"bad_short","cells":[{"column":"t","value":{"kind":"scalar","scalar":"'` + longText + `'::pg_catalog.text","inline":"short"}}]}`) + "\nINSERT INTO public.bad_short (t) VALUES (NULL);\n"},
		{"unpaired_inline", encodeMarker(`{"schema":"public","table":"value_size_hist","cells":[{"column":"t","value":{"kind":"scalar","scalar":"'abc'::pg_catalog.text","inline":"long"}}]}`) + "\nCREATE TABLE public.sentinel(x integer);\n"},
	} {
		if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(bad.script)); err == nil {
			t.Fatalf("malformed inline replay %s accepted", bad.name)
		}
		fixture.RunStep(t, p.Ctx, nativeBackend.DB, nativeBackend.Recorder, wantRows)
	}

	// Canceled Restore leaves state intact.
	canceled, cancel := context.WithCancel(p.Ctx)
	cancel()
	if err := stuntgres.Restore(canceled, p.Native, bytes.NewReader(dump.Bytes())); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	fixture.RunStep(t, p.Ctx, nativeBackend.DB, nativeBackend.Recorder, wantRows)
}
