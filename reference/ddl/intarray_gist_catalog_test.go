package reference_test

import (
	"fmt"
	"reflect"
	"testing"

	"stuntgres/reference/fixture"
)

func intarrayGiSTInstallSchema(run func(fixture.Step), schema string) {
	run(fixture.Exec("CREATE SCHEMA "+schema, 0))
	run(fixture.Exec("CREATE EXTENSION intarray SCHEMA "+schema+" VERSION '1.5'", 0))
}

func intarrayGiSTOwner(b fixture.Backend) string {
	if b.PG {
		return "stuntgres"
	}
	return "postgres"
}

func intarrayGiSTOID(relation, filter string) string {
	return "(SELECT oid FROM pg_catalog." + relation + " WHERE " + filter + ")"
}

func intarrayGiSTClassOID(schema, class string) string {
	return intarrayGiSTOID("pg_opclass", "opcmethod=783 AND opcnamespace='"+schema+"'::regnamespace AND opcname='"+class+"'")
}

func intarrayGiSTFamilyOID(schema, family string) string {
	return intarrayGiSTOID("pg_opfamily", "opfmethod=783 AND opfnamespace='"+schema+"'::regnamespace AND opfname='"+family+"'")
}

func intarrayGiSTGraph(run func(fixture.Step), schema, owner string) {
	const ext = "(SELECT oid FROM pg_catalog.pg_extension WHERE extname='intarray')"
	ns := "'" + schema + "'::regnamespace::oid"
	keyType := "'" + schema + ".intbig_gkey'::regtype::oid"
	queryType := "'" + schema + ".query_int'::regtype::oid"
	run(fixture.Select(`SELECT e.extversion,n.nspname,r.rolname,e.extrelocatable FROM pg_catalog.pg_extension e
		JOIN pg_catalog.pg_namespace n ON n.oid=e.extnamespace JOIN pg_catalog.pg_roles r ON r.oid=e.extowner WHERE e.oid=`+ext,
		[]string{"extversion", "nspname", "rolname", "extrelocatable"}, []string{"TEXT", "NAME", "NAME", "BOOL"},
		[][]any{{"1.5", schema, owner, true}}))
	run(fixture.Select(`SELECT f.opfname,f.opfmethod::integer AS method,f.oid>0 AS allocated,r.rolname
		FROM pg_catalog.pg_opfamily f JOIN pg_catalog.pg_roles r ON r.oid=f.opfowner
		WHERE f.opfnamespace=`+ns+` AND f.opfmethod=783 ORDER BY f.opfname`,
		[]string{"opfname", "method", "allocated", "rolname"}, []string{"NAME", "INT4", "BOOL", "NAME"},
		[][]any{{"gist__int_ops", int64(783), true, owner}, {"gist__intbig_ops", int64(783), true, owner}}))
	run(fixture.Select(`SELECT c.opcname,c.opcmethod::integer AS method,c.opcintype::integer AS input,c.opcdefault,
		f.opfname,f.opfnamespace=c.opcnamespace AND f.opfmethod=c.opcmethod AS family,
		c.opckeytype=CASE WHEN c.opcdefault THEN 0::oid ELSE `+keyType+` END AS storage_type,
		c.oid>0 AND c.oid<>f.oid AS allocated,r.rolname
		FROM pg_catalog.pg_opclass c JOIN pg_catalog.pg_opfamily f ON f.oid=c.opcfamily
		JOIN pg_catalog.pg_roles r ON r.oid=c.opcowner WHERE c.opcnamespace=`+ns+` AND c.opcmethod=783 ORDER BY c.opcname`,
		[]string{"opcname", "method", "input", "opcdefault", "opfname", "family", "storage_type", "allocated", "rolname"},
		[]string{"NAME", "INT4", "INT4", "BOOL", "NAME", "BOOL", "BOOL", "BOOL", "NAME"},
		[][]any{{"gist__int_ops", int64(783), int64(1007), true, "gist__int_ops", true, true, true, owner},
			{"gist__intbig_ops", int64(783), int64(1007), false, "gist__intbig_ops", true, true, true, owner}}))

	run(fixture.Select(`SELECT d.deptype,d.refobjid=`+ext+` AND d.objsubid=0 AND d.refobjsubid=0 AS member
		FROM pg_catalog.pg_depend d WHERE d.classid=1247 AND d.objid=`+keyType+` AND d.refclassid=3079`,
		[]string{"deptype", "member"}, []string{"CHAR", "BOOL"}, [][]any{{"e", true}}))
	for _, spec := range []struct {
		class, prefix, storage, storageOID string
	}{
		{"gist__int_ops", "g_int_", "integer[]", "1007::oid"},
		{"gist__intbig_ops", "g_intbig_", schema + ".intbig_gkey", keyType},
	} {
		class := intarrayGiSTClassOID(schema, spec.class)
		family := intarrayGiSTFamilyOID(schema, spec.class)
		cols, types := []string{"target", "deptype", "whole", "identity"}, []string{"INT4", "CHAR", "BOOL", "BOOL"}
		const fields = `SELECT refclassid::integer AS target,deptype,objsubid=0 AND refobjsubid=0 AS whole,refobjid=CASE refclassid `
		classEdges := [][]any{{int64(2615), "n", true, true}, {int64(2753), "a", true, true}, {int64(3079), "e", true, true}}
		if spec.storageOID == keyType {
			classEdges = append([][]any{{int64(1247), "n", true, true}}, classEdges...)
		}
		run(fixture.Select(fields+`WHEN 1247 THEN `+keyType+` WHEN 2615 THEN `+ns+` WHEN 2753 THEN `+family+` WHEN 3079 THEN `+ext+` END AS identity
			FROM pg_catalog.pg_depend WHERE classid=2616 AND objid=`+class+` ORDER BY refclassid`, cols, types, classEdges))
		run(fixture.Select(fields+`WHEN 2615 THEN `+ns+` WHEN 3079 THEN `+ext+` END AS identity
			FROM pg_catalog.pg_depend WHERE classid=2753 AND objid=`+family+` ORDER BY refclassid`, cols, types,
			[][]any{{int64(2615), "n", true, true}, {int64(3079), "e", true, true}}))
		intarrayGiSTSearchMembers(run, schema, family, queryType)
		intarrayGiSTSupportMembers(run, schema, family, class, ext, spec.prefix, spec.storage, spec.storageOID, owner)
	}
}

func intarrayGiSTSearchMembers(run func(fixture.Step), schema, family, queryType string) {
	arrayArgs := "integer[],integer[]"
	queryArgs := "integer[]," + schema + ".query_int"
	ops, procs := "CASE a.amopstrategy", "CASE a.amopstrategy"
	var members, edges [][]any
	for _, s := range []struct {
		number            int64
		operator, routine string
	}{
		{3, "'" + schema + ".&&(" + arrayArgs + ")'::regoperator::oid", "'" + schema + "._int_overlap(" + arrayArgs + ")'::regprocedure::oid"},
		{6, "1070::oid", "744::oid"}, // pg_catalog.=(anyarray,anyarray), pg_catalog.array_eq
		{7, "'" + schema + ".@>(" + arrayArgs + ")'::regoperator::oid", "'" + schema + "._int_contains(" + arrayArgs + ")'::regprocedure::oid"},
		{20, "'" + schema + ".@@(" + queryArgs + ")'::regoperator::oid", "'" + schema + ".boolop(" + queryArgs + ")'::regprocedure::oid"},
	} {
		ops += fmt.Sprintf(" WHEN %d THEN %s", s.number, s.operator)
		procs += fmt.Sprintf(" WHEN %d THEN %s", s.number, s.routine)
		members = append(members, []any{s.number, "s", int64(783), true, true, int64(0), true, true, true})
		if s.number != 6 { // Only the three installed operators are non-pinned.
			edges = append(edges, []any{s.number, int64(2617), "a", true, true})
		}
		edges = append(edges, []any{s.number, int64(2753), "a", true, true})
	}
	from := " FROM (SELECT * FROM pg_catalog.pg_amop WHERE amopfamily=" + family + ") a"
	// Exact row set: the old strategies 8, 13 and 14 and the scalar converse never appear.
	run(fixture.Select(`SELECT a.amopstrategy,a.amoppurpose,a.amopmethod::integer AS method,
		a.amoplefttype=CASE a.amopstrategy WHEN 6 THEN 2277::oid ELSE 1007::oid END AS lhs,
		a.amoprighttype=CASE a.amopstrategy WHEN 6 THEN 2277::oid WHEN 20 THEN `+queryType+` ELSE 1007::oid END AS rhs,
		a.amopsortfamily::integer AS sort_family,a.amopopr=`+ops+` END AS operator_identity,
		o.oprcode::oid=`+procs+` END AS procedure_identity,
		o.oprleft=a.amoplefttype AND o.oprright=a.amoprighttype AND o.oprresult=16 AS signature`+from+`
		LEFT JOIN pg_catalog.pg_operator o ON o.oid=a.amopopr ORDER BY a.amopstrategy`,
		[]string{"amopstrategy", "amoppurpose", "method", "lhs", "rhs", "sort_family", "operator_identity", "procedure_identity", "signature"},
		[]string{"INT2", "CHAR", "INT4", "BOOL", "BOOL", "INT4", "BOOL", "BOOL", "BOOL"}, members))
	run(fixture.Select(`SELECT a.amopstrategy,d.refclassid::integer AS target,d.deptype,d.objsubid=0 AND d.refobjsubid=0 AS whole,
		d.refobjid=CASE d.refclassid WHEN 2617 THEN a.amopopr WHEN 2753 THEN a.amopfamily END AS identity`+from+`
		JOIN (SELECT * FROM pg_catalog.pg_depend WHERE classid=2602) d ON d.objid=a.oid ORDER BY a.amopstrategy,d.refclassid`,
		[]string{"amopstrategy", "target", "deptype", "whole", "identity"}, []string{"INT2", "INT4", "CHAR", "BOOL", "BOOL"}, edges))
}

func intarrayGiSTSupportMembers(run func(fixture.Step), schema, family, class, ext, prefix, storage, storageOID, owner string) {
	procedure, result := "CASE a.amprocnum", "CASE a.amprocnum"
	var members, edges, ownership [][]any
	for _, s := range []struct {
		number, nargs         int64
		suffix, args, returns string
		hard                  bool
	}{
		{1, 5, "consistent", "internal,integer[],smallint,oid,internal", "16::oid", true},
		{2, 2, "union", "internal,internal", storageOID, true},
		{3, 1, "compress", "internal", "2281::oid", false},
		{4, 1, "decompress", "internal", "2281::oid", false},
		{5, 3, "penalty", "internal,internal,internal", "2281::oid", true},
		{6, 2, "picksplit", "internal,internal", "2281::oid", true},
		{7, 3, "same", storage + "," + storage + ",internal", "2281::oid", true},
		{10, 1, "options", "internal", "2278::oid", false},
	} {
		name := prefix + s.suffix
		procedure += fmt.Sprintf(" WHEN %d THEN '%s.%s(%s)'::regprocedure::oid", s.number, schema, name, s.args)
		result += fmt.Sprintf(" WHEN %d THEN %s", s.number, s.returns)
		members = append(members, []any{s.number, int64(1007), int64(1007), true, name, s.nargs, true, "f", false, s.number != 10, "i", "s", true, name, "$libdir/_int", schema, owner})
		if s.hard {
			edges = append(edges, []any{s.number, int64(1255), "n", true, true}, []any{s.number, int64(2616), "i", true, true})
		} else {
			edges = append(edges, []any{s.number, int64(1255), "a", true, true}, []any{s.number, int64(2753), "a", true, true})
		}
		ownership = append(ownership, []any{s.number, "e", true})
	}
	from := " FROM (SELECT * FROM pg_catalog.pg_amproc WHERE amprocfamily=" + family + ") a"
	// regprocedure equality checks the whole ordered argument vector, not just its length.
	run(fixture.Select(`SELECT a.amprocnum,a.amproclefttype::integer AS lhs,a.amprocrighttype::integer AS rhs,
		p.oid=`+procedure+` END AS procedure_identity,p.proname,p.pronargs,p.prorettype=`+result+` END AS result_identity,
		p.prokind,p.proretset,p.proisstrict,p.provolatile,p.proparallel,p.prolang=13::oid AS c_language,p.prosrc,p.probin,n.nspname,r.rolname`+from+`
		LEFT JOIN pg_catalog.pg_proc p ON p.oid=a.amproc::oid LEFT JOIN pg_catalog.pg_namespace n ON n.oid=p.pronamespace
		LEFT JOIN pg_catalog.pg_roles r ON r.oid=p.proowner ORDER BY a.amprocnum`,
		[]string{"amprocnum", "lhs", "rhs", "procedure_identity", "proname", "pronargs", "result_identity", "prokind", "proretset", "proisstrict", "provolatile", "proparallel", "c_language", "prosrc", "probin", "nspname", "rolname"},
		[]string{"INT2", "INT4", "INT4", "BOOL", "NAME", "INT2", "BOOL", "CHAR", "BOOL", "BOOL", "CHAR", "CHAR", "BOOL", "TEXT", "TEXT", "NAME", "NAME"}, members))
	run(fixture.Select(`SELECT a.amprocnum,d.refclassid::integer AS target,d.deptype,d.objsubid=0 AND d.refobjsubid=0 AS whole,
		d.refobjid=CASE d.refclassid WHEN 1255 THEN a.amproc::oid WHEN 2616 THEN `+class+` WHEN 2753 THEN a.amprocfamily END AS identity`+from+`
		JOIN (SELECT * FROM pg_catalog.pg_depend WHERE classid=2603) d ON d.objid=a.oid ORDER BY a.amprocnum,d.refclassid`,
		[]string{"amprocnum", "target", "deptype", "whole", "identity"}, []string{"INT2", "INT4", "CHAR", "BOOL", "BOOL"}, edges))
	run(fixture.Select(`SELECT a.amprocnum,d.deptype,d.refobjid=`+ext+` AND d.objsubid=0 AND d.refobjsubid=0 AS member`+from+`
		JOIN (SELECT * FROM pg_catalog.pg_depend WHERE classid=1255 AND refclassid=3079) d ON d.objid=a.amproc::oid ORDER BY a.amprocnum`,
		[]string{"amprocnum", "deptype", "member"}, []string{"INT2", "CHAR", "BOOL"}, ownership))
}

func intarrayGiSTIndexProjection(run func(fixture.Step), schema, table, index, class string, options any) {
	indexOID := "'public." + index + "'::regclass::oid"
	classOID := intarrayGiSTClassOID(schema, class)
	key, storage := "1007::oid", "x"
	if class == "gist__intbig_ops" {
		key, storage = "'"+schema+".intbig_gkey'::regtype::oid", "p"
	}
	run(fixture.Select(`SELECT r.relam::integer AS method,i.indclass[0]=`+classOID+` AS class_identity,
		i.indrelid='public.`+table+`'::regclass::oid AS table_identity,i.indnkeyatts,i.indnatts,
		a.attname,a.atttypid=`+key+` AS key_type,a.attlen,a.attalign,a.attstorage,a.attoptions::text AS options,
		pg_index_column_has_property(r.oid,1,'returnable') AS returnable,
		pg_index_column_has_property(r.oid,1,'distance_orderable') AS distance,
		pg_index_column_has_property(r.oid,1,'orderable') AS orderable
		FROM pg_catalog.pg_index i JOIN pg_catalog.pg_class r ON r.oid=i.indexrelid
		JOIN pg_catalog.pg_attribute a ON a.attrelid=r.oid AND a.attnum=1 WHERE r.oid=`+indexOID,
		[]string{"method", "class_identity", "table_identity", "indnkeyatts", "indnatts", "attname", "key_type", "attlen", "attalign", "attstorage", "options", "returnable", "distance", "orderable"},
		[]string{"INT4", "BOOL", "BOOL", "INT2", "INT2", "NAME", "BOOL", "INT2", "CHAR", "CHAR", "TEXT", "BOOL", "BOOL", "BOOL"},
		[][]any{{int64(783), true, true, int64(1), int64(1), "a", true, int64(-1), "i", storage, options, false, false, false}}))
	run(fixture.Select(`SELECT deptype,refobjid=`+classOID+` AND objsubid=0 AND refobjsubid=0 AS class_identity
		FROM pg_catalog.pg_depend WHERE classid=1259 AND objid=`+indexOID+` AND refclassid=2616`,
		[]string{"deptype", "class_identity"}, []string{"CHAR", "BOOL"}, [][]any{{"n", true}}))
}

func intarrayGiSTDefinition(run func(fixture.Step), table, index, key string) {
	oid := "'public." + index + "'::regclass::oid"
	run(fixture.Select("SELECT pg_get_indexdef("+oid+") AS definition,pg_get_indexdef("+oid+",1,false) AS ordinal",
		[]string{"definition", "ordinal"}, []string{"TEXT", "TEXT"}, [][]any{{"CREATE INDEX " + index + " ON public." + table + " USING gist (" + key + ")", "a"}}))
}

func TestReferenceIntarrayGiSTCatalog(t *testing.T) {
	const original, moved, table = "ia_gist_catalog", "ia_gist_catalog_moved", "ia_gist_catalog_values"
	fixture.SchemaReferenceCleanup(t, original, moved)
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
			run(fixture.Exec("SET search_path TO pg_catalog,public", 0))
			run(fixture.Exec("CREATE TABLE public."+table+"(id integer NOT NULL,a integer[])", 0))
			run(fixture.Exec("INSERT INTO public."+table+" VALUES (1,'{2,1,2}'),(2,NULL)", 2))
			const indexDDL = " ON public." + table + " USING gist "
			want := fixture.ControlsReferenceDiagnostic("42704", `data type integer[] has no default operator class for access method "gist"`)
			want.Hint = "You must specify an operator class for the index or define a default operator class for the data type."
			both(fixture.ErrorDiagnostic("CREATE INDEX ia_gist_bare_i"+indexDDL+"(a)", want))
			intarrayGiSTInstallSchema(run, original)
			intarrayGiSTGraph(both, original, intarrayGiSTOwner(b))
			both(fixture.ErrorDiagnostic("CREATE INDEX ia_gist_big_i"+indexDDL+"(a gist__intbig_ops)",
				fixture.ControlsReferenceDiagnostic("42704", `operator class "gist__intbig_ops" does not exist for access method "gist"`)))
			both(fixture.ErrorDiagnostic("CREATE INDEX ia_gist_bad_i"+indexDDL+"(id "+original+".gist__intbig_ops)",
				fixture.ControlsReferenceDiagnostic("42804", `operator class "ia_gist_catalog.gist__intbig_ops" does not accept data type integer`)))
			for _, ddl := range []string{
				"ia_gist_bare_i" + indexDDL + "(a)",
				"ia_gist_default_i" + indexDDL + "(a " + original + ".gist__int_ops)",
				"ia_gist_big_i" + indexDDL + "(a " + original + ".gist__intbig_ops(siglen=1))",
				"ia_gist_lexical_i" + indexDDL + "(a " + original + ".gist__int_ops(numranges='1.5'))",
			} {
				run(fixture.Prepared(fixture.Exec("CREATE INDEX "+ddl, 0)))
			}
			for _, name := range []string{"ia_gist_bare_i", "ia_gist_default_i"} {
				intarrayGiSTIndexProjection(both, original, table, name, "gist__int_ops", nil)
				intarrayGiSTDefinition(both, table, name, "a")
			}
			intarrayGiSTDefinition(both, table, "ia_gist_big_i", "a "+original+".gist__intbig_ops (siglen='1')")
			intarrayGiSTDefinition(both, table, "ia_gist_lexical_i", "a "+original+".gist__int_ops (numranges='1.5')")
			intarrayGiSTIndexProjection(both, original, table, "ia_gist_big_i", "gist__intbig_ops", "{siglen=1}")
			intarrayGiSTIndexProjection(both, original, table, "ia_gist_lexical_i", "gist__int_ops", "{numranges=1.5}")

			run(fixture.Exec("SET search_path TO "+original+",public", 0))
			run(fixture.Prepared(fixture.Exec("CREATE INDEX ia_gist_visible_i"+indexDDL+"(a gist__intbig_ops)", 0)))
			intarrayGiSTIndexProjection(both, original, table, "ia_gist_visible_i", "gist__intbig_ops", nil)
			intarrayGiSTDefinition(both, table, "ia_gist_visible_i", "a gist__intbig_ops")
			intarrayGiSTDefinition(both, table, "ia_gist_big_i", "a gist__intbig_ops (siglen='1')")
			before := intarrayGiSTControlIDs(t, p, c, original, "ia_gist_lexical_i", "ia_gist_big_i")
			run(fixture.Exec("CREATE SCHEMA "+moved, 0))
			run(fixture.Exec("ALTER EXTENSION intarray SET SCHEMA "+moved, 0))
			if after := intarrayGiSTControlIDs(t, p, c, moved, "ia_gist_lexical_i", "ia_gist_big_i"); !reflect.DeepEqual(after, before) {
				t.Fatalf("relocation changed class, family, storage or index identities: %v -> %v", before, after)
			}
			intarrayGiSTIndexProjection(both, moved, table, "ia_gist_visible_i", "gist__intbig_ops", nil)
			intarrayGiSTDefinition(both, table, "ia_gist_visible_i", "a "+moved+".gist__intbig_ops")
			intarrayGiSTDefinition(both, table, "ia_gist_lexical_i", "a "+moved+".gist__int_ops (numranges='1.5')")
			run(fixture.Exec("SET search_path TO "+moved+",public", 0))
			intarrayGiSTDefinition(both, table, "ia_gist_big_i", "a gist__intbig_ops (siglen='1')")
		})
	}
}
