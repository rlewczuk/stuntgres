package reference_test

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

const (
	cubeGiSTCatalogType      = "'cube_idx.cube'::regtype::oid"
	cubeGiSTCatalogNamespace = "'cube_idx'::regnamespace::oid"
	cubeGiSTCatalogExtension = "(SELECT oid FROM pg_extension WHERE extname='cube' AND extnamespace=" + cubeGiSTCatalogNamespace + ")"
	cubeGiSTCatalogOwner     = "(SELECT extowner FROM pg_extension WHERE extname='cube' AND extnamespace=" + cubeGiSTCatalogNamespace + ")"
	cubeGiSTCatalogClass     = "(SELECT oid FROM pg_opclass WHERE opcnamespace=" + cubeGiSTCatalogNamespace + " AND opcname='gist_cube_ops' AND opcmethod=783 AND opcintype=" + cubeGiSTCatalogType + ")"
	cubeGiSTCatalogFamily    = "(SELECT oid FROM pg_opfamily WHERE opfnamespace=" + cubeGiSTCatalogNamespace + " AND opfname='gist_cube_ops' AND opfmethod=783)"
	cubeGiSTCatalogBtree     = "(SELECT oid FROM pg_opfamily WHERE opfnamespace=" + cubeGiSTCatalogNamespace + " AND opfname='cube_ops' AND opfmethod=403)"
	cubeGiSTCatalogAMOps     = "(SELECT * FROM pg_amop WHERE amopfamily=" + cubeGiSTCatalogFamily + ")"
	cubeGiSTCatalogAMProcs   = "(SELECT * FROM pg_amproc WHERE amprocfamily=" + cubeGiSTCatalogFamily + ")"
)

func TestReferenceCubeGiSTCatalog(t *testing.T) {
	fixture.SchemaReferenceCleanup(t, "cube_idx")
	cubeScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
		both := func(s fixture.Step) { cubeSpatialBoth(t, p, b, c, s) }
		run(fixture.Exec("CREATE SCHEMA cube_idx", 0))
		run(fixture.Exec("CREATE EXTENSION cube SCHEMA cube_idx", 0))
		run(fixture.Exec("SET search_path TO cube_idx,public", 0))
		run(fixture.Exec("CREATE TABLE public.cube_gist_populated(id integer,v cube_idx.cube)", 0))
		run(fixture.Exec("INSERT INTO public.cube_gist_populated VALUES (1,'(0,0)'),(2,NULL)", 2))
		run(fixture.Exec("CREATE INDEX cube_gist_implicit_i ON public.cube_gist_populated USING gist(v) INCLUDE(id)", 0))
		run(fixture.Exec("CREATE TABLE public.cube_gist_empty(id integer,v cube_idx.cube)", 0))
		run(fixture.Prepared(fixture.Exec("CREATE INDEX cube_gist_explicit_i ON public.cube_gist_empty USING gist(v cube_idx.gist_cube_ops) WITH (buffering=off,fillfactor=80)", 0)))
		run(fixture.Prepared(fixture.Exec("INSERT INTO public.cube_gist_empty VALUES (1,'(3,4)')", 1)))

		cubeGiSTClassCatalog(both)
		cubeGiSTStrategyCatalog(both)
		cubeGiSTSupportCatalog(both)

		cubeGiSTIndexCatalog(both, "cube_gist_implicit_i", "cube_gist_populated", 2, nil, " INCLUDE (id)")
		cubeGiSTIndexCatalog(both, "cube_gist_explicit_i", "cube_gist_empty", 1,
			"{buffering=off,fillfactor=80}", " WITH (buffering=off, fillfactor='80')")
		alter := "ALTER INDEX public.cube_gist_explicit_i "
		for _, tc := range []struct {
			sql     string
			options any
			deparse string
		}{
			{"SET (buffering=auto)", "{fillfactor=80,buffering=auto}", " WITH (fillfactor='80', buffering=auto)"},
			{"RESET (buffering)", "{fillfactor=80}", " WITH (fillfactor='80')"},
			{"SET (fillfactor=10)", "{fillfactor=10}", " WITH (fillfactor='10')"},
			{"SET (fillfactor=100)", "{fillfactor=100}", " WITH (fillfactor='100')"},
			{"RESET (fillfactor)", nil, ""},
		} {
			run(fixture.Prepared(fixture.Exec(alter+tc.sql, 0)))
			both(cubeGiSTIndexOptions("cube_gist_explicit_i", "cube_gist_empty", tc.options, tc.deparse))
		}
	})
}

func cubeGiSTClassCatalog(both func(fixture.Step)) {
	both(fixture.Select(`SELECT opfname,opfmethod::integer AS method,opfowner=`+cubeGiSTCatalogOwner+` AS same_owner
FROM pg_opfamily WHERE opfnamespace=`+cubeGiSTCatalogNamespace+` ORDER BY opfmethod,opfname`,
		[]string{"opfname", "method", "same_owner"}, []string{"NAME", "INT4", "BOOL"},
		[][]any{{"cube_ops", int64(403), true}, {"gist_cube_ops", int64(783), true}}))
	both(fixture.Select(`SELECT opcname,opcmethod::integer AS method,opcdefault,opcintype=`+cubeGiSTCatalogType+` AS input,
       opcfamily=CASE opcmethod WHEN 403::oid THEN `+cubeGiSTCatalogBtree+` WHEN 783::oid THEN `+cubeGiSTCatalogFamily+` END AS family,
       opckeytype::integer AS storage_type,opcowner=`+cubeGiSTCatalogOwner+` AS same_owner
FROM pg_opclass WHERE opcnamespace=`+cubeGiSTCatalogNamespace+` ORDER BY opcmethod,opcname`,
		[]string{"opcname", "method", "opcdefault", "input", "family", "storage_type", "same_owner"},
		[]string{"NAME", "INT4", "BOOL", "BOOL", "BOOL", "INT4", "BOOL"},
		[][]any{{"cube_ops", int64(403), true, true, true, int64(0), true}, {"gist_cube_ops", int64(783), true, true, true, int64(0), true}}))
	both(fixture.Select(`SELECT opfname,opfmethod::integer AS method,opfnamespace='pg_catalog'::regnamespace::oid AS builtin
FROM pg_opfamily WHERE oid=1970`,
		[]string{"opfname", "method", "builtin"}, []string{"NAME", "INT4", "BOOL"}, [][]any{{"float_ops", int64(403), true}}))

	// The class depends on its input type, schema and family; the family and
	// the class are direct extension members, unlike their amop/amproc rows.
	const fields = `SELECT refclassid::integer AS target,deptype,objsubid=0 AND refobjsubid=0 AS whole,refobjid=CASE refclassid `
	cols, types := []string{"target", "deptype", "whole", "identity"}, []string{"INT4", "CHAR", "BOOL", "BOOL"}
	both(fixture.Select(fields+`WHEN 1247 THEN `+cubeGiSTCatalogType+` WHEN 2615 THEN `+cubeGiSTCatalogNamespace+`
WHEN 2753 THEN `+cubeGiSTCatalogFamily+` WHEN 3079 THEN `+cubeGiSTCatalogExtension+` END AS identity
FROM pg_depend WHERE classid=2616 AND objid=`+cubeGiSTCatalogClass+` ORDER BY refclassid`, cols, types,
		[][]any{{int64(1247), "n", true, true}, {int64(2615), "n", true, true}, {int64(2753), "a", true, true}, {int64(3079), "e", true, true}}))
	both(fixture.Select(fields+`WHEN 2615 THEN `+cubeGiSTCatalogNamespace+` WHEN 3079 THEN `+cubeGiSTCatalogExtension+` END AS identity
FROM pg_depend WHERE classid=2753 AND objid=`+cubeGiSTCatalogFamily+` ORDER BY refclassid`, cols, types,
		[][]any{{int64(2615), "n", true, true}, {int64(3079), "e", true, true}}))
}

func cubeGiSTStrategyCatalog(both func(fixture.Step)) {
	var operator, routine strings.Builder
	operator.WriteString("CASE a.amopstrategy")
	routine.WriteString("CASE a.amopstrategy")
	var rows, dependencies [][]any
	for _, tc := range []struct {
		number       int64
		symbol, proc string
		rhs, purpose string
		sortFamily   int64
	}{
		{3, "&&", "cube_overlap", "cube_idx.cube", "s", 0},
		{6, "=", "cube_eq", "cube_idx.cube", "s", 0},
		{7, "@>", "cube_contains", "cube_idx.cube", "s", 0},
		{8, "<@", "cube_contained", "cube_idx.cube", "s", 0},
		{15, "~>", "cube_coord_llur", "integer", "o", 1970},
		{16, "<#>", "distance_taxicab", "cube_idx.cube", "o", 1970},
		{17, "<->", "cube_distance", "cube_idx.cube", "o", 1970},
		{18, "<=>", "distance_chebyshev", "cube_idx.cube", "o", 1970},
	} {
		fmt.Fprintf(&operator, " WHEN %d THEN 'cube_idx.%s(cube_idx.cube,%s)'::regoperator::oid", tc.number, tc.symbol, tc.rhs)
		fmt.Fprintf(&routine, " WHEN %d THEN 'cube_idx.%s(cube_idx.cube,%s)'::regprocedure::oid", tc.number, tc.proc, tc.rhs)
		rows = append(rows, []any{tc.number, tc.purpose, int64(783), true, true, tc.sortFamily, true, true, true})
		dependencies = append(dependencies, []any{tc.number, int64(2617), "a", true, true}, []any{tc.number, int64(2753), "a", true, true})
	}
	both(fixture.Select(`SELECT a.amopstrategy,a.amoppurpose,a.amopmethod::integer AS method,
       a.amoplefttype=`+cubeGiSTCatalogType+` AS lhs,
       a.amoprighttype=CASE a.amopstrategy WHEN 15 THEN 23::oid ELSE `+cubeGiSTCatalogType+` END AS rhs,
       a.amopsortfamily::integer AS sort_family,a.amopopr=`+operator.String()+` END AS operator_identity,
       o.oprcode::oid=`+routine.String()+` END AS procedure_identity,
       o.oprresult=CASE a.amoppurpose WHEN 's' THEN 16::oid ELSE 701::oid END AS result_identity
FROM `+cubeGiSTCatalogAMOps+` a LEFT JOIN (SELECT oid,oprcode,oprresult FROM pg_operator WHERE oprnamespace=`+cubeGiSTCatalogNamespace+`) o
ON o.oid=a.amopopr ORDER BY a.amopstrategy`,
		[]string{"amopstrategy", "amoppurpose", "method", "lhs", "rhs", "sort_family", "operator_identity", "procedure_identity", "result_identity"},
		[]string{"INT2", "CHAR", "INT4", "BOOL", "BOOL", "INT4", "BOOL", "BOOL", "BOOL"}, rows))
	both(fixture.Select(`SELECT a.amopstrategy,d.refclassid::integer AS target,d.deptype,d.objsubid=0 AND d.refobjsubid=0 AS whole,
       d.refobjid=CASE d.refclassid WHEN 2617 THEN a.amopopr WHEN 2753 THEN a.amopfamily END AS identity
FROM `+cubeGiSTCatalogAMOps+` a JOIN (SELECT * FROM pg_depend WHERE classid=2602) d ON d.objid=a.oid
ORDER BY a.amopstrategy,d.refclassid`,
		[]string{"amopstrategy", "target", "deptype", "whole", "identity"}, []string{"INT2", "INT4", "CHAR", "BOOL", "BOOL"}, dependencies))
}

func cubeGiSTSupportCatalog(both func(fixture.Step)) {
	var procedure, result strings.Builder
	procedure.WriteString("CASE a.amprocnum")
	result.WriteString("CASE a.amprocnum")
	var rows, dependencies, extension [][]any
	for _, tc := range []struct {
		number                int64
		name, formals, result string
		nargs                 int64
		needsTypeEdge         bool
	}{
		{1, "g_cube_consistent", "internal,cube_idx.cube,smallint,oid,internal", "boolean", 5, false},
		{2, "g_cube_union", "internal,internal", "cube_idx.cube", 2, true},
		{5, "g_cube_penalty", "internal,internal,internal", "internal", 3, true},
		{6, "g_cube_picksplit", "internal,internal", "internal", 2, true},
		{7, "g_cube_same", "cube_idx.cube,cube_idx.cube,internal", "internal", 3, false},
		{8, "g_cube_distance", "internal,cube_idx.cube,smallint,oid,internal", "double precision", 5, false},
	} {
		fmt.Fprintf(&procedure, " WHEN %d THEN 'cube_idx.%s(%s)'::regprocedure::oid", tc.number, tc.name, tc.formals)
		fmt.Fprintf(&result, " WHEN %d THEN '%s'::regtype::oid", tc.number, tc.result)
		rows = append(rows, []any{tc.number, true, true, true, tc.name, tc.nargs, true, false, true, "i", "s", true, tc.name, "$libdir/cube"})
		if tc.needsTypeEdge {
			dependencies = append(dependencies, []any{tc.number, int64(1247), "n", true, true})
		}
		if tc.number == 8 {
			dependencies = append(dependencies, []any{tc.number, int64(1255), "a", true, true}, []any{tc.number, int64(2753), "a", true, true})
		} else {
			dependencies = append(dependencies, []any{tc.number, int64(1255), "n", true, true}, []any{tc.number, int64(2616), "i", true, true})
		}
		extension = append(extension, []any{tc.number, "e", true, true})
	}
	both(fixture.Select(`SELECT a.amprocnum,a.amproclefttype=`+cubeGiSTCatalogType+` AS lhs,a.amprocrighttype=`+cubeGiSTCatalogType+` AS rhs,
       a.amproc::oid=`+procedure.String()+` END AS procedure_identity,p.proname,p.pronargs,
       p.prorettype=`+result.String()+` END AS result_identity,p.proretset,p.proisstrict,p.provolatile,p.proparallel,
       p.prolang=13::oid AS c_language,p.prosrc,p.probin
FROM `+cubeGiSTCatalogAMProcs+` a LEFT JOIN (SELECT * FROM pg_proc WHERE pronamespace=`+cubeGiSTCatalogNamespace+`) p
ON p.oid=a.amproc::oid ORDER BY a.amprocnum`,
		[]string{"amprocnum", "lhs", "rhs", "procedure_identity", "proname", "pronargs", "result_identity", "proretset", "proisstrict", "provolatile", "proparallel", "c_language", "prosrc", "probin"},
		[]string{"INT2", "BOOL", "BOOL", "BOOL", "NAME", "INT2", "BOOL", "BOOL", "BOOL", "CHAR", "CHAR", "BOOL", "TEXT", "TEXT"}, rows))
	both(fixture.Select(`SELECT a.amprocnum,d.refclassid::integer AS target,d.deptype,d.objsubid=0 AND d.refobjsubid=0 AS whole,
       d.refobjid=CASE d.refclassid WHEN 1247 THEN `+cubeGiSTCatalogType+` WHEN 1255 THEN a.amproc::oid
       WHEN 2616 THEN `+cubeGiSTCatalogClass+` WHEN 2753 THEN a.amprocfamily END AS identity
FROM `+cubeGiSTCatalogAMProcs+` a JOIN (SELECT * FROM pg_depend WHERE classid=2603) d ON d.objid=a.oid
ORDER BY a.amprocnum,d.refclassid`,
		[]string{"amprocnum", "target", "deptype", "whole", "identity"}, []string{"INT2", "INT4", "CHAR", "BOOL", "BOOL"}, dependencies))
	both(fixture.Select(`SELECT a.amprocnum,d.deptype,d.objsubid=0 AND d.refobjsubid=0 AS whole,d.refobjid=`+cubeGiSTCatalogExtension+` AS identity
FROM `+cubeGiSTCatalogAMProcs+` a JOIN (SELECT * FROM pg_depend WHERE classid=1255 AND refclassid=3079) d ON d.objid=a.amproc::oid
ORDER BY a.amprocnum`,
		[]string{"amprocnum", "deptype", "whole", "identity"}, []string{"INT2", "CHAR", "BOOL", "BOOL"}, extension))
	// Limit the standalone inventory to GiST callbacks; PostgreSQL also
	// installs binary cube codecs outside this logical index contract.
	both(fixture.Select(`SELECT proname FROM pg_proc WHERE pronamespace=`+cubeGiSTCatalogNamespace+` AND left(proname::text,7)='g_cube_' ORDER BY proname`,
		[]string{"proname"}, []string{"NAME"}, [][]any{{"g_cube_consistent"}, {"g_cube_distance"}, {"g_cube_penalty"}, {"g_cube_picksplit"}, {"g_cube_same"}, {"g_cube_union"}}))
}

func cubeGiSTIndexCatalog(both func(fixture.Step), name, table string, columns int64, options any, suffix string) {
	oid := cubeLiteral("public."+name) + "::regclass::oid"
	both(fixture.Select(`SELECT c.relam::integer AS method,i.indclass[0]=`+cubeGiSTCatalogClass+` AS class_identity,
       i.indrelid=`+cubeLiteral("public."+table)+`::regclass::oid AS table_identity,i.indnkeyatts,i.indnatts
FROM (SELECT * FROM pg_index WHERE indexrelid=`+oid+`) i JOIN (SELECT oid,relam FROM pg_class WHERE oid=`+oid+`) c
ON c.oid=i.indexrelid`,
		[]string{"method", "class_identity", "table_identity", "indnkeyatts", "indnatts"}, []string{"INT4", "BOOL", "BOOL", "INT2", "INT2"},
		[][]any{{int64(783), true, true, int64(1), columns}}))
	both(fixture.Select(`SELECT deptype,refobjid=`+cubeGiSTCatalogClass+` AS class_identity,objsubid=0 AND refobjsubid=0 AS whole
FROM pg_depend WHERE classid=1259 AND objid=`+oid+` AND refclassid=2616`,
		[]string{"deptype", "class_identity", "whole"}, []string{"CHAR", "BOOL", "BOOL"}, [][]any{{"n", true, true}}))

	rows := [][]any{{int64(1), "v", true, nil, true, true, false}}
	if columns == 2 {
		rows = append(rows, []any{int64(2), "id", true, nil, nil, nil, false})
	}
	both(fixture.Select(`SELECT attnum,attname,atttypid=CASE attnum WHEN 1 THEN `+cubeGiSTCatalogType+` WHEN 2 THEN 23::oid END AS type_identity,
       attoptions::text AS options,
       pg_index_column_has_property(attrelid,attnum::integer,'distance_orderable') AS distance_orderable,
       pg_index_column_has_property(attrelid,attnum::integer,'returnable') AS returnable,
       pg_index_column_has_property(attrelid,attnum::integer,'orderable') AS orderable
FROM pg_attribute WHERE attrelid=`+oid+` AND attnum>0 ORDER BY attnum`,
		[]string{"attnum", "attname", "type_identity", "options", "distance_orderable", "returnable", "orderable"},
		[]string{"INT2", "NAME", "BOOL", "TEXT", "BOOL", "BOOL", "BOOL"}, rows))
	both(cubeGiSTIndexOptions(name, table, options, suffix))
}

func cubeGiSTIndexOptions(name, table string, options any, suffix string) fixture.Step {
	// An explicitly written default class may be omitted by the deparser.
	// indclass and pg_depend above, not the spelling of this clause, prove identity.
	return fixture.Select(`SELECT reloptions::text AS options,
       replace(replace(pg_get_indexdef(oid),'(v cube_idx.gist_cube_ops)','(v)'),'(v gist_cube_ops)','(v)') AS definition
FROM pg_class WHERE oid=`+cubeLiteral("public."+name)+`::regclass::oid`,
		[]string{"options", "definition"}, []string{"TEXT", "TEXT"}, [][]any{{options, "CREATE INDEX " + name + " ON public." + table + " USING gist (v)" + suffix}})
}
