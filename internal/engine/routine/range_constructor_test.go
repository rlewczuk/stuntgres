package routine

import (
	"testing"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

func TestBuiltinRangeConstructorRoutineDeclarations(t *testing.T) {
	specs := []struct {
		oid     ids.OID
		name    string
		sig     catalog.ProcedureSignature
		result  ids.OID
		formals []sqltype.ID
		source  string
	}{
		{3840, "int4range", "23,23", 3904, []sqltype.ID{sqltype.Int4, sqltype.Int4}, "range_constructor2"},
		{3841, "int4range", "23,23,25", 3904, []sqltype.ID{sqltype.Int4, sqltype.Int4, sqltype.Text}, "range_constructor3"},
		{3844, "numrange", "1700,1700", 3906, []sqltype.ID{sqltype.Numeric, sqltype.Numeric}, "range_constructor2"},
		{3845, "numrange", "1700,1700,25", 3906, []sqltype.ID{sqltype.Numeric, sqltype.Numeric, sqltype.Text}, "range_constructor3"},
		{3933, "tsrange", "1114,1114", 3908, []sqltype.ID{sqltype.Timestamp, sqltype.Timestamp}, "range_constructor2"},
		{3934, "tsrange", "1114,1114,25", 3908, []sqltype.ID{sqltype.Timestamp, sqltype.Timestamp, sqltype.Text}, "range_constructor3"},
		{3937, "tstzrange", "1184,1184", 3910, []sqltype.ID{sqltype.Timestamptz, sqltype.Timestamptz}, "range_constructor2"},
		{3938, "tstzrange", "1184,1184,25", 3910, []sqltype.ID{sqltype.Timestamptz, sqltype.Timestamptz, sqltype.Text}, "range_constructor3"},
		{3941, "daterange", "1082,1082", 3912, []sqltype.ID{sqltype.Date, sqltype.Date}, "range_constructor2"},
		{3942, "daterange", "1082,1082,25", 3912, []sqltype.ID{sqltype.Date, sqltype.Date, sqltype.Text}, "range_constructor3"},
		{3945, "int8range", "20,20", 3926, []sqltype.ID{sqltype.Int8, sqltype.Int8}, "range_constructor2"},
		{3946, "int8range", "20,20,25", 3926, []sqltype.ID{sqltype.Int8, sqltype.Int8, sqltype.Text}, "range_constructor3"},
	}

	procs := make(map[ids.OID]catalog.Procedure)
	for _, p := range BuiltinProcedures(authorization.PrincipalRef{}) {
		procs[p.Address().ObjectID] = p
	}

	for _, tc := range specs {
		d := BuiltinRoutine(tc.oid)
		identity := catalog.RoutineIdentity{ID: tc.oid, Namespace: ids.PGCatalogNamespaceOID, Name: tc.name, Signature: tc.sig}
		if d == nil || d.Identity != identity || d.Kind != catalog.FunctionRoutine || d.Result != tc.result || d.Strict || d.Volatility != expr.Immutable || d.Parallel != 's' || d.ReturnsSet || d.Variadic != 0 || d.Defaults != 0 || d.Providers != functions.RangeRoutineProvider || d.Outputs != nil {
			t.Fatalf("oid %d (%s): unexpected declaration %+v", tc.oid, tc.name, d)
		}
		got, err := LookupBuiltinRoutineDeclaration(functions.RangeRoutineProvider, tc.name, tc.formals)
		if err != nil || got != d {
			t.Fatalf("oid %d (%s): LookupBuiltinRoutineDeclaration = %v, %v", tc.oid, tc.name, got, err)
		}
		if _, err := LookupBuiltinRoutineDeclaration(functions.OperatorRoutineProvider, tc.name, tc.formals); err == nil {
			t.Fatalf("oid %d (%s): unexpected operator provider match", tc.oid, tc.name)
		}
		p, ok := procs[tc.oid]
		if !ok {
			t.Fatalf("oid %d (%s): missing from BuiltinProcedures", tc.oid, tc.name)
		}
		if p.Builtin != d || p.Signature != tc.sig || p.Result != tc.result || p.Cost != 1 || p.Display.Language != catalog.InternalRoutineLanguage || p.Display.Source != tc.source || p.InputNames != nil || p.LiteralDefaults != nil || p.DeclarationBody != nil || p.SecurityDefiner || p.ACL.Explicit {
			t.Fatalf("oid %d (%s): unexpected procedure metadata %+v", tc.oid, tc.name, p)
		}
	}
}
