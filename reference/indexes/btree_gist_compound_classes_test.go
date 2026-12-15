package reference_test

import (
	"database/sql"
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

var compoundGiSTClassCases = []struct {
	suffix, sqlType, dbType, key, literals string
	input, length, width, sortFamily       int64
	search                                 [6]int64
	values                                 [3]any
}{
	{"bit", "bit(3)", "BIT", "gbtreekey_var", "(1,'000'),(2,'100'),(3,'100'),(4,NULL)", 1560, -1, 3, 0,
		[6]int64{1786, 1788, 1784, 1789, 1787, 1785}, [3]any{"000", "100", "100"}},
	{"cash", "money", "MONEY", "gbtreekey16", "(1,'-1.25'),(2,'0.50'),(3,'0.50'),(4,NULL)", 790, 16, 0, 2099,
		[6]int64{902, 904, 900, 905, 903, 901}, [3]any{"-$1.25", "$0.50", "$0.50"}},
	{"enum", "cg_classes_enum_t", "", "gbtreekey8", "(1,'z'),(2,'a'),(3,'a'),(4,NULL)", 3500, 8, 0, 0,
		[6]int64{3518, 3520, 3516, 3521, 3519, 3517}, [3]any{"z", "a", "a"}},
	{"vbit", "varbit", "VARBIT", "gbtreekey_var", "(1,''),(2,'01'),(3,'01'),(4,NULL)", 1562, -1, -1, 0,
		[6]int64{1806, 1808, 1804, 1809, 1807, 1805}, [3]any{"", "01", "01"}},
}

const compoundGiSTClassNames = `('gist_bit_ops','gist_cash_ops','gist_enum_ops','gist_vbit_ops')`
const compoundGiSTClassFilter = `c.opcmethod=783 AND c.opcnamespace=$1::regnamespace AND c.opcname IN ` + compoundGiSTClassNames

func TestReferenceBtreeGiSTCompoundClasses(t *testing.T) {
	fixture.QuickModeParallel(t)
	for _, schema := range []string{"public", "compound_gist_classes_alt"} {
		t.Run(schema, func(t *testing.T) {
			if schema != "public" {
				fixture.SchemaReferenceCleanup(t, schema)
			}
			classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				conn, run := classConn(t, p, b)
				both := func(s fixture.Step) { classRoutes(t, p, b, conn, s) }
				run(fixture.Exec(`SET lc_monetary='C'`, 0))
				for _, s := range []fixture.Step{
					amCount(`SELECT count(*) FROM pg_extension WHERE extname='btree_gist'`, 0),
					amCount(`SELECT count(*) FROM pg_opclass WHERE opcmethod=783 AND opcname IN `+compoundGiSTClassNames, 0),
					amCount(`SELECT count(*) FROM pg_opfamily WHERE opfmethod=783 AND opfname IN `+compoundGiSTClassNames, 0),
				} {
					both(s)
				}
				if schema == "public" {
					run(fixture.Exec(`CREATE EXTENSION btree_gist`, 0))
				} else {
					run(fixture.Exec(`CREATE SCHEMA `+schema, 0))
					run(fixture.Prepared(fixture.Exec(`CREATE EXTENSION btree_gist WITH SCHEMA `+schema+` VERSION '1.8'`, 0)))
				}
				compoundGiSTClassGraph(both, schema)
				compoundGiSTMemberGraph(both, schema)
				compoundGiSTClassIndexes(t, p, b, conn, run, both, schema)
			})
		})
	}
}

func compoundGiSTClassGraph(both func(fixture.Step), schema string) {
	var rows [][]any
	for _, tc := range compoundGiSTClassCases {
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
 WHERE `+compoundGiSTClassFilter+` ORDER BY c.opcname`,
		[]string{"opcname", "opfname", "opcmethod", "opfmethod", "opcintype", "typname", "opcdefault", "distinct_objects", "class_owner", "family_owner", "class_member", "family_member", "class_family", "class_key"},
		[]string{"NAME", "NAME", "INT8", "INT8", "INT8", "NAME", "BOOL", "BOOL", "BOOL", "BOOL", "CHAR", "CHAR", "CHAR", "CHAR"}, rows, schema))
}

func compoundGiSTMemberGraph(both func(fixture.Step), schema string) {
	var operators, distances, support [][]any
	for _, tc := range compoundGiSTClassCases {
		class := "gist_" + tc.suffix + "_ops"
		for i, symbol := range []string{"<", "<=", "=", ">=", ">", "<>"} {
			operators = append(operators, []any{class, int64(i + 1), tc.input, tc.input, "s", int64(783), symbol, tc.search[i], int64(0), int64(16), "a", true, true})
		}
		if tc.sortFamily != 0 {
			operators = append(operators, []any{class, int64(15), tc.input, tc.input, "o", int64(783), "<->", int64(0), tc.sortFamily, tc.input, "a", true, true})
			distances = append(distances, []any{class, "money_ops", int64(403), true, int64(0), true, true, "cash_dist", "790 790", tc.input, "cash_dist", "$libdir/btree_gist", "c", "i", true, "s", true, "e", "e", "a", "n"})
		}
		prefix := "gbt_" + tc.suffix + "_"
		consistentArg := fmt.Sprintf("2281 %d 21 26 2281", tc.input)
		decompress, fetch, sortName := "gbt_decompress", prefix+"fetch", prefix+"sortsupport"
		switch tc.suffix {
		case "bit":
			decompress, fetch = "gbt_var_decompress", "gbt_var_fetch"
		case "vbit":
			prefix = "gbt_bit_"
			consistentArg = "2281 1560 21 26 2281"
			decompress, fetch, sortName = "gbt_var_decompress", "gbt_var_fetch", "gbt_varbit_sortsupport"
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
			{4, decompress, "2281", 2281, false},
			{5, prefix + "penalty", "2281 2281 2281", 2281, true},
			{6, prefix + "picksplit", "2281 2281", 2281, true},
			{7, prefix + "same", "key key 2281", 2281, true},
			{8, prefix + "distance", consistentArg, 701, false},
			{9, fetch, "2281", 2281, false},
			{11, sortName, "2281", 2278, false},
			{12, "gist_translate_cmptype_btree", "23", 21, false},
		} {
			if f.number == 8 && tc.sortFamily == 0 {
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
 WHERE `+compoundGiSTClassFilter+` ORDER BY c.opcname,a.amopstrategy,a.amoplefttype,a.amoprighttype`,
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
 WHERE `+compoundGiSTClassFilter+` ORDER BY c.opcname`,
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
 WHERE `+compoundGiSTClassFilter+` ORDER BY c.opcname,a.amprocnum,a.amproclefttype,a.amprocrighttype`,
		[]string{"opcname", "amprocnum", "amproclefttype", "amprocrighttype", "proname", "args", "result", "prosrc", "probin", "lanname", "provolatile", "proisstrict", "proparallel", "owned", "member", "owner_dependency", "class_owned", "procedure_dependency"},
		[]string{"NAME", "INT2", "INT8", "INT8", "NAME", "TEXT", "INT8", "TEXT", "TEXT", "NAME", "CHAR", "BOOL", "CHAR", "BOOL", "CHAR", "CHAR", "BOOL", "CHAR"}, support, schema))
	both(amCount(`SELECT count(*) FROM pg_opclass c JOIN pg_amop a ON a.amopfamily=c.opcfamily WHERE `+compoundGiSTClassFilter, 25, schema))
	both(amCount(`SELECT count(*) FROM pg_opclass c JOIN pg_amproc a ON a.amprocfamily=c.opcfamily WHERE `+compoundGiSTClassFilter, 41, schema))
	both(amCount(`SELECT count(DISTINCT a.amproc) FROM pg_opclass c JOIN pg_amproc a ON a.amprocfamily=c.opcfamily WHERE `+compoundGiSTClassFilter, 29, schema))
	both(amCount(`SELECT count(*) FROM pg_opclass cb JOIN pg_amproc ab ON ab.amprocfamily=cb.opcfamily
 JOIN pg_opclass cv ON cv.opcnamespace=cb.opcnamespace AND cv.opcmethod=cb.opcmethod AND cv.opcname='gist_vbit_ops'
 JOIN pg_amproc av ON av.amprocfamily=cv.opcfamily AND av.amprocnum=ab.amprocnum AND av.amproc=ab.amproc
 WHERE cb.opcmethod=783 AND cb.opcnamespace=$1::regnamespace AND cb.opcname='gist_bit_ops'`, 9, schema))
}

func compoundGiSTClassIndexes(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, run, both func(fixture.Step), schema string) {
	t.Helper()
	run(fixture.Exec(`CREATE TYPE cg_classes_enum_t AS ENUM('z','a','m')`, 0))
	for _, tc := range compoundGiSTClassCases {
		base := "cg_classes_" + tc.suffix
		class := "gist_" + tc.suffix + "_ops"
		rows := [][]any{{int64(1), tc.values[0]}, {int64(2), tc.values[1]}, {int64(3), tc.values[2]}, {int64(4), nil}}
		for _, empty := range []bool{false, true} {
			table := base
			if empty {
				table += "_empty"
			}
			index := table + "_i"
			run(fixture.Exec("CREATE TABLE "+table+"(id integer,v "+tc.sqlType+")", 0))
			q := "SELECT id,v FROM " + table + " ORDER BY id"
			seed := fixture.Exec("INSERT INTO "+table+" VALUES"+tc.literals, 4)
			if empty {
				run(fixture.Prepared(fixture.Exec("CREATE INDEX "+index+" ON "+table+" USING gist(v)", 0)))
				both(compoundValueStep(b, q, tc.dbType, tc.width, nil))
				run(seed)
			} else {
				run(seed)
				run(fixture.Exec("CREATE INDEX "+index+" ON "+table+" USING gist(v "+schema+"."+class+")", 0))
			}
			both(compoundValueStep(b, q, tc.dbType, tc.width, rows))
			storage := "p"
			if tc.length == -1 {
				storage = "x"
			}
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
				[][]any{{"gist", class, true, true, true, true, tc.key, true, tc.length, false, "i", storage, int64(-1), true, tc.sortFamily != 0, false}}, index, table, schema))
		}
	}
	// Cross-type binary-coercible bit/varbit classes are accepted.
	run(fixture.Exec(`CREATE TABLE cg_classes_cross(id integer,b bit(3),v varbit)`, 0))
	run(fixture.Exec(`INSERT INTO cg_classes_cross VALUES(1,'100','01'),(2,NULL,NULL)`, 2))
	run(fixture.Prepared(fixture.Exec(`CREATE INDEX cg_classes_cross_i ON cg_classes_cross USING gist(b `+schema+`.gist_vbit_ops,v `+schema+`.gist_bit_ops)`, 0)))
	both(ginIDs(`SELECT id FROM cg_classes_cross WHERE b='100'::bit(3) AND v='01'::varbit ORDER BY id`, []int64{1}))
}
