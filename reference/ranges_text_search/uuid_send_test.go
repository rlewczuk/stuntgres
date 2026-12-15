package reference_test

import (
	"bytes"
	"database/sql"
	"encoding/hex"
	"math"
	"reflect"
	"strings"
	"stuntgres"
	"stuntgres/reference/fixture"
	"testing"
	"time"
)

const (
	uuidSendV7 = "018f0a00-0000-7000-8000-000000000000"
	uuidSendV4 = "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"
)

var (
	uuidSendV7Time = time.Date(2024, 4, 23, 8, 8, 43, 264000000, time.UTC)
	uuidSendTS1    = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
)

func uuidSendRaw(t *testing.T, text string) string {
	t.Helper()
	raw, err := hex.DecodeString(strings.ReplaceAll(text, "-", ""))
	if err != nil || len(raw) != 16 {
		t.Fatalf("UUID %q: %v", text, err)
	}
	return string(raw)
}

func uuidSendScenario(t *testing.T, body func(*fixture.Pair, fixture.Backend)) {
	t.Helper()
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		body(p, b)
	}
}

func uuidSendBoth(t *testing.T, p *fixture.Pair, b fixture.Backend, s fixture.Step) {
	t.Helper()
	fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s)
	fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Prepared(s))
}

func uuidSendCheckColumns(t *testing.T, b fixture.Backend, columns []*sql.ColumnType, names []string) {
	t.Helper()
	if len(columns) != len(names) {
		t.Fatalf("columns %d want %d", len(columns), len(names))
	}
	for i, c := range columns {
		if c.Name() != names[i] || c.DatabaseTypeName() != "BYTEA" || c.ScanType() != reflect.TypeFor[[]byte]() {
			t.Fatalf("column %d got %s/%s/%v want %s/BYTEA/[]byte", i, c.Name(), c.DatabaseTypeName(), c.ScanType(), names[i])
		}
		length, known := c.Length()
		if b.PG {
			if !known || length != math.MaxInt64 {
				t.Fatalf("column %d Length=(%d,%v), want (%d,true)", i, length, known, int64(math.MaxInt64))
			}
		} else if known {
			t.Fatalf("column %d Length=(%d,true), want unknown", i, length)
		}
		if nullable, known := c.Nullable(); known {
			t.Fatalf("column %d Nullable=(%v,true), want unknown", i, nullable)
		}
		if _, _, known := c.DecimalSize(); known {
			t.Fatalf("column %d has known DecimalSize", i)
		}
	}
}

func uuidSendByteaMeta(b fixture.Backend) func(*testing.T, *sql.Rows) {
	return func(t *testing.T, rows *sql.Rows) {
		t.Helper()
		columns, err := rows.ColumnTypes()
		if err != nil {
			t.Fatal(err)
		}
		uuidSendCheckColumns(t, b, columns, []string{"v"})
	}
}

func uuidSendByteaStep(b fixture.Backend, q string, rows [][]any, args ...any) fixture.Step {
	s := fixture.Select(q, []string{"v"}, []string{"BYTEA"}, rows, args...)
	s.CheckMetadata = uuidSendByteaMeta(b)
	return s
}

func TestReferenceUUIDSendValues(t *testing.T) {
	uuidSendScenario(t, func(p *fixture.Pair, b fixture.Backend) {
		v7Raw := uuidSendRaw(t, uuidSendV7)
		v4Raw := uuidSendRaw(t, uuidSendV4)
		for _, name := range []string{"uuid_send", "pg_catalog.uuid_send"} {
			for _, tc := range []struct{ uuid, raw string }{{uuidSendV7, v7Raw}, {uuidSendV4, v4Raw}} {
				q := "SELECT " + name + "('" + tc.uuid + "'::uuid) AS v"
				uuidSendBoth(t, p, b, uuidSendByteaStep(b, q, [][]any{{tc.raw}}))
			}
		}
		for _, s := range []fixture.Step{
			fixture.Exec("CREATE TABLE uuid_send_values(id integer,u uuid)", 0),
			fixture.Exec("INSERT INTO uuid_send_values VALUES(1,'"+uuidSendV7+"'),(2,'"+uuidSendV4+"'),(3,NULL)", 3),
		} {
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s)
		}
		q := "SELECT uuid_send(u) AS v FROM uuid_send_values ORDER BY id"
		uuidSendBoth(t, p, b, uuidSendByteaStep(b, q, [][]any{{v7Raw}, {v4Raw}, {nil}}))
		uuidSendBoth(t, p, b, uuidSendByteaStep(b, "SELECT uuid_send(u) AS v FROM uuid_send_values WHERE id=0", nil))
		uuidSendBoth(t, p, b, uuidSendByteaStep(b, "SELECT uuid_send(NULL::uuid) AS v", [][]any{{nil}}))
		extract := "SELECT get_byte(uuid_send(u),6)>>4 AS v FROM uuid_send_values ORDER BY id"
		uuidSendBoth(t, p, b, fixture.Select(extract, []string{"v"}, []string{"INT4"}, [][]any{{int64(7)}, {int64(4)}, {nil}}))
		uuidSendBoth(t, p, b, uuidSendByteaStep(b, "SELECT uuid_send(VARIADIC u) AS v FROM uuid_send_values ORDER BY id", [][]any{{v7Raw}, {v4Raw}, {nil}}))
		uuidSendBoth(t, p, b, uuidSendByteaStep(b, "SELECT uuid_send(VARIADIC NULL::uuid) AS v", [][]any{{nil}}))
		fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec("CREATE FUNCTION uuid_send_wrapper(u uuid) RETURNS bytea LANGUAGE sql IMMUTABLE AS $$ SELECT uuid_send(u) $$", 0))
		for _, tc := range []struct {
			arg any
			raw any
		}{{uuidSendV7, v7Raw}, {uuidSendV4, v4Raw}, {nil, nil}} {
			uuidSendBoth(t, p, b, uuidSendByteaStep(b, "SELECT uuid_send_wrapper($1) AS v", [][]any{{tc.raw}}, tc.arg))
		}
	})
}

func TestReferenceUUIDSendPrepared(t *testing.T) {
	uuidSendScenario(t, func(p *fixture.Pair, b fixture.Backend) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
		v7Raw := uuidSendRaw(t, uuidSendV7)
		v4Raw := uuidSendRaw(t, uuidSendV4)
		run(fixture.Exec("PREPARE uuid_send_sql(uuid) AS SELECT uuid_send($1) AS v", 0))
		for _, tc := range []struct {
			arg string
			raw any
		}{{"'" + uuidSendV7 + "'", v7Raw}, {"'" + uuidSendV4 + "'", v4Raw}, {"NULL", nil}} {
			run(fixture.Select("EXECUTE uuid_send_sql("+tc.arg+")", []string{"v"}, []string{"BYTEA"}, [][]any{{tc.raw}}))
		}
		run(fixture.Exec("DISCARD PLANS", 0))
		run(fixture.Select("EXECUTE uuid_send_sql('"+uuidSendV7+"')", []string{"v"}, []string{"BYTEA"}, [][]any{{v7Raw}}))
		run(fixture.Exec("PREPARE uuid_send_version(uuid) AS SELECT get_byte(uuid_send($1),6)>>4 AS v", 0))
		for _, tc := range []struct {
			arg string
			ver any
		}{{"'" + uuidSendV7 + "'", int64(7)}, {"'" + uuidSendV4 + "'", int64(4)}, {"NULL", nil}} {
			run(fixture.Select("EXECUTE uuid_send_version("+tc.arg+")", []string{"v"}, []string{"INT4"}, [][]any{{tc.ver}}))
		}
		run(fixture.Exec("DISCARD PLANS", 0))
		run(fixture.Select("EXECUTE uuid_send_version('"+uuidSendV4+"')", []string{"v"}, []string{"INT4"}, [][]any{{int64(4)}}))
		sendSQL := "SELECT uuid_send($1) AS v"
		sendStmt, err := b.DB.PrepareContext(p.Ctx, sendSQL)
		if err != nil {
			t.Fatal(err)
		}
		sendHeld := fixture.HeldStatement{Executor: b.DB, Statement: sendStmt, SQL: sendSQL}
		for _, tc := range []struct {
			arg any
			raw any
		}{{uuidSendV7, v7Raw}, {uuidSendV4, v4Raw}, {nil, nil}} {
			fixture.RunStep(t, p.Ctx, sendHeld, b.Recorder, fixture.Select(sendSQL, []string{"v"}, []string{"BYTEA"}, [][]any{{tc.raw}}, tc.arg))
		}
		if err := sendStmt.Close(); err != nil {
			t.Fatal(err)
		}
		versionSQL := "SELECT get_byte(uuid_send($1),6)>>4 AS v"
		versionStmt, err := b.DB.PrepareContext(p.Ctx, versionSQL)
		if err != nil {
			t.Fatal(err)
		}
		versionHeld := fixture.HeldStatement{Executor: b.DB, Statement: versionStmt, SQL: versionSQL}
		for _, tc := range []struct {
			arg any
			ver any
		}{{uuidSendV7, int64(7)}, {uuidSendV4, int64(4)}, {nil, nil}} {
			fixture.RunStep(t, p.Ctx, versionHeld, b.Recorder, fixture.Select(versionSQL, []string{"v"}, []string{"INT4"}, [][]any{{tc.ver}}, tc.arg))
		}
		if err := versionStmt.Close(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestReferenceUUIDSendBodies(t *testing.T) {
	uuidSendScenario(t, func(p *fixture.Pair, b fixture.Backend) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
		for _, q := range []string{
			"CREATE OR REPLACE FUNCTION uuid_send_bucket(u uuid) RETURNS integer LANGUAGE sql IMMUTABLE AS $$ SELECT CASE WHEN u IS NOT NULL AND get_byte(uuid_send(u), 6) >> 4 = 7 THEN 7 ELSE 4 END; $$",
			"CREATE OR REPLACE FUNCTION uuid_send_column(u uuid) RETURNS integer LANGUAGE sql IMMUTABLE AS $$ SELECT get_byte(uuid_send(u), 6); $$",
			"CREATE OR REPLACE FUNCTION uuid_send_pl(u uuid) RETURNS integer LANGUAGE plpgsql IMMUTABLE AS $$ BEGIN RETURN get_byte(uuid_send($1), 6); END; $$",
		} {
			run(fixture.Exec(q, 0))
		}
		for _, tc := range []struct {
			arg  any
			want any
		}{{uuidSendV7, int64(7)}, {uuidSendV4, int64(4)}, {nil, int64(4)}} {
			uuidSendBoth(t, p, b, fixture.Select("SELECT uuid_send_bucket($1) AS v", []string{"v"}, []string{"INT4"}, [][]any{{tc.want}}, tc.arg))
		}
		for _, fn := range []string{"uuid_send_column", "uuid_send_pl"} {
			for _, tc := range []struct {
				arg  any
				want any
			}{{uuidSendV7, int64(112)}, {uuidSendV4, int64(78)}, {nil, nil}} {
				uuidSendBoth(t, p, b, fixture.Select("SELECT "+fn+"($1) AS v", []string{"v"}, []string{"INT4"}, [][]any{{tc.want}}, tc.arg))
			}
		}
	})
}

const uuidSendMigrationExtractUUID7 = `CREATE OR REPLACE FUNCTION extract_uuid7_timestamp(
    id UUID
) RETURNS TIMESTAMPTZ
    LANGUAGE sql
    IMMUTABLE
    PARALLEL SAFE
AS $$
    SELECT 'epoch'::TIMESTAMPTZ + ('x' || REPLACE(LEFT(id::TEXT, 13), '-', ''))::BIT(48)::BIGINT * INTERVAL '1 millisecond';
$$`

const uuidSendMigrationInsertedAt = `CREATE OR REPLACE FUNCTION v1_payload_inserted_at(
    payload_reference_id UUID,
    inserted_at TIMESTAMPTZ
) RETURNS TIMESTAMPTZ
    LANGUAGE sql
    IMMUTABLE
    PARALLEL SAFE
AS $$
    SELECT CASE
        WHEN payload_reference_id IS NOT NULL AND get_byte(uuid_send(payload_reference_id), 6) >> 4 = 7
        THEN extract_uuid7_timestamp(payload_reference_id)
        ELSE inserted_at
    END;
$$`

const uuidSendMigrationReadPayloads = `CREATE OR REPLACE FUNCTION read_payloads(
    tenant_ids UUID[],
    ids BIGINT[],
    inserted_ats TIMESTAMPTZ[],
    types v1_payload_type[],
    payload_reference_ids UUID[]
) RETURNS SETOF v1_payload
    LANGUAGE sql
    STABLE
AS $$
    WITH inputs AS (
        SELECT
            UNNEST(tenant_ids) AS tenant_id,
            UNNEST(ids) AS id,
            UNNEST(inserted_ats) AS inserted_at,
            UNNEST(types) AS type,
            NULLIF(UNNEST(payload_reference_ids), '00000000-0000-0000-0000-000000000000'::UUID) AS payload_reference_id
    )

    SELECT *
    FROM v1_payload
    WHERE (tenant_id, id, inserted_at, type) IN (
        SELECT tenant_id, id, inserted_at, type
        FROM inputs
        WHERE payload_reference_id IS NULL
    )

    UNION ALL

    SELECT *
    FROM v1_payload
    WHERE (tenant_id, external_id, inserted_at) IN (
        SELECT tenant_id, payload_reference_id, v1_payload_inserted_at(payload_reference_id, inserted_at)
        FROM inputs
        WHERE payload_reference_id IS NOT NULL
    );
$$`

func TestReferenceUUIDSendMigration(t *testing.T) {
	uuidSendScenario(t, func(p *fixture.Pair, b fixture.Backend) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
		tenant := "11111111-1111-4111-8111-111111111111"
		external := "22222222-2222-4222-8222-222222222222"
		for _, q := range []string{
			"CREATE TYPE v1_payload_type AS ENUM ('alpha','beta')",
			"CREATE TABLE v1_payload(tenant_id UUID, external_id UUID, id BIGINT, inserted_at TIMESTAMPTZ, type v1_payload_type)",
			uuidSendMigrationExtractUUID7,
			uuidSendMigrationInsertedAt,
			uuidSendMigrationReadPayloads,
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Select("SELECT proname::text AS name FROM pg_proc WHERE proname IN ('read_payloads','v1_payload_inserted_at') ORDER BY proname",
			[]string{"name"}, []string{"TEXT"}, [][]any{{"read_payloads"}, {"v1_payload_inserted_at"}}))
		for _, tc := range []struct {
			q    string
			want any
		}{
			{"SELECT v1_payload_inserted_at('" + uuidSendV7 + "'::uuid,'2026-01-02 03:04:05+00'::timestamptz) AS v", uuidSendV7Time},
			{"SELECT v1_payload_inserted_at('" + uuidSendV4 + "'::uuid,'2026-01-02 03:04:05+00'::timestamptz) AS v", uuidSendTS1},
			{"SELECT v1_payload_inserted_at(NULL::uuid,'2026-01-02 03:04:05+00'::timestamptz) AS v", uuidSendTS1},
		} {
			uuidSendBoth(t, p, b, fixture.Select(tc.q, []string{"v"}, []string{"TIMESTAMPTZ"}, [][]any{{tc.want}}))
		}
		run(fixture.Exec("INSERT INTO v1_payload VALUES('"+tenant+"','"+external+"',1,'2026-01-02 03:04:05+00'::timestamptz,'alpha'),('"+tenant+"','"+uuidSendV7+"',2,'2024-04-23 08:08:43.264+00'::timestamptz,'beta')", 2))
		q := "SELECT id,external_id,inserted_at FROM read_payloads(" +
			"ARRAY['" + tenant + "','" + tenant + "']::uuid[]," +
			"ARRAY[1,2]::bigint[]," +
			"ARRAY['2026-01-02 03:04:05+00'::timestamptz,'2026-01-02 03:04:05+00'::timestamptz]," +
			"ARRAY['alpha','beta']::v1_payload_type[]," +
			"ARRAY['00000000-0000-0000-0000-000000000000','" + uuidSendV7 + "']::uuid[]) ORDER BY id"
		uuidSendBoth(t, p, b, fixture.Select(q, []string{"id", "external_id", "inserted_at"}, []string{"INT8", "UUID", "TIMESTAMPTZ"},
			[][]any{{int64(1), external, uuidSendTS1}, {int64(2), uuidSendV7, uuidSendV7Time}}))
	})
}

func TestReferenceUUIDSendStored(t *testing.T) {
	uuidSendScenario(t, func(p *fixture.Pair, b fixture.Backend) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
		v7Raw := uuidSendRaw(t, uuidSendV7)
		v4Raw := uuidSendRaw(t, uuidSendV4)
		for _, s := range []fixture.Step{
			fixture.Exec("CREATE TABLE uuid_send_stored(id integer,u uuid,sent bytea GENERATED ALWAYS AS (uuid_send(u)) STORED,version integer GENERATED ALWAYS AS (get_byte(uuid_send(u),6)>>4) STORED,default_sent bytea DEFAULT uuid_send('"+uuidSendV7+"'::uuid),CHECK (get_byte(uuid_send(u),6)>>4 IN (4,7)))", 0),
			fixture.Exec("CREATE INDEX uuid_send_idx ON uuid_send_stored (get_byte(uuid_send(u),6))", 0),
			fixture.Exec("CREATE VIEW uuid_send_view AS SELECT id,uuid_send(u) AS sent,CASE WHEN get_byte(uuid_send(u),6)>>4=7 THEN 7 ELSE 4 END AS bucket FROM uuid_send_stored", 0),
		} {
			run(s)
		}
		insert := "INSERT INTO uuid_send_stored(id,u) VALUES($1,$2)"
		stmt, err := b.DB.PrepareContext(p.Ctx, insert)
		if err != nil {
			t.Fatal(err)
		}
		held := fixture.HeldStatement{Executor: b.DB, Statement: stmt, SQL: insert}
		for _, tc := range []struct {
			id int
			u  any
		}{{1, uuidSendV7}, {2, uuidSendV4}, {3, nil}} {
			fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Exec(insert, 1, tc.id, tc.u))
		}
		if err := stmt.Close(); err != nil {
			t.Fatal(err)
		}
		rowsQuery := "SELECT id,sent,version,default_sent FROM uuid_send_stored ORDER BY id"
		rowsWant := [][]any{
			{int64(1), v7Raw, int64(7), v7Raw},
			{int64(2), v4Raw, int64(4), v7Raw},
			{int64(3), nil, nil, v7Raw},
		}
		rowsStep := fixture.Select(rowsQuery, []string{"id", "sent", "version", "default_sent"}, []string{"INT4", "BYTEA", "INT4", "BYTEA"}, rowsWant)
		uuidSendBoth(t, p, b, rowsStep)
		viewQuery := "SELECT id,sent,bucket FROM uuid_send_view ORDER BY id"
		viewWant := [][]any{
			{int64(1), v7Raw, int64(7)},
			{int64(2), v4Raw, int64(4)},
			{int64(3), nil, int64(4)},
		}
		viewStep := fixture.Select(viewQuery, []string{"id", "sent", "bucket"}, []string{"INT4", "BYTEA", "INT4"}, viewWant)
		uuidSendBoth(t, p, b, viewStep)
		if b.PG {
			return
		}
		var dump bytes.Buffer
		if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
			t.Fatal(err)
		}
		for _, fragment := range []string{"pg_catalog.uuid_send(", "uuid_send_stored", "uuid_send_view", "uuid_send_idx"} {
			if !strings.Contains(dump.String(), fragment) {
				t.Fatalf("missing stored recipe %q in %s", fragment, dump.String())
			}
		}
		if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
			t.Fatal(err)
		}
		if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump.Bytes())); err != nil {
			t.Fatal(err)
		}
		uuidSendBoth(t, p, b, rowsStep)
		uuidSendBoth(t, p, b, viewStep)
		run(fixture.Exec("INSERT INTO uuid_send_stored(id,u) VALUES(4,'"+uuidSendV7+"')", 1))
		run(fixture.Select("SELECT id,sent,version,default_sent FROM uuid_send_stored WHERE id=4",
			[]string{"id", "sent", "version", "default_sent"}, []string{"INT4", "BYTEA", "INT4", "BYTEA"},
			[][]any{{int64(4), v7Raw, int64(7), v7Raw}}))
	})
}
