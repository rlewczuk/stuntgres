package reference_test

import (
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"stuntgres/reference/fixture"
)

func TestReferenceFTSTsvectorArrayWire(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			conn, err := pgconn.Connect(f.Ctx, f.DSNFor(b))
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close(f.Ctx)
			results, err := conn.Exec(f.Ctx, ftsTsvectorArrayDDL).ReadAll()
			if err != nil || len(results) != 1 || results[0].CommandTag.String() != "CREATE TABLE" {
				t.Fatalf("create vector array table: results=%v err=%v", results, err)
			}

			results, err = conn.Exec(f.Ctx, `SELECT attrelid::bigint, attnum FROM pg_catalog.pg_attribute
WHERE attrelid = 'public.fts_vector_arrays'::regclass::oid AND attname = 'vectors' AND NOT attisdropped`).ReadAll()
			if err != nil || len(results) != 1 || results[0].CommandTag.String() != "SELECT 1" ||
				len(results[0].Rows) != 1 || len(results[0].Rows[0]) != 2 {
				t.Fatalf("live array attribute: results=%v err=%v", results, err)
			}
			attribute := results[0].Rows[0]
			tableOID, err := strconv.ParseUint(string(attribute[0]), 10, 32)
			if err != nil || tableOID == 0 {
				t.Fatalf("live table OID %q: %v", attribute[0], err)
			}
			attnum, err := strconv.ParseUint(string(attribute[1]), 10, 16)
			if err != nil || attnum != 2 {
				t.Fatalf("live attribute number %q: %v, want 2", attribute[1], err)
			}
			want := pgconn.FieldDescription{
				Name: "vectors", TableOID: uint32(tableOID), TableAttributeNumber: uint16(attnum),
				DataTypeOID: 3643, DataTypeSize: -1, TypeModifier: -1, Format: 0,
			}
			checkFields := func(route string, fields []pgconn.FieldDescription) {
				t.Helper()
				if len(fields) != 1 || fields[0] != want {
					t.Errorf("%s fields=%+v, want [%+v]", route, fields, want)
				}
			}
			checkEmpty := func(route string, reader *pgconn.ResultReader) {
				t.Helper()
				// pgconn.ResultReader.Read only retains descriptions for nonempty rows.
				checkFields(route, reader.FieldDescriptions())
				if reader.NextRow() {
					t.Errorf("%s unexpectedly returned a row", route)
				}
				if tag, err := reader.Close(); err != nil || tag.String() != "SELECT 0" {
					t.Errorf("%s: tag=%q err=%v, want SELECT 0", route, tag, err)
				}
			}

			const query = `SELECT vectors FROM public.fts_vector_arrays LIMIT 0`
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

			const statement = "fts_vector_array_metadata"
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
