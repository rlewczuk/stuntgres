package reference_test

import (
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"stuntgres/reference/fixture"
)

func TestReferenceINETCompanionArraysWire(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			conn, err := pgconn.Connect(f.Ctx, f.DSNFor(b))
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close(f.Ctx)
			results, err := conn.Exec(f.Ctx, inetArraysDDL).ReadAll()
			if err != nil || len(results) != 1 || results[0].CommandTag.String() != "CREATE TABLE" {
				t.Fatalf("create array table: results=%v err=%v", results, err)
			}

			simple := conn.Exec(f.Ctx, inetArraysEmpty)
			if !simple.NextResult() {
				t.Fatalf("empty simple SELECT: %v", simple.Close())
			}
			checkINETArraysWireEmpty(t, simple.ResultReader())
			if simple.NextResult() {
				t.Error("simple SELECT returned an additional result")
			}
			if err := simple.Close(); err != nil {
				t.Fatal(err)
			}

			const statement = "inet_arrays_metadata"
			desc, err := conn.Prepare(f.Ctx, statement, inetArraysEmpty, nil)
			if err != nil {
				t.Fatal(err)
			}
			checkINETArraysWireFields(t, desc.Fields)
			checkINETArraysWireEmpty(t, conn.ExecPrepared(f.Ctx, statement, nil, nil, nil))

			results, err = conn.Exec(f.Ctx, "SELECT 1").ReadAll()
			if err != nil || len(results) != 1 || results[0].CommandTag.String() != "SELECT 1" ||
				len(results[0].Rows) != 1 || len(results[0].Rows[0]) != 1 || string(results[0].Rows[0][0]) != "1" {
				t.Fatalf("follow-up SELECT on the same connection: results=%v err=%v", results, err)
			}
		})
	}
}

func checkINETArraysWireFields(t *testing.T, fields []pgconn.FieldDescription) {
	t.Helper()
	want := [...]struct {
		name string
		oid uint32
	}{{"hosts", 1041}, {"networks", 651}}
	if len(fields) != len(want) {
		t.Errorf("array fields = %+v, want %d fields", fields, len(want))
		return
	}
	for i, w := range want {
		f := fields[i]
		if f.Name != w.name || f.DataTypeOID != w.oid || f.DataTypeSize != -1 || f.TypeModifier != -1 || f.Format != 0 {
			t.Errorf("array field %d = %+v, want %s, OID %d, size -1, typmod -1 and text format", i, f, w.name, w.oid)
		}
	}
}

func checkINETArraysWireEmpty(t *testing.T, reader *pgconn.ResultReader) {
	t.Helper()
	checkINETArraysWireFields(t, reader.FieldDescriptions())
	if reader.NextRow() {
		t.Error("empty array projection unexpectedly returned a row")
	}
	if tag, err := reader.Close(); err != nil || tag.String() != "SELECT 0" {
		t.Errorf("empty array projection: tag=%q err=%v, want SELECT 0", tag, err)
	}
}
