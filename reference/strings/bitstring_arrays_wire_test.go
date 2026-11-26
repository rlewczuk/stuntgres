package reference_test

import (
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"stuntgres/reference/fixture"
)

func TestReferenceBitstringArraysWire(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, backend := range f.Backends() {
		t.Run(backend.Name, func(t *testing.T) {
			conn, err := pgconn.Connect(f.Ctx, f.DSNFor(backend))
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close(f.Ctx)

			ddl, err := conn.Exec(f.Ctx, bitstringArrayDDL).ReadAll()
			if err != nil {
				t.Fatalf("create bitstring array table: %v", err)
			}
			if len(ddl) != 1 {
				t.Fatalf("CREATE TABLE result count = %d, want 1", len(ddl))
			}
			if tag := ddl[0].CommandTag; tag.String() != "CREATE TABLE" || tag.RowsAffected() != 0 || len(ddl[0].Rows) != 0 {
				t.Fatalf("CREATE TABLE tag = %q, affected = %d, rows = %d; want CREATE TABLE, 0, 0", tag, tag.RowsAffected(), len(ddl[0].Rows))
			}

			catalog, err := conn.Exec(f.Ctx, bitstringArrayCatalog).ReadAll()
			if err != nil {
				t.Fatalf("read bitstring array catalog: %v", err)
			}
			if len(catalog) != 1 {
				t.Fatalf("catalog result count = %d, want 1", len(catalog))
			}
			checkBitstringArrayWireCatalog(t, catalog[0])

			const query = bitstringArraySelect + " LIMIT 0"
			simple := conn.Exec(f.Ctx, query)
			if !simple.NextResult() {
				t.Fatalf("simple query has no result: %v", simple.Close())
			}
			checkBitstringArrayWireEmpty(t, "simple query", simple.ResultReader())
			if simple.NextResult() {
				t.Error("simple query returned another result")
			}
			if err := simple.Close(); err != nil {
				t.Fatalf("drain simple query: %v", err)
			}

			const statement = "bitstring_array_metadata"
			description, err := conn.Prepare(f.Ctx, statement, query, nil)
			if err != nil {
				t.Fatalf("prepare bitstring array SELECT: %v", err)
			}
			checkBitstringArrayWireFields(t, "statement Describe", description.Fields)

			// ExecPrepared describes the actual bound portal, not the cached statement.
			portal := conn.ExecPrepared(f.Ctx, statement, nil, nil, nil)
			checkBitstringArrayWireEmpty(t, "portal Describe/Execute", portal)
		})
	}
}

func checkBitstringArrayWireCatalog(t *testing.T, result *pgconn.Result) {
	t.Helper()
	wantFields := [...]struct {
		name string
		oid  uint32
	}{
		{"col", 25}, {"array_name", 25}, {"array_oid", 20},
		{"element_oid", 20}, {"typmod", 23}, {"reverse_oid", 20},
	}
	if len(result.FieldDescriptions) != len(wantFields) {
		t.Fatalf("catalog fields = %+v, want %d fields", result.FieldDescriptions, len(wantFields))
	}
	for i, want := range wantFields {
		got := result.FieldDescriptions[i]
		if got.Name != want.name || got.DataTypeOID != want.oid || got.Format != 0 {
			t.Errorf("catalog field %d = %+v, want name %q, type OID %d, text format", i, got, want.name, want.oid)
		}
	}
	wantRows := [...][6]string{
		{"b1", "_bit", "1561", "1560", "1", "1561"},
		{"b8", "_bit", "1561", "1560", "8", "1561"},
		{"v", "_varbit", "1563", "1562", "-1", "1563"},
	}
	if len(result.Rows) != len(wantRows) {
		t.Fatalf("catalog row count = %d, want %d", len(result.Rows), len(wantRows))
	}
	for i, want := range wantRows {
		got := result.Rows[i]
		if len(got) != len(want) {
			t.Fatalf("catalog row %d has %d cells, want %d", i, len(got), len(want))
		}
		for j, cell := range got {
			if string(cell) != want[j] {
				t.Errorf("catalog row %d field %s = %q, want %q", i, wantFields[j].name, cell, want[j])
			}
		}
	}
}

func checkBitstringArrayWireEmpty(t *testing.T, route string, reader *pgconn.ResultReader) {
	t.Helper()
	// Read only materializes fields when there is a row; inspect the live reader.
	checkBitstringArrayWireFields(t, route, reader.FieldDescriptions())
	if reader.NextRow() {
		t.Errorf("%s returned a row, want none", route)
	}
	tag, err := reader.Close()
	if err != nil {
		t.Errorf("%s: %v", route, err)
	} else if tag.String() != "SELECT 0" {
		t.Errorf("%s command tag = %q, want SELECT 0", route, tag)
	}
}

func checkBitstringArrayWireFields(t *testing.T, route string, fields []pgconn.FieldDescription) {
	t.Helper()
	want := [...]struct {
		name   string
		oid    uint32
		typmod int32
	}{
		{"b1", 1561, 1},
		{"b8", 1561, 8},
		{"v", 1563, -1},
	}
	if len(fields) != len(want) {
		t.Errorf("%s fields = %+v, want %d fields", route, fields, len(want))
		return
	}
	for i, field := range fields {
		expected := want[i]
		if field.Name != expected.name || field.DataTypeOID != expected.oid || field.TypeModifier != expected.typmod || field.DataTypeSize != -1 || field.Format != 0 {
			t.Errorf("%s field %d = %+v, want name %q, type OID %d, typmod %d, type size -1, text format", route, i, field, expected.name, expected.oid, expected.typmod)
		}
	}
}
