package reference_test

import (
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

const (
	laGiSTCatalogNS      = "'la_cat'::regnamespace::oid"
	laGiSTCatalogExt     = "(SELECT oid FROM pg_extension WHERE extname='ltree' AND extnamespace=" + laGiSTCatalogNS + " AND extversion='1.3')"
	laGiSTCatalogOwner   = "(SELECT extowner FROM pg_extension WHERE oid=" + laGiSTCatalogExt + ")"
	laGiSTCatalogInput   = "'la_cat.ltree[]'::regtype::oid"
	laGiSTCatalogStorage = "'la_cat.ltree_gist'::regtype::oid"
	laGiSTCatalogArray   = "'la_cat._ltree_gist'::regtype::oid"
	laGiSTCatalogClass   = "(SELECT oid FROM pg_opclass WHERE opcnamespace=" + laGiSTCatalogNS + " AND opcname='gist__ltree_ops' AND opcmethod=783)"
	laGiSTCatalogFamily  = "(SELECT oid FROM pg_opfamily WHERE opfnamespace=" + laGiSTCatalogNS + " AND opfname='gist__ltree_ops' AND opfmethod=783)"
)

func TestReferenceLtreeArrayGiSTCatalog(t *testing.T) {
	fixture.SchemaReferenceCleanup(t, "la_cat")
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		both := func(s fixture.Step) { classRoutes(t, p, b, conn, s) }
		run(fixture.Exec("CREATE SCHEMA la_cat", 0))
		run(fixture.Exec("CREATE EXTENSION ltree SCHEMA la_cat", 0))
		run(fixture.Exec("SET search_path TO la_cat,public", 0))
		laGiSTCatalogClassAndFamily(both)
		laGiSTCatalogStrategies(both)
		laGiSTCatalogSupports(both)
		laGiSTCatalogSharedStorage(run, both)
		laGiSTCatalogIndexAttributes(run, both)
	})
}

func laGiSTCatalogClassAndFamily(both func(fixture.Step)) {
	both(fixture.Select(`SELECT m.amname,c.opcmethod::integer AS method,c.opcname,f.opfname,c.opcdefault,
       c.opcowner=`+laGiSTCatalogOwner+` AND f.opfowner=c.opcowner AS owners,
       f.opfnamespace=c.opcnamespace AND f.opfmethod=c.opcmethod AS family_link,
       c.opcintype=`+laGiSTCatalogInput+` AS input_link,
       c.opckeytype=`+laGiSTCatalogStorage+` AS storage_link
FROM pg_opclass c
JOIN pg_opfamily f ON f.oid=c.opcfamily
JOIN pg_am m ON m.oid=c.opcmethod
WHERE c.opcnamespace=`+laGiSTCatalogNS+` AND c.opcintype=`+laGiSTCatalogInput+` AND c.opcmethod=783`,
		[]string{"amname", "method", "opcname", "opfname", "opcdefault", "owners", "family_link", "input_link", "storage_link"},
		[]string{"NAME", "INT4", "NAME", "NAME", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL"},
		[][]any{{"gist", int64(783), "gist__ltree_ops", "gist__ltree_ops", true, true, true, true, true}}))

	classDeps := fixture.Select(`SELECT refclassid::integer AS target,deptype,objsubid=0 AND refobjsubid=0 AS whole,
       CASE WHEN refclassid=1247 AND refobjid=`+laGiSTCatalogInput+` THEN 'input'
            WHEN refclassid=1247 AND refobjid=`+laGiSTCatalogStorage+` THEN 'storage'
            WHEN refclassid=2615 AND refobjid=`+laGiSTCatalogNS+` THEN 'namespace'
            WHEN refclassid=2753 AND refobjid=`+laGiSTCatalogFamily+` THEN 'family'
            WHEN refclassid=3079 AND refobjid=`+laGiSTCatalogExt+` THEN 'extension' END AS identity
FROM pg_depend WHERE classid=2616 AND objid=`+laGiSTCatalogClass,
		[]string{"target", "deptype", "whole", "identity"}, []string{"INT4", "CHAR", "BOOL", "TEXT"},
		[][]any{
			{int64(1247), "n", true, "input"},
			{int64(1247), "n", true, "storage"},
			{int64(2615), "n", true, "namespace"},
			{int64(2753), "a", true, "family"},
			{int64(3079), "e", true, "extension"},
		})
	classDeps.Bag = true
	both(classDeps)

	both(fixture.Select(`SELECT refclassid::integer AS target,deptype,objsubid=0 AND refobjsubid=0 AS whole,
       refobjid=CASE refclassid WHEN 2615 THEN `+laGiSTCatalogNS+` WHEN 3079 THEN `+laGiSTCatalogExt+` END AS identity
FROM pg_depend WHERE classid=2753 AND objid=`+laGiSTCatalogFamily+` ORDER BY refclassid`,
		[]string{"target", "deptype", "whole", "identity"}, []string{"INT4", "CHAR", "BOOL", "BOOL"},
		[][]any{{int64(2615), "n", true, true}, {int64(3079), "e", true, true}}))
}

func laGiSTCatalogStrategies(both func(fixture.Step)) {
	type opSpec struct {
		num                                 int64
		sym, routine, lhs, rhs, comSym      string
		comLHS, comRHS                      string
	}
	cases := []opSpec{
		{10, "<@", "_ltree_risparent", "ltree[]", "ltree", "@>", "ltree", "ltree[]"},
		{11, "@>", "_ltree_r_risparent", "ltree", "ltree[]", "<@", "ltree[]", "ltree"},
		{12, "~", "_ltq_regex", "ltree[]", "lquery", "~", "lquery", "ltree[]"},
		{13, "~", "_ltq_rregex", "lquery", "ltree[]", "~", "ltree[]", "lquery"},
		{14, "@", "_ltxtq_exec", "ltree[]", "ltxtquery", "@", "ltxtquery", "ltree[]"},
		{15, "@", "_ltxtq_rexec", "ltxtquery", "ltree[]", "@", "ltree[]", "ltxtquery"},
		{16, "?", "_lt_q_regex", "ltree[]", "lquery[]", "?", "lquery[]", "ltree[]"},
		{17, "?", "_lt_q_rregex", "lquery[]", "ltree[]", "?", "ltree[]", "lquery[]"},
	}
	var opExpr, procExpr, lhsExpr, rhsExpr, comExpr strings.Builder
	var rows, edges [][]any
	for _, tc := range cases {
		fmt.Fprintf(&opExpr, " WHEN %d THEN 'la_cat.%s(la_cat.%s,la_cat.%s)'::regoperator::oid", tc.num, tc.sym, tc.lhs, tc.rhs)
		fmt.Fprintf(&procExpr, " WHEN %d THEN 'la_cat.%s(la_cat.%s,la_cat.%s)'::regprocedure::oid", tc.num, tc.routine, tc.lhs, tc.rhs)
		fmt.Fprintf(&lhsExpr, " WHEN %d THEN 'la_cat.%s'::regtype::oid", tc.num, tc.lhs)
		fmt.Fprintf(&rhsExpr, " WHEN %d THEN 'la_cat.%s'::regtype::oid", tc.num, tc.rhs)
		fmt.Fprintf(&comExpr, " WHEN %d THEN 'la_cat.%s(la_cat.%s,la_cat.%s)'::regoperator::oid", tc.num, tc.comSym, tc.comLHS, tc.comRHS)
		rows = append(rows, []any{tc.num, "s", int64(783), int64(0), true, true, true, true, true, true, true})
		edges = append(edges,
			[]any{tc.num, int64(2617), "a", true, true},
			[]any{tc.num, int64(2753), "a", true, true},
		)
	}
	members := "(SELECT * FROM pg_amop WHERE amopfamily=" + laGiSTCatalogFamily + ")"
	both(fixture.Select(`SELECT a.amopstrategy,a.amoppurpose,a.amopmethod::integer AS method,a.amopsortfamily::integer AS sort_family,
       a.amoplefttype=CASE a.amopstrategy`+lhsExpr.String()+` END AS lhs,
       a.amoprighttype=CASE a.amopstrategy`+rhsExpr.String()+` END AS rhs,
       a.amopopr=CASE a.amopstrategy`+opExpr.String()+` END AS operator,
       o.oprcom=CASE a.amopstrategy`+comExpr.String()+` END AS commutator,
       o.oprcode::oid=CASE a.amopstrategy`+procExpr.String()+` END AND p.oid=o.oprcode::oid AS provider,
       o.oprresult=16 AND p.prorettype=16 AS result,
       od.deptype='e' AND od.refobjid=`+laGiSTCatalogExt+` AND od.objsubid=0 AND od.refobjsubid=0
       AND pd.deptype='e' AND pd.refobjid=od.refobjid AND pd.objsubid=0 AND pd.refobjsubid=0 AS members
FROM `+members+` a
LEFT JOIN pg_operator o ON o.oid=a.amopopr
LEFT JOIN pg_proc p ON p.oid=o.oprcode::oid
LEFT JOIN (SELECT * FROM pg_depend WHERE classid=2617 AND refclassid=3079) od ON od.objid=o.oid
LEFT JOIN (SELECT * FROM pg_depend WHERE classid=1255 AND refclassid=3079) pd ON pd.objid=p.oid
ORDER BY a.amopstrategy`,
		[]string{"amopstrategy", "amoppurpose", "method", "sort_family", "lhs", "rhs", "operator", "commutator", "provider", "result", "members"},
		[]string{"INT2", "CHAR", "INT4", "INT4", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL"}, rows))

	both(fixture.Select(`SELECT a.amopstrategy,d.refclassid::integer AS target,d.deptype,d.objsubid=0 AND d.refobjsubid=0 AS whole,
       d.refobjid=CASE d.refclassid WHEN 2617 THEN a.amopopr WHEN 2753 THEN a.amopfamily END AS identity
FROM `+members+` a JOIN (SELECT * FROM pg_depend WHERE classid=2602) d ON d.objid=a.oid
ORDER BY a.amopstrategy,d.refclassid`,
		[]string{"amopstrategy", "target", "deptype", "whole", "identity"},
		[]string{"INT2", "INT4", "CHAR", "BOOL", "BOOL"}, edges))
}

func laGiSTCatalogSupports(both func(fixture.Step)) {
	type procSpec struct {
		num                    int64
		name, formals, result  string
		nargs                  int64
		strict, hard, typeEdge bool
	}
	cases := []procSpec{
		{1, "_ltree_consistent", "internal,la_cat.ltree[],smallint,oid,internal", "boolean", 5, true, true, false},
		{2, "_ltree_union", "internal,internal", "la_cat.ltree_gist", 2, true, true, true},
		{3, "_ltree_compress", "internal", "internal", 1, true, false, true},
		{4, "ltree_decompress", "internal", "internal", 1, true, false, true},
		{5, "_ltree_penalty", "internal,internal,internal", "internal", 3, true, true, true},
		{6, "_ltree_picksplit", "internal,internal", "internal", 2, true, true, true},
		{7, "_ltree_same", "la_cat.ltree_gist,la_cat.ltree_gist,internal", "internal", 3, true, true, true},
		{10, "_ltree_gist_options", "internal", "void", 1, false, false, true},
	}
	var procExpr, resExpr strings.Builder
	var rows, edges [][]any
	for _, tc := range cases {
		fmt.Fprintf(&procExpr, " WHEN %d THEN 'la_cat.%s(%s)'::regprocedure::oid", tc.num, tc.name, tc.formals)
		fmt.Fprintf(&resExpr, " WHEN %d THEN '%s'::regtype::oid", tc.num, tc.result)
		rows = append(rows, []any{tc.num, true, true, true, tc.name, tc.nargs, true, false, tc.strict, "i", "s", true, tc.name, "$libdir/ltree", true, true})
		procDep, ownerDep, ownerClass := "a", "a", int64(2753)
		if tc.hard {
			procDep, ownerDep, ownerClass = "n", "i", 2616
		}
		if tc.typeEdge {
			edges = append(edges, []any{tc.num, int64(1247), procDep, true, true})
		}
		edges = append(edges,
			[]any{tc.num, int64(1255), procDep, true, true},
			[]any{tc.num, ownerClass, ownerDep, true, true},
		)
	}
	members := "(SELECT * FROM pg_amproc WHERE amprocfamily=" + laGiSTCatalogFamily + ")"
	both(fixture.Select(`SELECT a.amprocnum,a.amproclefttype=`+laGiSTCatalogInput+` AS lhs,a.amprocrighttype=`+laGiSTCatalogInput+` AS rhs,
       a.amproc::oid=CASE a.amprocnum`+procExpr.String()+` END AS procedure,p.proname,p.pronargs,
       p.prorettype=CASE a.amprocnum`+resExpr.String()+` END AS result,p.proretset,p.proisstrict,p.provolatile,p.proparallel,
       p.prolang=13 AS c_language,p.prosrc,p.probin,p.proowner=`+laGiSTCatalogOwner+` AS owner,
       d.deptype='e' AND d.refobjid=`+laGiSTCatalogExt+` AND d.objsubid=0 AND d.refobjsubid=0 AS member
FROM `+members+` a
LEFT JOIN pg_proc p ON p.oid=a.amproc::oid
LEFT JOIN (SELECT * FROM pg_depend WHERE classid=1255 AND refclassid=3079) d ON d.objid=p.oid
ORDER BY a.amprocnum`,
		[]string{"amprocnum", "lhs", "rhs", "procedure", "proname", "pronargs", "result", "proretset", "proisstrict", "provolatile", "proparallel", "c_language", "prosrc", "probin", "owner", "member"},
		[]string{"INT2", "BOOL", "BOOL", "BOOL", "NAME", "INT2", "BOOL", "BOOL", "BOOL", "CHAR", "CHAR", "BOOL", "TEXT", "TEXT", "BOOL", "BOOL"}, rows))

	both(fixture.Select(`SELECT a.amprocnum,d.refclassid::integer AS target,d.deptype,d.objsubid=0 AND d.refobjsubid=0 AS whole,
       d.refobjid=CASE d.refclassid WHEN 1247 THEN `+laGiSTCatalogInput+` WHEN 1255 THEN a.amproc::oid
       WHEN 2616 THEN `+laGiSTCatalogClass+` WHEN 2753 THEN a.amprocfamily END AS identity
FROM `+members+` a JOIN (SELECT * FROM pg_depend WHERE classid=2603) d ON d.objid=a.oid
ORDER BY a.amprocnum,d.refclassid`,
		[]string{"amprocnum", "target", "deptype", "whole", "identity"},
		[]string{"INT2", "INT4", "CHAR", "BOOL", "BOOL"}, edges))
}

func laGiSTCatalogSharedStorage(run, both func(fixture.Step)) {
	// Verify shared ltree_gist storage type, its reciprocal array companion,
	// and shared ltree_decompress belong to the same destination installation.
	both(fixture.Select(`SELECT t.typname,t.typlen,t.typbyval,t.typalign,t.typstorage,
       t.typarray=CASE t.typname WHEN 'ltree_gist' THEN `+laGiSTCatalogArray+` ELSE 0::oid END
       AND t.typelem=CASE t.typname WHEN '_ltree_gist' THEN `+laGiSTCatalogStorage+` ELSE 0::oid END AS links,
       d.deptype='e' AND d.refobjid=`+laGiSTCatalogExt+` AS ext_member
FROM pg_type t
JOIN pg_depend d ON d.classid=1247 AND d.objid=t.oid AND d.refclassid=3079
WHERE t.typnamespace=`+laGiSTCatalogNS+` AND t.typname IN ('ltree_gist','_ltree_gist')
ORDER BY t.typname`,
		[]string{"typname", "typlen", "typbyval", "typalign", "typstorage", "links", "ext_member"},
		[]string{"NAME", "INT2", "BOOL", "CHAR", "CHAR", "BOOL", "BOOL"},
		[][]any{
			{"_ltree_gist", int64(-1), false, "i", "x", true, true},
			{"ltree_gist", int64(-1), false, "i", "p", true, true},
		}))

	both(fixture.Select("SELECT NULL::la_cat.ltree_gist IS NULL AS is_null",
		[]string{"is_null"}, []string{"BOOL"}, [][]any{{true}}))
	opaqueLit := fixture.ControlsReferenceDiagnostic("0A000", "cannot accept a value of type ltree_gist")
	opaqueLit.Position = "8"
	litDirect := fixture.ErrorDiagnostic("SELECT 'foo'::la_cat.ltree_gist", opaqueLit)
	litDirect.SelectRows, litDirect.ErrorStage = true, "execute"
	run(litDirect)
	litPrep := fixture.ErrorDiagnostic("SELECT 'foo'::la_cat.ltree_gist", opaqueLit)
	litPrep.SelectRows, litPrep.Prepared, litPrep.ErrorStage = true, true, "prepare"
	run(litPrep)

	opaqueCast := fixture.ControlsReferenceDiagnostic("0A000", "cannot accept a value of type ltree_gist")
	castStep := fixture.ErrorDiagnostic("SELECT ($1::text)::la_cat.ltree_gist", opaqueCast, "foo")
	castStep.SelectRows, castStep.ErrorStage = true, "execute"
	both(castStep)
}

func laGiSTCatalogIndexAttributes(run, both func(fixture.Step)) {
	run(fixture.Exec("CREATE TABLE public.la_cat_tbl(id integer, v la_cat.ltree[])", 0))
	run(fixture.Exec("INSERT INTO public.la_cat_tbl VALUES (1, '{Top.Z}'), (2, NULL)", 2))
	run(fixture.Exec("CREATE INDEX la_cat_idx ON public.la_cat_tbl USING gist(v)", 0))

	both(fixture.Select(`SELECT attnum,attname,atttypid=`+laGiSTCatalogStorage+` AS storage_type,
       attlen,attbyval,attalign,attstorage,atttypmod,attoptions::text AS options
FROM pg_attribute WHERE attrelid='public.la_cat_idx'::regclass::oid AND attnum>0 ORDER BY attnum`,
		[]string{"attnum", "attname", "storage_type", "attlen", "attbyval", "attalign", "attstorage", "atttypmod", "options"},
		[]string{"INT2", "NAME", "BOOL", "INT2", "BOOL", "CHAR", "CHAR", "INT4", "TEXT"},
		[][]any{{int64(1), "v", true, int64(-1), false, "i", "p", int64(-1), nil}}))

	both(fixture.Select(`SELECT atttypid=`+laGiSTCatalogInput+` AS heap_type
FROM pg_attribute WHERE attrelid='public.la_cat_tbl'::regclass::oid AND attname='v'`,
		[]string{"heap_type"}, []string{"BOOL"}, [][]any{{true}}))

	both(fixture.Select(`SELECT pg_index_column_has_property('public.la_cat_idx'::regclass,1,'returnable') AS returnable,
       pg_index_column_has_property('public.la_cat_idx'::regclass,1,'orderable') AS orderable,
       pg_index_column_has_property('public.la_cat_idx'::regclass,1,'distance_orderable') AS distance_orderable,
       pg_index_column_has_property('public.la_cat_idx'::regclass,1,'search_nulls') AS search_nulls`,
		[]string{"returnable", "orderable", "distance_orderable", "search_nulls"},
		[]string{"BOOL", "BOOL", "BOOL", "BOOL"},
		[][]any{{false, false, false, true}}))
}
