package reference_test

import (
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// The released 1.8 class graph, not a dump of either backend's installed OIDs.
// Keep the rows in class name order, matching the catalog queries' order.
var scalarGiSTClassCases = []struct {
	typ, key, literals string
	input, length      int64
	sortFamily         int64
	search             [6]int64
	values             [3]any
}{
	{"bool", "gbtreekey2", "(1,true),(2,false),(3,false),(4,NULL)", 16, 2, 0, [6]int64{58, 1694, 91, 1695, 59, 85}, [3]any{true, false, false}},
	{"float4", "gbtreekey8", "(1,-1.25),(2,0.5),(3,0.5),(4,NULL)", 700, 8, 1970, [6]int64{622, 624, 620, 625, 623, 621}, [3]any{-1.25, 0.5, 0.5}},
	{"float8", "gbtreekey16", "(1,-2.25),(2,0.25),(3,0.25),(4,NULL)", 701, 16, 1970, [6]int64{672, 673, 670, 675, 674, 671}, [3]any{-2.25, 0.25, 0.25}},
	{"int2", "gbtreekey4", "(1,-32768),(2,7),(3,7),(4,NULL)", 21, 4, 1976, [6]int64{95, 522, 94, 524, 520, 519}, [3]any{int64(-32768), int64(7), int64(7)}},
	{"int4", "gbtreekey8", "(1,-2147483648),(2,8),(3,8),(4,NULL)", 23, 8, 1976, [6]int64{97, 523, 96, 525, 521, 518}, [3]any{int64(-2147483648), int64(8), int64(8)}},
	{"int8", "gbtreekey16", "(1,9007199254740993),(2,9007199254740992),(3,9007199254740992),(4,NULL)", 20, 16, 1976, [6]int64{412, 414, 410, 415, 413, 411}, [3]any{int64(9007199254740993), int64(9007199254740992), int64(9007199254740992)}},
	{"numeric", "gbtreekey_var", "(1,1.2300),(2,1.23),(3,1.23),(4,NULL)", 1700, -1, 0, [6]int64{1754, 1755, 1752, 1757, 1756, 1753}, [3]any{"1.2300", "1.23", "1.23"}},
}

const scalarGiSTClassNames = `('gist_bool_ops','gist_float4_ops','gist_float8_ops','gist_int2_ops','gist_int4_ops','gist_int8_ops','gist_numeric_ops')`
const scalarGiSTKeyNames = `('gbtreekey2','gbtreekey4','gbtreekey8','gbtreekey16','gbtreekey_var')`
const scalarGiSTClassFilter = `c.opcmethod=783 AND c.opcnamespace=$1::regnamespace AND c.opcname IN ` + scalarGiSTClassNames

func TestReferenceBtreeGiSTScalarClasses(t *testing.T) {
	fixture.QuickModeParallel(t)
	for _, schema := range []string{"public", "scalar_gist_classes_alt"} {
		t.Run(schema, func(t *testing.T) {
			if schema != "public" {
				fixture.SchemaReferenceCleanup(t, schema)
			}
			classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				conn, run := classConn(t, p, b)
				both := func(s fixture.Step) { classRoutes(t, p, b, conn, s) }
				for _, s := range []fixture.Step{
					amCount(`SELECT count(*) FROM pg_extension WHERE extname='btree_gist'`, 0),
					amCount(`SELECT count(*) FROM pg_opclass WHERE opcmethod=783 AND opcname IN `+scalarGiSTClassNames, 0),
					amCount(`SELECT count(*) FROM pg_opfamily WHERE opfmethod=783 AND opfname IN `+scalarGiSTClassNames, 0),
					amCount(`SELECT count(*) FROM pg_type WHERE typname IN `+scalarGiSTKeyNames, 0),
				} {
					both(s)
				}
				if schema == "public" {
					run(fixture.Exec(`CREATE EXTENSION btree_gist`, 0))
				} else {
					run(fixture.Exec(`CREATE SCHEMA `+schema, 0))
					run(fixture.Prepared(fixture.Exec(`CREATE EXTENSION btree_gist WITH SCHEMA `+schema+` VERSION '1.8'`, 0)))
				}
				both(fixture.Select(`SELECT e.extversion,e.extrelocatable,n.nspname,
 obj_description(e.oid,'pg_extension') AS comment,r.rolname=current_user AS owned,d.deptype
 FROM pg_extension e JOIN pg_namespace n ON n.oid=e.extnamespace JOIN pg_roles r ON r.oid=e.extowner
 JOIN pg_depend d ON d.classid='pg_extension'::regclass AND d.objid=e.oid AND d.objsubid=0
    AND d.refclassid='pg_namespace'::regclass AND d.refobjid=n.oid AND d.refobjsubid=0
 WHERE e.extname='btree_gist'`,
					[]string{"extversion", "extrelocatable", "nspname", "comment", "owned", "deptype"}, []string{"TEXT", "BOOL", "NAME", "TEXT", "BOOL", "CHAR"},
					[][]any{{"1.8", true, schema, "support for indexing common datatypes in GiST", true, "n"}}))
				both(fixture.Select(`SELECT name,version,superuser,trusted,relocatable FROM pg_available_extension_versions WHERE name='btree_gist' AND version='1.8'`,
					[]string{"name", "version", "superuser", "trusted", "relocatable"}, []string{"NAME", "TEXT", "BOOL", "BOOL", "BOOL"}, [][]any{{"btree_gist", "1.8", true, true, true}}))
				scalarGiSTClassGraph(both, schema)
				scalarGiSTKeyGraph(both, schema)
				scalarGiSTMemberGraph(both, schema)
				scalarGiSTClassIndexes(t, p, b, conn, run, both, schema)
			})
		})
	}
}

func scalarGiSTClassGraph(both func(fixture.Step), schema string) {
	var rows [][]any
	for _, tc := range scalarGiSTClassCases {
		name := "gist_" + tc.typ + "_ops"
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
 WHERE `+scalarGiSTClassFilter+` ORDER BY c.opcname`,
		[]string{"opcname", "opfname", "opcmethod", "opfmethod", "opcintype", "typname", "opcdefault", "distinct_objects", "class_owner", "family_owner", "class_member", "family_member", "class_family", "class_key"},
		[]string{"NAME", "NAME", "INT8", "INT8", "INT8", "NAME", "BOOL", "BOOL", "BOOL", "BOOL", "CHAR", "CHAR", "CHAR", "CHAR"}, rows, schema))
	both(fixture.Select(`SELECT count(DISTINCT c.oid) AS classes,count(DISTINCT c.opcfamily) AS families,count(DISTINCT c.opckeytype) AS key_types
 FROM pg_opclass c WHERE `+scalarGiSTClassFilter,
		[]string{"classes", "families", "key_types"}, []string{"INT8", "INT8", "INT8"}, [][]any{{int64(7), int64(7), int64(5)}}, schema))
}

func scalarGiSTKeyGraph(both func(fixture.Step), schema string) {
	var keys, io [][]any
	for _, tc := range []struct {
		name, storage string
		length        int64
	}{
		{"gbtreekey16", "p", 16}, {"gbtreekey2", "p", 2}, {"gbtreekey4", "p", 4}, {"gbtreekey8", "p", 8}, {"gbtreekey_var", "x", -1},
	} {
		keys = append(keys, []any{tc.name, tc.length, false, "i", tc.storage, "U", "b", true, "e", "_" + tc.name, true, "i", "e"})
		io = append(io,
			[]any{tc.name, tc.name + "_in", "gbtreekey_in", "$libdir/btree_gist", "c", "2275", true, true, "i", true, "s", "e", "n"},
			[]any{tc.name, tc.name + "_out", "gbtreekey_out", "$libdir/btree_gist", "c", "key", true, true, "i", true, "s", "e", "n"})
	}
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
 WHERE k.typnamespace=$1::regnamespace AND k.typname IN `+scalarGiSTKeyNames+` ORDER BY k.typname`,
		[]string{"typname", "typlen", "typbyval", "typalign", "typstorage", "typcategory", "typtype", "owned", "member", "array_name", "array_distinct", "array_dependency", "array_member"},
		[]string{"NAME", "INT2", "BOOL", "CHAR", "CHAR", "CHAR", "CHAR", "BOOL", "CHAR", "NAME", "BOOL", "CHAR", "CHAR"}, keys, schema))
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
 WHERE k.typnamespace=$1::regnamespace AND k.typname IN `+scalarGiSTKeyNames+` ORDER BY k.typname,p.proname`,
		[]string{"typname", "proname", "prosrc", "probin", "lanname", "args", "result", "owned", "provolatile", "proisstrict", "proparallel", "member", "key_dependency"},
		[]string{"NAME", "NAME", "TEXT", "TEXT", "NAME", "TEXT", "BOOL", "BOOL", "CHAR", "BOOL", "CHAR", "CHAR", "CHAR"}, io, schema))
}

func scalarGiSTMemberGraph(both func(fixture.Step), schema string) {
	var operators, distances, support [][]any
	for _, tc := range scalarGiSTClassCases {
		class := "gist_" + tc.typ + "_ops"
		for i, symbol := range []string{"<", "<=", "=", ">=", ">", "<>"} {
			operators = append(operators, []any{class, int64(i + 1), tc.input, tc.input, "s", int64(783), symbol, tc.search[i], int64(0), int64(16), "a", true, true})
		}
		if tc.sortFamily != 0 {
			operators = append(operators, []any{class, int64(15), tc.input, tc.input, "o", int64(783), "<->", int64(0), tc.sortFamily, tc.input, "a", true, true})
			sortName := "integer_ops"
			if tc.sortFamily == 1970 {
				sortName = "float_ops"
			}
			proc := tc.typ + "_dist"
			args := fmt.Sprintf("%d %d", tc.input, tc.input)
			distances = append(distances, []any{class, sortName, int64(403), true, int64(0), true, true, proc, args, tc.input, proc, "$libdir/btree_gist", "c", "i", true, "s", true, "e", "e", "a", "n"})
		}
		arg := fmt.Sprintf("2281 %d 21 26 2281", tc.input)
		prefix := "gbt_" + tc.typ + "_"
		decompress, fetch := "gbt_decompress", prefix+"fetch"
		if tc.typ == "numeric" {
			decompress, fetch = "gbt_var_decompress", "gbt_var_fetch"
		}
		for _, f := range []struct {
			number     int64
			name, args string
			result     int64 // -1 denotes the actual class key type
			required   bool
		}{
			{1, prefix + "consistent", arg, 16, true},
			{2, prefix + "union", "2281 2281", -1, true},
			{3, prefix + "compress", "2281", 2281, false},
			{4, decompress, "2281", 2281, false},
			{5, prefix + "penalty", "2281 2281 2281", 2281, true},
			{6, prefix + "picksplit", "2281 2281", 2281, true},
			{7, prefix + "same", "key key 2281", 2281, true},
			{8, prefix + "distance", arg, 701, false},
			{9, fetch, "2281", 2281, false},
			{11, prefix + "sortsupport", "2281", 2278, false},
			{12, "gist_translate_cmptype_btree", "23", 21, false},
		} {
			if f.number == 8 && tc.sortFamily == 0 {
				continue
			}
			input, parallel := tc.input, "s"
			if f.number == 12 {
				input = 2276 // "any" rather than the class input type
			}
			if tc.typ == "bool" && (f.required || f.number == 3 || f.number == 9) {
				parallel = "u"
			}
			ownerDep, procDep := "a", "a"
			if f.required {
				ownerDep, procDep = "i", "n"
			}
			support = append(support, []any{class, f.number, input, input, f.name, f.args, f.result, f.name, "$libdir/btree_gist", "c", "i", true, parallel, true, "e", ownerDep, f.required, procDep})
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
 WHERE `+scalarGiSTClassFilter+` ORDER BY c.opcname,a.amopstrategy,a.amoplefttype,a.amoprighttype`,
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
 WHERE `+scalarGiSTClassFilter+` ORDER BY c.opcname`,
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
 WHERE `+scalarGiSTClassFilter+` ORDER BY c.opcname,a.amprocnum,a.amproclefttype,a.amprocrighttype`,
		[]string{"opcname", "amprocnum", "amproclefttype", "amprocrighttype", "proname", "args", "result", "prosrc", "probin", "lanname", "provolatile", "proisstrict", "proparallel", "owned", "member", "owner_dependency", "class_owned", "procedure_dependency"},
		[]string{"NAME", "INT2", "INT8", "INT8", "NAME", "TEXT", "INT8", "TEXT", "TEXT", "NAME", "CHAR", "BOOL", "CHAR", "BOOL", "CHAR", "CHAR", "BOOL", "CHAR"}, support, schema))
	both(amCount(`SELECT count(*) FROM pg_opclass c JOIN pg_amop a ON a.amopfamily=c.opcfamily WHERE `+scalarGiSTClassFilter, 47, schema))
	both(amCount(`SELECT count(*) FROM pg_opclass c JOIN pg_amproc a ON a.amprocfamily=c.opcfamily WHERE `+scalarGiSTClassFilter, 75, schema))
	both(amCount(`SELECT count(DISTINCT a.amproc) FROM pg_opclass c JOIN pg_amproc a ON a.amprocfamily=c.opcfamily WHERE `+scalarGiSTClassFilter, 64, schema))
	both(amCount(`SELECT count(DISTINCT a.amopopr) FROM pg_opclass c JOIN pg_amop a ON a.amopfamily=c.opcfamily WHERE `+scalarGiSTClassFilter+` AND a.amopstrategy=15`, 5, schema))
	both(amCount(`SELECT count(*) FROM pg_depend d JOIN pg_extension e ON e.oid=d.refobjid
 WHERE e.extname='btree_gist' AND d.refclassid='pg_extension'::regclass AND d.deptype='e'
 AND d.classid IN ('pg_amop'::regclass,'pg_amproc'::regclass)`, 0))
}

func scalarGiSTClassIndexes(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, run, both func(fixture.Step), schema string) {
	t.Helper()
	for _, tc := range scalarGiSTClassCases {
		base := "sg_classes_" + tc.typ
		class := "gist_" + tc.typ + "_ops"
		rows := [][]any{{int64(1), tc.values[0]}, {int64(2), tc.values[1]}, {int64(3), tc.values[2]}, {int64(4), nil}}
		for _, empty := range []bool{false, true} {
			table := base
			if empty {
				table += "_empty"
			}
			index := table + "_i"
			run(fixture.Exec("CREATE TABLE "+table+"(id integer NOT NULL,v "+tc.typ+")", 0))
			q := "SELECT id,v FROM " + table + " ORDER BY id"
			seed := fixture.Exec("INSERT INTO "+table+" VALUES"+tc.literals, 4)
			if empty {
				var held fixture.HeldStatement
				if tc.typ == "int4" {
					held = classHeld(t, p, conn, q)
				}
				run(fixture.Prepared(fixture.Exec("CREATE INDEX "+index+" ON "+table+" USING gist(v)", 0)))
				both(scalarGiSTClassValues(b.PG, q, tc.typ, nil))
				run(seed)
				if tc.typ == "int4" {
					fixture.RunStep(t, p.Ctx, held, b.Recorder, scalarGiSTClassValues(b.PG, q, tc.typ, rows))
				}
			} else {
				run(seed)
				run(fixture.Exec("CREATE INDEX "+index+" ON "+table+" USING gist(v "+schema+"."+class+")", 0))
			}
			both(scalarGiSTClassValues(b.PG, q, tc.typ, rows))
			storage := "p"
			if tc.length == -1 {
				storage = "x"
			}
			both(fixture.Select(`SELECT m.amname,c.opcname,c.opcnamespace=$3::regnamespace AS class_schema,
 i.indisvalid,i.indisready,i.indislive,h.atttypid::bigint AS heap_type,a.attnum,k.typname,
 a.atttypid=c.opckeytype AS key_type,a.attlen,a.attbyval,a.attalign,a.attstorage,a.atttypmod,
 pg_index_column_has_property(r.oid,1,'returnable') AS returnable,
 pg_index_column_has_property(r.oid,1,'distance_orderable') AS distance_orderable,
 pg_index_column_has_property(r.oid,1,'orderable') AS orderable
 FROM pg_index i JOIN pg_class r ON r.oid=i.indexrelid JOIN pg_am m ON m.oid=r.relam
 JOIN pg_opclass c ON c.oid=i.indclass[0] AND c.opcmethod=m.oid
 JOIN pg_attribute a ON a.attrelid=r.oid AND a.attnum>0 JOIN pg_type k ON k.oid=a.atttypid
 JOIN pg_attribute h ON h.attrelid=i.indrelid AND h.attnum=i.indkey[0]
 WHERE r.oid=$1::regclass AND i.indrelid=$2::regclass`,
				[]string{"amname", "opcname", "class_schema", "indisvalid", "indisready", "indislive", "heap_type", "attnum", "typname", "key_type", "attlen", "attbyval", "attalign", "attstorage", "atttypmod", "returnable", "distance_orderable", "orderable"},
				[]string{"NAME", "NAME", "BOOL", "BOOL", "BOOL", "BOOL", "INT8", "INT2", "NAME", "BOOL", "INT2", "BOOL", "CHAR", "CHAR", "INT4", "BOOL", "BOOL", "BOOL"},
				[][]any{{"gist", class, true, true, true, true, tc.input, int64(1), tc.key, true, tc.length, false, "i", storage, int64(-1), true, tc.sortFamily != 0, false}}, index, table, schema))
		}
	}
	wrong := fixture.ErrorDiagnostic("CREATE INDEX sg_classes_wrong ON sg_classes_int4 USING gist(v "+schema+".gist_int2_ops)",
		fixture.ControlsReferenceDiagnostic("42804", `operator class "`+schema+`.gist_int2_ops" does not accept data type integer`))
	wrong.ErrorStage = "execute"
	both(wrong)
	compoundIndexAbsent(run, "sg_classes_int4", "sg_classes_wrong", 1)

	// Extension capabilities must not replace the built-in GiST or GIN ones.
	run(fixture.Exec(`CREATE TABLE sg_classes_controls(p point,v tsvector)`, 0))
	run(fixture.Exec(`CREATE INDEX sg_classes_point ON sg_classes_controls USING gist(p)`, 0))
	run(fixture.Prepared(fixture.Exec(`CREATE INDEX sg_classes_gin ON sg_classes_controls USING gin(v)`, 0)))
	for _, tc := range []struct {
		index                string
		returnable, distance bool
	}{
		{"sg_classes_point", true, true}, {"sg_classes_gin", false, false},
	} {
		both(fixture.Select(`SELECT pg_index_column_has_property($1::regclass,1,'returnable') AS returnable,
 pg_index_column_has_property($1::regclass,1,'distance_orderable') AS distance_orderable,
 pg_index_column_has_property($1::regclass,1,'orderable') AS orderable`,
			[]string{"returnable", "distance_orderable", "orderable"}, []string{"BOOL", "BOOL", "BOOL"}, [][]any{{tc.returnable, tc.distance, false}}, tc.index))
	}
}

func scalarGiSTClassValues(pg bool, query, typ string, values [][]any) fixture.Step {
	s := fixture.Select(query, []string{"id", "v"}, []string{"INT4", strings.ToUpper(typ)}, values)
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		cols, err := rows.ColumnTypes()
		if err != nil {
			t.Fatal(err)
		}
		fixture.ScalarAssertMetadata(t, pg, cols)
		for i, c := range cols {
			want := reflect.TypeFor[int64]()
			if i == 0 && pg {
				want = reflect.TypeFor[int32]()
			}
			if i == 1 {
				switch typ {
				case "int2":
					if pg {
						want = reflect.TypeFor[int16]()
					}
				case "int4":
					if pg {
						want = reflect.TypeFor[int32]()
					}
				case "float4", "float8":
					want = reflect.TypeFor[float64]()
					if pg && typ == "float4" {
						want = reflect.TypeFor[float32]()
					}
				case "numeric":
					want = reflect.TypeFor[string]()
					if pg {
						want = reflect.TypeFor[any]()
					}
				case "bool":
					want = reflect.TypeFor[bool]()
				}
			}
			if c.ScanType() != want {
				t.Fatalf("%s column %s ScanType=%v want %v", query, c.Name(), c.ScanType(), want)
			}
			if nullable, known := c.Nullable(); nullable != (!pg && i == 1) || known != !pg {
				t.Fatalf("%s column %s Nullable=%t/%t", query, c.Name(), nullable, known)
			}
		}
	}
	return s
}
