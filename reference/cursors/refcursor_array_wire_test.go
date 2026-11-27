package reference_test

import (
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"stuntgres/reference/fixture"
)

func TestReferenceRefcursorArrayWire(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			conn, err := pgconn.Connect(f.Ctx, f.DSNFor(b))
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := conn.Close(f.Ctx); err != nil {
					t.Errorf("close wire connection: %v", err)
				}
			}()
			results, err := conn.Exec(f.Ctx, refcursorArrayDDL).ReadAll()
			if err != nil || len(results) != 1 || results[0].CommandTag.String() != "CREATE TABLE" {
				t.Fatalf("create refcursor array table: results=%v err=%v", results, err)
			}

			results, err = conn.Exec(f.Ctx, `SELECT attrelid::bigint, attnum
FROM pg_catalog.pg_attribute
WHERE attrelid = 'public.refcursor_array_values'::regclass::oid
  AND attname::text = 'names' AND NOT attisdropped`).ReadAll()
			if err != nil || len(results) != 1 || len(results[0].Rows) != 1 || len(results[0].Rows[0]) != 2 {
				t.Fatalf("live names attribute: results=%v err=%v", results, err)
			}
			row := results[0].Rows[0]
			oid, err := strconv.ParseUint(string(row[0]), 10, 32)
			if err != nil || oid == 0 {
				t.Fatalf("live names attribute: invalid relation OID %q: %v", row[0], err)
			}
			attnum, err := strconv.ParseUint(string(row[1]), 10, 16)
			if err != nil || attnum != 2 {
				t.Fatalf("live names attribute: attnum=%q err=%v, want 2", row[1], err)
			}
			want := pgconn.FieldDescription{
				Name: "names", TableOID: uint32(oid), TableAttributeNumber: uint16(attnum),
				DataTypeOID: 2201, DataTypeSize: -1, TypeModifier: -1, Format: 0,
			}
			checkFields := func(route string, fields []pgconn.FieldDescription) {
				t.Helper()
				if len(fields) != 1 || fields[0] != want {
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
					t.Errorf("%s: tag=%q err=%v, want SELECT 0", route, tag, err)
				}
			}

			const query = `SELECT names FROM public.refcursor_array_values LIMIT 0`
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

			const statement = "refcursor_array_metadata"
			desc, err := conn.Prepare(f.Ctx, statement, query, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(desc.ParamOIDs) != 0 {
				t.Errorf("prepared Describe unexpectedly returned parameter OIDs %v", desc.ParamOIDs)
			}
			checkFields("prepared Describe", desc.Fields)
			checkEmpty("prepared SELECT", conn.ExecPrepared(f.Ctx, statement, nil, nil, nil))
		})
	}
}
