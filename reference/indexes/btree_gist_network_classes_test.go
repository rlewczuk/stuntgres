package reference_test

import (
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

var networkGiSTClassCases = []struct {
	suffix, sqlType, key, literals     string
	input, searchInput, length         int64
	sortFamily                         int64
	returnable                         bool
	search                             [6]int64
	values                             [3]any
}{
	{"cidr", "cidr", "gbtreekey16", "(1,'0.0.0.0/0'),(2,'10.0.0.0/24'),(3,'10.0.0.0/24'),(4,NULL)", 650, 869, 16, 0, false,
		[6]int64{1203, 1204, 1201, 1206, 1205, 1202}, [3]any{"0.0.0.0/0", "10.0.0.0/24", "10.0.0.0/24"}},
	{"inet", "inet", "gbtreekey16", "(1,'0.0.0.0/0'),(2,'10.0.0.1/24'),(3,'10.0.0.1/24'),(4,NULL)", 869, 869, 16, 0, false,
		[6]int64{1203, 1204, 1201, 1206, 1205, 1202}, [3]any{"0.0.0.0/0", "10.0.0.1/24", "10.0.0.1/24"}},
	{"macaddr8", "macaddr8", "gbtreekey16", "(1,'00:00:00:00:00:00:00:00'),(2,'08:00:2b:ff:fe:01:02:03'),(3,'08:00:2b:ff:fe:01:02:03'),(4,NULL)", 774, 774, 16, 0, true,
		[6]int64{3364, 3365, 3362, 3367, 3366, 3363}, [3]any{"00:00:00:00:00:00:00:00", "08:00:2b:ff:fe:01:02:03", "08:00:2b:ff:fe:01:02:03"}},
	{"macaddr", "macaddr", "gbtreekey16", "(1,'00:00:00:00:00:00'),(2,'08:00:2b:01:02:03'),(3,'08:00:2b:01:02:03'),(4,NULL)", 829, 829, 16, 0, true,
		[6]int64{1222, 1223, 1220, 1225, 1224, 1221}, [3]any{"00:00:00:00:00:00", "08:00:2b:01:02:03", "08:00:2b:01:02:03"}},
	{"oid", "oid", "gbtreekey8", "(1,0),(2,2147483648),(3,2147483648),(4,NULL)", 26, 26, 8, 1989, true,
		[6]int64{609, 611, 607, 612, 610, 608}, [3]any{int64(0), int64(2147483648), int64(2147483648)}},
	{"uuid", "uuid", "gbtreekey32", "(1,'00000000-0000-0000-0000-000000000000'),(2,'11111111-2222-3333-4444-555555555555'),(3,'11111111-2222-3333-4444-555555555555'),(4,NULL)", 2950, 2950, 32, 0, true,
		[6]int64{2974, 2976, 2972, 2977, 2975, 2973}, [3]any{"00000000-0000-0000-0000-000000000000", "11111111-2222-3333-4444-555555555555", "11111111-2222-3333-4444-555555555555"}},
}

const networkGiSTClassNames = `('gist_cidr_ops','gist_inet_ops','gist_macaddr_ops','gist_macaddr8_ops','gist_oid_ops','gist_uuid_ops')`
const networkGiSTClassFilter = `c.opcmethod=783 AND c.opcnamespace=$1::regnamespace AND c.opcname IN ` + networkGiSTClassNames

func networkGiSTValueStep(b fixture.Backend, query, sqlType string, values [][]any, args ...any) fixture.Step {
	dbType := strings.ToUpper(sqlType)
	if b.PG && sqlType == "macaddr8" {
		dbType = ""
	}
	expected := values
	if b.PG && sqlType == "oid" {
		expected = nil
		for _, row := range values {
			v := row[1]
			if v != nil {
				v = fmt.Sprint(v)
			}
			expected = append(expected, []any{row[0], v})
		}
	}
	s := fixture.Select(query, []string{"id", "v"}, []string{"INT4", dbType}, expected, args...)
	s.CheckRaw = func(t *testing.T, column, row int, value any) bool {
		if column != 1 {
			return false
		}
		want := values[row][1]
		if want == nil {
			if value != nil {
				t.Fatalf("%s NULL carrier %T", sqlType, value)
			}
			return true
		}
		if b.PG {
			raw, ok := value.([]byte)
			wantText := fmt.Sprint(want)
			if !ok || raw == nil || string(raw) != wantText {
				t.Fatalf("%s carrier %T %v want %q", sqlType, value, value, wantText)
			}
		} else if sqlType == "oid" {
			if raw, ok := value.(int64); !ok || raw != want {
				t.Fatalf("OID carrier %T %v want %v", value, value, want)
			}
		} else if raw, ok := value.(string); !ok || raw != want {
			t.Fatalf("%s carrier %T %v want %v", sqlType, value, value, want)
		}
		return true
	}
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		t.Helper()
		cols, err := rows.ColumnTypes()
		if err != nil {
			t.Fatal(err)
		}
		fixture.ScalarAssertDescription(t, cols, s.Columns, s.Types)
		fixture.ScalarAssertMetadata(t, b.PG, cols)
		for i, c := range cols {
			scan := reflect.TypeFor[string]()
			if i == 0 || sqlType == "oid" {
				scan = reflect.TypeFor[int64]()
			}
			if b.PG {
				scan = reflect.TypeFor[any]()
				if i == 0 {
					scan = reflect.TypeFor[int32]()
				}
			}
			if c.ScanType() != scan {
				t.Fatalf("%s column %d ScanType=%v want %v", sqlType, i, c.ScanType(), scan)
			}
			nullable, known := c.Nullable()
			if known != !b.PG || nullable != (!b.PG && i == 1) {
				t.Fatalf("%s column %d nullable=%t/%t", sqlType, i, nullable, known)
			}
			if n, ok := c.Length(); n != 0 || ok {
				t.Fatalf("%s column %d length=%d/%t", sqlType, i, n, ok)
			}
			if p, sc, ok := c.DecimalSize(); p != 0 || sc != 0 || ok {
				t.Fatalf("%s column %d decimal=%d,%d/%t", sqlType, i, p, sc, ok)
			}
		}
	}
	return s
}

func TestReferenceBtreeGiSTNetworkClasses(t *testing.T) {
	fixture.QuickModeParallel(t)
	for _, schema := range []string{"public", "network_gist_classes_alt"} {
		t.Run(schema, func(t *testing.T) {
			if schema != "public" {
				fixture.SchemaReferenceCleanup(t, schema)
			}
			classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				conn, run := classConn(t, p, b)
				both := func(s fixture.Step) { classRoutes(t, p, b, conn, s) }
				for _, s := range []fixture.Step{
					amCount(`SELECT count(*) FROM pg_extension WHERE extname='btree_gist'`, 0),
					amCount(`SELECT count(*) FROM pg_opclass WHERE opcmethod=783 AND opcname IN `+networkGiSTClassNames, 0),
					amCount(`SELECT count(*) FROM pg_opfamily WHERE opfmethod=783 AND opfname IN `+networkGiSTClassNames, 0),
					amCount(`SELECT count(*) FROM pg_type WHERE typname='gbtreekey32'`, 0),
				} {
					both(s)
				}
				if schema == "public" {
					run(fixture.Exec(`CREATE EXTENSION btree_gist`, 0))
				} else {
					run(fixture.Exec(`CREATE SCHEMA `+schema, 0))
					run(fixture.Prepared(fixture.Exec(`CREATE EXTENSION btree_gist WITH SCHEMA `+schema+` VERSION '1.8'`, 0)))
				}
				networkGiSTClassGraph(both, schema)
				networkGiSTKey32Graph(both, schema)
				networkGiSTMemberGraph(both, schema)
				networkGiSTClassIndexes(t, p, b, conn, run, both, schema)
			})
		})
	}
}

func networkGiSTClassGraph(both func(fixture.Step), schema string) {
	var rows [][]any
	for _, tc := range networkGiSTClassCases {
		name := "gist_" + tc.suffix + "_ops"
		rows = append(rows, []any{name, name, int64(783), int64(783), tc.input, tc.key, true, true, true, true, "e", "e", "a", "n"})
	}
	both(fixture.Select(`SELECT c.opcname,f.opfname,c.opcmethod::bigint,f.opfmethod::bigint,c.opcintype::bigint,k.typname,
 c.opcdefault,c.oid<>f.oid AS distinct_objects,c.opcowner=e.extowner AS class_owner,
 f.opfowner=e.extowner AS family_owner,dc.deptype AS class_member,df.deptype AS family_member,
 cf.deptype AS class_family,ck.deptype AS class_key
 FROM pg_opclass c JOIN pg_opfamily f ON f.oid=c.opcfamily AND f.opfnamespace=c.opcnamespace
 JOIN pg_type k ON k.oid=c.opckeytype AND k.typnamespace=c.opcnamespace
 JOIN pg_extension e ON e.extnamespace=c.opcnamespace AND e.extname='btree_gist'
 JOIN pg_depend dc ON dc.classid='pg_opclass'::regclass AND dc.objid=c.oid AND dc.objsubid=0
    AND dc.refclassid='pg_extension'::regclass AND dc.refobjid=e.oid AND dc.refobjsubid=0
 JOIN pg_depend df ON df.classid='pg_opfamily'::regclass AND df.objid=f.oid AND df.objsubid=0
    AND df.refclassid='pg_extension'::regclass AND df.refobjid=e.oid AND df.refobjsubid=0
 JOIN pg_depend cf ON cf.classid='pg_opclass'::regclass AND cf.objid=c.oid AND cf.objsubid=0
    AND cf.refclassid='pg_opfamily'::regclass AND cf.refobjid=f.oid AND cf.refobjsubid=0
 JOIN pg_depend ck ON ck.classid='pg_opclass'::regclass AND ck.objid=c.oid AND ck.objsubid=0
    AND ck.refclassid='pg_type'::regclass AND ck.refobjid=k.oid AND ck.refobjsubid=0
 WHERE `+networkGiSTClassFilter+` ORDER BY c.opcname`,
		[]string{"opcname", "opfname", "opcmethod", "opfmethod", "opcintype", "typname", "opcdefault", "distinct_objects", "class_owner", "family_owner", "class_member", "family_member", "class_family", "class_key"},
		[]string{"NAME", "NAME", "INT8", "INT8", "INT8", "NAME", "BOOL", "BOOL", "BOOL", "BOOL", "CHAR", "CHAR", "CHAR", "CHAR"}, rows, schema))
	both(fixture.Select(`SELECT count(DISTINCT c.oid) AS classes,count(DISTINCT c.opcfamily) AS families,count(DISTINCT c.opckeytype) AS key_types
 FROM pg_opclass c WHERE `+networkGiSTClassFilter,
		[]string{"classes", "families", "key_types"}, []string{"INT8", "INT8", "INT8"}, [][]any{{int64(6), int64(6), int64(3)}}, schema))
}

func networkGiSTKey32Graph(both func(fixture.Step), schema string) {
	both(fixture.Select(`SELECT k.typname,k.typlen,k.typbyval,k.typalign,k.typstorage,k.typcategory,k.typtype,
 k.typowner=e.extowner AS owned,d.deptype AS member,a.typname AS array_name,a.oid<>k.oid AS array_distinct,
 da.deptype AS array_dependency,ae.deptype AS array_member
 FROM pg_type k JOIN pg_extension e ON e.extname='btree_gist' AND e.extnamespace=k.typnamespace
 JOIN pg_type a ON a.oid=k.typarray AND a.typelem=k.oid AND a.typnamespace=k.typnamespace
 JOIN pg_depend d ON d.classid='pg_type'::regclass AND d.objid=k.oid AND d.objsubid=0
    AND d.refclassid='pg_extension'::regclass AND d.refobjid=e.oid AND d.refobjsubid=0
 JOIN pg_depend da ON da.classid='pg_type'::regclass AND da.objid=a.oid AND da.objsubid=0
    AND da.refclassid='pg_type'::regclass AND da.refobjid=k.oid AND da.refobjsubid=0
 JOIN pg_depend ae ON ae.classid='pg_type'::regclass AND ae.objid=a.oid AND ae.objsubid=0
    AND ae.refclassid='pg_extension'::regclass AND ae.refobjid=e.oid AND ae.refobjsubid=0
 WHERE k.typnamespace=$1::regnamespace AND k.typname='gbtreekey32'`,
		[]string{"typname", "typlen", "typbyval", "typalign", "typstorage", "typcategory", "typtype", "owned", "member", "array_name", "array_distinct", "array_dependency", "array_member"},
		[]string{"NAME", "INT2", "BOOL", "CHAR", "CHAR", "CHAR", "CHAR", "BOOL", "CHAR", "NAME", "BOOL", "CHAR", "CHAR"},
		[][]any{{"gbtreekey32", int64(32), false, "i", "p", "U", "b", true, "e", "_gbtreekey32", true, "i", "e"}}, schema))
	both(fixture.Select(`SELECT k.typname,p.proname,p.prosrc,p.probin,l.lanname,
 CASE WHEN p.oid=k.typoutput::oid AND p.pronargs=1 AND p.proargtypes[0]=k.oid THEN 'key' ELSE p.proargtypes::text END AS args,
 p.prorettype=CASE WHEN p.oid=k.typinput::oid THEN k.oid ELSE 2275::oid END AS result,
 p.proowner=e.extowner AS owned,p.provolatile,p.proisstrict,p.proparallel,d.deptype AS member,kd.deptype AS key_dependency
 FROM pg_type k JOIN pg_extension e ON e.extname='btree_gist' AND e.extnamespace=k.typnamespace
 JOIN pg_proc p ON p.oid IN (k.typinput::oid,k.typoutput::oid) AND p.pronamespace=k.typnamespace
 JOIN pg_language l ON l.oid=p.prolang
 JOIN pg_depend d ON d.classid='pg_proc'::regclass AND d.objid=p.oid AND d.objsubid=0
    AND d.refclassid='pg_extension'::regclass AND d.refobjid=e.oid AND d.refobjsubid=0
 JOIN pg_depend kd ON kd.classid='pg_type'::regclass AND kd.objid=k.oid AND kd.objsubid=0
    AND kd.refclassid='pg_proc'::regclass AND kd.refobjid=p.oid AND kd.refobjsubid=0
 WHERE k.typnamespace=$1::regnamespace AND k.typname='gbtreekey32' ORDER BY p.proname`,
		[]string{"typname", "proname", "prosrc", "probin", "lanname", "args", "result", "owned", "provolatile", "proisstrict", "proparallel", "member", "key_dependency"},
		[]string{"NAME", "NAME", "TEXT", "TEXT", "NAME", "TEXT", "BOOL", "BOOL", "CHAR", "BOOL", "CHAR", "CHAR", "CHAR"},
		[][]any{
			{"gbtreekey32", "gbtreekey32_in", "gbtreekey_in", "$libdir/btree_gist", "c", "2275", true, true, "i", true, "s", "e", "n"},
			{"gbtreekey32", "gbtreekey32_out", "gbtreekey_out", "$libdir/btree_gist", "c", "key", true, true, "i", true, "s", "e", "n"},
		}, schema))
	typ := schema + ".gbtreekey32"
	inExpr := typ + "_in(NULL::cstring)"
	outExpr := typ + "_out(NULL::" + typ + ")"
	both(fixture.Select("SELECT "+inExpr+" IS NULL AS in_null,"+outExpr+" IS NULL AS out_null,"+
		"pg_typeof("+inExpr+")='"+typ+"'::regtype AS in_type,pg_typeof("+outExpr+")='cstring'::regtype AS out_type",
		[]string{"in_null", "out_null", "in_type", "out_type"}, []string{"BOOL", "BOOL", "BOOL", "BOOL"}, [][]any{{true, true, true, true}}))
}

func networkGiSTMemberGraph(both func(fixture.Step), schema string) {
	var operators, distances, support [][]any
	for _, tc := range networkGiSTClassCases {
		class := "gist_" + tc.suffix + "_ops"
		for i, symbol := range []string{"<", "<=", "=", ">=", ">", "<>"} {
			operators = append(operators, []any{class, int64(i + 1), tc.searchInput, tc.searchInput, "s", int64(783), symbol, tc.search[i], int64(0), int64(16), "a", true, true})
		}
		if tc.sortFamily != 0 {
			operators = append(operators, []any{class, int64(15), tc.input, tc.input, "o", int64(783), "<->", int64(0), tc.sortFamily, tc.input, "a", true, true})
			distances = append(distances, []any{class, "oid_ops", int64(403), true, int64(0), true, true, "oid_dist", "26 26", tc.input, "oid_dist", "$libdir/btree_gist", "c", "i", true, "s", true, "e", "e", "a", "n"})
		}
		prefix := "gbt_" + tc.suffix + "_"
		consistentArg := fmt.Sprintf("2281 %d 21 26 2281", tc.searchInput)
		sortName := prefix + "sortsupport"
		switch tc.suffix {
		case "cidr":
			prefix = "gbt_inet_"
			sortName = "gbt_inet_sortsupport"
		case "macaddr":
			prefix = "gbt_macad_"
			sortName = "gbt_macaddr_sortsupport"
		case "macaddr8":
			prefix = "gbt_macad8_"
			sortName = "gbt_macad8_sortsupport"
		}
		for _, f := range []struct {
			number     int64
			name, args string
			result     int64
			required   bool
		}{
			{1, prefix + "consistent", consistentArg, 16, true},
			{2, prefix + "union", "2281 2281", -1, true},
			{3, prefix + "compress", "2281", 2281, false},
			{4, "gbt_decompress", "2281", 2281, false},
			{5, prefix + "penalty", "2281 2281 2281", 2281, true},
			{6, prefix + "picksplit", "2281 2281", 2281, true},
			{7, prefix + "same", "key key 2281", 2281, true},
			{8, prefix + "distance", consistentArg, 701, false},
			{9, prefix + "fetch", "2281", 2281, false},
			{11, sortName, "2281", 2278, false},
			{12, "gist_translate_cmptype_btree", "23", 21, false},
		} {
			if f.number == 8 && tc.sortFamily == 0 {
				continue
			}
			if f.number == 9 && !tc.returnable {
				continue
			}
			input := tc.input
			if f.number == 12 {
				input = 2276
			}
			ownerDep, procDep := "a", "a"
			if f.required {
				ownerDep, procDep = "i", "n"
			}
			support = append(support, []any{class, f.number, input, input, f.name, f.args, f.result, f.name, "$libdir/btree_gist", "c", "i", true, "s", true, "e", ownerDep, f.required, procDep})
		}
	}
	both(fixture.Select(`SELECT c.opcname,a.amopstrategy,a.amoplefttype::bigint,a.amoprighttype::bigint,a.amoppurpose,a.amopmethod::bigint,o.oprname,
 CASE WHEN a.amopstrategy=15 THEN 0::bigint ELSE o.oid::bigint END AS fixed_operator,
 a.amopsortfamily::bigint,o.oprresult::bigint,d.deptype,d.refobjid=c.opcfamily AS family_owner,
 o.oprnamespace=CASE WHEN a.amopstrategy=15 THEN c.opcnamespace ELSE 'pg_catalog'::regnamespace::oid END AS located
 FROM pg_opclass c JOIN pg_amop a ON a.amopfamily=c.opcfamily
 JOIN pg_operator o ON o.oid=a.amopopr AND o.oprleft=a.amoplefttype AND o.oprright=a.amoprighttype
 JOIN pg_depend d ON d.classid='pg_amop'::regclass AND d.objid=a.oid AND d.objsubid=0
    AND d.refclassid IN ('pg_opfamily'::regclass,'pg_opclass'::regclass) AND d.refobjsubid=0
    AND (d.deptype='i' OR d.deptype='a') AND d.refobjid<>a.amopsortfamily
 WHERE `+networkGiSTClassFilter+` ORDER BY c.opcname,a.amopstrategy,a.amoplefttype,a.amoprighttype`,
		[]string{"opcname", "amopstrategy", "amoplefttype", "amoprighttype", "amoppurpose", "amopmethod", "oprname", "fixed_operator", "amopsortfamily", "oprresult", "deptype", "family_owner", "located"},
		[]string{"NAME", "INT2", "INT8", "INT8", "CHAR", "INT8", "NAME", "INT8", "INT8", "INT8", "CHAR", "BOOL", "BOOL"}, operators, schema))
	both(fixture.Select(`SELECT c.opcname,f.opfname,f.opfmethod::bigint,o.oprcom=o.oid AS self_commutative,o.oprnegate::bigint,
 o.oprowner=e.extowner AS operator_owner,p.proowner=e.extowner AS function_owner,
 p.proname,p.proargtypes::text AS args,p.prorettype::bigint,p.prosrc,p.probin,l.lanname,p.provolatile,p.proisstrict,p.proparallel,
 p.pronamespace=e.extnamespace AS function_schema,dm.deptype AS operator_member,dp.deptype AS function_member,
 ao.deptype AS member_operator,op.deptype AS operator_function
 FROM pg_opclass c JOIN pg_amop a ON a.amopfamily=c.opcfamily AND a.amopstrategy=15
 JOIN pg_opfamily f ON f.oid=a.amopsortfamily AND f.opfnamespace='pg_catalog'::regnamespace
 JOIN pg_operator o ON o.oid=a.amopopr JOIN pg_proc p ON p.oid=o.oprcode::oid AND p.prorettype=o.oprresult
 JOIN pg_language l ON l.oid=p.prolang JOIN pg_extension e ON e.extname='btree_gist' AND e.extnamespace=o.oprnamespace
 JOIN pg_depend dm ON dm.classid='pg_operator'::regclass AND dm.objid=o.oid AND dm.objsubid=0
    AND dm.refclassid='pg_extension'::regclass AND dm.refobjid=e.oid AND dm.refobjsubid=0
 JOIN pg_depend dp ON dp.classid='pg_proc'::regclass AND dp.objid=p.oid AND dp.objsubid=0
    AND dp.refclassid='pg_extension'::regclass AND dp.refobjid=e.oid AND dp.refobjsubid=0
 JOIN pg_depend ao ON ao.classid='pg_amop'::regclass AND ao.objid=a.oid AND ao.objsubid=0
    AND ao.refclassid='pg_operator'::regclass AND ao.refobjid=o.oid AND ao.refobjsubid=0
 JOIN pg_depend op ON op.classid='pg_operator'::regclass AND op.objid=o.oid AND op.objsubid=0
    AND op.refclassid='pg_proc'::regclass AND op.refobjid=p.oid AND op.refobjsubid=0
 WHERE `+networkGiSTClassFilter+` ORDER BY c.opcname`,
		[]string{"opcname", "opfname", "opfmethod", "self_commutative", "oprnegate", "operator_owner", "function_owner", "proname", "args", "prorettype", "prosrc", "probin", "lanname", "provolatile", "proisstrict", "proparallel", "function_schema", "operator_member", "function_member", "member_operator", "operator_function"},
		[]string{"NAME", "NAME", "INT8", "BOOL", "INT8", "BOOL", "BOOL", "NAME", "TEXT", "INT8", "TEXT", "TEXT", "NAME", "CHAR", "BOOL", "CHAR", "BOOL", "CHAR", "CHAR", "CHAR", "CHAR"}, distances, schema))
	both(fixture.Select(`SELECT c.opcname,a.amprocnum,a.amproclefttype::bigint,a.amprocrighttype::bigint,p.proname,
 CASE WHEN a.amprocnum=7 AND p.pronargs=3 AND p.proargtypes[0]=c.opckeytype AND p.proargtypes[1]=c.opckeytype
       AND p.proargtypes[2]=2281 THEN 'key key 2281' ELSE p.proargtypes::text END AS args,
 CASE WHEN p.prorettype=c.opckeytype THEN -1::bigint ELSE p.prorettype::bigint END AS result,
 p.prosrc,p.probin,l.lanname,p.provolatile,p.proisstrict,p.proparallel,p.proowner=e.extowner AS owned,dm.deptype AS member,
 d.deptype AS owner_dependency,d.refclassid='pg_opclass'::regclass AS class_owned,dp.deptype AS procedure_dependency
 FROM pg_opclass c JOIN pg_amproc a ON a.amprocfamily=c.opcfamily
 JOIN pg_proc p ON p.oid=a.amproc::oid AND p.pronamespace=c.opcnamespace JOIN pg_language l ON l.oid=p.prolang
 JOIN pg_extension e ON e.extname='btree_gist' AND e.extnamespace=c.opcnamespace
 JOIN pg_depend dm ON dm.classid='pg_proc'::regclass AND dm.objid=p.oid AND dm.objsubid=0
    AND dm.refclassid='pg_extension'::regclass AND dm.refobjid=e.oid AND dm.refobjsubid=0
 JOIN pg_depend d ON d.classid='pg_amproc'::regclass AND d.objid=a.oid AND d.objsubid=0 AND d.refobjsubid=0
    AND ((d.refclassid='pg_opclass'::regclass AND d.refobjid=c.oid) OR (d.refclassid='pg_opfamily'::regclass AND d.refobjid=c.opcfamily))
 JOIN pg_depend dp ON dp.classid='pg_amproc'::regclass AND dp.objid=a.oid AND dp.objsubid=0
    AND dp.refclassid='pg_proc'::regclass AND dp.refobjid=p.oid AND dp.refobjsubid=0
 WHERE `+networkGiSTClassFilter+` ORDER BY c.opcname,a.amprocnum,a.amproclefttype,a.amprocrighttype`,
		[]string{"opcname", "amprocnum", "amproclefttype", "amprocrighttype", "proname", "args", "result", "prosrc", "probin", "lanname", "provolatile", "proisstrict", "proparallel", "owned", "member", "owner_dependency", "class_owned", "procedure_dependency"},
		[]string{"NAME", "INT2", "INT8", "INT8", "NAME", "TEXT", "INT8", "TEXT", "TEXT", "NAME", "CHAR", "BOOL", "CHAR", "BOOL", "CHAR", "CHAR", "BOOL", "CHAR"}, support, schema))
	both(amCount(`SELECT count(*) FROM pg_opclass c JOIN pg_amop a ON a.amopfamily=c.opcfamily WHERE `+networkGiSTClassFilter, 37, schema))
	both(amCount(`SELECT count(*) FROM pg_opclass c JOIN pg_amproc a ON a.amprocfamily=c.opcfamily WHERE `+networkGiSTClassFilter, 59, schema))
	both(amCount(`SELECT count(DISTINCT a.amproc) FROM pg_opclass c JOIN pg_amproc a ON a.amprocfamily=c.opcfamily WHERE `+networkGiSTClassFilter, 42, schema))
	both(amCount(`SELECT count(*) FROM pg_opclass ci JOIN pg_amproc ai ON ai.amprocfamily=ci.opcfamily
 JOIN pg_opclass cc ON cc.opcnamespace=ci.opcnamespace AND cc.opcmethod=ci.opcmethod AND cc.opcname='gist_cidr_ops'
 JOIN pg_amproc ac ON ac.amprocfamily=cc.opcfamily AND ac.amprocnum=ai.amprocnum AND ac.amproc=ai.amproc
 WHERE ci.opcmethod=783 AND ci.opcnamespace=$1::regnamespace AND ci.opcname='gist_inet_ops'`, 9, schema))
}

func networkGiSTClassIndexes(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, run, both func(fixture.Step), schema string) {
	t.Helper()
	for _, tc := range networkGiSTClassCases {
		base := "ng_classes_" + tc.suffix
		class := "gist_" + tc.suffix + "_ops"
		rows := [][]any{{int64(1), tc.values[0]}, {int64(2), tc.values[1]}, {int64(3), tc.values[2]}, {int64(4), nil}}
		for _, empty := range []bool{false, true} {
			table := base
			if empty {
				table += "_empty"
			}
			index := table + "_i"
			run(fixture.Exec("CREATE TABLE "+table+"(id integer NOT NULL,v "+tc.sqlType+")", 0))
			q := "SELECT id,v FROM " + table + " ORDER BY id"
			seed := fixture.Exec("INSERT INTO "+table+" VALUES"+tc.literals, 4)
			if empty {
				run(fixture.Prepared(fixture.Exec("CREATE INDEX "+index+" ON "+table+" USING gist(v)", 0)))
				both(networkGiSTValueStep(b, q, tc.sqlType, nil))
				run(seed)
			} else {
				run(seed)
				run(fixture.Exec("CREATE INDEX "+index+" ON "+table+" USING gist(v "+schema+"."+class+")", 0))
			}
			both(networkGiSTValueStep(b, q, tc.sqlType, rows))
			both(fixture.Select(`SELECT m.amname,c.opcname,c.opcnamespace=$3::regnamespace AS class_schema,
 i.indisvalid,i.indisready,i.indislive,k.typname,a.atttypid=c.opckeytype AS key_type,
 a.attlen,a.attbyval,a.attalign,a.attstorage,a.atttypmod,
 pg_index_column_has_property(r.oid,1,'returnable') AS returnable,
 pg_index_column_has_property(r.oid,1,'distance_orderable') AS distance_orderable,
 pg_index_column_has_property(r.oid,1,'orderable') AS orderable
 FROM pg_index i JOIN pg_class r ON r.oid=i.indexrelid JOIN pg_am m ON m.oid=r.relam
 JOIN pg_opclass c ON c.oid=i.indclass[0] AND c.opcmethod=m.oid
 JOIN pg_attribute a ON a.attrelid=r.oid AND a.attnum>0 JOIN pg_type k ON k.oid=a.atttypid
 WHERE r.oid=$1::regclass AND i.indrelid=$2::regclass`,
				[]string{"amname", "opcname", "class_schema", "indisvalid", "indisready", "indislive", "typname", "key_type", "attlen", "attbyval", "attalign", "attstorage", "atttypmod", "returnable", "distance_orderable", "orderable"},
				[]string{"NAME", "NAME", "BOOL", "BOOL", "BOOL", "BOOL", "NAME", "BOOL", "INT2", "BOOL", "CHAR", "CHAR", "INT4", "BOOL", "BOOL", "BOOL"},
				[][]any{{"gist", class, true, true, true, true, tc.key, true, tc.length, false, "i", "p", int64(-1), tc.returnable, tc.sortFamily != 0, false}}, index, table, schema))
		}
	}
	// Cross-type binary-coercible cidr column with explicit gist_inet_ops is accepted.
	run(fixture.Exec(`CREATE TABLE ng_classes_cidr_inet(id integer NOT NULL,v cidr)`, 0))
	run(fixture.Exec(`INSERT INTO ng_classes_cidr_inet VALUES(1,'10.0.0.0/24'),(2,'192.168.1.0/24'),(3,NULL)`, 3))
	run(fixture.Prepared(fixture.Exec(`CREATE INDEX ng_classes_cidr_inet_i ON ng_classes_cidr_inet USING gist(v `+schema+`.gist_inet_ops)`, 0)))
	both(ginIDs(`SELECT id FROM ng_classes_cidr_inet WHERE v='10.0.0.0/24'::cidr ORDER BY id`, []int64{1}))
}
