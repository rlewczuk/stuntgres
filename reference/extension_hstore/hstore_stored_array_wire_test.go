package reference_test

import (
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"stuntgres/reference/fixture"
)

func TestReferenceHstoreStoredArrayWire(t *testing.T) {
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
			for _, setup := range []struct{ query, tag string }{
				{"CREATE EXTENSION hstore", "CREATE EXTENSION"},
				{hstoreStoredArrayDDL, "CREATE TABLE"},
			} {
				results, err := conn.Exec(f.Ctx, setup.query).ReadAll()
				if err != nil || len(results) != 1 || results[0].CommandTag.String() != setup.tag {
					t.Fatalf("%s: results=%v err=%v", setup.query, results, err)
				}
			}
			readIDs := func(query string, count int) []uint32 {
				t.Helper()
				results, err := conn.Exec(f.Ctx, query).ReadAll()
				if err != nil || len(results) != 1 || len(results[0].Rows) != 1 || len(results[0].Rows[0]) != count {
					t.Fatalf("%s: results=%v err=%v", query, results, err)
				}
				row := results[0].Rows[0]
				out := make([]uint32, count)
				for i, cell := range row {
					n, err := strconv.ParseUint(string(cell), 10, 32)
					if err != nil || n == 0 {
						t.Fatalf("invalid catalog identity %q: %v", cell, err)
					}
					out[i] = uint32(n)
				}
				return out
			}
			types := readIDs(`SELECT oid, typarray FROM pg_catalog.pg_type WHERE oid = 'public.hstore'::regtype::oid`, 2)
			element := readIDs(`SELECT typelem FROM pg_catalog.pg_type WHERE oid = 'public._hstore'::regtype::oid`, 1)
			attribute := readIDs(`SELECT attrelid, attnum, atttypid FROM pg_catalog.pg_attribute
WHERE attrelid = 'public.hs_stored_array'::regclass::oid AND attname = 'items' AND NOT attisdropped`, 3)
			if types[0] == types[1] || types[0] != element[0] || attribute[1] != 2 || attribute[2] != types[1] {
				t.Fatalf("identity: scalar/array=%v element=%v attribute=%v", types, element, attribute)
			}
			want := pgconn.FieldDescription{
				Name: "items", TableOID: attribute[0], TableAttributeNumber: uint16(attribute[1]),
				DataTypeOID: types[1], DataTypeSize: -1, TypeModifier: -1, Format: 0,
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

			const query = `SELECT items FROM public.hs_stored_array LIMIT 0`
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

			const statement = "hstore_stored_array_metadata"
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
