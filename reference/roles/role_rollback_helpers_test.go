package reference_test

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"
	"time"

	"stuntgres/pgserver"
	"stuntgres/reference/fixture"
)

// roleRollbackNames lists every role these scenarios may leave behind,
// dependents first.
var roleRollbackNames = []string{"rrb_new", "rrb_new2", "rrb_renamed", "rrb_login", "rrb_c", "rrb_b", "rrb_a"}

// roleRollbackBase is the state roleRollbackScenario.reset establishes. Each
// line is one item of roleRollbackStateSQL.
var roleRollbackBase = []string{
	"comment rrb_b original",
	"database owner=bootstrap limit=-1",
	"grant rrb_a to rrb_b admin=false",
	"password rrb_c",
	"role rrb_a createdb=false limit=-1 login=false",
	"role rrb_b createdb=false limit=-1 login=false",
	"role rrb_c createdb=false limit=-1 login=false",
	"setting rrb_b {work_mem=3MB}",
}

const roleRollbackIdentity = "bootstrap/bootstrap/none"

// Every role can read these catalogs, so the acting session needs no RESET
// that would hide a leaked identity. pg_authid is read separately. The owner's
// privileges on the database are listed only as its ownership: whether the ACL
// names them depends on earlier tests.
const roleRollbackStateSQL = `SELECT item FROM (
	SELECT 'role '||rolname||' createdb='||rolcreatedb::text||' limit='||rolconnlimit::text||' login='||rolcanlogin::text AS item
		FROM pg_roles WHERE rolname LIKE 'rrb\_%'
	UNION ALL SELECT 'grant '||r.rolname||' to '||m.rolname||' admin='||a.admin_option::text
		FROM pg_auth_members a JOIN pg_roles r ON r.oid=a.roleid JOIN pg_roles m ON m.oid=a.member WHERE r.rolname LIKE 'rrb\_%'
	UNION ALL SELECT 'setting '||coalesce(r.rolname||CASE WHEN s.setdatabase=0 THEN '' ELSE ' in database' END, CASE WHEN s.setdatabase=0 THEN 'ALL' ELSE 'DATABASE' END)||' '||s.setconfig::text
		FROM pg_db_role_setting s LEFT JOIN pg_roles r ON r.oid=s.setrole
	UNION ALL SELECT 'comment '||rolname||' '||shobj_description(oid,'pg_authid')
		FROM pg_roles WHERE rolname LIKE 'rrb\_%' AND shobj_description(oid,'pg_authid') IS NOT NULL
	UNION ALL SELECT 'database owner='||CASE WHEN r.rolname LIKE 'rrb\_%' THEN r.rolname::text ELSE 'bootstrap' END||' limit='||d.datconnlimit::text
		FROM pg_database d JOIN pg_roles r ON r.oid=d.datdba WHERE d.datname=current_database()
	UNION ALL SELECT 'database grant '||r.rolname||' '||x.privilege_type
		FROM pg_database d CROSS JOIN LATERAL aclexplode(d.datacl) x JOIN pg_roles r ON r.oid=x.grantee
		WHERE d.datname=current_database() AND r.rolname LIKE 'rrb\_%' AND r.oid<>d.datdba
	UNION ALL SELECT 'parameter grant '||p.parname||' '||r.rolname||' '||x.privilege_type
		FROM pg_parameter_acl p CROSS JOIN LATERAL aclexplode(p.paracl) x JOIN pg_roles r ON r.oid=x.grantee WHERE r.rolname LIKE 'rrb\_%'
) items`

const roleRollbackPasswordSQL = ` UNION ALL SELECT 'password '||rolname FROM pg_authid WHERE rolpassword IS NOT NULL AND rolname LIKE 'rrb\_%'`

// A roleRollbackChange is one shared-object command, with its exact effect on
// roleRollbackBase and on the acting session's identity.
type roleRollbackChange struct {
	name, sql string
	body      string // the PL/pgSQL form where it differs from sql
	drops     []string
	adds      []string
	identity  string // current_user/session_user/role; empty when unchanged
}

func (c roleRollbackChange) routine() string {
	if c.body != "" {
		return c.body
	}
	return c.sql
}

func (c roleRollbackChange) state() []string {
	state := slices.DeleteFunc(slices.Clone(roleRollbackBase), func(item string) bool { return slices.Contains(c.drops, item) })
	return append(state, c.adds...)
}

func (c roleRollbackChange) wantIdentity() string {
	if c.identity != "" {
		return c.identity
	}
	return roleRollbackIdentity
}

// PL/pgSQL has the name of the current database only through EXECUTE.
const roleRollbackDatabaseSetting = "format('ALTER ROLE rrb_b IN DATABASE %I SET work_mem=''6MB''', current_database())"

var roleRollbackChanges = []roleRollbackChange{
	{name: "create", sql: "CREATE ROLE rrb_new", adds: []string{"role rrb_new createdb=false limit=-1 login=false"}},
	{name: "alter", sql: "ALTER ROLE rrb_b CREATEDB LOGIN CONNECTION LIMIT 7",
		drops: []string{"role rrb_b createdb=false limit=-1 login=false"}, adds: []string{"role rrb_b createdb=true limit=7 login=true"}},
	{name: "password", sql: "ALTER ROLE rrb_b PASSWORD 'secret'", body: "EXECUTE 'ALTER ROLE rrb_b PASSWORD ''secret'''", adds: []string{"password rrb_b"}},
	{name: "rename", sql: "ALTER ROLE rrb_a RENAME TO rrb_renamed",
		drops: []string{"role rrb_a createdb=false limit=-1 login=false", "grant rrb_a to rrb_b admin=false"},
		adds:  []string{"role rrb_renamed createdb=false limit=-1 login=false", "grant rrb_renamed to rrb_b admin=false"}},
	{name: "drop", sql: "DROP ROLE rrb_b",
		drops: []string{"role rrb_b createdb=false limit=-1 login=false", "grant rrb_a to rrb_b admin=false", "setting rrb_b {work_mem=3MB}", "comment rrb_b original"}},
	{name: "grant", sql: "GRANT rrb_a TO rrb_c", adds: []string{"grant rrb_a to rrb_c admin=false"}},
	{name: "grant_admin", sql: "GRANT rrb_a TO rrb_b WITH ADMIN OPTION",
		drops: []string{"grant rrb_a to rrb_b admin=false"}, adds: []string{"grant rrb_a to rrb_b admin=true"}},
	{name: "revoke", sql: "REVOKE rrb_a FROM rrb_b", drops: []string{"grant rrb_a to rrb_b admin=false"}},
	{name: "setting", sql: "ALTER ROLE rrb_b SET work_mem='5MB'",
		drops: []string{"setting rrb_b {work_mem=3MB}"}, adds: []string{"setting rrb_b {work_mem=5MB}"}},
	{name: "setting_reset", sql: "ALTER ROLE rrb_b RESET ALL", drops: []string{"setting rrb_b {work_mem=3MB}"}},
	{name: "setting_in_database", sql: "DO $x$BEGIN EXECUTE " + roleRollbackDatabaseSetting + "; END$x$", body: "EXECUTE " + roleRollbackDatabaseSetting,
		adds: []string{"setting rrb_b in database {work_mem=6MB}"}},
	{name: "setting_all_roles", sql: "ALTER ROLE ALL SET lock_timeout='9s'", adds: []string{"setting ALL {lock_timeout=9s}"}},
	{name: "comment", sql: "COMMENT ON ROLE rrb_b IS 'changed'",
		drops: []string{"comment rrb_b original"}, adds: []string{"comment rrb_b changed"}},
	{name: "set_role", sql: "SET ROLE rrb_b", identity: "rrb_b/bootstrap/rrb_b"},
	{name: "set_session_authorization", sql: "SET SESSION AUTHORIZATION rrb_b", identity: "rrb_b/rrb_b/none"},
}

// roleRollbackSelect returns the named roleRollbackChanges.
func roleRollbackSelect(names ...string) []roleRollbackChange {
	return slices.DeleteFunc(slices.Clone(roleRollbackChanges), func(c roleRollbackChange) bool { return !slices.Contains(names, c.name) })
}

// roleRollbackLocalRole is transaction-scoped: only explicit transactions use it.
var roleRollbackLocalRole = roleRollbackChange{name: "set_local_role", sql: "SET LOCAL ROLE rrb_b", identity: "rrb_b/bootstrap/rrb_b"}

type roleRollbackScenario struct {
	t           *testing.T
	p           *fixture.Pair
	b           fixture.Backend
	actor, peer *sql.Conn
	bootstrap   string
	database    string // quoted name of the current database
}

// roleRollbackCases runs body once per backend, with an acting session and a
// second one. body calls run for each of its cases.
func roleRollbackCases(t *testing.T, body func(*roleRollbackScenario)) {
	t.Helper()
	fixture.RoleReferenceCleanup(t, roleRollbackNames)
	roleRollbackSharedCleanup(t)
	fixture.SchemaReferenceCleanup(t, "rrb_s", "rrb_s2")
	p := fixture.NewScenario(t)
	roleRollbackBackends(t, p, p.Backends(), body)
}

// roleRollbackWireCases is roleRollbackCases with sessions that reach both
// backends over the wire protocol. lib/pq sends a query with arguments as
// Parse, Bind and Execute.
func roleRollbackWireCases(t *testing.T, body func(*roleRollbackScenario)) {
	t.Helper()
	fixture.RoleReferenceCleanup(t, roleRollbackNames)
	roleRollbackSharedCleanup(t)
	cfg := pgserver.Config{Listen: "127.0.0.1:0", Accounts: []pgserver.Account{{Username: fixture.ServerUser, Password: fixture.ServerPassword, Databases: []string{fixture.ServerDatabase}}}}
	f := fixture.NewEmbeddedServerFixture(t, cfg, fixture.ServerUser, fixture.ServerPassword, fixture.ServerDatabase)
	var backends []fixture.Backend
	for _, b := range f.Backends() {
		db, err := sql.Open("postgres", b.DSN)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		backends = append(backends, fixture.Backend{Name: b.Name, DB: db, PG: b.DialFunc == nil})
	}
	roleRollbackBackends(t, &fixture.Pair{Ctx: f.Ctx}, backends, body)
}

func roleRollbackBackends(t *testing.T, p *fixture.Pair, backends []fixture.Backend, body func(*roleRollbackScenario)) {
	t.Helper()
	for _, b := range backends {
		t.Run(b.Name, func(t *testing.T) {
			actor, peer := fixture.LockConnections(t, p.Ctx, b.DB)
			s := &roleRollbackScenario{t: t, p: p, b: b, actor: actor, peer: peer}
			if err := peer.QueryRowContext(p.Ctx, "SELECT current_user::text, quote_ident(current_database())").Scan(&s.bootstrap, &s.database); err != nil {
				t.Fatal(err)
			}
			// Runs before the connections return to the pool.
			t.Cleanup(func() {
				s.t = t
				s.clear()
			})
			body(s)
		})
	}
}

// roleRollbackSharedCleanup undoes changes of the oracle's cluster that a
// failed case may have committed; it runs before the roles are dropped.
func roleRollbackSharedCleanup(t *testing.T) {
	t.Cleanup(func() {
		if !fixture.Started {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var database string
		if err := fixture.Admin.QueryRowContext(ctx, "SELECT quote_ident(current_database())").Scan(&database); err != nil {
			t.Error(err)
			return
		}
		for _, q := range []string{
			"ALTER ROLE ALL RESET lock_timeout",
			"ALTER DATABASE " + database + " RESET statement_timeout",
			"ALTER DATABASE " + database + " OWNER TO CURRENT_USER",
			"ALTER DATABASE " + database + " CONNECTION LIMIT -1",
			`DO $$DECLARE r name; BEGIN FOR r IN SELECT rolname FROM pg_roles WHERE rolname LIKE 'rrb\_%' LOOP EXECUTE format('DROP OWNED BY %I', r); END LOOP; END$$`,
		} {
			if _, err := fixture.Admin.ExecContext(ctx, q); err != nil {
				t.Errorf("shared cleanup %s: %v", q, err)
			}
		}
	})
}

// run gives one case a fresh base state.
func (s *roleRollbackScenario) run(name string, body func()) {
	s.t.Helper()
	outer := s.t
	defer func() { s.t = outer }()
	outer.Run(name, func(t *testing.T) {
		s.t = t
		s.reset()
		body()
	})
}

func (s *roleRollbackScenario) clear() {
	s.t.Helper()
	for _, q := range []string{"ROLLBACK", "RESET SESSION AUTHORIZATION", "RESET ROLE"} {
		s.exec(s.actor, q)
	}
	s.exec(s.peer, "ROLLBACK")
	s.exec(s.actor, "ALTER ROLE ALL RESET lock_timeout")
	for _, name := range roleRollbackNames {
		s.exec(s.actor, "DROP ROLE IF EXISTS "+name)
	}
}

func (s *roleRollbackScenario) reset() {
	s.t.Helper()
	s.clear()
	for _, q := range []string{
		"CREATE ROLE rrb_a", "CREATE ROLE rrb_b", "CREATE ROLE rrb_c PASSWORD 'original'", "GRANT rrb_a TO rrb_b",
		"COMMENT ON ROLE rrb_b IS 'original'", "ALTER ROLE rrb_b SET work_mem='3MB'",
	} {
		s.exec(s.actor, q)
	}
}

func (s *roleRollbackScenario) exec(c fixture.Executor, q string) {
	s.t.Helper()
	if _, err := c.ExecContext(s.p.Ctx, q); err != nil {
		s.t.Fatalf("%s: %v", q, err)
	}
}

func (s *roleRollbackScenario) fails(c fixture.Executor, q, state string) {
	s.t.Helper()
	_, err := c.ExecContext(s.p.Ctx, q)
	fixture.State(s.t, err, state)
}

func (s *roleRollbackScenario) items(c *sql.Conn, q string) []string {
	s.t.Helper()
	rows, err := c.QueryContext(s.p.Ctx, q)
	if err != nil {
		s.t.Fatal(err)
	}
	defer rows.Close()
	var items []string
	for rows.Next() {
		var item string
		if err := rows.Scan(&item); err != nil {
			s.t.Fatal(err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		s.t.Fatal(err)
	}
	return items
}

// compare reports the items missing from and unexpected in got.
func (s *roleRollbackScenario) compare(who string, got, want []string) {
	s.t.Helper()
	got, want = slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))
	if !slices.Equal(got, want) {
		s.t.Errorf("%s sees\n  %s\nwant\n  %s", who, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// actorSees checks the acting session, inside or outside a transaction.
func (s *roleRollbackScenario) actorSees(want []string, identity string) {
	s.t.Helper()
	var current, session, setting string
	if err := s.actor.QueryRowContext(s.p.Ctx, "SELECT current_user::text, session_user::text, current_setting('role')").Scan(&current, &session, &setting); err != nil {
		s.t.Fatal(err)
	}
	for _, name := range []*string{&current, &session} {
		if *name == s.bootstrap {
			*name = "bootstrap"
		}
	}
	if got := current + "/" + session + "/" + setting; got != identity {
		s.t.Errorf("identity %s, want %s", got, identity)
	}
	public := slices.DeleteFunc(slices.Clone(want), func(item string) bool { return strings.HasPrefix(item, "password ") })
	s.compare("acting session", s.items(s.actor, roleRollbackStateSQL), public)
}

func (s *roleRollbackScenario) peerSees(want []string) {
	s.t.Helper()
	s.compare("second session", s.items(s.peer, roleRollbackStateSQL+roleRollbackPasswordSQL), want)
}

func (s *roleRollbackScenario) unchanged() {
	s.t.Helper()
	s.actorSees(roleRollbackBase, roleRollbackIdentity)
	s.peerSees(roleRollbackBase)
}

func roleRollbackDo(body string) string { return "DO $do$BEGIN " + body + "; END$do$" }

// roleRollbackCaught wraps body in a block that rolls it back. Any other error
// of body escapes the block.
func roleRollbackCaught(body string) string {
	return "BEGIN " + body + "; RAISE division_by_zero; EXCEPTION WHEN division_by_zero THEN NULL; END"
}

func roleRollbackFailed(body string) string { return body + "; RAISE division_by_zero" }

func (s *roleRollbackScenario) function(language, body string) {
	s.t.Helper()
	s.exec(s.actor, "CREATE OR REPLACE FUNCTION rrb_f() RETURNS int LANGUAGE "+language+" AS $f$"+body+"$f$")
}
