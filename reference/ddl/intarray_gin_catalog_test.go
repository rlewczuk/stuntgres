package reference_test

import (
	"database/sql"
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

// R1 uses a single SQL body and exact catalog expectations for both providers.
type intarrayGINR1Session struct {
	t    *testing.T
	p    *fixture.Pair
	b    fixture.Backend
	conn *sql.Conn
}

func intarrayGINR1Backends(t *testing.T, body func(intarrayGINR1Session)) {
	t.Helper()
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			conn, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			s := intarrayGINR1Session{t, p, b, conn}
			s.run(fixture.Exec("SET search_path TO public", 0))
			body(s)
		})
	}
}

func (s intarrayGINR1Session) run(step fixture.Step) {
	s.t.Helper()
	fixture.RunStep(s.t, s.p.Ctx, s.conn, s.b.Recorder, step)
}

func (s intarrayGINR1Session) both(step fixture.Step) {
	s.t.Helper()
	s.run(step)
	s.run(fixture.Prepared(step))
}

func (s intarrayGINR1Session) count(query string, want int64, args ...any) {
	s.t.Helper()
	s.run(fixture.Select(query, []string{"count"}, []string{"INT8"}, [][]any{{want}}, args...))
}

func (s intarrayGINR1Session) oid(query string, args ...any) int64 {
	s.t.Helper()
	var id int64
	if err := s.conn.QueryRowContext(s.p.Ctx, query, args...).Scan(&id); err != nil || id <= 0 {
		s.t.Fatalf("catalog identity %q %v returned %d: %v", query, args, id, err)
	}
	return id
}

const (
	intarrayGINR1Family = `SELECT f.oid::bigint FROM pg_opfamily f JOIN pg_namespace n ON n.oid=f.opfnamespace
JOIN pg_am m ON m.oid=f.opfmethod WHERE n.nspname=$1 AND m.amname='gin' AND f.opfname='gin__int_ops'`
	intarrayGINR1Class = `SELECT c.oid::bigint FROM pg_opclass c JOIN pg_namespace n ON n.oid=c.opcnamespace
JOIN pg_am m ON m.oid=c.opcmethod WHERE n.nspname=$1 AND m.amname='gin' AND c.opcname='gin__int_ops'`
	intarrayGINR1QueryType = `SELECT t.oid::bigint FROM pg_type t JOIN pg_namespace n ON n.oid=t.typnamespace
WHERE n.nspname=$1 AND t.typname='query_int'`
	intarrayGINR1IndexClass = `SELECT r.relname,r.oid::bigint AS index_oid,r.relam::bigint AS method_oid,
       i.indclass[0]::bigint AS class_oid,i.indisvalid,pg_get_indexdef(r.oid) AS definition
FROM pg_index i JOIN pg_class r ON r.oid=i.indexrelid
WHERE i.indrelid='public.ia_gin_catalog_rows'::regclass ORDER BY r.relname`
)

type intarrayGINR1Identity struct {
	family, class, queryType, extension int64
}

func (s intarrayGINR1Session) graph(schema string, reusedFamily int64) intarrayGINR1Identity {
	s.t.Helper()
	id := intarrayGINR1Identity{
		family:    s.oid(intarrayGINR1Family, schema),
		class:     s.oid(intarrayGINR1Class, schema),
		queryType: s.oid(intarrayGINR1QueryType, schema),
		extension: s.oid(`SELECT oid::bigint FROM pg_extension WHERE extname='intarray'`),
	}
	if id.family == id.class || id.queryType == id.class || id.queryType == id.family {
		s.t.Fatalf("class, family and query type must be distinct: %+v", id)
	}
	if reusedFamily != 0 && reusedFamily != id.family {
		s.t.Fatalf("installation replaced the preexisting family: got %d, want %d", id.family, reusedFamily)
	}
	fresh := reusedFamily == 0
	s.both(fixture.Select(`SELECT c.opcname,f.opfname,c.opcmethod::bigint AS class_method,f.opfmethod::bigint AS family_method,
       c.opcintype::bigint AS input,c.opckeytype::bigint AS storage,c.opcdefault,n.nspname,
       c.opcnamespace=e.extnamespace AND f.opfnamespace=e.extnamespace AS installed_schema,
       c.opcowner=e.extowner AS class_owner,f.opfowner=e.extowner AS family_owner,
       e.extversion,e.extrelocatable
FROM pg_opclass c JOIN pg_opfamily f ON f.oid=c.opcfamily JOIN pg_namespace n ON n.oid=c.opcnamespace
JOIN pg_extension e ON e.oid=$3::oid WHERE c.oid=$1::oid AND f.oid=$2::oid`,
		[]string{"opcname", "opfname", "class_method", "family_method", "input", "storage", "opcdefault", "nspname", "installed_schema", "class_owner", "family_owner", "extversion", "extrelocatable"},
		[]string{"NAME", "NAME", "INT8", "INT8", "INT8", "INT8", "BOOL", "NAME", "BOOL", "BOOL", "BOOL", "TEXT", "BOOL"},
		[][]any{{"gin__int_ops", "gin__int_ops", int64(2742), int64(2742), int64(1007), int64(23), false, schema, true, true, fresh, "1.5", true}},
		id.class, id.family, id.extension))
	s.count(`SELECT count(*) FROM pg_opclass c JOIN pg_am m ON m.oid=c.opcmethod
WHERE c.opcnamespace=$1::regnamespace AND c.opcname='gin__int_ops' AND m.amname='gist'`, 0, schema)

	s.ginSearchGraph(id, schema)
	s.ginSupportGraph(id, schema)
	s.ginDeclarationEdges(id, fresh)
	return id
}

func (s intarrayGINR1Session) ginSearchGraph(id intarrayGINR1Identity, schema string) {
	s.t.Helper()
	s.both(fixture.Select(`SELECT a.amopstrategy,a.amoppurpose,a.amoplefttype::bigint AS left_type,a.amoprighttype::bigint AS right_type,
       a.amopmethod::bigint AS method_oid,a.amopsortfamily::bigint AS sort_family,o.oprname,n.nspname AS operator_schema,
       CASE WHEN n.nspname='pg_catalog' THEN o.oid::bigint ELSE 0::bigint END AS builtin_oid,
       a.amoplefttype=o.oprleft AND a.amoprighttype=o.oprright AND o.oprresult=16 AS operator_signature,
       p.proname,pn.nspname AS backer_schema,p.proargtypes::text AS backer_args,p.prorettype=16 AS backer_returns_bool,
       COALESCE(od.refobjid=$2::oid AND od.objsubid=0 AND od.refobjsubid=0,false) AS operator_member,
       COALESCE(pd.refobjid=$2::oid AND pd.objsubid=0 AND pd.refobjsubid=0,false) AS backer_member
FROM pg_amop a JOIN pg_operator o ON o.oid=a.amopopr JOIN pg_namespace n ON n.oid=o.oprnamespace
JOIN pg_proc p ON p.oid=o.oprcode::oid JOIN pg_namespace pn ON pn.oid=p.pronamespace
LEFT JOIN pg_depend od ON od.classid='pg_operator'::regclass AND od.objid=o.oid AND od.refclassid='pg_extension'::regclass AND od.deptype='e'
LEFT JOIN pg_depend pd ON pd.classid='pg_proc'::regclass AND pd.objid=p.oid AND pd.refclassid='pg_extension'::regclass AND pd.deptype='e'
WHERE a.amopfamily=$1::oid ORDER BY a.amopstrategy`,
		[]string{"amopstrategy", "amoppurpose", "left_type", "right_type", "method_oid", "sort_family", "oprname", "operator_schema", "builtin_oid", "operator_signature", "proname", "backer_schema", "backer_args", "backer_returns_bool", "operator_member", "backer_member"},
		[]string{"INT2", "CHAR", "INT8", "INT8", "INT8", "INT8", "NAME", "NAME", "INT8", "BOOL", "NAME", "NAME", "TEXT", "BOOL", "BOOL", "BOOL"},
		[][]any{
			{int64(3), "s", int64(1007), int64(1007), int64(2742), int64(0), "&&", schema, int64(0), true, "_int_overlap", schema, "1007 1007", true, true, true},
			{int64(6), "s", int64(2277), int64(2277), int64(2742), int64(0), "=", "pg_catalog", int64(1070), true, "array_eq", "pg_catalog", "2277 2277", true, false, false},
			{int64(7), "s", int64(1007), int64(1007), int64(2742), int64(0), "@>", schema, int64(0), true, "_int_contains", schema, "1007 1007", true, true, true},
			{int64(8), "s", int64(1007), int64(1007), int64(2742), int64(0), "<@", schema, int64(0), true, "_int_contained", schema, "1007 1007", true, true, true},
			{int64(20), "s", int64(1007), id.queryType, int64(2742), int64(0), "@@", schema, int64(0), true, "boolop", schema, fmt.Sprintf("1007 %d", id.queryType), true, true, true},
		}, id.family, id.extension))

	// No amop row belongs internally to the class or directly to the extension.
	// Pinned core equality has no operator edge; the other four do.
	s.run(fixture.Select(`SELECT a.amopstrategy,r.relname,d.deptype,d.objsubid,d.refobjsubid,
       CASE WHEN r.relname='pg_opfamily' THEN d.refobjid=a.amopfamily
            WHEN r.relname='pg_operator' THEN d.refobjid=a.amopopr ELSE false END AS linked
FROM pg_amop a JOIN pg_depend d ON d.classid='pg_amop'::regclass AND d.objid=a.oid
JOIN pg_class r ON r.oid=d.refclassid WHERE a.amopfamily=$1::oid ORDER BY a.amopstrategy,r.relname`,
		[]string{"amopstrategy", "relname", "deptype", "objsubid", "refobjsubid", "linked"},
		[]string{"INT2", "NAME", "CHAR", "INT4", "INT4", "BOOL"},
		[][]any{
			{int64(3), "pg_operator", "a", int64(0), int64(0), true}, {int64(3), "pg_opfamily", "a", int64(0), int64(0), true},
			{int64(6), "pg_opfamily", "a", int64(0), int64(0), true},
			{int64(7), "pg_operator", "a", int64(0), int64(0), true}, {int64(7), "pg_opfamily", "a", int64(0), int64(0), true},
			{int64(8), "pg_operator", "a", int64(0), int64(0), true}, {int64(8), "pg_opfamily", "a", int64(0), int64(0), true},
			{int64(20), "pg_operator", "a", int64(0), int64(0), true}, {int64(20), "pg_opfamily", "a", int64(0), int64(0), true},
		}, id.family))
}

func (s intarrayGINR1Session) ginSupportGraph(id intarrayGINR1Identity, schema string) {
	s.t.Helper()
	s.both(fixture.Select(`SELECT a.amprocnum,a.amproclefttype::bigint AS left_type,a.amprocrighttype::bigint AS right_type,
       p.proname,p.proargtypes::text AS args,p.prorettype::bigint AS return_type,n.nspname,
       CASE WHEN n.nspname='pg_catalog' THEN p.oid::bigint ELSE 0::bigint END AS builtin_oid
FROM pg_amproc a JOIN pg_proc p ON p.oid=a.amproc::oid JOIN pg_namespace n ON n.oid=p.pronamespace
WHERE a.amprocfamily=$1::oid ORDER BY a.amprocnum`,
		[]string{"amprocnum", "left_type", "right_type", "proname", "args", "return_type", "nspname", "builtin_oid"},
		[]string{"INT2", "INT8", "INT8", "NAME", "TEXT", "INT8", "NAME", "INT8"},
		[][]any{
			{int64(1), int64(1007), int64(1007), "btint4cmp", "23 23", int64(23), "pg_catalog", int64(351)},
			{int64(2), int64(1007), int64(1007), "ginarrayextract", "2277 2281 2281", int64(2281), "pg_catalog", int64(2743)},
			{int64(3), int64(1007), int64(1007), "ginint4_queryextract", "1007 2281 21 2281 2281 2281 2281", int64(2281), schema, int64(0)},
			{int64(4), int64(1007), int64(1007), "ginint4_consistent", "2281 21 1007 23 2281 2281 2281 2281", int64(16), schema, int64(0)},
		}, id.family))
	s.both(fixture.Select(`SELECT a.amprocnum,p.pronargs,l.lanname,p.prosrc,p.probin,p.prokind,p.proisstrict,p.proretset,
       p.provolatile,p.proparallel,p.procost,p.prorows,p.prosecdef,p.proleakproof,p.proacl::text AS acl,
       p.proowner=e.extowner AS owned,p.pronamespace=e.extnamespace AS located,
       COALESCE(d.refobjid=e.oid AND d.objsubid=0 AND d.refobjsubid=0,false) AS installed
FROM pg_amproc a JOIN pg_proc p ON p.oid=a.amproc::oid JOIN pg_language l ON l.oid=p.prolang
JOIN pg_extension e ON e.oid=$2::oid
LEFT JOIN pg_depend d ON d.classid='pg_proc'::regclass AND d.objid=p.oid AND d.refclassid='pg_extension'::regclass AND d.deptype='e'
WHERE a.amprocfamily=$1::oid AND a.amprocnum IN (3,4) ORDER BY a.amprocnum`,
		[]string{"amprocnum", "pronargs", "lanname", "prosrc", "probin", "prokind", "proisstrict", "proretset", "provolatile", "proparallel", "procost", "prorows", "prosecdef", "proleakproof", "acl", "owned", "located", "installed"},
		[]string{"INT2", "INT2", "NAME", "TEXT", "TEXT", "CHAR", "BOOL", "BOOL", "CHAR", "CHAR", "FLOAT4", "FLOAT4", "BOOL", "BOOL", "TEXT", "BOOL", "BOOL", "BOOL"},
		[][]any{
			{int64(3), int64(7), "c", "ginint4_queryextract", "$libdir/_int", "f", true, false, "i", "s", float64(1), float64(0), false, false, nil, true, true, true},
			{int64(4), int64(8), "c", "ginint4_consistent", "$libdir/_int", "f", true, false, "i", "s", float64(1), float64(0), false, false, nil, true, true, true},
		}, id.family, id.extension))

	// Required extraction slots are class-owned; the comparator and consistent
	// slots are separately family-owned, and the two installed routines have
	// different callable dependency kinds.
	s.run(fixture.Select(`SELECT a.amprocnum,r.relname,d.deptype,d.objsubid,d.refobjsubid,
       CASE WHEN r.relname='pg_opfamily' THEN d.refobjid=a.amprocfamily
            WHEN r.relname='pg_opclass' THEN d.refobjid=$2::oid
            WHEN r.relname='pg_proc' THEN d.refobjid=a.amproc::oid ELSE false END AS linked
FROM pg_amproc a JOIN pg_depend d ON d.classid='pg_amproc'::regclass AND d.objid=a.oid
JOIN pg_class r ON r.oid=d.refclassid WHERE a.amprocfamily=$1::oid ORDER BY a.amprocnum,r.relname`,
		[]string{"amprocnum", "relname", "deptype", "objsubid", "refobjsubid", "linked"},
		[]string{"INT2", "NAME", "CHAR", "INT4", "INT4", "BOOL"},
		[][]any{
			{int64(1), "pg_opfamily", "a", int64(0), int64(0), true},
			{int64(2), "pg_opclass", "i", int64(0), int64(0), true},
			{int64(3), "pg_opclass", "i", int64(0), int64(0), true}, {int64(3), "pg_proc", "n", int64(0), int64(0), true},
			{int64(4), "pg_opfamily", "a", int64(0), int64(0), true}, {int64(4), "pg_proc", "a", int64(0), int64(0), true},
		}, id.family, id.class))
}

func (s intarrayGINR1Session) ginDeclarationEdges(id intarrayGINR1Identity, fresh bool) {
	s.t.Helper()
	s.run(fixture.Select(`SELECT d.refobjid::bigint AS target,d.deptype,d.objsubid,d.refobjsubid FROM pg_depend d
WHERE d.classid='pg_opclass'::regclass AND d.objid=$1::oid AND d.refclassid='pg_opfamily'::regclass`,
		[]string{"target", "deptype", "objsubid", "refobjsubid"}, []string{"INT8", "CHAR", "INT4", "INT4"},
		[][]any{{id.family, "a", int64(0), int64(0)}}, id.class))
	for _, member := range []struct {
		catalog  string
		id       int64
		attached bool
	}{
		{"pg_opclass", id.class, true}, {"pg_opfamily", id.family, fresh}, {"pg_type", id.queryType, true},
	} {
		var rows [][]any
		if member.attached {
			rows = [][]any{{id.extension, "e", int64(0), int64(0)}}
		}
		s.run(fixture.Select(`SELECT d.refobjid::bigint AS target,d.deptype,d.objsubid,d.refobjsubid FROM pg_depend d
WHERE d.classid=$1::regclass AND d.objid=$2::oid AND d.refclassid='pg_extension'::regclass`,
			[]string{"target", "deptype", "objsubid", "refobjsubid"}, []string{"INT8", "CHAR", "INT4", "INT4"}, rows, member.catalog, member.id))
	}
}

func intarrayGINR1IndexStep(plainIndex, explicitIndex, plainClass, explicitClass int64, explicitSpelling string) fixture.Step {
	return fixture.Select(intarrayGINR1IndexClass,
		[]string{"relname", "index_oid", "method_oid", "class_oid", "indisvalid", "definition"}, []string{"NAME", "INT8", "INT8", "INT8", "BOOL", "TEXT"},
		[][]any{
			{"ia_gin_catalog_explicit", explicitIndex, int64(2742), explicitClass, true, "CREATE INDEX ia_gin_catalog_explicit ON public.ia_gin_catalog_rows USING gin (a " + explicitSpelling + ")"},
			{"ia_gin_catalog_plain", plainIndex, int64(2742), plainClass, true, "CREATE INDEX ia_gin_catalog_plain ON public.ia_gin_catalog_rows USING gin (a)"},
		})
}

func TestReferenceIntarrayGINCatalog(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"ia_gin_r1_owner"})
	fixture.SchemaReferenceCleanup(t, "ia_gin_catalog_moved")
	intarrayGINR1Backends(t, func(s intarrayGINR1Session) {
		s.run(fixture.Exec("CREATE SCHEMA ia_gin_catalog_moved", 0))
		s.run(fixture.Exec("CREATE EXTENSION intarray WITH SCHEMA public", 0))
		installed := s.graph("public", 0)
		s.run(fixture.Exec("CREATE TABLE public.ia_gin_catalog_rows(a integer[])", 0))
		s.run(fixture.Exec("INSERT INTO public.ia_gin_catalog_rows VALUES ('{2,2}'),('{}')", 2))
		s.run(fixture.Exec("CREATE INDEX ia_gin_catalog_plain ON public.ia_gin_catalog_rows USING gin (a)", 0))
		s.run(fixture.Exec("CREATE INDEX ia_gin_catalog_explicit ON public.ia_gin_catalog_rows USING gin (a public.gin__int_ops)", 0))
		plainClass := s.oid(`SELECT c.oid::bigint FROM pg_opclass c JOIN pg_am m ON m.oid=c.opcmethod
WHERE c.opcnamespace='pg_catalog'::regnamespace AND c.opcname='array_ops' AND m.amname='gin' AND c.opcdefault`)
		plainIndex := s.oid(`SELECT 'public.ia_gin_catalog_plain'::regclass::oid::bigint`)
		explicitIndex := s.oid(`SELECT 'public.ia_gin_catalog_explicit'::regclass::oid::bigint`)
		if plainClass == installed.class || plainIndex == explicitIndex {
			s.t.Fatal("default and explicit GIN identities were not distinct")
		}
		held := fixture.IdentityHeld(s.t, s.p.Ctx, s.conn, intarrayGINR1IndexClass)
		before := intarrayGINR1IndexStep(plainIndex, explicitIndex, plainClass, installed.class, "gin__int_ops")
		s.both(before)
		fixture.RunStep(s.t, s.p.Ctx, held, s.b.Recorder, before)

		s.run(fixture.Exec("ALTER EXTENSION intarray SET SCHEMA ia_gin_catalog_moved", 0))
		if moved := s.graph("ia_gin_catalog_moved", 0); moved != installed {
			s.t.Fatalf("relocation changed installed identities: got %+v, want %+v", moved, installed)
		}
		s.count(`SELECT count(*) FROM pg_opclass WHERE opcname='gin__int_ops' AND opcnamespace='public'::regnamespace`, 0)
		s.count(`SELECT count(*) FROM pg_opfamily WHERE opfname='gin__int_ops' AND opfnamespace='public'::regnamespace`, 0)
		after := intarrayGINR1IndexStep(plainIndex, explicitIndex, plainClass, installed.class, "ia_gin_catalog_moved.gin__int_ops")
		s.both(after)
		fixture.RunStep(s.t, s.p.Ctx, held, s.b.Recorder, after)
		s.run(fixture.Exec("DROP EXTENSION intarray CASCADE", 0))

		s.run(fixture.Exec("CREATE ROLE ia_gin_r1_owner", 0))
		s.run(fixture.Exec("CREATE OPERATOR FAMILY public.gin__int_ops USING gin", 0))
		s.run(fixture.Exec("ALTER OPERATOR FAMILY public.gin__int_ops USING gin OWNER TO ia_gin_r1_owner", 0))
		family := s.oid(intarrayGINR1Family, "public")
		s.count(`SELECT count(*) FROM pg_amop WHERE amopfamily=$1::oid`, 0, family)
		s.count(`SELECT count(*) FROM pg_amproc WHERE amprocfamily=$1::oid`, 0, family)
		s.run(fixture.Exec("CREATE EXTENSION intarray WITH SCHEMA public", 0))
		s.graph("public", family)
		s.run(fixture.Select(`SELECT r.rolname FROM pg_opfamily f JOIN pg_roles r ON r.oid=f.opfowner WHERE f.oid=$1::oid`,
			[]string{"rolname"}, []string{"NAME"}, [][]any{{"ia_gin_r1_owner"}}, family))
	})
}
