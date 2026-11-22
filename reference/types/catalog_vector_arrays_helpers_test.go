package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

// Companion arrays have ordinary array transport, while extracted leaves retain
// scalar-vector transport. Keep the caller's Step and both metadata contracts.
func catalogVectorCompanionRows(t *testing.T, p *fixture.Pair, b fixture.Backend, executor fixture.Executor, s fixture.Step) {
	t.Helper()
	raw := s.RawTypes
	if raw == nil {
		raw = s.Types
	}
	array := fixture.ArrayReferenceSelect(s.Query, s.Columns, s.Types, raw, s.Rows, b.PG, s.Args...)
	previous := s.CheckMetadata
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		if previous != nil {
			previous(t, rows)
		}
		array.CheckMetadata(t, rows)
		columns, err := rows.ColumnTypes()
		if err != nil {
			t.Fatal(err)
		}
		for i, typ := range s.Types {
			if typ != "_INT2VECTOR" && typ != "_OIDVECTOR" {
				continue
			}
			if p, z, ok := columns[i].DecimalSize(); p != 0 || z != 0 || ok {
				t.Fatalf("%s DecimalSize=%d/%d/%t", typ, p, z, ok)
			}
		}
	}
	catalogVectorRows(t, p, b, executor, s)
}
