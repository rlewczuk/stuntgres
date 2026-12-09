package reference_test

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// REL_18_6 opclass support procedures and gtrgm I/O; the comparator is builtin.
var pgTrgmIndexProcedures = []struct {
	method, name, args, result, owner string
	number, arity                     int64
}{
	{"gin", "btint4cmp", "integer,integer", "integer", "a", 1, 2},
	{"gin", "gin_extract_value_trgm", "text,internal", "internal", "i", 2, 2},
	{"gin", "gin_extract_query_trgm", "text,internal,smallint,internal,internal,internal,internal", "internal", "i", 3, 7},
	{"gin", "gin_trgm_consistent", "internal,smallint,text,integer,internal,internal,internal,internal", "boolean", "a", 4, 8},
	{"gin", "gin_trgm_triconsistent", "internal,smallint,text,integer,internal,internal,internal", `"char"`, "a", 6, 7},
	{"gist", "gtrgm_consistent", "internal,text,smallint,oid,internal", "boolean", "i", 1, 5},
	{"gist", "gtrgm_union", "internal,internal", "gtrgm", "i", 2, 2},
	{"gist", "gtrgm_compress", "internal", "internal", "a", 3, 1},
	{"gist", "gtrgm_decompress", "internal", "internal", "a", 4, 1},
	{"gist", "gtrgm_penalty", "internal,internal,internal", "internal", "i", 5, 3},
	{"gist", "gtrgm_picksplit", "internal,internal", "internal", "i", 6, 2},
	{"gist", "gtrgm_same", "gtrgm,gtrgm,internal", "internal", "i", 7, 3},
	{"gist", "gtrgm_distance", "internal,text,smallint,oid,internal", "double precision", "a", 8, 5},
	{"gist", "gtrgm_options", "internal", "void", "a", 10, 1},
	{"", "gtrgm_in", "cstring", "gtrgm", "", 0, 1},
	{"", "gtrgm_out", "gtrgm", "cstring", "", 0, 1},
}

func TestReferencePgTrgmIndexCatalog(t *testing.T) {
	pgTrgmCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, _ *[]fixture.Diagnostic) {
		run := pgTrgmRun(t, p, b, c)
		run(fixture.Exec("CREATE EXTENSION pg_trgm", 0))
		pgTrgmIndexCatalogRows(run, b)
		pgTrgmIndexOptionRows(run)
		pgTrgmIndexOptionErrors(run)
	})
	t.Run("InstallRollback", func(t *testing.T) {
		pgTrgmCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, _ *[]fixture.Diagnostic) {
			run := pgTrgmRun(t, p, b, c)
			run(fixture.Exec("BEGIN", 0))
			run(fixture.Exec("CREATE EXTENSION pg_trgm", 0))
			run(fixture.Exec("CREATE TABLE docs(s text)", 0))
			run(fixture.Exec("CREATE INDEX trgm_gin ON docs USING gin (s gin_trgm_ops)", 0))
			run(fixture.Exec("ROLLBACK", 0))
			pgTrgmIndexNoInstall(run, "public")
			run(fixture.Select("SELECT to_regclass('public.trgm_gin')::text AS idx", []string{"idx"}, []string{"TEXT"}, [][]any{{nil}}))
			run(fixture.Exec("CREATE EXTENSION pg_trgm", 0))
			run(fixture.Exec("CREATE TABLE docs(s text)", 0))
			run(fixture.Exec("CREATE INDEX trgm_gin ON docs USING gin (s gin_trgm_ops)", 0))
		})
	})
}

func pgTrgmIndexCatalogRows(run func(fixture.Step), b fixture.Backend) {
	run(fixture.Select(`SELECT t.typname,t.typlen,t.typbyval,t.typalign,t.typstorage,t.typcategory,
		t.typinput::regproc::text AS input,t.typoutput::regproc::text AS output,t.typarray::regtype::text AS array_type,
		t.typelem::regtype::text AS element,t.typnamespace=e.extnamespace AS namespace,t.typowner=e.extowner AS owner
		FROM pg_type t JOIN pg_depend d ON d.classid=1247 AND d.objid=t.oid AND d.objsubid=0 AND d.deptype='e'
		JOIN pg_extension e ON e.oid=d.refobjid AND d.refclassid=3079 AND d.refobjsubid=0 AND e.extname='pg_trgm'
		ORDER BY t.typname`,
		[]string{"typname", "typlen", "typbyval", "typalign", "typstorage", "typcategory", "input", "output", "array_type", "element", "namespace", "owner"},
		[]string{"NAME", "INT2", "BOOL", "CHAR", "CHAR", "CHAR", "TEXT", "TEXT", "TEXT", "TEXT", "BOOL", "BOOL"},
		[][]any{{"_gtrgm", int64(-1), false, "i", "x", "A", "array_in", "array_out", "-", "gtrgm", true, true},
			{"gtrgm", int64(-1), false, "i", "p", "U", "gtrgm_in", "gtrgm_out", "gtrgm[]", "-", true, true}},
	))
	run(fixture.Select(`SELECT count(*) FROM pg_depend d WHERE d.classid=1247 AND d.objid='gtrgm[]'::regtype::oid AND d.objsubid=0
		AND d.refclassid=1247 AND d.refobjid='gtrgm'::regtype::oid AND d.refobjsubid=0 AND d.deptype='i'`,
		[]string{"count"}, []string{"INT8"}, [][]any{{int64(1)}},
	))
	run(fixture.Select(`SELECT c.opcname,f.opfname,m.amname,m.oid::bigint AS method,c.opcdefault,c.opcintype::bigint AS input,
		c.opckeytype::regtype::text AS storage,c.opcnamespace=e.extnamespace AND f.opfnamespace=e.extnamespace AS namespace,
		c.opcowner=e.extowner AND f.opfowner=e.extowner AS owner,
		(SELECT count(*) FROM pg_depend d WHERE d.classid=2616 AND d.objid=c.oid AND d.refclassid=3079 AND d.refobjid=e.oid AND d.deptype='e') AS class_member,
		(SELECT count(*) FROM pg_depend d WHERE d.classid=2753 AND d.objid=f.oid AND d.refclassid=3079 AND d.refobjid=e.oid AND d.deptype='e') AS family_member,
		(SELECT count(*) FROM pg_depend d WHERE d.classid=2616 AND d.objid=c.oid AND d.refclassid=2753 AND d.refobjid=f.oid AND d.deptype='a') AS class_family
		FROM pg_opclass c JOIN pg_opfamily f ON f.oid=c.opcfamily AND f.opfmethod=c.opcmethod
		JOIN pg_am m ON m.oid=c.opcmethod JOIN pg_extension e ON e.extname='pg_trgm' AND c.opcnamespace=e.extnamespace
		WHERE c.opcname IN ('gin_trgm_ops','gist_trgm_ops') ORDER BY c.opcname`,
		[]string{"opcname", "opfname", "amname", "method", "opcdefault", "input", "storage", "namespace", "owner", "class_member", "family_member", "class_family"},
		[]string{"NAME", "NAME", "NAME", "INT8", "BOOL", "INT8", "TEXT", "BOOL", "BOOL", "INT8", "INT8", "INT8"},
		[][]any{
			{"gin_trgm_ops", "gin_trgm_ops", "gin", int64(2742), false, int64(25), "integer", true, true, int64(1), int64(1), int64(1)},
			{"gist_trgm_ops", "gist_trgm_ops", "gist", int64(783), false, int64(25), "gtrgm", true, true, int64(1), int64(1), int64(1)},
		},
	))
	pgTrgmIndexFamilyRows(run)
	for _, d := range pgTrgmIndexProcedures[1:] {
		q := `SELECT p.proname,p.pronargs,p.prorettype=$2::regtype::oid AS result,p.provolatile,p.proisstrict,p.proparallel,p.prokind,
			p.proretset,p.proargnames,p.pronargdefaults,p.provariadic=0 AS nonvariadic,l.lanname,p.probin,p.prosrc,
			p.pronamespace=e.extnamespace AS namespace,p.proowner=e.extowner AS owner,
			(SELECT count(*) FROM pg_depend d WHERE d.classid=1255 AND d.objid=p.oid AND d.refclassid=3079 AND d.refobjid=e.oid AND d.deptype='e') AS membership
			FROM pg_proc p JOIN pg_language l ON l.oid=p.prolang JOIN pg_extension e ON e.extname='pg_trgm' WHERE p.oid=$1::regprocedure::oid`
		run(fixture.Select(q,
			[]string{"proname", "pronargs", "result", "provolatile", "proisstrict", "proparallel", "prokind", "proretset", "proargnames", "pronargdefaults", "nonvariadic", "lanname", "probin", "prosrc", "namespace", "owner", "membership"},
			[]string{"NAME", "INT2", "BOOL", "CHAR", "BOOL", "CHAR", "CHAR", "BOOL", "_TEXT", "INT2", "BOOL", "NAME", "TEXT", "TEXT", "BOOL", "BOOL", "INT8"},
			[][]any{{d.name, d.arity, true, "i", d.name != "gtrgm_options", "s", "f", false, nil, int64(0), true, "c", "$libdir/pg_trgm", d.name, true, true, int64(1)}},
			"public."+d.name+"("+d.args+")", d.result,
		))
	}
	run(fixture.Select(`SELECT pg_catalog.pg_typeof(NULL::public.gtrgm)::text AS storage_type,
		'public.gtrgm'::regtype::oid='gtrgm'::regtype::oid AS installed,
		(SELECT typinput FROM pg_type WHERE oid='gtrgm'::regtype::oid)='public.gtrgm_in(cstring)'::regprocedure::oid AS real_input,
		(SELECT typoutput FROM pg_type WHERE oid='gtrgm'::regtype::oid)='public.gtrgm_out(public.gtrgm)'::regprocedure::oid AS real_output`,
		[]string{"storage_type", "installed", "real_input", "real_output"}, []string{"TEXT", "BOOL", "BOOL", "BOOL"}, [][]any{{"gtrgm", true, true, true}},
	))
	run(fixture.Exec("CREATE TABLE trgm_storage(v public.gtrgm)", 0))
	run(fixture.Exec("INSERT INTO trgm_storage VALUES (NULL)", 1))
	gtrgm := "GTRGM"
	if b.PG {
		// lib/pq has no static type name for an installation-allocated OID.
		gtrgm = ""
	}
	column := pgTrgmSelectNullability(b, "SELECT v FROM trgm_storage", []string{"v"}, []string{gtrgm}, [][]any{{nil}}, !b.PG, !b.PG)
	run(column)
	run(fixture.Prepared(column))
	typed := pgTrgmScalar(b, "SELECT $1::public.gtrgm AS typed", "typed", gtrgm, nil, nil)
	run(typed)
	run(fixture.Prepared(typed))
	reject := fixture.Diagnostic{Code: "0A000", Message: "cannot accept a value of type gtrgm"}
	run(pgTrgmFailure("SELECT public.gtrgm_in('x')", reject))
	reject.Position = "8"
	run(pgTrgmFailure("SELECT 'x'::gtrgm", reject))
}

func pgTrgmIndexFamilyRows(run func(fixture.Step)) {
	var operators, procedures [][]any
	for _, method := range []string{"gin", "gist"} {
		for _, s := range []struct {
			number, oid int64
			operator    string
			ordering    bool
		}{
			{1, 0, "%", false}, {2, 0, "<->", true}, {3, 1209, "~~", false}, {4, 1627, "~~*", false},
			{5, 641, "~", false}, {6, 1228, "~*", false}, {7, 0, "%>", false}, {8, 0, "<->>", true},
			{9, 0, "%>>", false}, {10, 0, "<->>>", true}, {11, 98, "=", false},
		} {
			purpose, sort := "s", int64(0)
			if s.ordering {
				if method == "gin" {
					continue
				}
				purpose, sort = "o", 1970
			}
			operators = append(operators, []any{method + "_trgm_ops", s.number, purpose, s.operator + "(text,text)", s.oid, sort,
				"a", true, true, int64(25), int64(25), s.oid == 0})
		}
	}
	run(fixture.Select(`SELECT c.opcname,a.amopstrategy,a.amoppurpose,a.amopopr::regoperator::text AS signature,
		(CASE WHEN o.oprnamespace=e.extnamespace THEN 0::oid ELSE o.oid END)::bigint AS builtin,
		a.amopsortfamily::bigint AS amopsortfamily,d.deptype,
		d.refclassid=2753 AND d.refobjid=c.opcfamily AS family,a.amopmethod=c.opcmethod AS method,
		a.amoplefttype::bigint AS amoplefttype,a.amoprighttype::bigint AS amoprighttype,
		EXISTS(SELECT 1 FROM pg_depend ed WHERE ed.classid=2617 AND ed.objid=o.oid AND ed.refclassid=3079 AND ed.refobjid=e.oid AND ed.deptype='e') AS member
		FROM pg_opclass c JOIN pg_extension e ON e.extname='pg_trgm' AND e.extnamespace=c.opcnamespace
		JOIN pg_amop a ON a.amopfamily=c.opcfamily JOIN pg_operator o ON o.oid=a.amopopr
		JOIN pg_depend d ON d.classid=2602 AND d.objid=a.oid AND d.objsubid=0 AND d.refobjsubid=0 AND d.deptype IN ('a','i')
			AND d.refclassid IN (2616,2753)
		WHERE c.opcname IN ('gin_trgm_ops','gist_trgm_ops') ORDER BY c.opcname,a.amopstrategy`,
		[]string{"opcname", "amopstrategy", "amoppurpose", "signature", "builtin", "amopsortfamily", "deptype", "family", "method", "amoplefttype", "amoprighttype", "member"},
		[]string{"NAME", "INT2", "CHAR", "TEXT", "INT8", "INT8", "CHAR", "BOOL", "BOOL", "INT8", "INT8", "BOOL"}, operators,
	))
	for _, d := range pgTrgmIndexProcedures {
		if d.method == "" {
			continue
		}
		builtin := int64(0)
		if d.name == "btint4cmp" {
			builtin = 351
		}
		procedures = append(procedures, []any{d.method + "_trgm_ops", d.number, d.name + "(" + d.args + ")", d.result, builtin,
			int64(25), int64(25), d.owner, true, builtin == 0})
	}
	run(fixture.Select(`SELECT c.opcname,a.amprocnum,a.amproc::regprocedure::text AS signature,p.prorettype::regtype::text AS result,
		(CASE WHEN p.pronamespace=e.extnamespace THEN 0::oid ELSE p.oid END)::bigint AS builtin,
		a.amproclefttype::bigint AS amproclefttype,a.amprocrighttype::bigint AS amprocrighttype,d.deptype,
		CASE WHEN d.deptype='i' THEN d.refclassid=2616 AND d.refobjid=c.oid ELSE d.refclassid=2753 AND d.refobjid=c.opcfamily END AS owner,
		EXISTS(SELECT 1 FROM pg_depend ed WHERE ed.classid=1255 AND ed.objid=p.oid AND ed.refclassid=3079 AND ed.refobjid=e.oid AND ed.deptype='e') AS member
		FROM pg_opclass c JOIN pg_extension e ON e.extname='pg_trgm' AND e.extnamespace=c.opcnamespace
		JOIN pg_amproc a ON a.amprocfamily=c.opcfamily JOIN pg_proc p ON p.oid=a.amproc
		JOIN pg_depend d ON d.classid=2603 AND d.objid=a.oid AND d.objsubid=0 AND d.refobjsubid=0 AND d.deptype IN ('a','i')
			AND d.refclassid IN (2616,2753)
		WHERE c.opcname IN ('gin_trgm_ops','gist_trgm_ops') ORDER BY c.opcname,a.amprocnum`,
		[]string{"opcname", "amprocnum", "signature", "result", "builtin", "amproclefttype", "amprocrighttype", "deptype", "owner", "member"},
		[]string{"NAME", "INT2", "TEXT", "TEXT", "INT8", "INT8", "INT8", "CHAR", "BOOL", "BOOL"}, procedures,
	))
}

func pgTrgmIndexOptionRows(run func(fixture.Step)) {
	run(fixture.Exec("CREATE TABLE docs(id integer,s text,v tsvector)", 0))
	run(fixture.Exec("CREATE INDEX trgm_gin ON docs USING gin (s gin_trgm_ops)", 0))
	rows := [][]any{
		{"trgm_gin", "s", "integer", int64(4), true, "i", "p", int64(-1), int64(100), nil, false, false, false,
			"CREATE INDEX trgm_gin ON public.docs USING gin (s gin_trgm_ops)"},
	}
	for _, tc := range []struct{ name, option string }{{"trgm_gist", "1"}, {"trgm_gist_12", "12"}, {"trgm_gist_2024", "2024"}, {"trgm_gist_default", ""}} {
		create, deparse := "", ""
		var options any
		if tc.option != "" {
			create = " (siglen=" + tc.option + ")"
			deparse = " (siglen='" + tc.option + "')"
			options = "{siglen=" + tc.option + "}"
		}
		run(fixture.Exec("CREATE INDEX "+tc.name+" ON docs USING gist (s gist_trgm_ops"+create+")", 0))
		rows = append(rows, []any{tc.name, "s", "gtrgm", int64(-1), false, "i", "p", int64(-1), int64(100), options, true, false, false,
			"CREATE INDEX " + tc.name + " ON public.docs USING gist (s gist_trgm_ops" + deparse + ")"})
	}
	check := fixture.Select(`SELECT c.relname,a.attname,a.atttypid::regtype::text AS key_type,a.attlen,a.attbyval,a.attalign,a.attstorage,
		a.atttypmod,a.attcollation::bigint AS attcollation,a.attoptions,
		pg_index_column_has_property(c.oid,1,'distance_orderable') AS distance,pg_index_column_has_property(c.oid,1,'returnable') AS returnable,
		pg_index_column_has_property(c.oid,1,'orderable') AS ordinary_order,pg_get_indexdef(c.oid) AS definition
		FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid JOIN pg_attribute a ON a.attrelid=c.oid AND a.attnum=1
		WHERE i.indrelid='public.docs'::regclass ORDER BY c.relname`,
		[]string{"relname", "attname", "key_type", "attlen", "attbyval", "attalign", "attstorage", "atttypmod", "attcollation", "attoptions", "distance", "returnable", "ordinary_order", "definition"},
		[]string{"NAME", "NAME", "TEXT", "INT2", "BOOL", "CHAR", "CHAR", "INT4", "INT8", "_TEXT", "BOOL", "BOOL", "BOOL", "TEXT"}, rows,
	)
	run(check)
	run(fixture.Prepared(check))
	run(fixture.Exec("CREATE INDEX trgm_ts_default ON docs USING gist (v)", 0))
	run(fixture.Exec("CREATE INDEX trgm_ts_explicit ON docs USING gist (v tsvector_ops (siglen=124))", 0))
	run(fixture.Select(`SELECT a.attoptions,pg_get_indexdef(c.oid) AS definition FROM pg_class c JOIN pg_attribute a ON a.attrelid=c.oid AND a.attnum=1
		WHERE c.oid IN ('trgm_ts_default'::regclass,'trgm_ts_explicit'::regclass) ORDER BY c.relname`,
		[]string{"attoptions", "definition"}, []string{"_TEXT", "TEXT"}, [][]any{
			{nil, "CREATE INDEX trgm_ts_default ON public.docs USING gist (v)"},
			{"{siglen=124}", "CREATE INDEX trgm_ts_explicit ON public.docs USING gist (v tsvector_ops (siglen='124'))"},
		},
	))
}

func pgTrgmIndexOptionErrors(run func(fixture.Step)) {
	const hint = "You must specify an operator class for the index or define a default operator class for the data type."
	const detail = `Valid values are between "1" and "2024".`
	for _, tc := range []struct {
		definition string
		want       fixture.Diagnostic
	}{
		{"gist (s gist_trgm_ops(siglen=0))", fixture.Diagnostic{Code: "22023", Message: `value 0 out of bounds for option "siglen"`, Detail: detail}},
		{"gist (s gist_trgm_ops(siglen=2025))", fixture.Diagnostic{Code: "22023", Message: `value 2025 out of bounds for option "siglen"`, Detail: detail}},
		{"gist (s gist_trgm_ops(siglen=abc))", fixture.Diagnostic{Code: "22023", Message: `invalid value for integer option "siglen": abc`}},
		{"gist (s gist_trgm_ops(siglen=1,siglen=2))", fixture.Diagnostic{Code: "22023", Message: `parameter "siglen" specified more than once`}},
		{"gist (s gist_trgm_ops(unknown=1))", fixture.Diagnostic{Code: "22023", Message: `unrecognized parameter "unknown"`}},
		{"gin (s gin_trgm_ops(siglen=1))", fixture.Diagnostic{Code: "22023", Message: `operator class public.gin_trgm_ops has no options`}},
		{"gin (id gin_trgm_ops)", fixture.Diagnostic{Code: "42804", Message: `operator class "gin_trgm_ops" does not accept data type integer`}},
		{"gin (s gist_trgm_ops)", fixture.Diagnostic{Code: "42704", Message: `operator class "gist_trgm_ops" does not exist for access method "gin"`}},
		{"gin (s)", fixture.Diagnostic{Code: "42704", Message: `data type text has no default operator class for access method "gin"`, Hint: hint}},
		{"gist (s)", fixture.Diagnostic{Code: "42704", Message: `data type text has no default operator class for access method "gist"`, Hint: hint}},
	} {
		failure := fixture.ImplicitError("CREATE INDEX trgm_retry ON docs USING "+tc.definition, tc.want)
		failure.ErrorStage = "execute"
		run(failure)
		run(fixture.Prepared(failure))
		run(fixture.Select("SELECT to_regclass('public.trgm_retry')::text AS idx", []string{"idx"}, []string{"TEXT"}, [][]any{{nil}}))
	}
	run(fixture.Exec("CREATE INDEX trgm_retry ON docs USING gist (s gist_trgm_ops(siglen=1))", 0))
}

func pgTrgmIndexNoInstall(run func(fixture.Step), schema string) {
	for _, obj := range []struct{ rel, name, ns, filter string }{
		{"pg_extension", "extname", "extnamespace", "'pg_trgm'"},
		{"pg_type", "typname", "typnamespace", "'gtrgm','_gtrgm'"},
		{"pg_opclass", "opcname", "opcnamespace", "'gin_trgm_ops','gist_trgm_ops'"},
		{"pg_opfamily", "opfname", "opfnamespace", "'gin_trgm_ops','gist_trgm_ops'"},
		{"pg_proc", "proname", "pronamespace", pgTrgmIndexSupportNames()},
	} {
		q := fmt.Sprintf("SELECT count(*) FROM %s WHERE %s=$1::regnamespace::oid AND %s IN (%s)", obj.rel, obj.ns, obj.name, obj.filter)
		run(fixture.Select(q, []string{"count"}, []string{"INT8"}, [][]any{{int64(0)}}, schema))
	}
}

func pgTrgmIndexSupportNames() string {
	var names []string
	for _, d := range pgTrgmIndexProcedures[1:] {
		names = append(names, pgTrgmLiteral(d.name))
	}
	return strings.Join(names, ",")
}
