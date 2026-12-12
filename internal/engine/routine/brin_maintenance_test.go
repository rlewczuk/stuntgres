package routine

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/sqltype"
	"testing"
)

func TestBrinMaintenanceDeclarations(t *testing.T) {
	for _, tc := range []struct {
		name   string
		oid    uint32
		inputs []sqltype.ID
		result sqltype.ID
	}{
		{"brin_summarize_new_values", 3952, []sqltype.ID{sqltype.Regclass}, sqltype.Int4},
		{"brin_summarize_range", 3999, []sqltype.ID{sqltype.Regclass, sqltype.Int8}, sqltype.Int4},
		{"brin_desummarize_range", 4014, []sqltype.ID{sqltype.Regclass, sqltype.Int8}, sqltype.Void},
	} {
		d, err := LookupBuiltinRoutineDeclaration(functions.CatalogRoutineProvider, tc.name, tc.inputs)
		if err != nil {
			t.Fatal(err)
		}
		if uint32(d.Identity.ID) != tc.oid || d.Kind != catalog.FunctionRoutine || uint32(d.Result) != uint32(tc.result) || !d.Strict || d.Volatility != expr.Volatile || d.Parallel != 'u' || d.ReturnsSet || d.Defaults != 0 || d.Variadic != 0 || d.Providers != functions.CatalogRoutineProvider {
			t.Fatal("wrong released declaration", d)
		}
	}
}
