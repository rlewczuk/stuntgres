package reference_test

import (
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

const (
	ltreeGiSTCatalogNS      = "'ltgc'::regnamespace::oid"
	ltreeGiSTCatalogExt     = "(SELECT oid FROM pg_extension WHERE extname='ltree' AND extnamespace=" + ltreeGiSTCatalogNS + " AND extversion='1.3')"
	ltreeGiSTCatalogOwner   = "(SELECT extowner FROM pg_extension WHERE oid=" + ltreeGiSTCatalogExt + ")"
	ltreeGiSTCatalogPath    = "'ltgc.ltree'::regtype::oid"
	ltreeGiSTCatalogStorage = "'ltgc.ltree_gist'::regtype::oid"
	ltreeGiSTCatalogArray   = "'ltgc._ltree_gist'::regtype::oid"
)

func TestReferenceLtreeGiSTCatalog(t *testing.T) {
	fixture.SchemaReferenceCleanup(t, "ltgc")
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			both := func(s fixture.Step) { run(s); run(fixture.Prepared(s)) }
			run(fixture.Exec("CREATE SCHEMA ltgc", 0))
			run(fixture.Exec("CREATE EXTENSION ltree SCHEMA ltgc", 0))
			run(fixture.Exec("SET search_path TO ltgc,public", 0))
			ltreeGiSTCatalogGraph(both)
			ltreeGiSTCatalogKeyType(b.PG, run, both)
			ltreeGiSTCatalogIndexKeys(run, both)
		})
	}
}

func ltreeGiSTCatalogGraph(both func(fixture.Step)) {
	// Restrict the inventory to the installed scalar input type. PostgreSQL has
	// additional ltree extension objects outside this test's contract.
	both(fixture.Select(`SELECT m.amname,c.opcmethod::integer AS method,c.opcname,f.opfname,c.opcdefault,
       c.opcowner=`+ltreeGiSTCatalogOwner+` AND f.opfowner=c.opcowner AS owners,
       f.opfnamespace=c.opcnamespace AND f.opfmethod=c.opcmethod AS family_link,
       c.opckeytype=CASE WHEN c.opcmethod=783 THEN `+ltreeGiSTCatalogStorage+` ELSE 0::oid END AS storage
FROM (SELECT * FROM pg_opclass WHERE opcnamespace=`+ltreeGiSTCatalogNS+` AND opcintype=`+ltreeGiSTCatalogPath+`) c
JOIN pg_opfamily f ON f.oid=c.opcfamily JOIN pg_am m ON m.oid=c.opcmethod ORDER BY c.opcmethod`,
		[]string{"amname", "method", "opcname", "opfname", "opcdefault", "owners", "family_link", "storage"},
		[]string{"NAME", "INT4", "NAME", "NAME", "BOOL", "BOOL", "BOOL", "BOOL"},
		[][]any{{"btree", int64(403), "ltree_ops", "ltree_ops", true, true, true, true},
			{"hash", int64(405), "hash_ltree_ops", "hash_ltree_ops", true, true, true, true},
			{"gist", int64(783), "gist_ltree_ops", "gist_ltree_ops", true, true, true, true}}))

	gist := []ltreeGiSTCatalogOperator{
		{1, "<", "ltree_lt", "ltree", "ltree"},
		{2, "<=", "ltree_le", "ltree", "ltree"},
		{3, "=", "ltree_eq", "ltree", "ltree"},
		{4, ">=", "ltree_ge", "ltree", "ltree"},
		{5, ">", "ltree_gt", "ltree", "ltree"},
		{10, "@>", "ltree_isparent", "ltree", "ltree"},
		{11, "<@", "ltree_risparent", "ltree", "ltree"},
		{12, "~", "ltq_regex", "ltree", "lquery"},
		{13, "~", "ltq_rregex", "lquery", "ltree"},
		{14, "@", "ltxtq_exec", "ltree", "ltxtquery"},
		{15, "@", "ltxtq_rexec", "ltxtquery", "ltree"},
		{16, "?", "lt_q_regex", "ltree", "lquery[]"},
		{17, "?", "lt_q_rregex", "lquery[]", "ltree"},
	}
	for _, tc := range []struct {
		method    int64
		name      string
		operators []ltreeGiSTCatalogOperator
		support   []ltreeGiSTCatalogSupport
	}{
		{403, "ltree_ops", gist[:5], []ltreeGiSTCatalogSupport{{1, "ltree_cmp", "ltgc.ltree,ltgc.ltree", "integer", 2, true, true, false}}},
		{405, "hash_ltree_ops", []ltreeGiSTCatalogOperator{{1, "=", "ltree_eq", "ltree", "ltree"}}, []ltreeGiSTCatalogSupport{
			{1, "hash_ltree", "ltgc.ltree", "integer", 1, true, true, false},
			{2, "hash_ltree_extended", "ltgc.ltree,bigint", "bigint", 2, true, false, false},
		}},
		{783, "gist_ltree_ops", gist, []ltreeGiSTCatalogSupport{
			{1, "ltree_consistent", "internal,ltgc.ltree,smallint,oid,internal", "boolean", 5, true, true, false},
			{2, "ltree_union", "internal,internal", "ltgc.ltree_gist", 2, true, true, true},
			{3, "ltree_compress", "internal", "internal", 1, true, false, true},
			{4, "ltree_decompress", "internal", "internal", 1, true, false, true},
			{5, "ltree_penalty", "internal,internal,internal", "internal", 3, true, true, true},
			{6, "ltree_picksplit", "internal,internal", "internal", 2, true, true, true},
			{7, "ltree_same", "ltgc.ltree_gist,ltgc.ltree_gist,internal", "internal", 3, true, true, true},
			{10, "ltree_gist_options", "internal", "void", 1, false, false, true},
		}},
	} {
		class := fmt.Sprintf("(SELECT oid FROM pg_opclass WHERE opcnamespace=%s AND opcname='%s' AND opcmethod=%d)", ltreeGiSTCatalogNS, tc.name, tc.method)
		family := fmt.Sprintf("(SELECT oid FROM pg_opfamily WHERE opfnamespace=%s AND opfname='%s' AND opfmethod=%d)", ltreeGiSTCatalogNS, tc.name, tc.method)
		ltreeGiSTCatalogClassEdges(both, class, family, tc.method == 783)
		ltreeGiSTCatalogStrategies(both, class, family, tc.method, tc.operators)
		ltreeGiSTCatalogSupports(both, class, family, tc.support)
	}
}

func ltreeGiSTCatalogClassEdges(both func(fixture.Step), class, family string, storage bool) {
	s := fixture.Select(`SELECT refclassid::integer AS target,deptype,objsubid=0 AND refobjsubid=0 AS whole,
       CASE WHEN refclassid=1247 AND refobjid=`+ltreeGiSTCatalogPath+` THEN 'input'
            WHEN refclassid=1247 AND refobjid=`+ltreeGiSTCatalogStorage+` THEN 'storage'
            WHEN refclassid=2615 AND refobjid=`+ltreeGiSTCatalogNS+` THEN 'namespace'
            WHEN refclassid=2753 AND refobjid=`+family+` THEN 'family'
            WHEN refclassid=3079 AND refobjid=`+ltreeGiSTCatalogExt+` THEN 'extension' END AS identity
FROM pg_depend WHERE classid=2616 AND objid=`+class,
		[]string{"target", "deptype", "whole", "identity"}, []string{"INT4", "CHAR", "BOOL", "TEXT"},
		[][]any{{int64(1247), "n", true, "input"}, {int64(2615), "n", true, "namespace"}, {int64(2753), "a", true, "family"}, {int64(3079), "e", true, "extension"}})
	if storage {
		s.Rows = append(s.Rows, []any{int64(1247), "n", true, "storage"})
	}
	s.Bag = true
	both(s)
	both(fixture.Select(`SELECT refclassid::integer AS target,deptype,objsubid=0 AND refobjsubid=0 AS whole,
       refobjid=CASE refclassid WHEN 2615 THEN `+ltreeGiSTCatalogNS+` WHEN 3079 THEN `+ltreeGiSTCatalogExt+` END AS identity
FROM pg_depend WHERE classid=2753 AND objid=`+family+` ORDER BY refclassid`,
		[]string{"target", "deptype", "whole", "identity"}, []string{"INT4", "CHAR", "BOOL", "BOOL"},
		[][]any{{int64(2615), "n", true, true}, {int64(3079), "e", true, true}}))
}

type ltreeGiSTCatalogOperator struct {
	number                    int64
	symbol, routine, lhs, rhs string
}

func ltreeGiSTCatalogStrategies(both func(fixture.Step), class, family string, method int64, cases []ltreeGiSTCatalogOperator) {
	var operator, routine, lhs, rhs strings.Builder
	var rows, edges [][]any
	for _, tc := range cases {
		fmt.Fprintf(&operator, " WHEN %d THEN 'ltgc.%s(ltgc.%s,ltgc.%s)'::regoperator::oid", tc.number, tc.symbol, tc.lhs, tc.rhs)
		fmt.Fprintf(&routine, " WHEN %d THEN 'ltgc.%s(ltgc.%s,ltgc.%s)'::regprocedure::oid", tc.number, tc.routine, tc.lhs, tc.rhs)
		fmt.Fprintf(&lhs, " WHEN %d THEN 'ltgc.%s'::regtype::oid", tc.number, tc.lhs)
		fmt.Fprintf(&rhs, " WHEN %d THEN 'ltgc.%s'::regtype::oid", tc.number, tc.rhs)
		rows = append(rows, []any{tc.number, "s", method, int64(0), true, true, true, true, true, true})
		if method == 783 {
			edges = append(edges, []any{tc.number, int64(2617), "a", true, true}, []any{tc.number, int64(2753), "a", true, true})
		} else {
			edges = append(edges, []any{tc.number, int64(2616), "i", true, true}, []any{tc.number, int64(2617), "n", true, true})
		}
	}
	members := "(SELECT * FROM pg_amop WHERE amopfamily=" + family + ")"
	both(fixture.Select(`SELECT a.amopstrategy,a.amoppurpose,a.amopmethod::integer AS method,a.amopsortfamily::integer AS sort_family,
       a.amoplefttype=CASE a.amopstrategy`+lhs.String()+` END AS lhs,
       a.amoprighttype=CASE a.amopstrategy`+rhs.String()+` END AS rhs,
       a.amopopr=CASE a.amopstrategy`+operator.String()+` END AS operator,
       o.oprcode::oid=CASE a.amopstrategy`+routine.String()+` END AND p.oid=o.oprcode::oid AS provider,
       o.oprresult=16 AND p.prorettype=16 AS result,
       od.deptype='e' AND od.refobjid=`+ltreeGiSTCatalogExt+` AND od.objsubid=0 AND od.refobjsubid=0
       AND pd.deptype='e' AND pd.refobjid=od.refobjid AND pd.objsubid=0 AND pd.refobjsubid=0 AS members
FROM `+members+` a LEFT JOIN pg_operator o ON o.oid=a.amopopr LEFT JOIN pg_proc p ON p.oid=o.oprcode::oid
LEFT JOIN (SELECT * FROM pg_depend WHERE classid=2617 AND refclassid=3079) od ON od.objid=o.oid
LEFT JOIN (SELECT * FROM pg_depend WHERE classid=1255 AND refclassid=3079) pd ON pd.objid=p.oid
ORDER BY a.amopstrategy`,
		[]string{"amopstrategy", "amoppurpose", "method", "sort_family", "lhs", "rhs", "operator", "provider", "result", "members"},
		[]string{"INT2", "CHAR", "INT4", "INT4", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL"}, rows))
	both(fixture.Select(`SELECT a.amopstrategy,d.refclassid::integer AS target,d.deptype,d.objsubid=0 AND d.refobjsubid=0 AS whole,
       d.refobjid=CASE d.refclassid WHEN 2616 THEN `+class+` WHEN 2617 THEN a.amopopr WHEN 2753 THEN a.amopfamily END AS identity
FROM `+members+` a JOIN (SELECT * FROM pg_depend WHERE classid=2602) d ON d.objid=a.oid
ORDER BY a.amopstrategy,d.refclassid`,
		[]string{"amopstrategy", "target", "deptype", "whole", "identity"}, []string{"INT2", "INT4", "CHAR", "BOOL", "BOOL"}, edges))
}

type ltreeGiSTCatalogSupport struct {
	number                 int64
	name, formals, result  string
	nargs                  int64
	strict, hard, typeEdge bool
}

func ltreeGiSTCatalogSupports(both func(fixture.Step), class, family string, cases []ltreeGiSTCatalogSupport) {
	var routine, result strings.Builder
	var rows, edges [][]any
	for _, tc := range cases {
		fmt.Fprintf(&routine, " WHEN %d THEN 'ltgc.%s(%s)'::regprocedure::oid", tc.number, tc.name, tc.formals)
		fmt.Fprintf(&result, " WHEN %d THEN '%s'::regtype::oid", tc.number, tc.result)
		rows = append(rows, []any{tc.number, true, true, true, tc.name, tc.nargs, true, false, tc.strict, "i", "s", true, tc.name, "$libdir/ltree", true, true})
		procedureKind, ownerKind, ownerClass := "a", "a", int64(2753)
		if tc.hard {
			procedureKind, ownerKind, ownerClass = "n", "i", 2616
		}
		if tc.typeEdge {
			edges = append(edges, []any{tc.number, int64(1247), procedureKind, true, true})
		}
		edges = append(edges, []any{tc.number, int64(1255), procedureKind, true, true}, []any{tc.number, ownerClass, ownerKind, true, true})
	}
	members := "(SELECT * FROM pg_amproc WHERE amprocfamily=" + family + ")"
	both(fixture.Select(`SELECT a.amprocnum,a.amproclefttype=`+ltreeGiSTCatalogPath+` AS lhs,a.amprocrighttype=`+ltreeGiSTCatalogPath+` AS rhs,
       a.amproc::oid=CASE a.amprocnum`+routine.String()+` END AS procedure,p.proname,p.pronargs,
       p.prorettype=CASE a.amprocnum`+result.String()+` END AS result,p.proretset,p.proisstrict,p.provolatile,p.proparallel,
       p.prolang=13 AS c_language,p.prosrc,p.probin,p.proowner=`+ltreeGiSTCatalogOwner+` AS owner,
       d.deptype='e' AND d.refobjid=`+ltreeGiSTCatalogExt+` AND d.objsubid=0 AND d.refobjsubid=0 AS member
FROM `+members+` a LEFT JOIN pg_proc p ON p.oid=a.amproc::oid
LEFT JOIN (SELECT * FROM pg_depend WHERE classid=1255 AND refclassid=3079) d ON d.objid=p.oid ORDER BY a.amprocnum`,
		[]string{"amprocnum", "lhs", "rhs", "procedure", "proname", "pronargs", "result", "proretset", "proisstrict", "provolatile", "proparallel", "c_language", "prosrc", "probin", "owner", "member"},
		[]string{"INT2", "BOOL", "BOOL", "BOOL", "NAME", "INT2", "BOOL", "BOOL", "BOOL", "CHAR", "CHAR", "BOOL", "TEXT", "TEXT", "BOOL", "BOOL"}, rows))
	both(fixture.Select(`SELECT a.amprocnum,d.refclassid::integer AS target,d.deptype,d.objsubid=0 AND d.refobjsubid=0 AS whole,
       d.refobjid=CASE d.refclassid WHEN 1247 THEN `+ltreeGiSTCatalogPath+` WHEN 1255 THEN a.amproc::oid
       WHEN 2616 THEN `+class+` WHEN 2753 THEN a.amprocfamily END AS identity
FROM `+members+` a JOIN (SELECT * FROM pg_depend WHERE classid=2603) d ON d.objid=a.oid ORDER BY a.amprocnum,d.refclassid`,
		[]string{"amprocnum", "target", "deptype", "whole", "identity"}, []string{"INT2", "INT4", "CHAR", "BOOL", "BOOL"}, edges))
}

func ltreeGiSTCatalogKeyType(pg bool, run, both func(fixture.Step)) {
	const input = "'ltgc.ltree_gist_in(cstring)'::regprocedure::oid"
	const output = "'ltgc.ltree_gist_out(ltgc.ltree_gist)'::regprocedure::oid"
	both(fixture.Select(`SELECT typname,typlen,typbyval,typalign,typstorage,typtype,typcategory,
       typarray=CASE typname WHEN 'ltree_gist' THEN `+ltreeGiSTCatalogArray+` ELSE 0::oid END
       AND typelem=CASE typname WHEN '_ltree_gist' THEN `+ltreeGiSTCatalogStorage+` ELSE 0::oid END AS type_links,
       typinput::oid=CASE typname WHEN 'ltree_gist' THEN `+input+` ELSE 'pg_catalog.array_in'::regproc::oid END
       AND typoutput::oid=CASE typname WHEN 'ltree_gist' THEN `+output+` ELSE 'pg_catalog.array_out'::regproc::oid END AS text_io,
       typreceive::oid=CASE typname WHEN 'ltree_gist' THEN 0::oid ELSE 'pg_catalog.array_recv'::regproc::oid END
       AND typsend::oid=CASE typname WHEN 'ltree_gist' THEN 0::oid ELSE 'pg_catalog.array_send'::regproc::oid END AS binary_io,
       typowner=`+ltreeGiSTCatalogOwner+` AS owner
FROM pg_type WHERE typnamespace=`+ltreeGiSTCatalogNS+` AND typname IN ('ltree_gist','_ltree_gist') ORDER BY typname`,
		[]string{"typname", "typlen", "typbyval", "typalign", "typstorage", "typtype", "typcategory", "type_links", "text_io", "binary_io", "owner"},
		[]string{"NAME", "INT2", "BOOL", "CHAR", "CHAR", "CHAR", "CHAR", "BOOL", "BOOL", "BOOL", "BOOL"},
		[][]any{{"_ltree_gist", int64(-1), false, "i", "x", "b", "A", true, true, true, true},
			{"ltree_gist", int64(-1), false, "i", "p", "b", "U", true, true, true, true}}))
	dependencies := fixture.Select(`SELECT t.typname,d.refclassid::integer AS target,d.deptype,d.objsubid=0 AND d.refobjsubid=0 AS whole,
       CASE WHEN d.refclassid=1247 AND d.refobjid=`+ltreeGiSTCatalogStorage+` THEN 'base'
            WHEN d.refclassid=1255 AND d.refobjid=`+input+` THEN 'input'
            WHEN d.refclassid=1255 AND d.refobjid=`+output+` THEN 'output'
            WHEN d.refclassid=2615 AND d.refobjid=`+ltreeGiSTCatalogNS+` THEN 'namespace'
            WHEN d.refclassid=3079 AND d.refobjid=`+ltreeGiSTCatalogExt+` THEN 'extension' END AS identity
FROM (SELECT oid,typname FROM pg_type WHERE typnamespace=`+ltreeGiSTCatalogNS+` AND typname IN ('ltree_gist','_ltree_gist')) t
JOIN (SELECT * FROM pg_depend WHERE classid=1247) d ON d.objid=t.oid`,
		[]string{"typname", "target", "deptype", "whole", "identity"}, []string{"NAME", "INT4", "CHAR", "BOOL", "TEXT"},
		[][]any{{"_ltree_gist", int64(1247), "i", true, "base"}, {"_ltree_gist", int64(3079), "e", true, "extension"},
			{"ltree_gist", int64(1255), "n", true, "input"}, {"ltree_gist", int64(1255), "n", true, "output"},
			{"ltree_gist", int64(2615), "n", true, "namespace"}, {"ltree_gist", int64(3079), "e", true, "extension"}})
	dependencies.Bag = true
	both(dependencies)
	both(fixture.Select(`SELECT p.proname,p.pronargs,p.prorettype=CASE p.proname WHEN 'ltree_gist_in' THEN `+ltreeGiSTCatalogStorage+` ELSE 'cstring'::regtype::oid END AS result,
       p.proisstrict,p.proretset,p.provolatile,p.proparallel,p.prolang=13 AS c_language,p.prosrc,p.probin,
       p.proowner=`+ltreeGiSTCatalogOwner+` AS owner,
       d.deptype='e' AND d.refobjid=`+ltreeGiSTCatalogExt+` AND d.objsubid=0 AND d.refobjsubid=0 AS member
FROM (SELECT * FROM pg_proc WHERE oid IN (`+input+`,`+output+`)) p
LEFT JOIN (SELECT * FROM pg_depend WHERE classid=1255 AND refclassid=3079) d ON d.objid=p.oid ORDER BY p.proname`,
		[]string{"proname", "pronargs", "result", "proisstrict", "proretset", "provolatile", "proparallel", "c_language", "prosrc", "probin", "owner", "member"},
		[]string{"NAME", "INT2", "BOOL", "BOOL", "BOOL", "CHAR", "CHAR", "BOOL", "TEXT", "TEXT", "BOOL", "BOOL"},
		[][]any{{"ltree_gist_in", int64(1), true, true, false, "i", "s", true, "ltree_gist_in", "$libdir/ltree", true, true},
			{"ltree_gist_out", int64(1), true, true, false, "i", "s", true, "ltree_gist_out", "$libdir/ltree", true, true}}))

	run(fixture.Exec("CREATE TABLE public.ltgc_storage(id integer,k ltgc.ltree_gist,a ltgc.ltree_gist[])", 0))
	run(fixture.Exec("INSERT INTO public.ltgc_storage VALUES(1,NULL,NULL),(2,NULL,'{}'),(3,NULL,'{NULL}')", 3))
	for _, tc := range []struct {
		filter string
		rows   [][]any
	}{
		{"", [][]any{{nil, nil}, {nil, "{}"}, {nil, "{NULL}"}}},
		{" WHERE id=1", [][]any{{nil, nil}}},
		{" WHERE id=99", nil},
	} {
		types := []string{"LTREE_GIST", "_LTREE_GIST"}
		scan := reflect.TypeFor[string]()
		if pg {
			types = []string{"", ""} // lib/pq does not have names or ScanTypes for installation-local OIDs.
			scan = reflect.TypeFor[any]()
		}
		s := fixture.Select("SELECT k,a FROM public.ltgc_storage"+tc.filter+" ORDER BY id", []string{"k", "a"}, types, tc.rows)
		s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
			columns, err := rows.ColumnTypes()
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range columns {
				if c.ScanType() != scan {
					t.Errorf("%s ScanType=%v want %v", c.Name(), c.ScanType(), scan)
				}
			}
		}
		s.CheckRaw = func(t *testing.T, column, row int, value any) bool {
			if column == 1 && value != nil {
				want := reflect.TypeFor[string]()
				if pg {
					want = reflect.TypeFor[[]byte]()
				}
				if reflect.TypeOf(value) != want {
					t.Fatalf("storage array row %d raw type=%T want %v", row, value, want)
				}
			}
			return true
		}
		both(s)
	}
}

func ltreeGiSTCatalogIndexKeys(run, both func(fixture.Step)) {
	run(fixture.Exec("CREATE TABLE public.ltgc_data(id integer,path ltgc.ltree)", 0))
	run(fixture.Exec("INSERT INTO public.ltgc_data VALUES(1,'Top.Child'),(2,NULL)", 2))
	for i, tc := range []struct {
		name, am, class, declaration, siglen string
		method                               int64
	}{
		{"ltgc_btree", "btree", "ltree_ops", "(path)", "", 403},
		{"ltgc_hash", "hash", "hash_ltree_ops", "(path)", "", 405},
		{"ltgc_implicit", "gist", "gist_ltree_ops", "(path) INCLUDE(id)", "", 783},
		{"ltgc_explicit", "gist", "gist_ltree_ops", "(path ltgc.gist_ltree_ops)", "", 783},
		{"ltgc_min", "gist", "gist_ltree_ops", "(path ltgc.gist_ltree_ops(siglen=4))", "4", 783},
		{"ltgc_default", "gist", "gist_ltree_ops", "(path gist_ltree_ops(siglen=8))", "8", 783},
		{"ltgc_max", "gist", "gist_ltree_ops", "(path ltgc.gist_ltree_ops(siglen=2024))", "2024", 783},
		{"ltgc_round", "gist", "gist_ltree_ops", "(path ltgc.gist_ltree_ops(siglen=4.5))", "4.5", 783},
	} {
		prefix := "CREATE INDEX " + tc.name + " ON public.ltgc_data USING " + tc.am
		create := fixture.Exec(prefix+" "+tc.declaration, 0)
		create.Prepared = i%2 != 0
		run(create)
		oid := "'public." + tc.name + "'::regclass::oid"
		var options any
		key, tail := "path", ""
		if tc.siglen != "" {
			options = "{siglen=" + tc.siglen + "}"
			key += " gist_ltree_ops (siglen='" + tc.siglen + "')"
		}
		natts := int64(1)
		if tc.name == "ltgc_implicit" {
			natts, tail = 2, " INCLUDE (id)"
		}
		both(fixture.Select(`SELECT r.relam::integer AS method,c.opcname,c.opcnamespace=`+ltreeGiSTCatalogNS+` AND c.opcmethod=r.relam AS installed,
       i.indrelid='public.ltgc_data'::regclass::oid AS table_link,i.indnkeyatts,i.indnatts
FROM (SELECT oid,relam FROM pg_class WHERE oid=`+oid+`) r JOIN pg_index i ON i.indexrelid=r.oid
JOIN pg_opclass c ON c.oid=i.indclass[0]`,
			[]string{"method", "opcname", "installed", "table_link", "indnkeyatts", "indnatts"}, []string{"INT4", "NAME", "BOOL", "BOOL", "INT2", "INT2"},
			[][]any{{tc.method, tc.class, true, true, int64(1), natts}}))
		// The comparison controls assert the classes, not the access methods'
		// physical key layouts (PostgreSQL hash stores a hash word).
		if tc.am == "gist" {
			attributes := [][]any{{int64(1), "path", true, int64(-1), false, "i", "p", options}}
			properties := [][]any{{int64(1), false, false, false, true}}
			if natts == 2 {
				attributes = append(attributes, []any{int64(2), "id", true, int64(4), true, "i", "p", nil})
				properties = append(properties, []any{int64(2), nil, nil, false, nil})
			}
			both(fixture.Select(`SELECT attnum,attname,atttypid=CASE attnum WHEN 1 THEN `+ltreeGiSTCatalogStorage+` ELSE 23::oid END AS type_identity,
       attlen,attbyval,attalign,attstorage,attoptions::text AS options
FROM pg_attribute WHERE attrelid=`+oid+` AND attnum>0 ORDER BY attnum`,
				[]string{"attnum", "attname", "type_identity", "attlen", "attbyval", "attalign", "attstorage", "options"},
				[]string{"INT2", "NAME", "BOOL", "INT2", "BOOL", "CHAR", "CHAR", "TEXT"}, attributes))
			both(fixture.Select(`SELECT attnum,pg_index_column_has_property(attrelid,attnum::integer,'returnable') AS returnable,
       pg_index_column_has_property(attrelid,attnum::integer,'distance_orderable') AS distance_orderable,
       pg_index_column_has_property(attrelid,attnum::integer,'orderable') AS orderable,
       pg_index_column_has_property(attrelid,attnum::integer,'search_nulls') AS search_nulls
FROM pg_attribute WHERE attrelid=`+oid+` AND attnum>0 ORDER BY attnum`,
				[]string{"attnum", "returnable", "distance_orderable", "orderable", "search_nulls"}, []string{"INT2", "BOOL", "BOOL", "BOOL", "BOOL"}, properties))
		}
		both(fixture.Select(`SELECT reloptions::text AS relation_options,pg_get_indexdef(oid) AS definition,
       pg_get_indexdef(oid,1,false) AS ordinal FROM pg_class WHERE oid=`+oid,
			[]string{"relation_options", "definition", "ordinal"}, []string{"TEXT", "TEXT", "TEXT"}, [][]any{{nil, prefix + " (" + key + ")" + tail, "path"}}))
	}
	both(fixture.Select(`SELECT atttypid=`+ltreeGiSTCatalogPath+` AS input,attstorage,attoptions::text AS options
FROM pg_attribute WHERE attrelid='public.ltgc_data'::regclass::oid AND attname='path'`,
		[]string{"input", "attstorage", "options"}, []string{"BOOL", "CHAR", "TEXT"}, [][]any{{true, "x", nil}}))
	run(fixture.Exec("SET search_path TO public", 0))
	both(fixture.Select(`SELECT pg_get_indexdef('public.ltgc_min'::regclass) AS definition`,
		[]string{"definition"}, []string{"TEXT"}, [][]any{{"CREATE INDEX ltgc_min ON public.ltgc_data USING gist (path ltgc.gist_ltree_ops (siglen='4'))"}}))
}
