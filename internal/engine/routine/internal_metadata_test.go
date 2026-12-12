package routine

import (
	"strconv"
	"strings"
	"testing"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

func TestRoutineInternalMetadataDescriptors(t *testing.T) {
	// Independent released parser/vector/DDL-receiver/RI roster. This is not
	// the complete identity ledger and does not grant executable providers.
	roster := [...]ids.OID{40, 41, 54, 55, 88, 2410, 2411, 2420, 2421, 3717, 3718, 3719, 3720, 3721, 1644, 1645, 1646, 1647, 1648, 1649, 1650, 1651, 1652, 1653, 1654, 1655}
	seen := make(map[uint32]int)
	for _, d := range BuiltinProcedures(authorization.PrincipalRef{}) {
		if d.Builtin == nil {
			continue
		}
		for _, id := range roster {
			if d.Address().ObjectID != id {
				continue
			}
			seen[uint32(id)]++
			if d.Builtin != BuiltinRoutine(id) || d.Builtin.Providers != 0 || d.RoutineKind != catalog.FunctionRoutine || !d.Strict || d.ReturnsSet() || d.Display.Language != catalog.InternalRoutineLanguage || d.Display.Source != d.Name() || d.Display.HasBinary || d.SQL != nil || d.SQLBody != nil || d.SQLDefaults != nil || d.CostEstimate() != 1 {
				t.Fatalf("invalid metadata-only descriptor: %+v", d)
			}
			want := expr.Immutable
			if id >= 1644 && id <= 1655 {
				want = expr.Volatile
			}
			if d.Volatility != want || d.Builtin.Parallel != 's' || d.Builtin.Defaults != 0 || d.Builtin.Variadic != 0 {
				t.Fatal("released routine attributes", d)
			}
			var inputs []sqltype.ID
			if d.Signature != "" {
				for token := range strings.SplitSeq(string(d.Signature), ",") {
					n, err := strconv.ParseUint(token, 10, 32)
					if err != nil {
						t.Fatal(err)
					}
					inputs = append(inputs, sqltype.ID(n))
				}
			}
			for _, provider := range []expr.RoutineProvider{functions.CatalogRoutineProvider, functions.OperatorRoutineProvider} {
				if _, err := LookupBuiltinRoutineDeclaration(provider, d.Name(), inputs); err == nil {
					t.Fatal("metadata descriptor acquired executable authority", d.Name())
				}
			}
		}
	}
	for _, id := range roster {
		if seen[uint32(id)] != 1 {
			t.Fatal("descriptor multiplicity", id, seen[uint32(id)])
		}
	}
}

func TestRoutineOperatorEstimatorMetadataDescriptors(t *testing.T) {
	// REL_18_6 pg_proc.dat and pg_proc.h defaults independently specify this
	// bounded roster. Metadata never supplies an executable scalar provider.
	roster := []struct {
		id        ids.OID
		name      string
		signature catalog.ProcedureSignature
	}{
		{101, "eqsel", "2281,26,2281,23"},
		{102, "neqsel", "2281,26,2281,23"},
		{103, "scalarltsel", "2281,26,2281,23"},
		{104, "scalargtsel", "2281,26,2281,23"},
		{105, "eqjoinsel", "2281,26,2281,21,2281"},
		{106, "neqjoinsel", "2281,26,2281,21,2281"},
		{107, "scalarltjoinsel", "2281,26,2281,21,2281"},
		{108, "scalargtjoinsel", "2281,26,2281,21,2281"},
		{336, "scalarlesel", "2281,26,2281,23"},
		{337, "scalargesel", "2281,26,2281,23"},
		{386, "scalarlejoinsel", "2281,26,2281,21,2281"},
		{398, "scalargejoinsel", "2281,26,2281,21,2281"},
	}
	procedures := BuiltinProcedures(authorization.PrincipalRef{})
	for _, want := range roster {
		matches := 0
		for _, d := range procedures {
			if d.Address().ObjectID != want.id {
				continue
			}
			matches++
			identity := catalog.RoutineIdentity{ID: want.id, Namespace: ids.PGCatalogNamespaceOID, Name: want.name, Signature: want.signature}
			if d.Builtin == nil || d.Builtin != BuiltinRoutine(want.id) || d.Builtin.Identity != identity ||
				d.Builtin.Providers != 0 || d.Name() != want.name || d.Signature != want.signature ||
				d.Namespace() != (ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PGCatalogNamespaceOID}) ||
				d.Result != 701 || d.RoutineKind != catalog.FunctionRoutine || !d.Strict || d.Volatility != expr.Stable ||
				d.Builtin.Parallel != 's' || d.Builtin.Defaults != 0 || d.Builtin.Variadic != 0 ||
				d.ReturnsSet() || d.Rows != 0 || d.CostEstimate() != 1 || d.SecurityDefiner ||
				d.Display != (catalog.RoutineDisplay{Language: catalog.InternalRoutineLanguage, Source: want.name}) ||
				d.SQL != nil || d.SQLBody != nil || d.SQLDefaults != nil || d.Language != (ids.ObjectAddress{}) {
				t.Fatal("invalid genuine estimator metadata", want, d)
			}
			inputs := []sqltype.ID{2281, 26, 2281, 23}
			if strings.Contains(string(want.signature), ",21,") {
				inputs = []sqltype.ID{2281, 26, 2281, 21, 2281}
			}
			for _, provider := range []expr.RoutineProvider{functions.CatalogRoutineProvider, functions.OperatorRoutineProvider, functions.EmbeddedRoutineProvider, functions.IndexSupportRoutineProvider} {
				if _, err := LookupBuiltinRoutineDeclaration(provider, want.name, inputs); err == nil {
					t.Fatal("metadata acquired scalar provider", want.name, provider)
				}
			}
		}
		if matches != 1 {
			t.Fatal("estimator descriptor multiplicity", want.id, matches)
		}
	}
}

func TestRoutineTypeInputMetadataDescriptors(t *testing.T) {
	// REL_18_6 pg_proc.dat and pg_proc.h defaults independently specify all 89
	// metadata-only builtin type-input descriptors. None grant scalar providers.
	roster := []struct {
		id         ids.OID
		name       string
		signature  catalog.ProcedureSignature
		result     ids.OID
		volatility expr.Volatility
		strict     bool
	}{
		{34, "namein", "2275", 19, expr.Immutable, true},
		{38, "int2in", "2275", 21, expr.Immutable, true},
		{42, "int4in", "2275", 23, expr.Immutable, true},
		{44, "regprocin", "2275", 24, expr.Stable, true},
		{46, "textin", "2275", 25, expr.Immutable, true},
		{48, "tidin", "2275", 27, expr.Immutable, true},
		{50, "xidin", "2275", 28, expr.Immutable, true},
		{52, "cidin", "2275", 29, expr.Immutable, true},
		{86, "pg_ddl_command_in", "2275", 32, expr.Immutable, true},
		{109, "unknownin", "2275", 705, expr.Immutable, true},
		{117, "point_in", "2275", 600, expr.Immutable, true},
		{119, "lseg_in", "2275", 601, expr.Immutable, true},
		{121, "path_in", "2275", 602, expr.Immutable, true},
		{123, "box_in", "2275", 603, expr.Immutable, true},
		{195, "pg_node_tree_in", "2275", 194, expr.Immutable, true},
		{200, "float4in", "2275", 700, expr.Immutable, true},
		{214, "float8in", "2275", 701, expr.Immutable, true},
		{267, "table_am_handler_in", "2275", 269, expr.Immutable, false},
		{321, "json_in", "2275", 114, expr.Immutable, true},
		{326, "index_am_handler_in", "2275", 325, expr.Immutable, false},
		{347, "poly_in", "2275", 604, expr.Immutable, true},
		{436, "macaddr_in", "2275", 829, expr.Immutable, true},
		{460, "int8in", "2275", 20, expr.Immutable, true},
		{750, "array_in", "2275,26,23", 2277, expr.Stable, true},
		{886, "cash_in", "2275", 790, expr.Stable, true},
		{910, "inet_in", "2275", 869, expr.Immutable, true},
		{1031, "aclitemin", "2275", 1033, expr.Stable, true},
		{1044, "bpcharin", "2275,26,23", 1042, expr.Immutable, true},
		{1046, "varcharin", "2275,26,23", 1043, expr.Immutable, true},
		{1084, "date_in", "2275", 1082, expr.Stable, true},
		{1143, "time_in", "2275,26,23", 1083, expr.Stable, true},
		{1150, "timestamptz_in", "2275,26,23", 1184, expr.Stable, true},
		{1160, "interval_in", "2275,26,23", 1186, expr.Stable, true},
		{1242, "boolin", "2275", 16, expr.Immutable, true},
		{1244, "byteain", "2275", 17, expr.Immutable, true},
		{1245, "charin", "2275", 18, expr.Immutable, true},
		{1267, "cidr_in", "2275", 650, expr.Immutable, true},
		{1312, "timestamp_in", "2275,26,23", 1114, expr.Stable, true},
		{1350, "timetz_in", "2275,26,23", 1266, expr.Stable, true},
		{1450, "circle_in", "2275", 718, expr.Immutable, true},
		{1490, "line_in", "2275", 628, expr.Immutable, true},
		{1564, "bit_in", "2275,26,23", 1560, expr.Immutable, true},
		{1579, "varbit_in", "2275,26,23", 1562, expr.Immutable, true},
		{1701, "numeric_in", "2275,26,23", 1700, expr.Immutable, true},
		{1798, "oidin", "2275", 26, expr.Immutable, true},
		{2212, "regprocedurein", "2275", 2202, expr.Stable, true},
		{2214, "regoperin", "2275", 2203, expr.Stable, true},
		{2216, "regoperatorin", "2275", 2204, expr.Stable, true},
		{2218, "regclassin", "2275", 2205, expr.Stable, true},
		{2220, "regtypein", "2275", 2206, expr.Stable, true},
		{2290, "record_in", "2275,26,23", 2249, expr.Stable, true},
		{2292, "cstring_in", "2275", 2275, expr.Immutable, true},
		{2294, "any_in", "2275", 2276, expr.Immutable, true},
		{2296, "anyarray_in", "2275", 2277, expr.Immutable, true},
		{2298, "void_in", "2275", 2278, expr.Immutable, true},
		{2300, "trigger_in", "2275", 2279, expr.Immutable, false},
		{2302, "language_handler_in", "2275", 2280, expr.Immutable, false},
		{2304, "internal_in", "2275", 2281, expr.Immutable, false},
		{2312, "anyelement_in", "2275", 2283, expr.Immutable, true},
		{2597, "domain_in", "2275,26,23", 2276, expr.Stable, false},
		{2777, "anynonarray_in", "2275", 2776, expr.Immutable, true},
		{2893, "xml_in", "2275", 142, expr.Stable, true},
		{2952, "uuid_in", "2275", 2950, expr.Immutable, true},
		{3116, "fdw_handler_in", "2275", 3115, expr.Immutable, false},
		{3229, "pg_lsn_in", "2275", 3220, expr.Immutable, true},
		{3311, "tsm_handler_in", "2275", 3310, expr.Immutable, false},
		{3504, "anyenum_in", "2275", 3500, expr.Immutable, true},
		{3506, "enum_in", "2275,26", 3500, expr.Stable, true},
		{3594, "event_trigger_in", "2275", 3838, expr.Immutable, false},
		{3610, "tsvectorin", "2275", 3614, expr.Immutable, true},
		{3612, "tsqueryin", "2275", 3615, expr.Immutable, true},
		{3736, "regconfigin", "2275", 3734, expr.Stable, true},
		{3771, "regdictionaryin", "2275", 3769, expr.Stable, true},
		{3806, "jsonb_in", "2275", 3802, expr.Immutable, true},
		{3832, "anyrange_in", "2275,26,23", 3831, expr.Stable, true},
		{3834, "range_in", "2275,26,23", 3831, expr.Stable, true},
		{4001, "jsonpath_in", "2275", 4072, expr.Immutable, true},
		{4084, "regnamespacein", "2275", 4089, expr.Stable, true},
		{4098, "regrolein", "2275", 4096, expr.Stable, true},
		{4110, "macaddr8_in", "2275", 774, expr.Immutable, true},
		{4193, "regcollationin", "2275", 4191, expr.Stable, true},
		{4226, "anycompatiblemultirange_in", "2275,26,23", 4538, expr.Stable, true},
		{4229, "anymultirange_in", "2275,26,23", 4537, expr.Stable, true},
		{4231, "multirange_in", "2275,26,23", 4537, expr.Stable, true},
		{5070, "xid8in", "2275", 5069, expr.Immutable, true},
		{5086, "anycompatible_in", "2275", 5077, expr.Immutable, true},
		{5088, "anycompatiblearray_in", "2275", 5078, expr.Immutable, true},
		{5092, "anycompatiblenonarray_in", "2275", 5079, expr.Immutable, true},
		{5094, "anycompatiblerange_in", "2275,26,23", 5080, expr.Stable, true},
	}
	procedures := BuiltinProcedures(authorization.PrincipalRef{})
	for _, want := range roster {
		matches := 0
		for _, d := range procedures {
			if d.Address().ObjectID != want.id {
				continue
			}
			matches++
			identity := catalog.RoutineIdentity{ID: want.id, Namespace: ids.PGCatalogNamespaceOID, Name: want.name, Signature: want.signature}
			if d.Builtin == nil || d.Builtin != BuiltinRoutine(want.id) || d.Builtin.Identity != identity ||
				d.Builtin.Providers != 0 || d.Name() != want.name || d.Signature != want.signature ||
				d.Namespace() != (ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PGCatalogNamespaceOID}) ||
				d.Result != want.result || d.RoutineKind != catalog.FunctionRoutine || d.Strict != want.strict || d.Volatility != want.volatility ||
				d.Builtin.Parallel != 's' || d.Builtin.Defaults != 0 || d.Builtin.Variadic != 0 ||
				d.ReturnsSet() || d.Rows != 0 || d.CostEstimate() != 1 || d.SecurityDefiner ||
				d.Display != (catalog.RoutineDisplay{Language: catalog.InternalRoutineLanguage, Source: want.name}) ||
				d.SQL != nil || d.SQLBody != nil || d.SQLDefaults != nil || d.Language != (ids.ObjectAddress{}) {
				t.Fatal("invalid type-input metadata", want, d)
			}
			var inputs []sqltype.ID
			for token := range strings.SplitSeq(string(want.signature), ",") {
				n, err := strconv.ParseUint(token, 10, 32)
				if err != nil {
					t.Fatal(err)
				}
				inputs = append(inputs, sqltype.ID(n))
			}
			for _, provider := range []expr.RoutineProvider{functions.CatalogRoutineProvider, functions.OperatorRoutineProvider, functions.EmbeddedRoutineProvider, functions.IndexSupportRoutineProvider} {
				if _, err := LookupBuiltinRoutineDeclaration(provider, want.name, inputs); err == nil {
					t.Fatal("type-input metadata acquired scalar provider", want.name, provider)
				}
			}
		}
		if matches != 1 {
			t.Fatal("type-input descriptor multiplicity", want.id, matches)
		}
	}
}
