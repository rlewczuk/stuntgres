package reference_test

import (
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"stuntgres/reference/fixture"
)

func TestReferenceMACADDRArrayWire(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			conn, err := pgconn.Connect(f.Ctx, f.DSNFor(b))
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close(f.Ctx)
			results, err := conn.Exec(f.Ctx, macaddrArrayDDL).ReadAll()
			if err != nil || len(results) != 1 || results[0].CommandTag.String() != "CREATE TABLE" {
				t.Fatalf("create array table: results=%v err=%v", results, err)
			}
			results, err = conn.Exec(f.Ctx, `SELECT 'public.mac_array_values'::regclass::oid`).ReadAll()
			if err != nil || len(results) != 1 || len(results[0].Rows) != 1 || len(results[0].Rows[0]) != 1 {
				t.Fatalf("table identity: results=%v err=%v", results, err)
			}
			oid, err := strconv.ParseUint(string(results[0].Rows[0][0]), 10, 32)
			if err != nil || oid == 0 {
				t.Fatalf("table identity: oid=%d err=%v", oid, err)
			}
			want := pgconn.FieldDescription{
				Name: "addresses", TableOID: uint32(oid), TableAttributeNumber: 2,
				DataTypeOID: 1040, DataTypeSize: -1, TypeModifier: -1, Format: 0,
			}
			checkFields := func(fields []pgconn.FieldDescription) {
				t.Helper()
				if len(fields) != 1 || fields[0] != want {
					t.Fatalf("wire fields: got %+v, want %+v", fields, want)
				}
			}
			checkEmpty := func(reader *pgconn.ResultReader) {
				t.Helper()
				checkFields(reader.FieldDescriptions())
				if reader.NextRow() {
					t.Error("empty array projection returned a row")
				}
				if tag, err := reader.Close(); err != nil || tag.String() != "SELECT 0" {
					t.Fatalf("empty array projection: tag=%q err=%v", tag, err)
				}
			}

			simple := conn.Exec(f.Ctx, macaddrArrayEmpty)
			if !simple.NextResult() {
				t.Fatalf("empty simple SELECT: %v", simple.Close())
			}
			checkEmpty(simple.ResultReader())
			if simple.NextResult() {
				t.Error("simple SELECT returned an additional result")
			}
			if err := simple.Close(); err != nil {
				t.Fatal(err)
			}

			const statement = "macaddr_array_metadata"
			desc, err := conn.Prepare(f.Ctx, statement, macaddrArrayEmpty, nil)
			if err != nil {
				t.Fatal(err)
			}
			checkFields(desc.Fields)
			checkEmpty(conn.ExecPrepared(f.Ctx, statement, nil, nil, nil))

			results, err = conn.Exec(f.Ctx, "SELECT 1").ReadAll()
			if err != nil || len(results) != 1 || results[0].CommandTag.String() != "SELECT 1" ||
				len(results[0].Rows) != 1 || len(results[0].Rows[0]) != 1 || string(results[0].Rows[0][0]) != "1" {
				t.Fatalf("follow-up SELECT on the same connection: results=%v err=%v", results, err)
			}
		})
	}
}
