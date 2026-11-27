package reference_test

import (
	"slices"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"stuntgres/reference/fixture"
)

func TestReferenceGeometryCompanionArraysWire(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			conn, err := pgconn.Connect(f.Ctx, f.DSNFor(b))
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close(f.Ctx)
			results, err := conn.Exec(f.Ctx, geometryArraysDDL).ReadAll()
			if err != nil || len(results) != 1 || results[0].CommandTag.String() != "CREATE TABLE" {
				t.Fatalf("create array table: results=%v err=%v", results, err)
			}

			results, err = conn.Exec(f.Ctx, `SELECT attrelid::bigint, attname::text, attnum
FROM pg_catalog.pg_attribute
WHERE attrelid = 'public.geom_arrays_values'::regclass::oid AND attnum > 0 AND NOT attisdropped
ORDER BY attnum`).ReadAll()
			if err != nil || len(results) != 1 || len(results[0].Rows) != len(geometryArrayTypes)+1 {
				t.Fatalf("live relation and attributes: results=%v err=%v", results, err)
			}
			want := make([]pgconn.FieldDescription, 0, len(geometryArrayTypes))
			var tableOID, lastAttnum uint64
			for i, row := range results[0].Rows {
				if len(row) != 3 {
					t.Fatalf("catalog row %d: got %q, want relation OID, name and attnum", i, row)
				}
				oid, err := strconv.ParseUint(string(row[0]), 10, 32)
				if err != nil || oid == 0 {
					t.Fatalf("catalog row %d: invalid relation OID %q: %v", i, row[0], err)
				}
				attnum, err := strconv.ParseUint(string(row[2]), 10, 16)
				if err != nil || attnum <= lastAttnum {
					t.Fatalf("catalog row %d: invalid attnum %q after %d: %v", i, row[2], lastAttnum, err)
				}
				lastAttnum = attnum
				if i == 0 {
					if string(row[1]) != "id" {
						t.Fatalf("leading catalog column: got %q, want id", row[1])
					}
					tableOID = oid
					continue
				}
				typ := geometryArrayTypes[i-1]
				if oid != tableOID || string(row[1]) != typ.column {
					t.Fatalf("catalog row %d: got table %d column %q, want table %d column %s", i, oid, row[1], tableOID, typ.column)
				}
				want = append(want, pgconn.FieldDescription{
					Name: typ.column, TableOID: uint32(tableOID), TableAttributeNumber: uint16(attnum),
					DataTypeOID: typ.arrayOID, DataTypeSize: -1, TypeModifier: -1, Format: 0,
				})
			}

			checkFields := func(route string, fields []pgconn.FieldDescription) {
				t.Helper()
				if !slices.Equal(fields, want) {
					t.Errorf("%s fields: got %+v, want %+v", route, fields, want)
				}
			}
			checkEmpty := func(route string, reader *pgconn.ResultReader) {
				t.Helper()
				checkFields(route, reader.FieldDescriptions())
				if reader.NextRow() {
					t.Errorf("%s returned an unexpected row", route)
				}
				if tag, err := reader.Close(); err != nil || tag.String() != "SELECT 0" {
					t.Fatalf("%s: tag=%q err=%v, want SELECT 0", route, tag, err)
				}
			}

			const query = `SELECT ` + geometryArrayColumns + ` FROM public.geom_arrays_values LIMIT 0`
			simple := conn.Exec(f.Ctx, query)
			if !simple.NextResult() {
				t.Fatalf("empty simple SELECT: %v", simple.Close())
			}
			checkEmpty("simple SELECT", simple.ResultReader())
			if simple.NextResult() {
				t.Error("simple SELECT returned an additional result")
			}
			if err := simple.Close(); err != nil {
				t.Fatal(err)
			}

			const statement = "geom_arrays_metadata"
			desc, err := conn.Prepare(f.Ctx, statement, query, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(desc.ParamOIDs) != 0 {
				t.Errorf("prepared Describe unexpectedly returned parameter OIDs %v", desc.ParamOIDs)
			}
			checkFields("prepared Describe", desc.Fields)
			checkEmpty("prepared SELECT", conn.ExecPrepared(f.Ctx, statement, nil, nil, nil))

			results, err = conn.Exec(f.Ctx, "SELECT 1").ReadAll()
			if err != nil || len(results) != 1 || results[0].CommandTag.String() != "SELECT 1" ||
				len(results[0].Rows) != 1 || len(results[0].Rows[0]) != 1 || string(results[0].Rows[0][0]) != "1" {
				t.Fatalf("follow-up SELECT on the same connection: results=%v err=%v", results, err)
			}
		})
	}
}
