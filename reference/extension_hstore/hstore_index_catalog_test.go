package reference_test

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

const hstoreIndexSchema = "hs_index_provider"

func hstoreIndexBoth(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, s fixture.Step) {
	t.Helper()
	hstoreRun(t, p, b, c, s)
	hstoreRun(t, p, b, c, fixture.Prepared(s))
}

func hstoreIndexInstall(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	hstoreRun(t, p, b, c, fixture.Exec("CREATE SCHEMA "+hstoreIndexSchema, 0))
	hstoreRun(t, p, b, c, fixture.Exec("CREATE EXTENSION hstore SCHEMA "+hstoreIndexSchema, 0))
	hstoreIndexPath(t, p, b, c)
}

func hstoreIndexPath(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	hstoreRun(t, p, b, c, fixture.Exec("SET search_path=public,"+hstoreIndexSchema, 0))
}

type hstoreIndexOperator struct {
	strategy            int
	name, right, backer string
}

type hstoreIndexSupport struct {
	slot               int
	name, args, result string
	internal, strict   bool
}

func hstoreIndexGraph(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, schema string) {
	t.Helper()
	hs, key := schema+".hstore", schema+".ghstore"
	hsOID := hstoreLiteral(hs) + "::regtype::oid"
	ns := hstoreLiteral(schema) + "::regnamespace::oid"
	ext := "(SELECT oid FROM pg_extension WHERE extname='hstore')"
	owner := "(SELECT extowner FROM pg_extension WHERE extname='hstore')"
	run := func(s fixture.Step) { hstoreIndexBoth(t, p, b, c, s) }
	run(fixture.Select("SELECT m.amname,c.opcname FROM pg_opclass c JOIN pg_am m ON m.oid=c.opcmethod WHERE c.opcintype="+hsOID+" AND c.opcdefault ORDER BY m.amname",
		[]string{"amname", "opcname"}, []string{"NAME", "NAME"}, [][]any{
			{"btree", "btree_hstore_ops"}, {"gin", "gin_hstore_ops"}, {"gist", "gist_hstore_ops"}, {"hash", "hash_hstore_ops"},
		}))
	proc := func(schema, name, args string) string {
		return hstoreLiteral(schema+"."+name+"("+args+")") + "::regprocedure::oid"
	}
	eq := hstoreIndexOperator{3, "=", hs, "hstore_eq"}
	search := []hstoreIndexOperator{{7, "@>", hs, "hs_contains"}, {9, "?", "text", "exist"}, {10, "?|", "text[]", "exists_any"}, {11, "?&", "text[]", "exists_all"}}
	for _, tc := range []struct {
		method, storage string
		methodOID       int
		operators       []hstoreIndexOperator
		support         []hstoreIndexSupport
	}{
		{"btree", "", 403, []hstoreIndexOperator{{1, "#<#", hs, "hstore_lt"}, {2, "#<=#", hs, "hstore_le"}, eq, {4, "#>=#", hs, "hstore_ge"}, {5, "#>#", hs, "hstore_gt"}}, []hstoreIndexSupport{
			{1, "hstore_cmp", hs + "," + hs, "integer", true, true},
		}},
		{"hash", "", 405, []hstoreIndexOperator{{1, "=", hs, "hstore_eq"}}, []hstoreIndexSupport{
			{1, "hstore_hash", hs, "integer", true, true},
			{2, "hstore_hash_extended", hs + ",bigint", "bigint", false, true},
		}},
		{"gist", key, 783, search, []hstoreIndexSupport{
			{1, "ghstore_consistent", "internal," + hs + ",smallint,oid,internal", "boolean", true, true},
			{2, "ghstore_union", "internal,internal", key, true, true},
			{3, "ghstore_compress", "internal", "internal", false, true},
			{4, "ghstore_decompress", "internal", "internal", false, true},
			{5, "ghstore_penalty", "internal,internal,internal", "internal", true, true},
			{6, "ghstore_picksplit", "internal,internal", "internal", true, true},
			{7, "ghstore_same", key + "," + key + ",internal", "internal", true, true},
			{10, "ghstore_options", "internal", "void", false, false},
		}},
		{"gin", "pg_catalog.text", 2742, search, []hstoreIndexSupport{
			{1, "bttextcmp", "text,text", "integer", false, true},
			{2, "gin_extract_hstore", hs + ",internal", "internal", true, true},
			{3, "gin_extract_hstore_query", hs + ",internal,smallint,internal,internal", "internal", true, true},
			{4, "gin_consistent_hstore", "internal,smallint," + hs + ",integer,internal,internal", "boolean", false, true},
		}},
	} {
		name, method := tc.method+"_hstore_ops", strconv.Itoa(tc.methodOID)
		classFilter := "opcname=" + hstoreLiteral(name) + " AND opcnamespace=" + ns + " AND opcmethod=" + method
		familyFilter := "opfname=" + hstoreLiteral(name) + " AND opfnamespace=" + ns + " AND opfmethod=" + method
		class := "(SELECT oid FROM pg_opclass WHERE " + classFilter + ")"
		family := "(SELECT oid FROM pg_opfamily WHERE " + familyFilter + ")"
		storage := "0::oid"
		if tc.storage != "" {
			storage = hstoreLiteral(tc.storage) + "::regtype::oid"
		}
		run(fixture.Select("SELECT c.opcname,m.amname,m.oid::integer AS method,c.opcdefault,c.opcintype="+hsOID+" AS input,c.opcfamily="+family+" AS family,c.opckeytype="+storage+" AS storage,c.opcowner="+owner+" AS owner FROM pg_opclass c JOIN pg_am m ON m.oid=c.opcmethod WHERE "+classFilter,
			[]string{"opcname", "amname", "method", "opcdefault", "input", "family", "storage", "owner"}, []string{"NAME", "NAME", "INT4", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL"}, [][]any{{name, tc.method, int64(tc.methodOID), true, true, true, true, true}}))
		run(fixture.Select("SELECT opfname,opfowner="+owner+" AS owner FROM pg_opfamily WHERE "+familyFilter, []string{"opfname", "owner"}, []string{"NAME", "BOOL"}, [][]any{{name, true}}))
		for _, object := range []struct{ classID, identity string }{{"2616", class}, {"2753", family}} {
			run(fixture.Select("SELECT count(*) AS n FROM pg_depend WHERE classid="+object.classID+" AND objid="+object.identity+" AND objsubid=0 AND refclassid=3079 AND refobjid="+ext+" AND refobjsubid=0 AND deptype='e'", []string{"n"}, []string{"INT8"}, [][]any{{int64(1)}}))
		}

		right, op, backer := "CASE a.amopstrategy", "CASE a.amopstrategy", "CASE a.amopstrategy"
		var operatorRows, operatorDeps [][]any
		for _, want := range tc.operators {
			when := fmt.Sprintf(" WHEN %d THEN ", want.strategy)
			right += when + hstoreLiteral(want.right) + "::regtype::oid"
			op += when + hstoreLiteral(schema+"."+want.name+"("+hs+","+want.right+")") + "::regoperator::oid"
			backer += when + proc(schema, want.backer, hs+","+want.right)
			operatorRows = append(operatorRows, []any{int64(want.strategy), want.name, true, true, true, true, true, true, "s", true})
			operatorDeps = append(operatorDeps, []any{int64(want.strategy), int64(2617), "a", true}, []any{int64(want.strategy), int64(2753), "a", true})
		}
		run(fixture.Select("SELECT a.amopstrategy,o.oprname,a.amopopr="+op+" END AS operator_identity,o.oprcode::oid="+backer+" END AS backer,a.amoplefttype="+hsOID+" AS leftarg,a.amoprighttype="+right+" END AS rightarg,o.oprresult=16::oid AS boolean_result,a.amopmethod="+method+" AS method,a.amoppurpose,a.amopsortfamily=0::oid AS no_sort FROM pg_amop a JOIN pg_operator o ON o.oid=a.amopopr WHERE a.amopfamily="+family+" ORDER BY a.amopstrategy",
			[]string{"amopstrategy", "oprname", "operator_identity", "backer", "leftarg", "rightarg", "boolean_result", "method", "amoppurpose", "no_sort"}, []string{"INT2", "NAME", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "CHAR", "BOOL"}, operatorRows))
		if tc.method == "gist" || tc.method == "gin" {
			run(fixture.Select("SELECT a.amopstrategy,d.refclassid::integer AS owner_kind,d.deptype,d.refobjid=CASE WHEN d.refclassid=2617 THEN a.amopopr ELSE a.amopfamily END AS owner_link FROM pg_amop a JOIN pg_depend d ON d.classid=2602 AND d.objid=a.oid WHERE a.amopfamily="+family+" AND d.refclassid IN (2616,2617,2753) AND d.objsubid=0 AND d.refobjsubid=0 ORDER BY a.amopstrategy,d.refclassid",
				[]string{"amopstrategy", "owner_kind", "deptype", "owner_link"}, []string{"INT2", "INT4", "CHAR", "BOOL"}, operatorDeps))
		}

		signature, result, implementationSchema := "CASE a.amprocnum", "CASE a.amprocnum", "CASE a.amprocnum"
		var supports, supportDeps [][]any
		extensionRoutines := 0
		for _, want := range tc.support {
			when := fmt.Sprintf(" WHEN %d THEN ", want.slot)
			location, language, binary := schema, "c", any("$libdir/hstore")
			if want.name == "bttextcmp" {
				location, language, binary = "pg_catalog", "internal", nil
			} else {
				extensionRoutines++
			}
			signature += when + proc(location, want.name, want.args)
			result += when + hstoreLiteral(want.result) + "::regtype::oid"
			implementationSchema += when + hstoreLiteral(location) + "::regnamespace::oid"
			supports = append(supports, []any{int64(want.slot), want.name, true, true, true, true, true, want.strict, "i", "s", false, language, want.name, binary})
			kind, ownerClass := "a", int64(2753)
			if want.internal {
				kind, ownerClass = "i", 2616
			}
			supportDeps = append(supportDeps, []any{int64(want.slot), kind, ownerClass, true})
		}
		run(fixture.Select("SELECT a.amprocnum,p.proname,a.amproc::oid="+signature+" END AS signature,a.amproclefttype="+hsOID+" AS leftarg,a.amprocrighttype="+hsOID+" AS rightarg,p.prorettype="+result+" END AS result,p.pronamespace="+implementationSchema+" END AS implementation_schema,p.proisstrict,p.provolatile,p.proparallel,p.proretset,l.lanname,p.prosrc,p.probin FROM pg_amproc a JOIN pg_proc p ON p.oid=a.amproc JOIN pg_language l ON l.oid=p.prolang WHERE a.amprocfamily="+family+" ORDER BY a.amprocnum",
			[]string{"amprocnum", "proname", "signature", "leftarg", "rightarg", "result", "implementation_schema", "proisstrict", "provolatile", "proparallel", "proretset", "lanname", "prosrc", "probin"}, []string{"INT2", "NAME", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "CHAR", "CHAR", "BOOL", "NAME", "TEXT", "TEXT"}, supports))
		run(fixture.Select("SELECT a.amprocnum,d.deptype,d.refclassid::integer AS owner_kind,d.refobjid=CASE WHEN d.refclassid=2616 THEN "+class+" ELSE a.amprocfamily END AS owner_link FROM pg_amproc a JOIN pg_depend d ON d.classid=2603 AND d.objid=a.oid WHERE a.amprocfamily="+family+" AND d.refclassid IN (2616,2753) AND d.objsubid=0 AND d.refobjsubid=0 ORDER BY a.amprocnum",
			[]string{"amprocnum", "deptype", "owner_kind", "owner_link"}, []string{"INT2", "CHAR", "INT4", "BOOL"}, supportDeps))
		run(fixture.Select("SELECT count(*) AS n FROM pg_depend WHERE classid=1255 AND objid IN (SELECT amproc::oid FROM pg_amproc WHERE amprocfamily="+family+") AND objsubid=0 AND refclassid=3079 AND refobjid="+ext+" AND refobjsubid=0 AND deptype='e'", []string{"n"}, []string{"INT8"}, [][]any{{int64(extensionRoutines)}}))
		if tc.method == "gin" {
			run(fixture.Select("SELECT amproc::oid::integer AS builtin FROM pg_amproc WHERE amprocfamily="+family+" AND amprocnum=1", []string{"builtin"}, []string{"INT4"}, [][]any{{int64(360)}}))
		}
	}
	run(fixture.Select("SELECT t.typname,t.typlen,t.typbyval,t.typtype,t.typcategory,t.typalign,t.typstorage,t.typinput::oid="+proc(schema, "ghstore_in", "cstring")+" AS input,t.typoutput::oid="+proc(schema, "ghstore_out", key)+" AS output,i.prorettype=t.oid AS input_result,o.prorettype='cstring'::regtype::oid AS output_result,i.proisstrict AND o.proisstrict AS strict_io,a.typname AS companion,a.typelem=t.oid AS element,a.typnamespace=t.typnamespace AS companion_namespace,t.typowner="+owner+" AS owner FROM pg_type t JOIN pg_type a ON a.oid=t.typarray JOIN pg_proc i ON i.oid=t.typinput JOIN pg_proc o ON o.oid=t.typoutput WHERE t.oid="+hstoreLiteral(key)+"::regtype::oid",
		[]string{"typname", "typlen", "typbyval", "typtype", "typcategory", "typalign", "typstorage", "input", "output", "input_result", "output_result", "strict_io", "companion", "element", "companion_namespace", "owner"}, []string{"NAME", "INT2", "BOOL", "CHAR", "CHAR", "CHAR", "CHAR", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "NAME", "BOOL", "BOOL", "BOOL"}, [][]any{{"ghstore", int64(-1), false, "b", "U", "i", "p", true, true, true, true, true, "_ghstore", true, true, true}}))
	io := proc(schema, "ghstore_in", "cstring") + "," + proc(schema, "ghstore_out", key)
	run(fixture.Select("SELECT p.proname,p.pronamespace="+ns+" AS namespace,p.prolang=13::oid AS c_language,p.provolatile,p.proparallel,p.proretset,p.prosrc,p.probin FROM pg_proc p WHERE p.oid IN ("+io+") ORDER BY p.proname",
		[]string{"proname", "namespace", "c_language", "provolatile", "proparallel", "proretset", "prosrc", "probin"}, []string{"NAME", "BOOL", "BOOL", "CHAR", "CHAR", "BOOL", "TEXT", "TEXT"}, [][]any{
			{"ghstore_in", true, true, "i", "s", false, "ghstore_in", "$libdir/hstore"}, {"ghstore_out", true, true, "i", "s", false, "ghstore_out", "$libdir/hstore"},
		}))
	run(fixture.Select("SELECT classid::integer AS member_class,count(*) AS n FROM pg_depend WHERE ((classid=1247 AND objid="+hstoreLiteral(key)+"::regtype::oid) OR (classid=1255 AND objid IN ("+io+"))) AND objsubid=0 AND refclassid=3079 AND refobjid="+ext+" AND refobjsubid=0 AND deptype='e' GROUP BY classid ORDER BY classid",
		[]string{"member_class", "n"}, []string{"INT4", "INT8"}, [][]any{{int64(1247), int64(1)}, {int64(1255), int64(2)}}))
}

type hstoreIndexKey struct {
	name, method, storage, storageKind string
	option                             any
}

func hstoreIndexKeys(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, schema string, keys ...hstoreIndexKey) {
	t.Helper()
	var names, storageNames []string
	var storageTypes string
	var keysRows, storageRows [][]any
	for _, key := range keys { // callers supply relname order
		name := hstoreLiteral(key.name)
		names = append(names, name)
		keysRows = append(keysRows, []any{key.name, key.method, key.method + "_hstore_ops", true, true, int64(1), key.option, nil})
		if key.storage != "" {
			storageNames = append(storageNames, name)
			storageTypes += " WHEN " + name + " THEN " + hstoreLiteral(key.storage) + "::regtype::oid"
			storageRows = append(storageRows, []any{key.name, true, int64(-1), false, "i", key.storageKind, int64(-1), false, false, false})
		}
	}
	hstoreIndexBoth(t, p, b, c, fixture.Select("SELECT r.relname,m.amname,c.opcname,c.opcnamespace="+hstoreLiteral(schema)+"::regnamespace::oid AS class_schema,c.opcintype="+hstoreLiteral(schema+".hstore")+"::regtype::oid AS input,a.attnum,a.attoptions::text AS key_options,r.reloptions::text AS relation_options FROM pg_index i JOIN pg_class r ON r.oid=i.indexrelid JOIN pg_am m ON m.oid=r.relam JOIN pg_opclass c ON c.oid=i.indclass[0] AND c.opcmethod=m.oid JOIN pg_attribute a ON a.attrelid=r.oid WHERE r.relname IN ("+strings.Join(names, ",")+") AND r.relnamespace='public'::regnamespace::oid AND a.attnum>0 ORDER BY r.relname,a.attnum",
		[]string{"relname", "amname", "opcname", "class_schema", "input", "attnum", "key_options", "relation_options"}, []string{"NAME", "NAME", "NAME", "BOOL", "BOOL", "INT2", "TEXT", "TEXT"}, keysRows))
	// Check the declared GiST/GIN storage types, not PostgreSQL's unrelated
	// physical hash-code layout. These catalog flags are not planner output.
	hstoreIndexBoth(t, p, b, c, fixture.Select("SELECT r.relname,a.atttypid=CASE r.relname"+storageTypes+" END AS storage,a.attlen,a.attbyval,a.attalign,a.attstorage,a.atttypmod,pg_index_column_has_property(r.oid,1,'orderable') AS orderable,pg_index_column_has_property(r.oid,1,'distance_orderable') AS distance_orderable,pg_index_column_has_property(r.oid,1,'returnable') AS returnable FROM pg_class r JOIN pg_attribute a ON a.attrelid=r.oid WHERE r.relname IN ("+strings.Join(storageNames, ",")+") AND r.relnamespace='public'::regnamespace::oid AND a.attnum=1 ORDER BY r.relname",
		[]string{"relname", "storage", "attlen", "attbyval", "attalign", "attstorage", "atttypmod", "orderable", "distance_orderable", "returnable"}, []string{"NAME", "BOOL", "INT2", "BOOL", "CHAR", "CHAR", "INT4", "BOOL", "BOOL", "BOOL"}, storageRows))
}

func TestReferenceHstoreIndexCatalog(t *testing.T) {
	fixture.SchemaReferenceCleanup(t, hstoreIndexSchema)
	hstoreScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		hstoreIndexInstall(t, p, b, c)
		hstoreIndexGraph(t, p, b, c, hstoreIndexSchema)
		hstoreRun(t, p, b, c, fixture.Exec("CREATE TABLE hs_idx_catalog(h "+hstoreIndexSchema+".hstore)", 0))
		// The defaults must resolve even without the provider on search_path.
		hstoreRun(t, p, b, c, fixture.Exec("SET search_path=public", 0))
		for _, sql := range []string{
			"CREATE INDEX hs_cat_btree ON hs_idx_catalog(h)",
			"CREATE INDEX hs_cat_gin ON hs_idx_catalog USING gin(h)",
			"CREATE INDEX hs_cat_gin_explicit ON hs_idx_catalog USING gin(h " + hstoreIndexSchema + ".gin_hstore_ops)",
			"CREATE INDEX hs_cat_gist ON hs_idx_catalog USING gist(h)",
			"CREATE INDEX hs_cat_gist_explicit ON hs_idx_catalog USING gist(h " + hstoreIndexSchema + ".gist_hstore_ops)",
			"CREATE INDEX hs_cat_hash ON hs_idx_catalog USING hash(h)",
		} {
			hstoreRun(t, p, b, c, fixture.Exec(sql, 0))
		}
		hstoreIndexKeys(t, p, b, c, hstoreIndexSchema,
			hstoreIndexKey{"hs_cat_btree", "btree", "", "", nil},
			hstoreIndexKey{"hs_cat_gin", "gin", "pg_catalog.text", "x", nil},
			hstoreIndexKey{"hs_cat_gin_explicit", "gin", "pg_catalog.text", "x", nil},
			hstoreIndexKey{"hs_cat_gist", "gist", hstoreIndexSchema + ".ghstore", "p", nil},
			hstoreIndexKey{"hs_cat_gist_explicit", "gist", hstoreIndexSchema + ".ghstore", "p", nil},
			hstoreIndexKey{"hs_cat_hash", "hash", "", "", nil},
		)
	})
}
