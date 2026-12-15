package reference_test

import (
	"database/sql"
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

// Keep rows in C-locale opcname order matching the catalog queries.
var temporalGiSTClassCases = []struct {
	suffix, sqlType, dbType, key, distFunc, sortFamilyName, literals string
	input, length, sortFamily, distResult                            int64
	search                                                           [6]int64
	texts                                                            [3]any
}{
	{"date", "date", "DATE", "gbtreekey8", "date_dist", "integer_ops", "(1,'1999-12-31'),(2,'2026-06-15'),(3,'2026-06-15'),(4,NULL)", 1082, 8, 1976, 23,
		[6]int64{1095, 1096, 1093, 1098, 1097, 1094}, [3]any{"1999-12-31", "2026-06-15", "2026-06-15"}},
	{"interval", "interval", "INTERVAL", "gbtreekey32", "interval_dist", "interval_ops", "(1,'-1 day'),(2,'02:30:00'),(3,'02:30:00'),(4,NULL)", 1186, 32, 1982, 1186,
		[6]int64{1332, 1333, 1330, 1335, 1334, 1331}, [3]any{"-1 days", "02:30:00", "02:30:00"}},
	{"time", "time", "TIME", "gbtreekey16", "time_dist", "interval_ops", "(1,'00:00:00'),(2,'12:30:00'),(3,'12:30:00'),(4,NULL)", 1083, 16, 1982, 1186,
		[6]int64{1110, 1111, 1108, 1113, 1112, 1109}, [3]any{"00:00:00", "12:30:00", "12:30:00"}},
	{"timestamp", "timestamp", "TIMESTAMP", "gbtreekey16", "ts_dist", "interval_ops", "(1,'1970-01-01 00:00:00'),(2,'2026-01-01 12:00:00'),(3,'2026-01-01 12:00:00'),(4,NULL)", 1114, 16, 1982, 1186,
		[6]int64{2062, 2063, 2060, 2065, 2064, 2061}, [3]any{"1970-01-01 00:00:00", "2026-01-01 12:00:00", "2026-01-01 12:00:00"}},
	{"timestamptz", "timestamptz", "TIMESTAMPTZ", "gbtreekey16", "tstz_dist", "interval_ops", "(1,'1970-01-01 00:00:00+00'),(2,'2026-01-01 12:00:00+00'),(3,'2026-01-01 12:00:00+00'),(4,NULL)", 1184, 16, 1982, 1186,
		[6]int64{1322, 1323, 1320, 1325, 1324, 1321}, [3]any{"1970-01-01 00:00:00+00", "2026-01-01 12:00:00+00", "2026-01-01 12:00:00+00"}},
	{"timetz", "timetz", "TIMETZ", "gbtreekey16", "", "", "(1,'00:00:00+00'),(2,'10:00:00+00'),(3,'10:00:00+00'),(4,NULL)", 1266, 16, 0, 0,
		[6]int64{1552, 1553, 1550, 1555, 1554, 1551}, [3]any{"00:00:00+00", "10:00:00+00", "10:00:00+00"}},
}

const temporalGiSTClassNames = `('gist_date_ops','gist_interval_ops','gist_time_ops','gist_timestamp_ops','gist_timestamptz_ops','gist_timetz_ops')`
const temporalGiSTClassFilter = `c.opcmethod=783 AND c.opcnamespace=$1::regnamespace AND c.opcname IN ` + temporalGiSTClassNames

func TestReferenceBtreeGiSTTemporalClasses(t *testing.T) {
	fixture.QuickModeParallel(t)
	for _, schema := range []string{"public", "temporal_gist_classes_alt"} {
		t.Run(schema, func(t *testing.T) {
			if schema != "public" {
				fixture.SchemaReferenceCleanup(t, schema)
			}
			classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				conn, run := classConn(t, p, b)
				both := func(s fixture.Step) { classRoutes(t, p, b, conn, s) }
				run(fixture.Exec(`SET TimeZone='UTC'`, 0))
				for _, s := range []fixture.Step{
					amCount(`SELECT count(*) FROM pg_extension WHERE extname='btree_gist'`, 0),
					amCount(`SELECT count(*) FROM pg_opclass WHERE opcmethod=783 AND opcname IN `+temporalGiSTClassNames, 0),
					amCount(`SELECT count(*) FROM pg_opfamily WHERE opfmethod=783 AND opfname IN `+temporalGiSTClassNames, 0),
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
				temporalGiSTKey32Graph(t, p, b, conn, both, schema)
				temporalGiSTClassGraph(both, schema)
				temporalGiSTMemberGraph(both, schema)
				temporalGiSTClassIndexes(t, p, b, conn, run, both, schema)
			})
		})
	}
}

func temporalGiSTKey32Graph(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, both func(fixture.Step), schema string) {
	t.Helper()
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
	keyDisplay := "gbtreekey32"
	if schema != "public" {
		keyDisplay = typ
	}
	btreeGiSTDistanceUnavailable(t, p, b, conn, "SELECT 'x'::"+typ,
		fixture.Diagnostic{Code: "0A000", Message: "cannot accept a value of type " + keyDisplay, Position: "8"})
}

func temporalGiSTClassGraph(both func(fixture.Step), schema string) {
	var rows [][]any
	for _, tc := range temporalGiSTClassCases {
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
 WHERE `+temporalGiSTClassFilter+` ORDER BY c.opcname`,
		[]string{"opcname", "opfname", "opcmethod", "opfmethod", "opcintype", "typname", "opcdefault", "distinct_objects", "class_owner", "family_owner", "class_member", "family_member", "class_family", "class_key"},
		[]string{"NAME", "NAME", "INT8", "INT8", "INT8", "NAME", "BOOL", "BOOL", "BOOL", "BOOL", "CHAR", "CHAR", "CHAR", "CHAR"}, rows, schema))
}

func temporalGiSTMemberGraph(both func(fixture.Step), schema string) {
	var operators, distances, support [][]any
	for _, tc := range temporalGiSTClassCases {
		class := "gist_" + tc.suffix + "_ops"
		for i, symbol := range []string{"<", "<=", "=", ">=", ">", "<>"} {
			operators = append(operators, []any{class, int64(i + 1), tc.input, tc.input, "s", int64(783), symbol, tc.search[i], int64(0), int64(16), "a", true, true})
		}
		if tc.sortFamily != 0 {
			operators = append(operators, []any{class, int64(15), tc.input, tc.input, "o", int64(783), "<->", int64(0), tc.sortFamily, tc.distResult, "a", true, true})
			argPair := fmt.Sprintf("%d %d", tc.input, tc.input)
			distances = append(distances, []any{class, tc.sortFamilyName, int64(403), true, int64(0), true, true, tc.distFunc, argPair, tc.distResult, tc.distFunc, "$libdir/btree_gist", "c", "i", true, "s", true, "e", "e", "a", "n"})
		}
		ownPrefix, sharedPrefix, decompress := "gbt_"+tc.suffix+"_", "gbt_"+tc.suffix+"_", "gbt_decompress"
		switch tc.suffix {
		case "interval":
			ownPrefix, sharedPrefix, decompress = "gbt_intv_", "gbt_intv_", "gbt_intv_decompress"
		case "timestamp":
			ownPrefix, sharedPrefix = "gbt_ts_", "gbt_ts_"
		case "timestamptz":
			ownPrefix, sharedPrefix = "gbt_tstz_", "gbt_ts_"
		case "timetz":
			ownPrefix, sharedPrefix = "gbt_timetz_", "gbt_time_"
		}
		consistentArg := fmt.Sprintf("2281 %d 21 26 2281", tc.input)
		for _, f := range []struct {
			number     int64
			name, args string
			result     int64
			required   bool
		}{
			{1, ownPrefix + "consistent", consistentArg, 16, true},
			{2, sharedPrefix + "union", "2281 2281", -1, true},
			{3, ownPrefix + "compress", "2281", 2281, false},
			{4, decompress, "2281", 2281, false},
			{5, sharedPrefix + "penalty", "2281 2281 2281", 2281, true},
			{6, sharedPrefix + "picksplit", "2281 2281", 2281, true},
			{7, sharedPrefix + "same", "key key 2281", 2281, true},
			{8, ownPrefix + "distance", consistentArg, 701, false},
			{9, sharedPrefix + "fetch", "2281", 2281, false},
			{11, sharedPrefix + "sortsupport", "2281", 2278, false},
			{12, "gist_translate_cmptype_btree", "23", 21, false},
		} {
			if (f.number == 8 || f.number == 9) && tc.suffix == "timetz" {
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
 WHERE `+temporalGiSTClassFilter+` ORDER BY c.opcname,a.amopstrategy,a.amoplefttype,a.amoprighttype`,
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
 WHERE `+temporalGiSTClassFilter+` ORDER BY c.opcname`,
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
 WHERE `+temporalGiSTClassFilter+` ORDER BY c.opcname,a.amprocnum,a.amproclefttype,a.amprocrighttype`,
		[]string{"opcname", "amprocnum", "amproclefttype", "amprocrighttype", "proname", "args", "result", "prosrc", "probin", "lanname", "provolatile", "proisstrict", "proparallel", "owned", "member", "owner_dependency", "class_owned", "procedure_dependency"},
		[]string{"NAME", "INT2", "INT8", "INT8", "NAME", "TEXT", "INT8", "TEXT", "TEXT", "NAME", "CHAR", "BOOL", "CHAR", "BOOL", "CHAR", "CHAR", "BOOL", "CHAR"}, support, schema))
	both(amCount(`SELECT count(*) FROM pg_opclass c JOIN pg_amop a ON a.amopfamily=c.opcfamily WHERE `+temporalGiSTClassFilter, 41, schema))
	both(amCount(`SELECT count(*) FROM pg_opclass c JOIN pg_amproc a ON a.amprocfamily=c.opcfamily WHERE `+temporalGiSTClassFilter, 64, schema))
	both(amCount(`SELECT count(DISTINCT a.amproc) FROM pg_opclass c JOIN pg_amproc a ON a.amprocfamily=c.opcfamily WHERE `+temporalGiSTClassFilter, 44, schema))
	// Shared support OIDs: timestamp/timestamptz share 2,4,5,6,7,9,11,12 (8); time/timetz share 2,4,5,6,7,11,12 (7).
	both(amCount(`SELECT count(*) FROM pg_opclass c1 JOIN pg_amproc a1 ON a1.amprocfamily=c1.opcfamily
 JOIN pg_opclass c2 ON c2.opcnamespace=c1.opcnamespace AND c2.opcmethod=c1.opcmethod AND c2.opcname='gist_timestamptz_ops'
 JOIN pg_amproc a2 ON a2.amprocfamily=c2.opcfamily AND a2.amprocnum=a1.amprocnum AND a2.amproc=a1.amproc
 WHERE c1.opcmethod=783 AND c1.opcnamespace=$1::regnamespace AND c1.opcname='gist_timestamp_ops'`, 8, schema))
	both(amCount(`SELECT count(*) FROM pg_opclass c1 JOIN pg_amproc a1 ON a1.amprocfamily=c1.opcfamily
 JOIN pg_opclass c2 ON c2.opcnamespace=c1.opcnamespace AND c2.opcmethod=c1.opcmethod AND c2.opcname='gist_timetz_ops'
 JOIN pg_amproc a2 ON a2.amprocfamily=c2.opcfamily AND a2.amprocnum=a1.amprocnum AND a2.amproc=a1.amproc
 WHERE c1.opcmethod=783 AND c1.opcnamespace=$1::regnamespace AND c1.opcname='gist_time_ops'`, 7, schema))
	// Interval uses its own gbt_intv_decompress; the other 5 share gbt_decompress.
	both(amCount(`SELECT count(DISTINCT a.amproc) FROM pg_opclass c JOIN pg_amproc a ON a.amprocfamily=c.opcfamily
 WHERE `+temporalGiSTClassFilter+` AND a.amprocnum=4`, 2, schema))
}

func temporalGiSTClassIndexes(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, run, both func(fixture.Step), schema string) {
	t.Helper()
	for _, tc := range temporalGiSTClassCases {
		base := "tg_classes_" + tc.suffix
		class := "gist_" + tc.suffix + "_ops"
		rows := [][]any{{int64(1), tc.texts[0]}, {int64(2), tc.texts[1]}, {int64(3), tc.texts[2]}, {int64(4), nil}}
		for _, empty := range []bool{false, true} {
			table := base
			if empty {
				table += "_empty"
			}
			index := table + "_i"
			run(fixture.Exec("CREATE TABLE "+table+"(id integer NOT NULL,v "+tc.sqlType+")", 0))
			q := "SELECT id,v::text AS vt FROM " + table + " ORDER BY id"
			seed := fixture.Exec("INSERT INTO "+table+" VALUES"+tc.literals, 4)
			if empty {
				run(fixture.Prepared(fixture.Exec("CREATE INDEX "+index+" ON "+table+" USING gist(v)", 0)))
				both(fixture.Select(q, []string{"id", "vt"}, []string{"INT4", "TEXT"}, nil))
				run(seed)
			} else {
				run(seed)
				run(fixture.Exec("CREATE INDEX "+index+" ON "+table+" USING gist(v "+schema+"."+class+")", 0))
			}
			both(fixture.Select(q, []string{"id", "vt"}, []string{"INT4", "TEXT"}, rows))
			both(fixture.Select("SELECT v FROM "+table+" WHERE false", []string{"v"}, []string{tc.dbType}, nil))
			returnable := tc.suffix != "timetz"
			distOrderable := tc.sortFamily != 0
			both(fixture.Select(`SELECT m.amname,c.opcname,c.opcnamespace=$3::regnamespace AS class_schema,
 i.indisvalid,i.indisready,i.indislive,k.typname,a.atttypid=c.opckeytype AS key_type,
 a.attlen,a.attbyval,a.attalign,a.attstorage,a.atttypmod,
 pg_index_column_has_property(r.oid,1,'returnable') AS returnable,
 pg_index_column_has_property(r.oid,1,'distance_orderable') AS distance_orderable,
 pg_index_column_has_property(r.oid,1,'orderable') AS orderable,
 pg_index_column_has_property(r.oid,1,'search_nulls') AS search_nulls,
 pg_index_column_has_property(r.oid,1,'asc') AS prop_asc,
 pg_index_column_has_property(r.oid,1,'desc') AS prop_desc,
 pg_index_column_has_property(r.oid,1,'nulls_first') AS nulls_first,
 pg_index_column_has_property(r.oid,1,'nulls_last') AS nulls_last,
 pg_index_column_has_property(r.oid,1,'search_array') AS search_array
 FROM pg_index i JOIN pg_class r ON r.oid=i.indexrelid JOIN pg_am m ON m.oid=r.relam
 JOIN pg_opclass c ON c.oid=i.indclass[0] AND c.opcmethod=m.oid
 JOIN pg_attribute a ON a.attrelid=r.oid AND a.attnum>0 JOIN pg_type k ON k.oid=a.atttypid
 WHERE r.oid=$1::regclass AND i.indrelid=$2::regclass`,
				[]string{"amname", "opcname", "class_schema", "indisvalid", "indisready", "indislive", "typname", "key_type", "attlen", "attbyval", "attalign", "attstorage", "atttypmod", "returnable", "distance_orderable", "orderable", "search_nulls", "prop_asc", "prop_desc", "nulls_first", "nulls_last", "search_array"},
				[]string{"NAME", "NAME", "BOOL", "BOOL", "BOOL", "BOOL", "NAME", "BOOL", "INT2", "BOOL", "CHAR", "CHAR", "INT4", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL"},
				[][]any{{"gist", class, true, true, true, true, tc.key, true, tc.length, false, "i", "p", int64(-1), returnable, distOrderable, false, true, false, false, false, false, false}}, index, table, schema))
		}
	}
}
