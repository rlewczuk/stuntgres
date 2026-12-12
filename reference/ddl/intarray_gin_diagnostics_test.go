package reference_test

import (
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

const intarrayGINR1Create = `CREATE EXTENSION intarray WITH SCHEMA public`

// The creation failure reports the original 1.2 script statement, not the
// upgraded catalog graph. Preserve its tabs and the subsequently retired aliases.
const intarrayGINR1ClassContext = `SQL statement "CREATE OPERATOR CLASS gin__int_ops
FOR TYPE _int4 USING gin
AS
	OPERATOR	3	&&,
	OPERATOR	6	= (anyarray, anyarray),
	OPERATOR	7	@>,
	OPERATOR	8	<@,
	OPERATOR	13	@,
	OPERATOR	14	~,
	OPERATOR	20	@@ (_int4, query_int),
	FUNCTION	1	btint4cmp (int4, int4),
	FUNCTION	2	ginarrayextract (anyarray, internal, internal),
	FUNCTION	3	ginint4_queryextract (_int4, internal, int2, internal, internal, internal, internal),
	FUNCTION	4	ginint4_consistent (internal, int2, _int4, int4, internal, internal, internal, internal),
	STORAGE		int4"
extension script file "intarray--1.2.sql", near line 506`

func TestReferenceIntarrayGINDiagnostics(t *testing.T) {
	intarrayGINR1Backends(t, func(s intarrayGINR1Session) {
		s.ginIndexAdmissionAndRetirement()
		s.ginClassCollision()
		s.ginHelperCollision("ginint4_queryextract", "integer[],internal,smallint,internal,internal,internal,internal",
			`SQL statement "CREATE FUNCTION ginint4_queryextract(_int4, internal, int2, internal, internal, internal, internal)
RETURNS internal
AS '$libdir/_int'
LANGUAGE C IMMUTABLE STRICT PARALLEL SAFE"
extension script file "intarray--1.2.sql", near line 496`)
		s.ginHelperCollision("ginint4_consistent", "internal,smallint,integer[],integer,internal,internal,internal,internal",
			`SQL statement "CREATE FUNCTION ginint4_consistent(internal, int2, _int4, int4, internal, internal, internal, internal)
RETURNS bool
AS '$libdir/_int'
LANGUAGE C IMMUTABLE STRICT PARALLEL SAFE"
extension script file "intarray--1.2.sql", near line 501`)
	})
}

func (s intarrayGINR1Session) ginIndexAdmissionAndRetirement() {
	s.t.Helper()
	s.run(fixture.Exec("CREATE OPERATOR FAMILY public.gin__int_ops USING gin", 0))
	family := s.oid(intarrayGINR1Family, "public")
	s.run(fixture.Exec(intarrayGINR1Create, 0))
	class := s.oid(intarrayGINR1Class, "public")
	s.run(fixture.Exec("CREATE TABLE public.gin_aux(id integer,a integer[],n integer)", 0))
	s.run(fixture.Exec("INSERT INTO public.gin_aux VALUES (1,'{2,2}',2),(2,'{}',0)", 2))
	s.run(fixture.Exec("CREATE INDEX gin_aux_plain ON public.gin_aux USING gin (a)", 0))
	plain := s.oid(`SELECT 'public.gin_aux_plain'::regclass::oid::bigint`)

	perKey := fixture.ControlsReferenceDiagnostic("22023", "operator class public.gin__int_ops has no options")
	badLimit := fixture.ControlsReferenceDiagnostic("22023", `value 63 out of bounds for option "gin_pending_list_limit"`)
	badLimit.Detail = `Valid values are between "64" and "2147483647".`
	badType := fixture.ControlsReferenceDiagnostic("42804", `operator class "public.gin__int_ops" does not accept data type integer`)
	badMethod := fixture.ControlsReferenceDiagnostic("42704", `operator class "public.gin__int_ops" does not exist for access method "gist"`)
	for _, step := range []fixture.Step{
		fixture.ErrorDiagnostic(`CREATE INDEX gin_aux_bad ON public.gin_aux USING gin (a public.gin__int_ops(fastupdate=off))`, perKey),
		fixture.ErrorDiagnostic(`CREATE INDEX gin_aux_bad ON public.gin_aux USING gin (a public.gin__int_ops) WITH (fastupdate=off,gin_pending_list_limit=63)`, badLimit),
		fixture.ErrorDiagnostic(`CREATE INDEX gin_aux_bad ON public.gin_aux USING gin (n public.gin__int_ops)`, badType),
		fixture.ErrorDiagnostic(`CREATE INDEX gin_aux_bad ON public.gin_aux USING gist (a public.gin__int_ops)`, badMethod),
	} {
		s.both(step)
		s.ginAuxRowsAndPlainIndex(plain)
		s.count(`SELECT count(*) FROM pg_class WHERE relnamespace='public'::regnamespace AND relname='gin_aux_bad'`, 0)
	}
	badCall := fixture.ControlsReferenceDiagnostic("42883", "function ginint4_queryextract(integer[], unknown, unknown, unknown, unknown, unknown, unknown) does not exist")
	badCall.Position = "8"
	badCall.Hint = "No function matches the given name and argument types. You might need to add explicit type casts."
	s.both(fixture.ErrorDiagnostic(`SELECT ginint4_queryextract(NULL::integer[],NULL,NULL,NULL,NULL,NULL,NULL)`, badCall))
	s.ginAuxRowsAndPlainIndex(plain)

	s.run(fixture.Prepared(fixture.Exec(`CREATE INDEX gin_aux_bad ON public.gin_aux USING gin (a public.gin__int_ops) WITH (fastupdate=off,gin_pending_list_limit=64)`, 0)))
	dependent := s.oid(`SELECT 'public.gin_aux_bad'::regclass::oid::bigint`)
	restrict := fixture.ControlsReferenceDiagnostic("2BP01", "cannot drop extension intarray because other objects depend on it")
	restrict.Detail = "index gin_aux_bad depends on operator class gin__int_ops for access method gin"
	restrict.Hint = "Use DROP ... CASCADE to drop the dependent objects too."
	s.both(fixture.ErrorDiagnostic(`DROP EXTENSION intarray`, restrict))
	s.both(fixture.Select(`SELECT i.indclass[0]::bigint AS class_oid,i.indisvalid,pg_get_indexdef(i.indexrelid) AS definition
FROM pg_index i WHERE i.indexrelid=$1::oid`,
		[]string{"class_oid", "indisvalid", "definition"}, []string{"INT8", "BOOL", "TEXT"},
		[][]any{{class, true, "CREATE INDEX gin_aux_bad ON public.gin_aux USING gin (a gin__int_ops) WITH (fastupdate=off, gin_pending_list_limit='64')"}}, dependent))
	s.ginAuxRowsAndPlainIndex(plain)

	equality := s.oid(`SELECT oid::bigint FROM pg_amop WHERE amopfamily=$1::oid AND amopstrategy=6`, family)
	comparator := s.oid(`SELECT oid::bigint FROM pg_amproc WHERE amprocfamily=$1::oid AND amprocnum=1`, family)
	s.run(fixture.Exec("DROP EXTENSION intarray CASCADE", 0))
	s.ginUnpublished(0, 1, 0)
	s.ginAuxRowsAndPlainIndex(plain)
	s.count(`SELECT count(*) FROM pg_class WHERE relnamespace='public'::regnamespace AND relname='gin_aux_bad'`, 0)
	s.count(`SELECT count(*) FROM pg_depend WHERE classid='pg_class'::regclass AND objid=$1::oid`, 0, dependent)
	s.ginReusedRemainder(family, equality, comparator)

	// The surviving pinned members make a second install conflict, not a
	// successful no-op or a generic duplicate without catalog object fields.
	duplicate := fixture.ControlsReferenceDiagnostic("23505", `duplicate key value violates unique constraint "pg_amop_fam_strat_index"`)
	duplicate.Detail = fmt.Sprintf("Key (amopfamily, amoplefttype, amoprighttype, amopstrategy)=(%d, 2277, 2277, 6) already exists.", family)
	duplicate.Context = intarrayGINR1ClassContext
	duplicate.Schema, duplicate.Table, duplicate.Constraint = "pg_catalog", "pg_amop", "pg_amop_fam_strat_index"
	s.both(fixture.ErrorDiagnostic(intarrayGINR1Create, duplicate))
	s.ginUnpublished(0, 1, 0)
	s.ginAuxRowsAndPlainIndex(plain)
	s.ginReusedRemainder(family, equality, comparator)
	s.run(fixture.Exec("DROP OPERATOR FAMILY public.gin__int_ops USING gin", 0))
	s.run(fixture.Exec(intarrayGINR1Create, 0))
	s.ginDomainAdmission()
	s.run(fixture.Exec("DROP EXTENSION intarray", 0))
	s.ginAuxRowsAndPlainIndex(plain)
}

func (s intarrayGINR1Session) ginDomainAdmission() {
	s.t.Helper()
	s.run(fixture.Exec("CREATE DOMAIN public.gin_aux_array AS integer[] CHECK (VALUE IS NOT NULL)", 0))
	s.run(fixture.Exec("CREATE TABLE public.gin_aux_domain(id integer,a public.gin_aux_array)", 0))
	s.run(fixture.Exec("INSERT INTO public.gin_aux_domain VALUES (1,'{2,2}'),(2,'{}')", 2))
	s.run(fixture.Exec("CREATE INDEX gin_aux_domain_i ON public.gin_aux_domain USING gin (a public.gin__int_ops)", 0))
	class := s.oid(intarrayGINR1Class, "public")
	s.both(fixture.Select(`SELECT indclass[0]::bigint AS class_oid FROM pg_index WHERE indexrelid='public.gin_aux_domain_i'::regclass`,
		[]string{"class_oid"}, []string{"INT8"}, [][]any{{class}}))
	s.both(fixture.Select(`SELECT id FROM public.gin_aux_domain WHERE a @@ '!2'::public.query_int ORDER BY id`,
		[]string{"id"}, []string{"INT4"}, [][]any{{int64(2)}}))
	s.run(fixture.Exec("DROP TABLE public.gin_aux_domain", 0))
	s.run(fixture.Exec("DROP DOMAIN public.gin_aux_array", 0))
}

func (s intarrayGINR1Session) ginAuxRowsAndPlainIndex(plain int64) {
	s.t.Helper()
	s.run(fixture.Select(`SELECT id,a::text AS array_text,n FROM public.gin_aux ORDER BY id`,
		[]string{"id", "array_text", "n"}, []string{"INT4", "TEXT", "INT4"}, [][]any{{int64(1), "{2,2}", int64(2)}, {int64(2), "{}", int64(0)}}))
	s.run(fixture.Select(`SELECT r.oid::bigint AS index_oid,c.opcname,n.nspname,i.indisvalid
FROM pg_class r JOIN pg_index i ON i.indexrelid=r.oid JOIN pg_opclass c ON c.oid=i.indclass[0]
JOIN pg_namespace n ON n.oid=c.opcnamespace WHERE r.relnamespace='public'::regnamespace AND r.relname='gin_aux_plain'`,
		[]string{"index_oid", "opcname", "nspname", "indisvalid"}, []string{"INT8", "NAME", "NAME", "BOOL"},
		[][]any{{plain, "array_ops", "pg_catalog", true}}))
}

func (s intarrayGINR1Session) ginReusedRemainder(family, equality, comparator int64) {
	s.t.Helper()
	if live := s.oid(intarrayGINR1Family, "public"); live != family {
		s.t.Fatalf("ordinary family changed identity: got %d, want %d", live, family)
	}
	s.run(fixture.Select(`SELECT oid::bigint AS member_oid,amopstrategy,amoplefttype::bigint AS left_type,
       amoprighttype::bigint AS right_type,amopopr::bigint AS operator_oid FROM pg_amop WHERE amopfamily=$1::oid`,
		[]string{"member_oid", "amopstrategy", "left_type", "right_type", "operator_oid"}, []string{"INT8", "INT2", "INT8", "INT8", "INT8"},
		[][]any{{equality, int64(6), int64(2277), int64(2277), int64(1070)}}, family))
	s.run(fixture.Select(`SELECT oid::bigint AS member_oid,amprocnum,amproclefttype::bigint AS left_type,
       amprocrighttype::bigint AS right_type,amproc::oid::bigint AS procedure_oid FROM pg_amproc WHERE amprocfamily=$1::oid`,
		[]string{"member_oid", "amprocnum", "left_type", "right_type", "procedure_oid"}, []string{"INT8", "INT2", "INT8", "INT8", "INT8"},
		[][]any{{comparator, int64(1), int64(1007), int64(1007), int64(351)}}, family))
}

func (s intarrayGINR1Session) ginClassCollision() {
	s.t.Helper()
	s.run(fixture.Exec("CREATE OPERATOR FAMILY public.gin__int_ops USING gin", 0))
	s.run(fixture.Exec(`CREATE OPERATOR CLASS public.gin__int_ops FOR TYPE integer USING gin FAMILY public.gin__int_ops AS STORAGE integer`, 0))
	family, class := s.oid(intarrayGINR1Family, "public"), s.oid(intarrayGINR1Class, "public")
	d := fixture.ControlsReferenceDiagnostic("42710", `operator class "gin__int_ops" for access method "gin" already exists`)
	d.Context = intarrayGINR1ClassContext
	s.both(fixture.ErrorDiagnostic(intarrayGINR1Create, d))
	s.ginUnpublished(1, 1, 0)
	s.run(fixture.Select(`SELECT oid::bigint AS class_oid,opcfamily::bigint AS family_oid,opcintype::bigint AS input
FROM pg_opclass WHERE oid=$1::oid`, []string{"class_oid", "family_oid", "input"}, []string{"INT8", "INT8", "INT8"},
		[][]any{{class, family, int64(23)}}, class))
	s.count(`SELECT count(*) FROM pg_amop WHERE amopfamily=$1::oid`, 0, family)
	s.count(`SELECT count(*) FROM pg_amproc WHERE amprocfamily=$1::oid`, 0, family)
	s.run(fixture.Exec("DROP OPERATOR CLASS public.gin__int_ops USING gin", 0))
	s.run(fixture.Exec(intarrayGINR1Create, 0))
	s.run(fixture.Exec("DROP EXTENSION intarray", 0))
	s.run(fixture.Exec("DROP OPERATOR FAMILY public.gin__int_ops USING gin", 0))
}

func (s intarrayGINR1Session) ginHelperCollision(name, args, scriptContext string) {
	s.t.Helper()
	s.run(fixture.Exec(intarrayGINR1Create, 0))
	// Detach a genuine released C declaration. Do not install a stand-in or
	// try to execute a routine with internal arguments from scalar SQL.
	signature := "public." + name + "(" + args + ")"
	identity := `SELECT '` + signature + `'::regprocedure::oid::bigint`
	helper := s.oid(identity)
	s.run(fixture.Exec("ALTER EXTENSION intarray DROP FUNCTION "+signature, 0))
	s.run(fixture.Exec("DROP EXTENSION intarray CASCADE", 0))
	s.ginUnpublished(0, 0, 1)
	d := fixture.ControlsReferenceDiagnostic("42723", fmt.Sprintf("function %q already exists with same argument types", name))
	d.Context = scriptContext
	s.both(fixture.ErrorDiagnostic(intarrayGINR1Create, d))
	s.ginUnpublished(0, 0, 1)
	s.run(fixture.Select(`SELECT oid::bigint AS helper_oid,proname,prosrc,probin FROM pg_proc WHERE oid=$1::oid`,
		[]string{"helper_oid", "proname", "prosrc", "probin"}, []string{"INT8", "NAME", "TEXT", "TEXT"},
		[][]any{{helper, name, name, "$libdir/_int"}}, helper))
	if live := s.oid(identity); live != helper {
		s.t.Fatalf("helper signature changed identity: got %d, want %d", live, helper)
	}
	s.run(fixture.Exec("DROP FUNCTION "+signature, 0))
	s.run(fixture.Exec(intarrayGINR1Create, 0))
	s.run(fixture.Exec("DROP EXTENSION intarray", 0))
}

func (s intarrayGINR1Session) ginUnpublished(classes, families, routines int64) {
	s.t.Helper()
	s.count(`SELECT count(*) FROM pg_extension WHERE extname='intarray'`, 0)
	s.count(`SELECT count(*) FROM pg_type WHERE typnamespace='public'::regnamespace AND typname IN ('query_int','_query_int')`, 0)
	s.count(`SELECT count(*) FROM pg_operator WHERE oprnamespace='public'::regnamespace`, 0)
	s.count(`SELECT count(*) FROM pg_opclass WHERE opcnamespace='public'::regnamespace`, classes)
	s.count(`SELECT count(*) FROM pg_opfamily WHERE opfnamespace='public'::regnamespace`, families)
	s.count(`SELECT count(*) FROM pg_proc WHERE pronamespace='public'::regnamespace`, routines)
}
