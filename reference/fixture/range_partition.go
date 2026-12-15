package fixture

import (
	"database/sql"
	"math"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// All RANGE scenarios share the actual fixture backend/recorder and assertion routes.
func RangePartitionScenario(t *testing.T, body func(*testing.T, *Pair, Backend)) {
	t.Helper()
	p := NewScenario(t)
	for _, backend := range p.Backends() {
		t.Run(backend.Name, func(t *testing.T) { body(t, p, backend) })
	}
}

func RangePartitionError(query, code, message string, fields Diagnostic) Step {
	fields.Code, fields.Message = code, message
	s := ImplicitError(query, fields)
	s.ErrorStage = "execute"
	return s
}

// Position predictions count SQL characters, including quoted UTF8 identifiers.
// Each caller supplies the exact independently chosen deciding occurrence.
func RangePartitionPosition(query, token string) string {
	i := strings.Index(query, token)
	if i < 0 {
		panic("range diagnostic token absent")
	}
	return strconv.Itoa(utf8.RuneCountInString(query[:i]) + 1)
}

func RangePartitionRows(query string, values ...int64) Step {
	rows := make([][]any, len(values))
	for i, value := range values {
		rows[i] = []any{value}
	}
	return Select(query, []string{"k"}, []string{"INT4"}, rows)
}

func RangePartitionMiss(query, table, keys, values string) Step {
	detail := "Partition key of the failing row contains (" + keys + ") = (" + values + ")."
	return RangePartitionError(query, "23514", "no partition of relation \""+table+"\" found for row", Diagnostic{Schema: "public", Table: table, Detail: detail})
}

func RangePartitionMetadata(pg bool, names, types []string, nullable []bool) func(*testing.T, *sql.Rows) {
	return func(t *testing.T, rows *sql.Rows) {
		columns, err := rows.ColumnTypes()
		if err != nil {
			t.Fatal(err)
		}
		TableDDLColumnTypes(t, pg, columns, names, types, nullable)
		for _, column := range columns {
			wantLength, wantLengthKnown := int64(0), false
			if column.DatabaseTypeName() == "TEXT" {
				wantLength, wantLengthKnown = math.MaxInt64, true
			}
			if n, known := column.Length(); n != wantLength || known != wantLengthKnown {
				t.Fatalf("length got %d/%t want %d/%t", n, known, wantLength, wantLengthKnown)
			}
			if precision, scale, known := column.DecimalSize(); precision != 0 || scale != 0 || known {
				t.Fatalf("unexpected decimal metadata %d/%d/%t", precision, scale, known)
			}
		}
	}
}
