package reference_test

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func holdXID8ArrayStatement(t *testing.T, ctx context.Context, db *sql.DB, query string) fixture.HeldStatement {
	t.Helper()
	stmt, err := db.PrepareContext(ctx, query)
	if err != nil {
		t.Fatalf("prepare %s: %v", query, err)
	}
	t.Cleanup(func() {
		if err := stmt.Close(); err != nil {
			t.Errorf("close statement: %v", err)
		}
	})
	return fixture.HeldStatement{Executor: db, Statement: stmt, SQL: query}
}

func xid8ArrayGuardSQL(left, right string) string {
	return fmt.Sprintf("SELECT %s = ANY(%s) AS any_match, %s <> ALL(%s) AS all_nonmatch", left, right, left, right)
}

func TestReferenceXID8ArrayGuard(t *testing.T) {
	p := fixture.NewScenario(t)
	xidReferenceBackends(t, p, func(t *testing.T, b fixture.Backend) {
		check := func(t *testing.T, e fixture.Executor, q string, want []any, args ...any) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, e, b.Recorder, fixture.Select(q,
				[]string{"any_match", "all_nonmatch"}, []string{"BOOL", "BOOL"}, [][]any{want}, args...))
		}
		for _, tc := range []struct {
			name, left, right string
			want              []any
		}{
			{"inferred", "'18446744073709551615'::xid8", "ARRAY['18446744073709551615'::xid8]", []any{true, false}},
			{"untyped_rhs", "'1'::xid8", "'{2,NULL}'", []any{nil, nil}},
			{"annotated_empty", "'1'::xid8", "ARRAY[]::pg_catalog.xid8[]", []any{false, true}},
			{"annotated_match", "'1'::xid8", "ARRAY[NULL,'1']::xid8[]", []any{true, false}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				check(t, b.DB, xid8ArrayGuardSQL(tc.left, tc.right), tc.want)
			})
		}
		t.Run("held", func(t *testing.T) {
			q := xid8ArrayGuardSQL("$1::xid8", "$2")
			held := holdXID8ArrayStatement(t, p.Ctx, b.DB, q)
			for _, tc := range []struct{ left, right, anyMatch, allNonmatch any }{
				{"1", "{}", false, true},
				{"1", "{1}", true, false},
				{"1", "{2}", false, true},
				{"1", "{NULL,1}", true, false},
				{"1", "{2,NULL}", nil, nil},
				{"1", nil, nil, nil},
				{nil, "{}", false, true},
				{"1", "{1}", true, false},
			} {
				check(t, held, q, []any{tc.anyMatch, tc.allNonmatch}, tc.left, tc.right)
			}
		})
		t.Run("snapshot", func(t *testing.T) {
			const snapshot = "'10:20:10,15'::pg_snapshot"
			const antiJoin = `NOT EXISTS (
    SELECT 1 FROM pg_snapshot_xip(` + snapshot + `) AS replica_xip
    WHERE replica_xip < %s AND replica_xip <> ALL (%s)
)`
			check := func(e fixture.Executor, expr string, want bool, args ...any) {
				t.Helper()
				fixture.RunStep(t, p.Ctx, e, b.Recorder, fixture.Select("SELECT "+expr+" AS snapshot_dominates",
					[]string{"snapshot_dominates"}, []string{"BOOL"}, [][]any{{want}}, args...))
			}
			const complete = "ARRAY['10'::xid8,'15'::xid8]::xid8[]"
			for _, tc := range []struct {
				rhs  string
				want bool
			}{
				{complete, true},
				{"ARRAY['10'::xid8]::xid8[]", false},
				{"ARRAY[]::xid8[]", false},
				{"ARRAY['10'::xid8,NULL]::xid8[]", true}, // WHERE excludes unknown.
				{"NULL::xid8[]", true},
			} {
				check(b.DB, fmt.Sprintf(antiJoin, "'20'::xid8", tc.rhs), tc.want)
			}
			const laterCutoff = "'21'::xid8"
			check(b.DB, "pg_snapshot_xmax("+snapshot+") >= "+laterCutoff+" AND "+fmt.Sprintf(antiJoin, laterCutoff, complete), false)

			expr := fmt.Sprintf(antiJoin, "'20'::xid8", "$1::xid8[]")
			held := holdXID8ArrayStatement(t, p.Ctx, b.DB, "SELECT "+expr+" AS snapshot_dominates")
			check(held, expr, true, "{10,15}")
			check(held, expr, false, "{10}")
		})
	})
}

func xid8ArrayStorageStep(b fixture.Backend, q string, rows [][]any) fixture.Step {
	name, scanType, rawType := "_XID8", reflect.TypeFor[string](), reflect.TypeFor[string]()
	if b.PG {
		// lib/pq has no OID 271 name or specialized decoder.
		name, scanType, rawType = "", reflect.TypeFor[any](), reflect.TypeFor[[]byte]()
	}
	s := fixture.Select(q, []string{"id", "v"}, []string{"INT4", name}, rows)
	s.RawTypes = []string{"INT4", "_XID8"}
	s.CheckRaw = func(t *testing.T, column, row int, value any) bool {
		t.Helper()
		if column != 1 {
			return false
		}
		data, isBytes := value.([]byte)
		if value != nil && (reflect.TypeOf(value) != rawType || isBytes && data == nil) {
			t.Fatalf("xid8[] row %d: raw %T %#v, want non-NULL %v", row, value, value, rawType)
		}
		return true
	}
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		t.Helper()
		columns, err := rows.ColumnTypes()
		if err != nil {
			t.Fatal(err)
		}
		v := columns[1]
		if v.ScanType() != scanType {
			t.Fatalf("xid8[] ScanType %v, want %v", v.ScanType(), scanType)
		}
		if _, ok := v.Length(); ok {
			t.Fatal("xid8[] unexpectedly exposes a length")
		}
		if _, _, ok := v.DecimalSize(); ok {
			t.Fatal("xid8[] unexpectedly exposes a decimal size")
		}
	}
	return s
}

func TestReferenceXID8ArrayStorage(t *testing.T) {
	p := fixture.NewScenario(t)
	xidReferenceBackends(t, p, func(t *testing.T, b fixture.Backend) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
		run(fixture.Exec(`CREATE TABLE xid8_array_values (id integer PRIMARY KEY, v pg_catalog.xid8[])`, 0))
		run(fixture.Exec(`INSERT INTO xid8_array_values VALUES (1, ARRAY['18446744073709551615'::xid8,NULL,'1'::xid8])`, 1))
		const populated = "{9223372036854775808,18446744073709551614}"
		if !t.Run("held_insert", func(t *testing.T) {
			const q = `INSERT INTO xid8_array_values VALUES ($1,$2::pg_catalog.xid8[])`
			held := holdXID8ArrayStatement(t, p.Ctx, b.DB, q)
			for i, value := range []any{populated, "{}", nil} {
				fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Exec(q, 1, i+2, value))
			}
		}) {
			return
		}

		const selectRows = `SELECT id, v FROM xid8_array_values`
		const all = selectRows + ` ORDER BY id`
		want := [][]any{{int64(1), "{18446744073709551615,NULL,1}"}, {int64(2), populated}, {int64(3), "{}"}, {int64(4), nil}}
		allRows := xid8ArrayStorageStep(b, all, want)
		run(allRows)
		t.Run("held_select", func(t *testing.T) {
			held := holdXID8ArrayStatement(t, p.Ctx, b.DB, all)
			fixture.RunStep(t, p.Ctx, held, b.Recorder, allRows)
		})
		for _, s := range []fixture.Step{
			xid8ArrayStorageStep(b, selectRows+` WHERE false`, nil),
			xid8ArrayStorageStep(b, selectRows+` WHERE id = 4`, [][]any{{int64(4), nil}}),
		} {
			run(s)
			run(fixture.Prepared(s))
		}

		xidReferenceRows(t, p.Ctx, b, b.DB, fixture.Select(`SELECT v[1] AS largest,
    v[1] = '18446744073709551615'::xid8 AS exact,
    v[1] > ALL(ARRAY['1'::xid8,'9223372036854775808'::xid8,'18446744073709551614'::xid8]) AS above_all
FROM xid8_array_values WHERE id = 1`, []string{"largest", "exact", "above_all"}, []string{"XID8", "BOOL", "BOOL"},
			[][]any{{"18446744073709551615", true, true}}))
		run(fixture.Select(`SELECT pg_typeof(ARRAY['1'::xid8])::oid::bigint AS array_oid`,
			[]string{"array_oid"}, []string{"INT8"}, [][]any{{int64(271)}}))
		run(fixture.Select(`SELECT oid::bigint AS oid, typelem::bigint AS typelem, typarray::bigint AS typarray
FROM pg_catalog.pg_type WHERE oid IN (271,5069) ORDER BY oid`,
			[]string{"oid", "typelem", "typarray"}, []string{"INT8", "INT8", "INT8"},
			[][]any{{int64(271), int64(5069), int64(0)}, {int64(5069), int64(0), int64(271)}}))
		attribute := fixture.Select(`SELECT atttypid::bigint AS atttypid, atttypmod
FROM pg_catalog.pg_attribute
WHERE attrelid = 'public.xid8_array_values'::regclass::oid AND attnum = 2 AND attname::text = 'v' AND NOT attisdropped`,
			[]string{"atttypid", "atttypmod"}, []string{"INT8", "INT4"}, [][]any{{int64(271), int64(-1)}})
		run(attribute)

		// Native controls have no PostgreSQL API counterpart.
		if !b.PG {
			var dump bytes.Buffer
			if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
				t.Fatal("dump xid8[] storage:", err)
			}
			if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
				t.Fatal("reset xid8[] storage:", err)
			}
			run(fixture.Select(`SELECT to_regclass('public.xid8_array_values') IS NULL AS gone`,
				[]string{"gone"}, []string{"BOOL"}, [][]any{{true}}))
			if err := stuntgres.Restore(p.Ctx, p.Native, &dump); err != nil {
				t.Fatal("restore xid8[] storage:", err)
			}
			run(attribute)
			run(allRows)
		}
	})
}
