package reference_test

import (
	"database/sql"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// maintenanceOwner is a superuser session with captured notices. The tables and
// functions of its scenario belong to mo_owner, who wants to run code as the
// superuser.
type maintenanceOwner struct {
	*testing.T
	p       *fixture.Pair
	b       fixture.Backend
	c       *sql.Conn
	notices *[]fixture.Diagnostic
}

const (
	maintenanceEnvironment = "as mo_owner path pg_catalog, pg_temp"
	maintenanceRoleRefused = `42501: cannot set parameter "role" within security-restricted operation`
	maintenanceReport      = "RAISE NOTICE 'as % path %', current_user, pg_catalog.current_setting('search_path');"
	maintenanceEscape      = maintenanceReport + " RESET ROLE; CREATE ROLE mo_evil SUPERUSER; SET ROLE mo_owner;"
)

func maintenanceScenario(t *testing.T, body func(maintenanceOwner)) {
	t.Helper()
	fixture.RoleReferenceCleanup(t, []string{"mo_owner", "mo_other", "mo_caller", "mo_evil"})
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			var notices []fixture.Diagnostic
			_, c, _ := fixture.NoticeReferencePool(t, p, b.PG, &notices)
			m := maintenanceOwner{t, p, b, c, &notices}
			m.exec("CREATE ROLE mo_owner", "CREATE ROLE mo_other", "CREATE ROLE mo_caller",
				"GRANT ALL ON SCHEMA public TO mo_owner, mo_other", "GRANT USAGE ON SCHEMA public TO mo_caller",
				"SET work_mem='7MB'")
			body(m)
		})
	}
}

func (m maintenanceOwner) exec(queries ...string) {
	m.Helper()
	for _, q := range queries {
		if _, err := m.c.ExecContext(m.p.Ctx, q); err != nil {
			m.Fatalf("%s: %+v", q, fixture.ExtractDiagnostic(m.T, err))
		}
	}
}

func (m maintenanceOwner) text(q string) string {
	m.Helper()
	var value sql.NullString
	if err := m.c.QueryRowContext(m.p.Ctx, q).Scan(&value); err != nil {
		m.Fatalf("%s: %v", q, err)
	}
	return value.String
}

// function creates an immutable function of mo_owner over a volatile one, since
// only a volatile function may write.
func (m maintenanceOwner) function(name, body string) {
	m.Helper()
	m.body(name, body)
	m.exec("SET ROLE mo_owner",
		"CREATE OR REPLACE FUNCTION public."+name+"(v integer) RETURNS integer IMMUTABLE LANGUAGE plpgsql AS $$BEGIN RETURN public."+name+"_body(v); END$$",
		"RESET ROLE")
}

// body replaces only the volatile function. A view keeps working with that: in
// stuntgres REFRESH fails after its own function was replaced.
func (m maintenanceOwner) body(name, body string) {
	m.Helper()
	m.exec("SET ROLE mo_owner",
		"CREATE OR REPLACE FUNCTION public."+name+"_body(v integer) RETURNS integer LANGUAGE plpgsql AS $$DECLARE q text; n integer; BEGIN "+body+" RETURN v; END$$",
		"RESET ROLE")
}

// observe runs q and returns its distinct notices and its error. PostgreSQL also
// calls immutable functions while planning, so the number of notices is no fact.
func (m maintenanceOwner) observe(q string, prepared bool) []string {
	m.Helper()
	*m.notices = nil
	var err error
	if prepared {
		var held *sql.Stmt
		if held, err = m.c.PrepareContext(m.p.Ctx, q); err == nil {
			_, err = held.ExecContext(m.p.Ctx)
			held.Close()
		}
	} else {
		_, err = m.c.ExecContext(m.p.Ctx, q)
	}
	var got []string
	for _, n := range *m.notices {
		if !slices.Contains(got, n.Message) {
			got = append(got, n.Message)
		}
	}
	if err != nil {
		d := fixture.ExtractDiagnostic(m.T, err)
		got = append(got, d.Code+": "+d.Message)
		if d.Detail != "" {
			got = append(got, "DETAIL "+d.Detail)
		}
		if d.Context != "" {
			got = append(got, "CONTEXT "+d.Context)
		}
	}
	return got
}

// environment is what a maintenance command must leave as it was.
func (m maintenanceOwner) environment() string {
	m.Helper()
	return m.text(`SELECT concat_ws('|', current_user, session_user, current_setting('search_path'), current_setting('work_mem'),
		current_setting('lock_timeout'), current_setting('default_tablespace'), nullif(current_setting('mo.leak', true), ''),
		(SELECT count(*) FROM pg_roles WHERE rolname='mo_evil' OR rolname='mo_owner' AND rolsuper))`)
}

func (m maintenanceOwner) want(q string, want ...string) {
	m.Helper()
	m.wantRoute(q, false, want...)
}

func (m maintenanceOwner) wantRoute(q string, prepared bool, want ...string) {
	m.Helper()
	before := m.environment()
	if !strings.HasSuffix(before, "|0") {
		m.Fatal("role escaped before", q, before)
	}
	if got := m.observe(q, prepared); !reflect.DeepEqual(got, want) {
		m.Errorf("%s (prepared %v)\n got %q\nwant %q", q, prepared, got, want)
	}
	if after := m.environment(); after != before {
		m.Errorf("%s changed the environment\n got %s\nwant %s", q, after, before)
		m.exec("RESET ROLE", "DROP ROLE IF EXISTS mo_evil")
	}
}

func maintenanceContext(name string, outer ...string) string {
	lines := append([]string{
		"SQL statement \"RESET ROLE\"",
		fmt.Sprintf("PL/pgSQL function %s_body(integer) line 1 at SQL statement", name),
		fmt.Sprintf("PL/pgSQL function %s(integer) line 1 at RETURN", name),
	}, outer...)
	return "CONTEXT " + strings.Join(lines, "\n")
}

const maintenanceIndexes = `SELECT coalesce(string_agg(c.relname||':'||i.indisvalid, ' ' ORDER BY c.relname), '')
	FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid WHERE i.indrelid='public.mo_own'::regclass`

func TestReferenceMaintenanceOwnerIndex(t *testing.T) {
	setup := func(m maintenanceOwner) {
		m.function("mo_key", "")
		m.exec("SET ROLE mo_owner", "CREATE TABLE public.mo_own(a integer)", "INSERT INTO public.mo_own VALUES (1)",
			"CREATE INDEX mo_i ON public.mo_own(public.mo_key(a))", "RESET ROLE")
	}
	for _, tc := range []struct {
		name, query string
		nested      bool   // also inside a block, DO and a function
		left        string // indexes after a refused command
	}{
		{"create", "CREATE INDEX mo_n ON public.mo_own(public.mo_key(a))", true, "mo_i:true"},
		{"create_unique", "CREATE UNIQUE INDEX mo_n ON public.mo_own(public.mo_key(a))", false, "mo_i:true"},
		{"create_concurrently", "CREATE INDEX CONCURRENTLY mo_n ON public.mo_own(public.mo_key(a))", false, "mo_i:true mo_n:false"},
		{"predicate", "CREATE INDEX mo_n ON public.mo_own(a) WHERE public.mo_key(a)=1", true, "mo_i:true"},
		{"predicate_concurrently", "CREATE INDEX CONCURRENTLY mo_n ON public.mo_own(a) WHERE public.mo_key(a)=1", false, "mo_i:true mo_n:false"},
		{"brin", "CREATE INDEX mo_n ON public.mo_own USING brin (public.mo_key(a))", false, "mo_i:true"},
		{"hash", "CREATE INDEX mo_n ON public.mo_own USING hash (public.mo_key(a))", false, "mo_i:true"},
		{"constraint", "ALTER TABLE public.mo_own ADD EXCLUDE USING btree (public.mo_key(a) WITH =)", false, "mo_i:true"},
		{"index", "REINDEX INDEX public.mo_i", true, "mo_i:true"},
		{"index_concurrently", "REINDEX INDEX CONCURRENTLY public.mo_i", false, "mo_i:true mo_i_ccnew:false"},
		{"table", "REINDEX TABLE public.mo_own", true, "mo_i:true"},
		{"table_concurrently", "REINDEX TABLE CONCURRENTLY public.mo_own", false, "mo_i:true mo_i_ccnew:false"},
		{"schema", "REINDEX SCHEMA public", false, "mo_i:true"},
		{"schema_concurrently", "REINDEX SCHEMA CONCURRENTLY public", false, "mo_i:true mo_i_ccnew:false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			maintenanceScenario(t, func(m maintenanceOwner) {
				setup(m)
				clean := func(want string) {
					m.Helper()
					if got := m.text(maintenanceIndexes); got != want {
						m.Errorf("%s left indexes %s, want %s", tc.query, got, want)
					}
					m.exec("DROP INDEX IF EXISTS public.mo_n, public.mo_i_ccnew")
				}
				m.function("mo_key", maintenanceEscape)
				for _, prepared := range []bool{false, true} {
					m.wantRoute(tc.query, prepared, maintenanceEnvironment, maintenanceRoleRefused, maintenanceContext("mo_key"))
					clean(tc.left)
				}
				if tc.nested {
					m.exec("BEGIN", "SAVEPOINT s")
					if got := m.observe(tc.query, false); !reflect.DeepEqual(got, []string{maintenanceEnvironment, maintenanceRoleRefused, maintenanceContext("mo_key")}) {
						m.Errorf("%s in a block: %q", tc.query, got)
					}
					m.exec("ROLLBACK TO s")
					if got := m.environment(); !strings.HasSuffix(got, "|0") {
						m.Error("environment in the block", got)
					}
					m.exec("ROLLBACK")
					quoted := strings.ReplaceAll(tc.query, "'", "''")
					m.want("DO $x$BEGIN EXECUTE '"+quoted+"'; END$x$", maintenanceEnvironment, maintenanceRoleRefused,
						maintenanceContext("mo_key", `SQL statement "`+tc.query+`"`, "PL/pgSQL function inline_code_block line 1 at EXECUTE"))
					m.exec("CREATE FUNCTION public.mo_run() RETURNS text LANGUAGE plpgsql AS $x$BEGIN " + tc.query +
						"; RETURN 'no'; EXCEPTION WHEN insufficient_privilege THEN RETURN current_user::text||current_setting('work_mem'); END$x$")
					before := m.text("SELECT current_user") + "7MB"
					if got := m.text("SELECT public.mo_run()"); got != before {
						m.Errorf("%s caught in a function: %s, want %s", tc.query, got, before)
					}
				}
				// A function that keeps to the rules runs as the owner.
				m.function("mo_key", maintenanceReport)
				m.want(tc.query, maintenanceEnvironment)
				if strings.Contains(tc.query, "mo_n") {
					clean("mo_i:true mo_n:true")
				} else if tc.name == "constraint" {
					clean("mo_i:true mo_own_mo_key_excl:true")
				} else {
					clean("mo_i:true")
				}
			})
		})
	}
}

// Each partition's index is built as the owner of that partition.
func TestReferenceMaintenanceOwnerPartition(t *testing.T) {
	const other = "as mo_other path pg_catalog, pg_temp"
	maintenanceScenario(t, func(m maintenanceOwner) {
		m.function("mo_key", maintenanceReport)
		m.exec("CREATE TABLE public.mo_part(a integer) PARTITION BY RANGE (a)",
			"CREATE TABLE public.mo_part1 PARTITION OF public.mo_part FOR VALUES FROM (0) TO (10)",
			"CREATE TABLE public.mo_part2 PARTITION OF public.mo_part FOR VALUES FROM (10) TO (20)",
			"CREATE TABLE public.mo_part3(a integer)",
			"INSERT INTO public.mo_part VALUES (1),(11)", "INSERT INTO public.mo_part3 VALUES (21)",
			"ALTER TABLE public.mo_part1 OWNER TO mo_owner", "ALTER TABLE public.mo_part2 OWNER TO mo_other", "ALTER TABLE public.mo_part3 OWNER TO mo_other")
		// The order in which stuntgres builds the partitions is not fixed.
		got := m.observe("CREATE INDEX mo_pi ON public.mo_part(public.mo_key(a))", false)
		if slices.Sort(got); !reflect.DeepEqual(got, []string{other, maintenanceEnvironment}) {
			m.Errorf("CREATE INDEX on a partitioned table: %q", got)
		}
		const attach = "ALTER TABLE public.mo_part ATTACH PARTITION public.mo_part3 FOR VALUES FROM (20) TO (30)"
		const reindex = "REINDEX TABLE public.mo_part2"
		m.exec("BEGIN")
		if got := m.observe(attach, false); !reflect.DeepEqual(got, []string{other}) {
			m.Errorf("ATTACH in a block: %q", got)
		}
		m.exec("ROLLBACK")
		m.function("mo_key", maintenanceEscape)
		for _, q := range []string{attach, reindex, "CREATE INDEX mo_pn ON public.mo_part2(public.mo_key(a))"} {
			m.want(q, other, maintenanceRoleRefused, maintenanceContext("mo_key"))
		}
		if got := m.observe("CREATE INDEX mo_pn ON public.mo_part(public.mo_key(a))", false); len(got) != 3 || !reflect.DeepEqual(got[1:], []string{maintenanceRoleRefused, maintenanceContext("mo_key")}) {
			m.Errorf("CREATE INDEX on a partitioned table: %q", got)
		}
		m.function("mo_key", maintenanceReport)
		m.want(attach, other)
		if got := m.text("SELECT count(*) FROM pg_index WHERE indrelid='public.mo_part3'::regclass AND indisvalid"); got != "1" {
			m.Error("indexes of the attached partition", got)
		}
	})
}

// A role that may only maintain the table lends the owner's rights to nobody and
// needs none of its own.
func TestReferenceMaintenanceOwnerGrantee(t *testing.T) {
	maintenanceScenario(t, func(m maintenanceOwner) {
		m.function("mo_key", "")
		m.exec("SET ROLE mo_owner", "CREATE TABLE public.mo_own(a integer)", "INSERT INTO public.mo_own VALUES (1),(2)",
			"CREATE TABLE public.mo_secret(token integer)", "INSERT INTO public.mo_secret VALUES (1)",
			"CREATE UNIQUE INDEX mo_i ON public.mo_own(public.mo_key(a))", "GRANT MAINTAIN ON public.mo_own TO mo_caller", "RESET ROLE")
		commands := []string{"REINDEX TABLE public.mo_own", "REINDEX INDEX public.mo_i", "REINDEX TABLE CONCURRENTLY public.mo_own", "REINDEX INDEX CONCURRENTLY public.mo_i"}
		m.function("mo_key", maintenanceReport+" PERFORM token FROM public.mo_secret;")
		m.exec("SET ROLE mo_caller")
		for _, q := range commands {
			m.want(q, maintenanceEnvironment)
		}
		m.function("mo_key", "v := 7;")
		m.exec("SET ROLE mo_caller")
		for i, q := range commands {
			index := "mo_i"
			if i >= 2 {
				index = "mo_i_ccnew"
			}
			m.want(q, `23505: could not create unique index "`+index+`"`, "DETAIL Key (public.mo_key(a))=(7) is duplicated.")
			m.exec("RESET ROLE", "DROP INDEX IF EXISTS public.mo_i_ccnew", "SET ROLE mo_caller")
		}
		m.exec("RESET ROLE")
	})
}
