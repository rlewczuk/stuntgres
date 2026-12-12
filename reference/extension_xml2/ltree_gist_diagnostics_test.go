package reference_test

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"stuntgres/reference/fixture"
)

func TestReferenceLtreeGiSTDiagnostics(t *testing.T) {
	fixture.SchemaReferenceCleanup(t, "ltgd", "ltgd_tmp")
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			ltreeGiSTDiagnosticInstall(t, p, c, run)
			run(fixture.Exec("SET search_path TO ltgd,public", 0))
			run(fixture.Exec("CREATE TABLE public.ltgd_data(id integer,path ltgd.ltree)", 0))
			run(fixture.Exec("INSERT INTO public.ltgd_data VALUES(1,'Top.leaf5.Child'),(2,'Top.leaf10.Child'),(3,NULL)", 3))
			ltreeGiSTDiagnosticIndex(t, p, b, c, run)
			ltreeGiSTDiagnosticInput(t, p, b, c, run)
		})
	}
}

func ltreeGiSTDiagnosticRoutes(run func(fixture.Step), s fixture.Step, preparedStage string) {
	s.ErrorStage = "execute"
	run(s)
	s.Prepared, s.ErrorStage = true, preparedStage
	run(s)
}

func ltreeGiSTDiagnosticInstall(t *testing.T, p *fixture.Pair, c *sql.Conn, run func(fixture.Step)) {
	t.Helper()
	run(fixture.Exec("CREATE SCHEMA ltgd", 0))
	run(fixture.Exec("CREATE TYPE ltgd.ltree_gist AS ENUM ('occupied')", 0))
	collider := func() int64 {
		t.Helper()
		var oid int64
		if err := c.QueryRowContext(p.Ctx, "SELECT 'ltgd.ltree_gist'::regtype::bigint").Scan(&oid); err != nil || oid <= 0 {
			t.Fatalf("colliding type identity=%d, err=%v", oid, err)
		}
		return oid
	}
	original := collider()
	const install = "CREATE EXTENSION ltree SCHEMA ltgd"
	// When both ltree_gist_in(cstring) and type ltree_gist occupy the target
	// schema, the released script creates ltree_gist_in first (42723 before 42710).
	run(fixture.Exec("CREATE SCHEMA ltgd_tmp", 0))
	run(fixture.Exec("CREATE EXTENSION citext SCHEMA ltgd_tmp", 0))
	run(fixture.Exec("ALTER EXTENSION citext DROP FUNCTION ltgd_tmp.citextin(cstring)", 0))
	run(fixture.Exec("ALTER FUNCTION ltgd_tmp.citextin(cstring) SET SCHEMA ltgd", 0))
	run(fixture.Exec("ALTER FUNCTION ltgd.citextin(cstring) RENAME TO ltree_gist_in", 0))
	wantInput := fixture.ControlsReferenceDiagnostic("42723", `function "ltree_gist_in" already exists with same argument types`)
	wantInput.Context = "SQL statement \"CREATE FUNCTION ltree_gist_in(cstring)\nRETURNS ltree_gist\nAS '$libdir/ltree'\nLANGUAGE C STRICT IMMUTABLE PARALLEL SAFE\"\nextension script file \"ltree--1.1.sql\", near line 481"
	for _, prepared := range []bool{false, true} {
		s := fixture.ErrorDiagnostic(install, wantInput)
		s.Prepared, s.ErrorStage = prepared, "execute"
		run(s)
		if got := collider(); got != original {
			t.Fatalf("failed CREATE EXTENSION replaced the occupying type: old=%d new=%d", original, got)
		}
		run(fixture.Select("SELECT extname FROM pg_extension WHERE extname='ltree'", []string{"extname"}, []string{"NAME"}, nil))
	}
	run(fixture.Exec("ALTER FUNCTION ltgd.ltree_gist_in(cstring) RENAME TO citextin", 0))
	run(fixture.Exec("ALTER FUNCTION ltgd.citextin(cstring) SET SCHEMA ltgd_tmp", 0))
	run(fixture.Exec("ALTER EXTENSION citext ADD FUNCTION ltgd_tmp.citextin(cstring)", 0))
	run(fixture.Exec("DROP EXTENSION citext", 0))
	run(fixture.Exec("DROP SCHEMA ltgd_tmp", 0))

	want := fixture.ControlsReferenceDiagnostic("42710", `type "ltree_gist" already exists`)
	want.Context = "SQL statement \"CREATE TYPE ltree_gist (\n\tinternallength = -1,\n\tinput = ltree_gist_in,\n\toutput = ltree_gist_out,\n\tstorage = plain\n)\"\nextension script file \"ltree--1.1.sql\", near line 491"
	for _, prepared := range []bool{false, true} {
		s := fixture.ErrorDiagnostic(install, want)
		s.Prepared, s.ErrorStage = prepared, "execute"
		run(s)
		if got := collider(); got != original {
			t.Fatalf("failed CREATE EXTENSION replaced the occupying type: old=%d new=%d", original, got)
		}
		run(fixture.Select("SELECT 'occupied'::ltgd.ltree_gist::text AS value", []string{"value"}, []string{"TEXT"}, [][]any{{"occupied"}}))
		for _, s := range []fixture.Step{
			fixture.Select("SELECT extname FROM pg_extension WHERE extname='ltree'", []string{"extname"}, []string{"NAME"}, nil),
			fixture.Select("SELECT typname FROM pg_type WHERE typnamespace='ltgd'::regnamespace::oid AND typname IN ('ltree','lquery','ltxtquery')", []string{"typname"}, []string{"NAME"}, nil),
			fixture.Select("SELECT proname FROM pg_proc WHERE pronamespace='ltgd'::regnamespace::oid", []string{"proname"}, []string{"NAME"}, nil),
			fixture.Select("SELECT opcname FROM pg_opclass WHERE opcnamespace='ltgd'::regnamespace::oid", []string{"opcname"}, []string{"NAME"}, nil),
		} {
			run(s)
		}
	}
	run(fixture.Exec("DROP TYPE ltgd.ltree_gist", 0))
	run(fixture.Prepared(fixture.Exec(install, 0)))
}

func ltreeGiSTDiagnosticIndex(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, run func(fixture.Step)) {
	t.Helper()
	const index = "INDEX ltgd_bad_i ON public.ltgd_data USING "
	const bounds = `Valid values are between "4" and "2024".`
	noRelation := fixture.Select(`SELECT relname FROM pg_class WHERE relname='ltgd_bad_i' AND relnamespace='public'::regnamespace::oid`,
		[]string{"relname"}, []string{"NAME"}, nil)
	noIndex := fixture.Select(`SELECT count(*) AS indexes FROM pg_index WHERE indrelid='public.ltgd_data'::regclass::oid`,
		[]string{"indexes"}, []string{"INT8"}, [][]any{{int64(0)}})
	check := func(t *testing.T, suffix, code, message, detail string, unique bool) {
		t.Helper()
		q := "/*é*/ CREATE "
		if unique {
			q += "UNIQUE "
		}
		s := fixture.ImplicitError(q+index+suffix, fixture.Diagnostic{Code: code, Message: message, Detail: detail})
		for _, prepared := range []bool{false, true} {
			s.Prepared, s.ErrorStage = prepared, "execute"
			fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
			fixture.RunStep(t, p.Ctx, c, b.Recorder, noRelation)
			fixture.RunStep(t, p.Ctx, c, b.Recorder, noIndex)
		}
	}
	for _, n := range []int{0, 3, 2025} {
		t.Run(fmt.Sprintf("range_%d", n), func(t *testing.T) {
			check(t, fmt.Sprintf("gist(path ltgd.gist_ltree_ops(siglen=%d))", n), "22023", fmt.Sprintf(`value %d out of bounds for option "siglen"`, n), bounds, false)
		})
	}
	for _, n := range []int{5, 6, 2023} {
		t.Run(fmt.Sprintf("alignment_%d", n), func(t *testing.T) {
			check(t, fmt.Sprintf("gist(path ltgd.gist_ltree_ops(siglen=%d))", n), "22023", "siglen value must be a multiple of 4", "", false)
		})
	}
	for _, tc := range []struct {
		name, suffix, code, message string
		unique                      bool
	}{
		{"invalid_integer", "gist(path ltgd.gist_ltree_ops(siglen=abc))", "22023", `invalid value for integer option "siglen": abc`, false},
		{"quoted_leading_zero", "gist(path ltgd.gist_ltree_ops(siglen='0008'))", "22023", `invalid value for integer option "siglen": 0008`, false},
		{"boolean_is_not_integer", "gist(path ltgd.gist_ltree_ops(siglen=true))", "22023", `invalid value for integer option "siglen": true`, false},
		{"duplicate_key_option", "gist(path ltgd.gist_ltree_ops(siglen=4,siglen=8))", "22023", `parameter "siglen" specified more than once`, false},
		{"unknown_key_option", "gist(path ltgd.gist_ltree_ops(siglens=4))", "22023", `unrecognized parameter "siglens"`, false},
		{"relation_option_used_on_key", "gist(path ltgd.gist_ltree_ops(buffering=on))", "22023", `unrecognized parameter "buffering"`, false},
		{"key_option_used_on_relation", "gist(path) WITH (siglen=4)", "22023", `unrecognized parameter "siglen"`, false},
		{"btree_no_key_options", "btree(path ltree_ops(siglen=4))", "22023", "operator class ltgd.ltree_ops has no options", false},
		{"hash_no_key_options", "hash(path ltgd.hash_ltree_ops(siglen=4))", "22023", "operator class ltgd.hash_ltree_ops has no options", false},
		{"wrong_method", "gist(path ltree_ops)", "42704", `operator class "ltree_ops" does not exist for access method "gist"`, false},
		{"wrong_input", "gist(id ltgd.gist_ltree_ops)", "42804", `operator class "ltgd.gist_ltree_ops" does not accept data type integer`, false},
		{"unsupported_unique", "gist(path)", "0A000", `access method "gist" does not support unique indexes`, true},
	} {
		t.Run(tc.name, func(t *testing.T) { check(t, tc.suffix, tc.code, tc.message, "", tc.unique) })
	}

	// A retry uses the same relation and index name, with a valid option at the
	// lower bound; both index catalogs must now expose the new descriptor.
	run(fixture.Prepared(fixture.Exec("CREATE "+index+"gist(path ltgd.gist_ltree_ops(siglen=4))", 0)))
	good := fixture.Select(`SELECT i.indisvalid,a.attoptions::text AS options FROM pg_index i
JOIN pg_attribute a ON a.attrelid=i.indexrelid
WHERE i.indexrelid='public.ltgd_bad_i'::regclass::oid AND i.indrelid='public.ltgd_data'::regclass::oid AND a.attnum=1`,
		[]string{"indisvalid", "options"}, []string{"BOOL", "TEXT"}, [][]any{{true, "{siglen=4}"}})
	run(good)
	run(fixture.Prepared(good))

	// Unquoted decimal integer tokens with leading zeroes normalize to decimal
	// ("8"), distinct from quoted '0008' rejected above.
	run(fixture.Prepared(fixture.Exec("CREATE INDEX ltgd_leading_zero_i ON public.ltgd_data USING gist(path ltgd.gist_ltree_ops(siglen=0008))", 0)))
	leadingZero := fixture.Select(`SELECT i.indisvalid,a.attoptions::text AS options FROM pg_index i
JOIN pg_attribute a ON a.attrelid=i.indexrelid
WHERE i.indexrelid='public.ltgd_leading_zero_i'::regclass::oid AND i.indrelid='public.ltgd_data'::regclass::oid AND a.attnum=1`,
		[]string{"indisvalid", "options"}, []string{"BOOL", "TEXT"}, [][]any{{true, "{siglen=8}"}})
	run(leadingZero)
	run(fixture.Prepared(leadingZero))
}

func ltreeGiSTDiagnosticInput(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, run func(fixture.Step)) {
	t.Helper()
	opaque := fixture.ControlsReferenceDiagnostic("0A000", "cannot accept a value of type ltree_gist")
	badQuery := fixture.ControlsReferenceDiagnostic("42601", "lquery syntax error at character 3")
	badTextQuery := fixture.ControlsReferenceDiagnostic("42601", "modifiers syntax error")
	badArray := fixture.ControlsReferenceDiagnostic("22004", "array must not contain nulls")
	const portal = "unnamed portal parameter $1 = '...'"
	const textQuery = "SELECT id FROM public.ltgd_data WHERE path @ $1::ltgd.ltxtquery ORDER BY id"
	for _, tc := range []struct {
		name, query, preparedStage string
		want                       fixture.Diagnostic
		position, context          string
		args                       []any
	}{
		{"opaque_literal", "/*é*/ SELECT 'foo'::ltgd.ltree_gist", "prepare", opaque, "14", "", nil},
		{"opaque_prefix_qualified", "/*é*/ SELECT ltgd.ltree_gist 'foo'", "prepare", opaque, "30", "", nil},
		{"opaque_prefix_unqualified", "/*é*/ SELECT ltree_gist 'foo'", "prepare", opaque, "25", "", nil},
		{"opaque_array_literal", "/*é*/ SELECT '{foo}'::ltgd.ltree_gist[]", "prepare", opaque, "14", "", nil},
		{"opaque_bound", "SELECT $1::ltgd.ltree_gist", "execute", opaque, "", portal, []any{"foo"}},
		{"opaque_bound_array", "SELECT $1::ltgd.ltree_gist[]", "execute", opaque, "", portal, []any{"{foo}"}},
		{"opaque_runtime_text_cast", "SELECT ($1::text)::ltgd.ltree_gist", "execute", opaque, "", "", []any{"foo"}},
		{"opaque_direct_input", "SELECT ltgd.ltree_gist_in('foo')", "execute", opaque, "", "", nil},
		{"lquery_literal", "/*é*/ SELECT 'a..b'::ltgd.lquery ~ path FROM public.ltgd_data", "prepare", badQuery, "14", "", nil},
		{"ltxtquery_bound", textQuery, "execute", badTextQuery, "", portal, []any{"foo@bar"}},
		{"lquery_array_null_element", "SELECT id FROM public.ltgd_data WHERE path ? '{Top.leaf5.Child,NULL}'::ltgd.lquery[]", "execute", badArray, "", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := tc.want
			want.Position, want.Context = tc.position, tc.context
			s := fixture.ErrorDiagnostic(tc.query, want, tc.args...)
			s.SelectRows = true
			ltreeGiSTDiagnosticRoutes(func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }, s, tc.preparedStage)
		})
	}

	stmt, err := c.PrepareContext(p.Ctx, textQuery)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: textQuery}
	valid := fixture.Select(textQuery, []string{"id"}, []string{"INT4"}, [][]any{{int64(1)}}, "leaf5 & Child")
	fixture.RunStep(t, p.Ctx, held, b.Recorder, valid)
	badTextQuery.Context = portal
	rejected := fixture.ErrorDiagnostic(textQuery, badTextQuery, "foo@bar")
	rejected.SelectRows, rejected.ErrorStage = true, "execute"
	fixture.RunStep(t, p.Ctx, held, b.Recorder, rejected)
	fixture.RunStep(t, p.Ctx, held, b.Recorder, valid)

	strict := fixture.Select(`SELECT ltgd.ltree_gist_in(NULL) IS NULL AS input_is_null,
ltgd.ltree_gist_out(NULL::ltgd.ltree_gist) IS NULL AS output_is_null`,
		[]string{"input_is_null", "output_is_null"}, []string{"BOOL", "BOOL"}, [][]any{{true, true}})
	run(strict)
	run(fixture.Prepared(strict))

	run(fixture.Exec("CREATE TABLE public.ltgd_storage(id integer,k ltgd.ltree_gist)", 0))
	run(fixture.Exec("INSERT INTO public.ltgd_storage VALUES(0,NULL)", 1))
	const insert = "/*é*/ INSERT INTO public.ltgd_storage VALUES(1,NULL),(2,'foo')"
	opaque.Position = fixture.Position(utf8.RuneCountInString(insert[:strings.Index(insert, "'foo'")]) + 1)
	for _, prepared := range []bool{false, true} {
		s := fixture.ErrorDiagnostic(insert, opaque)
		s.Prepared, s.ErrorStage = prepared, "execute"
		if prepared {
			s.ErrorStage = "prepare"
		}
		run(s)
		run(fixture.Select("SELECT id FROM public.ltgd_storage ORDER BY id", []string{"id"}, []string{"INT4"}, [][]any{{int64(0)}}))
	}
	run(fixture.Prepared(fixture.Exec("INSERT INTO public.ltgd_storage VALUES(1,NULL),(2,NULL)", 2)))
	run(fixture.Select("SELECT id FROM public.ltgd_storage WHERE k IS NULL ORDER BY id", []string{"id"}, []string{"INT4"}, [][]any{{int64(0)}, {int64(1)}, {int64(2)}}))
}
