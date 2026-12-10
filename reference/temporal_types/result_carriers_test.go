package reference_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"reflect"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

const (
	carrierOriginal   = ` {"z":"last","a":"old","a":"new"} `
	carrierNormalized = `{"a": "new", "z": "last"}`
	carrierPairQuery  = `SELECT j,jb FROM carrier_rows WHERE id<=2 ORDER BY id`
)

type resultCarrierRow struct {
	id          int64
	date        any // time.Time, []byte for either infinity, or nil
	json, jsonb []byte
	object      map[string]string
}

func TestReferenceDriverResultCarriers(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			conn, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, conn, b.Recorder, s) }
			for _, q := range []string{
				`SET DateStyle = 'ISO, MDY'`,
				`SET TIME ZONE 'UTC'`,
				`CREATE TABLE carrier_rows (id integer PRIMARY KEY, d date, j json DEFAULT 'null', jb jsonb DEFAULT 'null')`,
				`CREATE VIEW carrier_view AS SELECT id,d,j,jb FROM carrier_rows`,
			} {
				run(fixture.Exec(q, 0))
			}
			run(fixture.Exec(`INSERT INTO carrier_rows VALUES
				(1,DATE '2024-02-29','`+carrierOriginal+`','`+carrierOriginal+`'),
				(2,DATE '0001-12-31 BC',' {"b":"other"} ',' {"b":"other"} '),
				(7,NULL,NULL,NULL)`, 3))
			run(fixture.Exec(`INSERT INTO carrier_rows(id,d) VALUES
				(3,DATE '0001-01-01'),(4,DATE '0001-02-29 BC'),(5,DATE '-infinity'),(6,DATE 'infinity')`, 4))

			midnight := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
			leap := midnight(2024, time.February, 29)
			jsonNull := []byte("null")
			want := []resultCarrierRow{
				{1, leap, []byte(carrierOriginal), []byte(carrierNormalized), map[string]string{"a": "new", "z": "last"}},
				{2, midnight(0, time.December, 31), []byte(` {"b":"other"} `), []byte(`{"b": "other"}`), map[string]string{"b": "other"}},
				{3, midnight(1, time.January, 1), jsonNull, jsonNull, nil},
				{4, midnight(0, time.February, 29), jsonNull, jsonNull, nil},
				{5, []byte("-infinity"), jsonNull, jsonNull, nil},
				{6, []byte("infinity"), jsonNull, jsonNull, nil},
				{id: 7},
			}

			// Show the downstream typed scan failure directly, before inspecting metadata.
			var day time.Time
			var j, jb json.RawMessage
			if err := conn.QueryRowContext(p.Ctx, `SELECT d,j,jb FROM carrier_rows WHERE id=1`).Scan(&day, &j, &jb); err != nil {
				t.Fatalf("finite DATE/JSON scan: %v", err)
			}
			assertResultCarrierDate(t, b.PG, day, leap)
			assertResultCarrierBytes(t, "json", j, want[0].json)
			assertResultCarrierBytes(t, "jsonb", jb, want[0].jsonb)

			table := `SELECT id,d,j,jb FROM carrier_rows`
			nullable := []bool{false, true, true, true}
			run(resultCarrierStep(b.PG, table+` ORDER BY id`, want, nullable))
			query := table + ` WHERE id >= $1 ORDER BY id`
			stmt, err := conn.PrepareContext(p.Ctx, query)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close()
			held := fixture.HeldStatement{Executor: conn, Statement: stmt, SQL: query}
			fixture.RunStep(t, p.Ctx, held, b.Recorder, resultCarrierStep(b.PG, query, want, nullable, int64(1)))
			run(resultCarrierStep(b.PG, `SELECT id,d,j,jb FROM carrier_view ORDER BY id`, want, nil))
			run(resultCarrierStep(b.PG, table+` WHERE id=0`, nil, nullable))
			run(resultCarrierStep(b.PG, table+` WHERE id=7`, want[6:], nullable))

			for _, q := range []string{
				`CREATE DOMAIN carrier_date AS date`,
				`CREATE DOMAIN carrier_json AS json`,
				`CREATE DOMAIN carrier_jsonb AS jsonb`,
				`CREATE TABLE carrier_domains (id integer NOT NULL, d carrier_date NOT NULL, j carrier_json NOT NULL, jb carrier_jsonb NOT NULL)`,
			} {
				run(fixture.Exec(q, 0))
			}
			run(fixture.Prepared(fixture.Exec(`INSERT INTO carrier_domains VALUES (1,$1,$2,$3)`, 1,
				"2024-02-29", carrierOriginal, []byte(carrierOriginal))))
			run(resultCarrierStep(b.PG, `SELECT id,d,j,jb FROM carrier_domains`, want[:1], []bool{false, false, false, false}))
			computed := want[0]
			computed.date = midnight(2024, time.March, 1)
			run(resultCarrierStep(b.PG, `SELECT id,d+1 AS d,COALESCE(j,'null'::json) AS j,COALESCE(jb,'null'::jsonb) AS jb
				FROM carrier_rows WHERE id IN (1,7) ORDER BY id`,
				[]resultCarrierRow{computed, {id: 7, json: jsonNull, jsonb: jsonNull}}, nil))

			resultCarrierBatch(t, p.Ctx, conn, b, leap)
			resultCarrierControls(t, b.PG, run)
			if !b.PG {
				resultCarrierOwnership(t, p, conn, want[:2])
			}
			textQuery := `SELECT CAST(d AS text) AS day,CAST(j AS text) AS doc,CAST(jb AS text) AS normalized
				FROM carrier_rows WHERE id=1`
			textStep := func(day string) fixture.Step {
				return fixture.Select(textQuery, []string{"day", "doc", "normalized"}, []string{"TEXT", "TEXT", "TEXT"},
					[][]any{{day, carrierOriginal, carrierNormalized}})
			}
			run(textStep("2024-02-29"))
			run(fixture.Exec(`SET DateStyle = 'SQL,DMY'`, 0))
			run(textStep("29/02/2024"))
			if !b.PG {
				// pq parses DATE result text and only supports ISO here; native exports the typed day.
				if err := conn.QueryRowContext(p.Ctx, `SELECT d FROM carrier_rows WHERE id=1`).Scan(&day); err != nil {
					t.Fatal(err)
				}
				assertResultCarrierDate(t, false, day, leap)
			}
		})
	}
}

func resultCarrierStep(pg bool, query string, want []resultCarrierRow, nullable []bool, args ...any) fixture.Step {
	columns := []string{"id", "d", "j", "jb"}
	types := []string{"INT4", "DATE", "JSON", "JSONB"}
	values := make([][]any, len(want))
	for i, row := range want {
		values[i] = []any{row.id, fixture.Normalize(row.date), nil, nil}
		if row.json != nil {
			values[i][2] = string(row.json)
		}
		if row.jsonb != nil {
			values[i][3] = string(row.jsonb)
		}
	}
	s := fixture.Select(query, columns, types, values, args...)
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		resultCarrierMetadata(t, rows, pg, columns, types, nullable)
	}
	// Use exact, typed expectations for both Scan(&any) and the recorder stream.
	// The shared raw helper also checks all unchanged codec families.
	s.CheckRaw = func(t *testing.T, col, i int, got any) bool {
		row := want[i]
		switch col {
		case 1:
			assertResultCarrierRawDate(t, pg, got, row.date)
		case 2:
			assertResultCarrierRawBytes(t, "json", got, row.json)
		case 3:
			assertResultCarrierRawBytes(t, "jsonb", got, row.jsonb)
		default:
			return false
		}
		return true
	}
	s.CheckScan = func(t *testing.T, rows *sql.Rows, i int) {
		row := want[i]
		var id int64
		var day time.Time
		var special []byte
		var null any
		var dateDest any = &null
		switch row.date.(type) {
		case time.Time:
			dateDest = &day
		case []byte:
			dateDest = &special
		}
		var j, jb json.RawMessage
		// database/sql accepts SQL NULL in *[]byte, but not in *json.RawMessage.
		jDest, jbDest := any(&j), any(&jb)
		if row.json == nil {
			jDest = (*[]byte)(&j)
		}
		if row.jsonb == nil {
			jbDest = (*[]byte)(&jb)
		}
		if err := rows.Scan(&id, dateDest, jDest, jbDest); err != nil {
			t.Fatalf("typed scan of id %d: %v", row.id, err)
		}
		if id != row.id {
			t.Fatalf("id %d, want %d", id, row.id)
		}
		switch dateDest {
		case &day:
			assertResultCarrierDate(t, pg, day, row.date.(time.Time))
		case &special:
			assertResultCarrierBytes(t, "DATE infinity", special, row.date.([]byte))
		default:
			if null != nil {
				t.Fatalf("SQL NULL date got %T %v", null, null)
			}
		}
		assertResultCarrierBytes(t, "json.RawMessage for json", j, row.json)
		assertResultCarrierBytes(t, "json.RawMessage for jsonb", jb, row.jsonb)

		var jMap, jbMap resultCarrierStringMap
		if err := rows.Scan(&id, dateDest, &jMap, &jbMap); err != nil {
			t.Fatalf("byte-only scanners for id %d: %v", row.id, err)
		}
		if !reflect.DeepEqual(map[string]string(jMap), row.object) || !reflect.DeepEqual(map[string]string(jbMap), row.object) {
			t.Fatalf("JSON maps: %v and %v, want %v", jMap, jbMap, row.object)
		}
		if row.json != nil && row.jsonb != nil {
			var jText, jbText string
			if err := rows.Scan(&id, dateDest, &jText, &jbText); err != nil || jText != string(row.json) || jbText != string(row.jsonb) {
				t.Fatalf("JSON string scans: %q, %q, err=%v; want %q, %q", jText, jbText, err, row.json, row.jsonb)
			}
		}
	}
	return s
}

type resultCarrierStringMap map[string]string

func (m *resultCarrierStringMap) Scan(src any) error {
	if src == nil {
		*m = nil
		return nil
	}
	data, ok := src.([]byte)
	if !ok {
		return fmt.Errorf("JSON map scanner requires []byte, got %T", src)
	}
	return json.Unmarshal(data, m)
}

func assertResultCarrierDate(t *testing.T, pg bool, got, want time.Time) {
	t.Helper()
	y, m, d := got.Date()
	wy, wm, wd := want.Date()
	hour, min, sec := got.Clock()
	_, offset := got.Zone()
	if !got.Equal(want) || y != wy || m != wm || d != wd || hour != 0 || min != 0 || sec != 0 || got.Nanosecond() != 0 || offset != 0 || (!pg && got.Location() != time.UTC) {
		t.Fatalf("DATE = %v (zone %v), want civil midnight %v at UTC", got, got.Location(), want)
	}
}

func assertResultCarrierRawDate(t *testing.T, pg bool, got, want any) {
	t.Helper()
	switch want := want.(type) {
	case time.Time:
		stamp, ok := got.(time.Time)
		if !ok {
			t.Fatalf("raw DATE = %T %v, want time.Time", got, got)
		}
		assertResultCarrierDate(t, pg, stamp, want)
	case []byte:
		assertResultCarrierRawBytes(t, "DATE infinity", got, want)
	case nil:
		if got != nil {
			t.Fatalf("raw SQL NULL DATE = %T %v", got, got)
		}
	}
}

func assertResultCarrierRawBytes(t *testing.T, column string, got any, want []byte) {
	t.Helper()
	if want == nil {
		if got != nil {
			t.Fatalf("raw SQL NULL %s = %T %v", column, got, got)
		}
		return
	}
	data, ok := got.([]byte)
	if !ok {
		t.Fatalf("raw %s = %T %v, want []byte", column, got, got)
	}
	assertResultCarrierBytes(t, column, data, want)
}

func assertResultCarrierBytes(t *testing.T, column string, got, want []byte) {
	t.Helper()
	if (got == nil) != (want == nil) || string(got) != string(want) {
		t.Fatalf("%s bytes = %#v (%q), want %#v (%q)", column, got, got, want, want)
	}
}

func resultCarrierMetadata(t *testing.T, rows *sql.Rows, pg bool, names, types []string, nullable []bool) {
	t.Helper()
	metadata, err := rows.ColumnTypes()
	if err != nil {
		t.Fatal(err)
	}
	if len(metadata) != len(names) {
		t.Fatalf("column count %d, want %d", len(metadata), len(names))
	}
	for i, col := range metadata {
		typ := types[i]
		scan := reflect.TypeFor[string]()
		var length int64
		var lengthKnown bool
		if pg {
			scan = reflect.TypeFor[any]()
		}
		switch typ {
		case "INT4":
			scan = reflect.TypeFor[int64]()
			if pg {
				scan = reflect.TypeFor[int32]()
			}
		case "DATE", "TIMESTAMP", "TIMESTAMPTZ":
			scan = reflect.TypeFor[time.Time]()
		case "TIME", "TIMETZ":
			if pg {
				scan = reflect.TypeFor[time.Time]()
			}
		case "JSON", "JSONB":
			if !pg {
				scan = reflect.TypeFor[[]byte]()
			}
		case "BYTEA":
			scan = reflect.TypeFor[[]byte]()
			if pg {
				length, lengthKnown = math.MaxInt64, true
			}
		}
		if col.Name() != names[i] || col.DatabaseTypeName() != typ || col.ScanType() != scan {
			t.Fatalf("column %d metadata = %q/%q/%v, want %q/%q/%v", i, col.Name(), col.DatabaseTypeName(), col.ScanType(), names[i], typ, scan)
		}
		if n, known := col.Length(); n != length || known != lengthKnown {
			t.Fatalf("%s Length = %d/%t, want %d/%t", col.Name(), n, known, length, lengthKnown)
		}
		if precision, scale, known := col.DecimalSize(); precision != 0 || scale != 0 || known {
			t.Fatalf("%s unexpected DecimalSize %d/%d/%t", col.Name(), precision, scale, known)
		}
		if n, known := col.Nullable(); pg && (n || known) || !pg && nullable != nil && (n != nullable[i] || !known) {
			t.Fatalf("%s Nullable = %t/%t; postgres=%t, native declarations=%v", col.Name(), n, known, pg, nullable)
		}
	}
}

func resultCarrierBatch(t *testing.T, ctx context.Context, conn *sql.Conn, b fixture.Backend, leap time.Time) {
	t.Helper()
	ctx = context.WithValue(ctx, fixture.RecorderKey{}, b.Recorder)
	rows, err := conn.QueryContext(ctx, `SELECT d AS finite,j AS original FROM carrier_rows WHERE id=1;
		SELECT d AS infinite,jb AS normalized FROM carrier_rows WHERE id=6`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for i, set := range []struct {
		names   []string
		docType string
		date    any
		doc     []byte
	}{
		{[]string{"finite", "original"}, "JSON", leap, []byte(carrierOriginal)},
		{[]string{"infinite", "normalized"}, "JSONB", []byte("infinity"), []byte("null")},
	} {
		if i > 0 && !rows.NextResultSet() {
			t.Fatalf("missing batch set %d: %v", i, rows.Err())
		}
		resultCarrierMetadata(t, rows, b.PG, set.names, []string{"DATE", set.docType}, []bool{true, true})
		if !rows.Next() {
			t.Fatalf("empty batch set %d: %v", i, rows.Err())
		}
		var day, doc any
		if err := rows.Scan(&day, &doc); err != nil {
			t.Fatal(err)
		}
		assertResultCarrierRawDate(t, b.PG, day, set.date)
		assertResultCarrierRawBytes(t, set.docType, doc, set.doc)
		if rows.Next() || rows.Err() != nil {
			t.Fatalf("extra batch row or error in set %d: %v", i, rows.Err())
		}
	}
	if rows.NextResultSet() || rows.Err() != nil {
		t.Fatalf("extra batch set or error: %v", rows.Err())
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
}

func resultCarrierControls(t *testing.T, pg bool, run func(fixture.Step)) {
	t.Helper()
	run(fixture.Exec(`CREATE TYPE carrier_pair AS (d date)`, 0))
	stamp := time.Date(2024, time.February, 29, 12, 34, 56, 123456000, time.UTC)
	var clock, zonedClock any = "12:34:56", "12:34:56+02"
	if pg {
		clock = time.Date(0, 1, 1, 12, 34, 56, 0, time.UTC)
		zonedClock = time.Date(0, 1, 1, 10, 34, 56, 0, time.UTC)
	}
	columns := []string{"ts", "tz", "pos", "neg", "b", "path", "x", "days", "docs", "pair", "span", "spans", "tod", "ztod", "elapsed"}
	logicalTypes := []string{"TIMESTAMP", "TIMESTAMPTZ", "TIMESTAMP", "TIMESTAMPTZ", "BYTEA", "JSONPATH", "XML", "_DATE", "_JSON", "RECORD", "DATERANGE", "INT4MULTIRANGE", "TIME", "TIMETZ", "INTERVAL"}
	types := append([]string(nil), logicalTypes...)
	types[9] = "" // Neither driver advertises a name for the custom composite OID.
	if pg {
		types[5], types[11] = "", "" // pq's OID inventory predates JSONPATH and multiranges.
	}
	want := []any{stamp, stamp, "infinity", "-infinity", "\x00\xffA", "$", "<v/>", "{2024-02-29}", "{true}",
		"(2024-02-29)", "[2024-02-29,2024-03-02)", "{[1,5)}", clock, zonedClock, "2 days 03:04:05"}
	s := fixture.Select(`SELECT
		TIMESTAMP '2024-02-29 12:34:56.123456' AS ts, TIMESTAMPTZ '2024-02-29 14:34:56.123456+02' AS tz,
		TIMESTAMP 'infinity' AS pos, TIMESTAMPTZ '-infinity' AS neg, '\x00ff41'::bytea AS b,
		'$'::jsonpath AS path, '<v/>'::xml AS x, ARRAY[DATE '2024-02-29'] AS days, ARRAY['true'::json] AS docs,
		'(2024-02-29)'::carrier_pair AS pair, '[2024-02-29,2024-03-02)'::daterange AS span,
		'{[1,5)}'::int4multirange AS spans, TIME '12:34:56' AS tod,
		TIMETZ '12:34:56+02' AS ztod, INTERVAL '2 days 03:04:05' AS elapsed`, columns, types, [][]any{want})
	s.RawTypes = logicalTypes
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) { resultCarrierMetadata(t, rows, pg, columns, types, nil) }
	s.CheckRaw = func(t *testing.T, col, _ int, got any) bool {
		switch logicalTypes[col] {
		case "DATERANGE":
			if pg {
				assertResultCarrierRawBytes(t, columns[col], got, []byte(want[col].(string)))
			} else if got != want[col] {
				t.Fatalf("%s raw = %T %v, want string %q", columns[col], got, got, want[col])
			}
			return true
		}
		return false
	}
	run(s)
}

func resultCarrierOwnership(t *testing.T, p *fixture.Pair, conn *sql.Conn, want []resultCarrierRow) {
	t.Helper()
	rows, err := conn.QueryContext(p.Ctx, carrierPairQuery)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var held, secondScan, next [2][]byte
	for _, pair := range []*[2][]byte{&held, &secondScan, &next} {
		if pair != &secondScan && !rows.Next() {
			t.Fatalf("missing ownership row: %v", rows.Err())
		}
		if err := rows.Scan(&pair[0], &pair[1]); err != nil {
			t.Fatal(err)
		}
	}
	if rows.Next() || rows.Err() != nil {
		t.Fatalf("extra ownership row or error: %v", rows.Err())
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	assertResultCarrierPair(t, next, want[1])
	assertResultCarrierIndependent(t, held, secondScan, want[0])

	// database/sql and the recorder copy bytes. Bypass both to witness actual
	// driver ownership across Next, Close and independent exports of stored values.
	unwrapped, err := p.Native.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer unwrapped.Close()
	if err := unwrapped.Raw(func(raw any) error {
		queryer := raw.(driver.QueryerContext)
		first := resultCarrierRawPairs(t, p.Ctx, queryer)
		again := resultCarrierRawPairs(t, p.Ctx, queryer)
		for i := range first {
			assertResultCarrierIndependent(t, first[i], again[i], want[i])
		}
		reread := resultCarrierRawPairs(t, p.Ctx, queryer)
		for i := range reread {
			assertResultCarrierPair(t, reread[i], want[i])
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func resultCarrierRawPairs(t *testing.T, ctx context.Context, queryer driver.QueryerContext) [2][2][]byte {
	t.Helper()
	rows, err := queryer.QueryContext(ctx, carrierPairQuery, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got [2][2][]byte
	var dest [2]driver.Value
	for i := range got {
		if err := rows.Next(dest[:]); err != nil {
			t.Fatalf("raw row %d: %v", i, err)
		}
		for j, v := range dest {
			data, ok := v.([]byte)
			if !ok {
				t.Fatalf("raw row %d col %d = %T %v, want []byte", i, j, v, v)
			}
			got[i][j] = data
		}
	}
	if err := rows.Next(dest[:]); err != io.EOF {
		t.Fatalf("raw end of rows = %v, want EOF", err)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	return got
}

func assertResultCarrierPair(t *testing.T, got [2][]byte, want resultCarrierRow) {
	t.Helper()
	assertResultCarrierBytes(t, "retained json", got[0], want.json)
	assertResultCarrierBytes(t, "retained jsonb", got[1], want.jsonb)
}

func assertResultCarrierIndependent(t *testing.T, first, again [2][]byte, want resultCarrierRow) {
	t.Helper()
	assertResultCarrierPair(t, first, want)
	assertResultCarrierPair(t, again, want)
	for i := range first {
		if &first[i][0] == &again[i][0] {
			t.Fatalf("row %d col %d reused backing storage", want.id, i)
		}
		first[i][0] = '!'
	}
	assertResultCarrierPair(t, again, want)
}
