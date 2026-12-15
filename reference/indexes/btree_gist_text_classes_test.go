package reference_test

import (
	"bytes"
	"database/sql"
	"fmt"
	"reflect"
	"testing"

	"stuntgres/reference/fixture"
)

// The released 1.8 text/bpchar/bytea class graph, in class name order matching
// the catalog queries. varchar uses gist_text_ops via binary-coercible cast.
var textGiSTClassCases = []struct {
	typ    string
	input  int64
	search [6]int64
}{
	{"bpchar", 1042, [6]int64{1058, 1059, 1054, 1061, 1060, 1057}},
	{"bytea", 17, [6]int64{1957, 1958, 1955, 1960, 1959, 1956}},
	{"text", 25, [6]int64{664, 665, 98, 667, 666, 531}},
}

const textGiSTClassNames = `('gist_bpchar_ops','gist_bytea_ops','gist_text_ops')`
const textGiSTClassFilter = `c.opcmethod=783 AND c.opcnamespace=$1::regnamespace AND c.opcname IN ` + textGiSTClassNames

func TestReferenceBtreeGiSTTextClasses(t *testing.T) {
	fixture.QuickModeParallel(t)
	for _, schema := range []string{"public", "text_gist_classes_alt"} {
		t.Run(schema, func(t *testing.T) {
			if schema != "public" {
				fixture.SchemaReferenceCleanup(t, schema)
			}
			classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				conn, run := classConn(t, p, b)
				both := func(s fixture.Step) { classRoutes(t, p, b, conn, s) }
				for _, s := range []fixture.Step{
					amCount(`SELECT count(*) FROM pg_extension WHERE extname='btree_gist'`, 0),
					amCount(`SELECT count(*) FROM pg_opclass WHERE opcmethod=783 AND opcname IN `+textGiSTClassNames, 0),
					amCount(`SELECT count(*) FROM pg_opfamily WHERE opfmethod=783 AND opfname IN `+textGiSTClassNames, 0),
				} {
					both(s)
				}
				if schema == "public" {
					run(fixture.Exec(`CREATE EXTENSION btree_gist`, 0))
				} else {
					run(fixture.Exec(`CREATE SCHEMA `+schema, 0))
					run(fixture.Prepared(fixture.Exec(`CREATE EXTENSION btree_gist WITH SCHEMA `+schema+` VERSION '1.8'`, 0)))
				}
				textGiSTClassGraph(both, schema)
				textGiSTMemberGraph(both, schema)
				textGiSTClassIndexes(t, p, b, conn, run, both, schema)
			})
		})
	}
}

func textGiSTClassGraph(both func(fixture.Step), schema string) {
	var rows [][]any
	for _, tc := range textGiSTClassCases {
		name := "gist_" + tc.typ + "_ops"
		rows = append(rows, []any{name, name, int64(783), int64(783), tc.input, "gbtreekey_var", int64(-1), true, true, true, true, "e", "e", "a", "n"})
	}
	both(fixture.Select(`SELECT c.opcname,f.opfname,c.opcmethod::bigint,f.opfmethod::bigint,c.opcintype::bigint,k.typname,k.typlen,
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
 WHERE `+textGiSTClassFilter+` ORDER BY c.opcname`,
		[]string{"opcname", "opfname", "opcmethod", "opfmethod", "opcintype", "typname", "typlen", "opcdefault", "distinct_objects", "class_owner", "family_owner", "class_member", "family_member", "class_family", "class_key"},
		[]string{"NAME", "NAME", "INT8", "INT8", "INT8", "NAME", "INT2", "BOOL", "BOOL", "BOOL", "BOOL", "CHAR", "CHAR", "CHAR", "CHAR"}, rows, schema))
	both(fixture.Select(`SELECT count(DISTINCT c.oid) AS classes,count(DISTINCT c.opcfamily) AS families,count(DISTINCT c.opckeytype) AS key_types
 FROM pg_opclass c WHERE `+textGiSTClassFilter,
		[]string{"classes", "families", "key_types"}, []string{"INT8", "INT8", "INT8"}, [][]any{{int64(3), int64(3), int64(1)}}, schema))
}

func textGiSTMemberGraph(both func(fixture.Step), schema string) {
	var operators, support [][]any
	for _, tc := range textGiSTClassCases {
		class := "gist_" + tc.typ + "_ops"
		for i, symbol := range []string{"<", "<=", "=", ">=", ">", "<>"} {
			operators = append(operators, []any{class, int64(i + 1), tc.input, tc.input, "s", int64(783), symbol, tc.search[i], int64(0), int64(16), "a", true, true})
		}
		arg := fmt.Sprintf("2281 %d 21 26 2281", tc.input)
		prefix := "gbt_" + tc.typ + "_"
		sharedPrefix := prefix
		if tc.typ == "bpchar" {
			sharedPrefix = "gbt_text_"
		}
		for _, f := range []struct {
			number     int64
			name, args string
			result     int64 // -1 denotes the actual class key type
			required   bool
		}{
			{1, prefix + "consistent", arg, 16, true},
			{2, sharedPrefix + "union", "2281 2281", -1, true},
			{3, prefix + "compress", "2281", 2281, false},
			{4, "gbt_var_decompress", "2281", 2281, false},
			{5, sharedPrefix + "penalty", "2281 2281 2281", 2281, true},
			{6, sharedPrefix + "picksplit", "2281 2281", 2281, true},
			{7, sharedPrefix + "same", "key key 2281", 2281, true},
			{9, "gbt_var_fetch", "2281", 2281, false},
			{11, prefix + "sortsupport", "2281", 2278, false},
			{12, "gist_translate_cmptype_btree", "23", 21, false},
		} {
			input := tc.input
			if f.number == 12 {
				input = 2276 // "any"
			}
			ownerDep, procDep := "a", "a"
			if f.required {
				ownerDep, procDep = "i", "n"
			}
			support = append(support, []any{class, f.number, input, input, f.name, f.args, f.result, f.name, "$libdir/btree_gist", "c", "i", true, "s", true, "e", ownerDep, f.required, procDep})
		}
	}
	both(fixture.Select(`SELECT c.opcname,a.amopstrategy,a.amoplefttype::bigint,a.amoprighttype::bigint,a.amoppurpose,a.amopmethod::bigint,o.oprname,
 o.oid::bigint AS fixed_operator,a.amopsortfamily::bigint,o.oprresult::bigint,d.deptype,d.refobjid=c.opcfamily AS family_owner,
 o.oprnamespace='pg_catalog'::regnamespace::oid AS located
 FROM pg_opclass c JOIN pg_amop a ON a.amopfamily=c.opcfamily
 JOIN pg_operator o ON o.oid=a.amopopr AND o.oprleft=a.amoplefttype AND o.oprright=a.amoprighttype
 JOIN pg_depend d ON d.classid='pg_amop'::regclass AND d.objid=a.oid AND d.objsubid=0
    AND d.refclassid IN ('pg_opfamily'::regclass,'pg_opclass'::regclass) AND d.refobjsubid=0
    AND (d.deptype='i' OR d.deptype='a')
 WHERE `+textGiSTClassFilter+` ORDER BY c.opcname,a.amopstrategy,a.amoplefttype,a.amoprighttype`,
		[]string{"opcname", "amopstrategy", "amoplefttype", "amoprighttype", "amoppurpose", "amopmethod", "oprname", "fixed_operator", "amopsortfamily", "oprresult", "deptype", "family_owner", "located"},
		[]string{"NAME", "INT2", "INT8", "INT8", "CHAR", "INT8", "NAME", "INT8", "INT8", "INT8", "CHAR", "BOOL", "BOOL"}, operators, schema))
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
 WHERE `+textGiSTClassFilter+` ORDER BY c.opcname,a.amprocnum,a.amproclefttype,a.amprocrighttype`,
		[]string{"opcname", "amprocnum", "amproclefttype", "amprocrighttype", "proname", "args", "result", "prosrc", "probin", "lanname", "provolatile", "proisstrict", "proparallel", "owned", "member", "owner_dependency", "class_owned", "procedure_dependency"},
		[]string{"NAME", "INT2", "INT8", "INT8", "NAME", "TEXT", "INT8", "TEXT", "TEXT", "NAME", "CHAR", "BOOL", "CHAR", "BOOL", "CHAR", "CHAR", "BOOL", "CHAR"}, support, schema))
	// bpchar shares gbt_text_{union,penalty,picksplit,same} OIDs with gist_text_ops.
	both(fixture.Select(`SELECT at.amprocnum,at.amproc=ab.amproc AS shared_oid
 FROM pg_opclass ct JOIN pg_amproc at ON at.amprocfamily=ct.opcfamily
 JOIN pg_opclass cb ON cb.opcmethod=783 AND cb.opcnamespace=ct.opcnamespace AND cb.opcname='gist_bpchar_ops'
 JOIN pg_amproc ab ON ab.amprocfamily=cb.opcfamily AND ab.amprocnum=at.amprocnum
 WHERE ct.opcmethod=783 AND ct.opcnamespace=$1::regnamespace AND ct.opcname='gist_text_ops'
 ORDER BY at.amprocnum`,
		[]string{"amprocnum", "shared_oid"}, []string{"INT2", "BOOL"},
		[][]any{
			{int64(1), false}, {int64(2), true}, {int64(3), false}, {int64(4), true}, {int64(5), true},
			{int64(6), true}, {int64(7), true}, {int64(9), true}, {int64(11), false}, {int64(12), true},
		}, schema))
	both(amCount(`SELECT count(*) FROM pg_opclass c JOIN pg_amop a ON a.amopfamily=c.opcfamily WHERE `+textGiSTClassFilter, 18, schema))
	both(amCount(`SELECT count(*) FROM pg_opclass c JOIN pg_amop a ON a.amopfamily=c.opcfamily WHERE `+textGiSTClassFilter+` AND a.amopstrategy=15`, 0, schema))
	both(amCount(`SELECT count(*) FROM pg_opclass c JOIN pg_amproc a ON a.amprocfamily=c.opcfamily WHERE `+textGiSTClassFilter, 30, schema))
	both(amCount(`SELECT count(DISTINCT a.amproc) FROM pg_opclass c JOIN pg_amproc a ON a.amprocfamily=c.opcfamily WHERE `+textGiSTClassFilter, 20, schema))
	both(amCount(`SELECT count(*) FROM pg_depend d JOIN pg_extension e ON e.oid=d.refobjid
 WHERE e.extname='btree_gist' AND d.refclassid='pg_extension'::regclass AND d.deptype='e'
 AND d.classid IN ('pg_amop'::regclass,'pg_amproc'::regclass)`, 0))
}

func textGiSTClassIndexes(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, run, both func(fixture.Step), schema string) {
	t.Helper()
	for _, tc := range []struct {
		label, sqlType, colType, class, literals string
		heapOID                                  int64
		values                                   [3]any
	}{
		{"text", "text", "TEXT", "gist_text_ops", `(1,'alpha'),(2,'beta'),(3,'beta'),(4,NULL)`, 25, [3]any{"alpha", "beta", "beta"}},
		{"varchar", "varchar(32)", "VARCHAR", "gist_text_ops", `(1,'alpha'),(2,'beta'),(3,'beta'),(4,NULL)`, 1043, [3]any{"alpha", "beta", "beta"}},
		{"bpchar", "char(6)", "BPCHAR", "gist_bpchar_ops", `(1,'alpha'),(2,'ab'),(3,'ab  '),(4,NULL)`, 1042, [3]any{"alpha ", "ab    ", "ab    "}},
		{"bytea", "bytea", "BYTEA", "gist_bytea_ops", `(1,'\x00'),(2,'\x7f'),(3,'\x80'),(4,NULL)`, 17, [3]any{[]byte{0x00}, []byte{0x7f}, []byte{0x80}}},
	} {
		base := "tg_classes_" + tc.label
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
				var held fixture.HeldStatement
				if tc.label == "text" {
					held = classHeld(t, p, conn, q)
				}
				run(fixture.Prepared(fixture.Exec("CREATE INDEX "+index+" ON "+table+" USING gist(v)", 0)))
				both(textGiSTClassValues(b.PG, q, tc.colType, nil))
				run(seed)
				if tc.label == "text" {
					fixture.RunStep(t, p.Ctx, held, b.Recorder, textGiSTClassValues(b.PG, q, tc.colType, rows))
				}
			} else {
				run(seed)
				run(fixture.Exec("CREATE INDEX "+index+" ON "+table+" USING gist(v "+schema+"."+tc.class+")", 0))
			}
			both(textGiSTClassValues(b.PG, q, tc.colType, rows))
			both(fixture.Select(`SELECT m.amname,c.opcname,c.opcnamespace=$3::regnamespace AS class_schema,
 i.indisvalid,i.indisready,i.indislive,h.atttypid::bigint AS heap_type,a.attnum,k.typname,
 a.atttypid=c.opckeytype AS key_type,a.attlen,a.attbyval,a.attalign,a.attstorage,a.atttypmod,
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
 JOIN pg_attribute h ON h.attrelid=i.indrelid AND h.attnum=i.indkey[0]
 WHERE r.oid=$1::regclass AND i.indrelid=$2::regclass`,
				[]string{"amname", "opcname", "class_schema", "indisvalid", "indisready", "indislive", "heap_type", "attnum", "typname", "key_type", "attlen", "attbyval", "attalign", "attstorage", "atttypmod", "returnable", "distance_orderable", "orderable", "search_nulls", "prop_asc", "prop_desc", "nulls_first", "nulls_last", "search_array"},
				[]string{"NAME", "NAME", "BOOL", "BOOL", "BOOL", "BOOL", "INT8", "INT2", "NAME", "BOOL", "INT2", "BOOL", "CHAR", "CHAR", "INT4", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL"},
				[][]any{{"gist", tc.class, true, true, true, true, tc.heapOID, int64(1), "gbtreekey_var", true, int64(-1), false, "i", "x", int64(-1), true, false, false, true, false, false, false, false, false}}, index, table, schema))
		}
	}
	// text and varchar also accept explicit gist_bpchar_ops via binary-coercible cast.
	for _, tc := range []struct {
		label, table string
		heapOID      int64
	}{
		{"text", "tg_classes_text", 25},
		{"varchar", "tg_classes_varchar", 1043},
	} {
		index := "tg_classes_" + tc.label + "_as_bpchar"
		run(fixture.Exec("CREATE INDEX "+index+" ON "+tc.table+" USING gist(v "+schema+".gist_bpchar_ops)", 0))
		both(fixture.Select(`SELECT c.opcname,h.atttypid::bigint AS heap_type,i.indisvalid
 FROM pg_index i JOIN pg_opclass c ON c.oid=i.indclass[0]
 JOIN pg_attribute h ON h.attrelid=i.indrelid AND h.attnum=i.indkey[0]
 WHERE i.indexrelid=$1::regclass`,
			[]string{"opcname", "heap_type", "indisvalid"}, []string{"NAME", "INT8", "BOOL"},
			[][]any{{"gist_bpchar_ops", tc.heapOID, true}}, index))
	}
}

func textGiSTClassValues(pg bool, query, colType string, values [][]any) fixture.Step {
	s := fixture.Select(query, []string{"id", "v"}, []string{"INT4", colType}, values)
	if colType == "BYTEA" {
		s.Rows = make([][]any, len(values))
		for i, row := range values {
			s.Rows[i] = []any{row[0], fixture.Normalize(row[1])}
		}
		s.CheckRaw = func(t *testing.T, col, row int, v any) bool {
			if col != 1 {
				return false
			}
			want := values[row][1]
			if want == nil {
				if v != nil {
					t.Fatalf("NULL bytea carrier=%T %v", v, v)
				}
				return true
			}
			got, ok := v.([]byte)
			if !ok || !bytes.Equal(got, want.([]byte)) || (!pg && got == nil) {
				t.Fatalf("bytea carrier=%T %v want=%v", v, v, want)
			}
			return true
		}
	}
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		cols, err := rows.ColumnTypes()
		if err != nil {
			t.Fatal(err)
		}
		fixture.ScalarAssertDescription(t, cols, s.Columns, s.Types)
		for i, c := range cols {
			want := reflect.TypeFor[string]()
			if i == 0 {
				want = reflect.TypeFor[int64]()
				if pg {
					want = reflect.TypeFor[int32]()
				}
			} else if colType == "BYTEA" {
				want = reflect.TypeFor[[]byte]()
			} else if pg && colType == "BPCHAR" {
				want = reflect.TypeFor[any]()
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
