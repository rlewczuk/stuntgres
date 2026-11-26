package reference_test

import (
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"stuntgres/reference/fixture"
)

func TestReferenceMoneyArrayWire(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			conn, err := pgconn.Connect(f.Ctx, f.DSNFor(b))
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close(f.Ctx)
			results, err := conn.Exec(f.Ctx, moneyArrayDDL).ReadAll()
			if err != nil || len(results) != 1 || results[0].CommandTag.String() != "CREATE TABLE" {
				t.Fatalf("create money[] table: results=%v err=%v", results, err)
			}

			simple := conn.Exec(f.Ctx, moneyArrayEmpty)
			if !simple.NextResult() {
				t.Fatalf("empty simple SELECT: %v", simple.Close())
			}
			checkMoneyArrayWireEmpty(t, simple.ResultReader())
			if simple.NextResult() {
				t.Error("simple SELECT returned an additional result")
			}
			if err := simple.Close(); err != nil {
				t.Fatal(err)
			}

			const statement = "money_array_metadata"
			desc, err := conn.Prepare(f.Ctx, statement, moneyArrayEmpty, nil)
			if err != nil {
				t.Fatal(err)
			}
			checkMoneyArrayWireFields(t, desc.Fields)
			checkMoneyArrayWireEmpty(t, conn.ExecPrepared(f.Ctx, statement, nil, nil, nil))

			results, err = conn.Exec(f.Ctx, "SELECT 1").ReadAll()
			if err != nil || len(results) != 1 || len(results[0].Rows) != 1 ||
				len(results[0].Rows[0]) != 1 || string(results[0].Rows[0][0]) != "1" {
				t.Fatalf("follow-up SELECT on the same connection: results=%v err=%v", results, err)
			}
		})
	}
}

func checkMoneyArrayWireFields(t *testing.T, fields []pgconn.FieldDescription) {
	t.Helper()
	if len(fields) != 1 {
		t.Errorf("money[] fields = %+v, want one field", fields)
		return
	}
	f := fields[0]
	if f.Name != "v" || f.DataTypeOID != 791 || f.DataTypeSize != -1 || f.TypeModifier != -1 || f.Format != 0 {
		t.Errorf("money[] field = %+v, want v, OID 791, size -1, typmod -1 and text format", f)
	}
}

func checkMoneyArrayWireEmpty(t *testing.T, reader *pgconn.ResultReader) {
	t.Helper()
	// FieldDescriptions must be read while the empty result is live.
	checkMoneyArrayWireFields(t, reader.FieldDescriptions())
	if reader.NextRow() {
		t.Error("money[] projection unexpectedly returned a row")
	}
	if tag, err := reader.Close(); err != nil || tag.String() != "SELECT 0" {
		t.Errorf("empty money[] projection: tag=%q err=%v, want SELECT 0", tag, err)
	}
}
