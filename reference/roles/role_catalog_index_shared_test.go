package reference_test

import (
	"context"
	"database/sql"
	"reflect"
	"strconv"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

// TestReferenceRoleCatalogIndexSharedLifecycle verifies shared catalog index
// keys (pg_authid, pg_auth_members, pg_db_role_setting, pg_database,
// pg_shdepend) coherently across two databases on one cluster and isolated
// from an independent Driver, through direct and same held-prepared routes.
func TestReferenceRoleCatalogIndexSharedLifecycle(t *testing.T) {
	roleCatIdxSharedCase(t, "rcidx_shared_peer",
		[]string{"rcidx_role", "rcidx_role_renamed", "rcidx_member_a", "rcidx_member_b", "rcidx_grantor_a", "rcidx_grantor_b"},
		roleCatIdxSharedLifecycle)
}

func roleCatIdxSharedLifecycle(c, peer *roleCatIdxCase) {
	c.exec(
		"CREATE ROLE rcidx_role",
		"CREATE ROLE rcidx_member_a",
		"CREATE ROLE rcidx_member_b",
		"CREATE ROLE rcidx_grantor_a",
		"CREATE ROLE rcidx_grantor_b",
	)
	role := c.oid("SELECT oid FROM pg_authid WHERE rolname='rcidx_role'")
	memberA := c.oid("SELECT oid FROM pg_authid WHERE rolname='rcidx_member_a'")
	memberB := c.oid("SELECT oid FROM pg_authid WHERE rolname='rcidx_member_b'")
	grantorA := c.oid("SELECT oid FROM pg_authid WHERE rolname='rcidx_grantor_a'")
	grantorB := c.oid("SELECT oid FROM pg_authid WHERE rolname='rcidx_grantor_b'")

	// Independent Driver sees neither cluster roles nor the peer database.
	roleCatIdxIndependent(c, "rcidx_role", "rcidx_shared_peer")
	roleCatIdxBothAttachments(c, peer, roleCatIdxRoleRows(role, "rcidx_role", false))

	// Retained result preserves old role name across RENAME while probes see new name.
	old := roleCatIdxRetain(c, "SELECT oid,rolname FROM pg_authid WHERE oid=$1::oid", []string{"oid", "rolname"}, []string{"OID", "NAME"}, role)
	defer old.rows.Close()
	c.exec("ALTER ROLE rcidx_role RENAME TO rcidx_role_renamed")
	roleCatIdxBothAttachments(c, peer, roleCatIdxRoleRows(role, "rcidx_role_renamed", false))
	c.duplicate("CREATE ROLE rcidx_role_renamed", "42710", `role "rcidx_role_renamed" already exists`)
	old.consume(c, [][]any{{role, "rcidx_role"}})

	c.exec("ALTER ROLE rcidx_role_renamed LOGIN")
	roleCatIdxBothAttachments(c, peer, roleCatIdxRoleRows(role, "rcidx_role_renamed", true))

	// Membership with two distinct grantors: OID, (roleid,member,grantor), (member,roleid,grantor) and grantor multiplicity.
	c.exec(
		"GRANT rcidx_role_renamed TO rcidx_grantor_a,rcidx_grantor_b WITH ADMIN TRUE",
		"GRANT rcidx_role_renamed TO rcidx_member_a,rcidx_member_b GRANTED BY rcidx_grantor_a",
		"GRANT rcidx_role_renamed TO rcidx_member_a GRANTED BY rcidx_grantor_b",
	)
	idA := c.oid("SELECT oid FROM pg_auth_members WHERE roleid=$1::oid AND member=$2::oid AND grantor=$3::oid", role, memberA, grantorA)
	idB := c.oid("SELECT oid FROM pg_auth_members WHERE roleid=$1::oid AND member=$2::oid AND grantor=$3::oid", role, memberB, grantorA)
	idOther := c.oid("SELECT oid FROM pg_auth_members WHERE roleid=$1::oid AND member=$2::oid AND grantor=$3::oid", role, memberA, grantorB)
	if idA == idB || idA == idOther || idB == idOther {
		c.t.Fatal("membership identities collapsed")
	}
	memQ := "SELECT oid,roleid,member,grantor,admin_option,inherit_option,set_option FROM pg_auth_members WHERE roleid=$1::oid AND member IN ($2::oid,$3::oid) ORDER BY member,grantor"
	memRows := [][]any{
		{idA, role, memberA, grantorA, false, true, true},
		{idOther, role, memberA, grantorB, false, true, true},
		{idB, role, memberB, grantorA, false, true, true},
	}
	checkMem := func(want [][]any) {
		roleCatIdxBothAttachments(c, peer, fixture.Select(memQ,
			[]string{"oid", "roleid", "member", "grantor", "admin_option", "inherit_option", "set_option"},
			[]string{"OID", "OID", "OID", "OID", "BOOL", "BOOL", "BOOL"}, want, role, memberA, memberB))
	}
	checkMem(memRows)
	grantorDeps := fixture.Select("SELECT dbid,classid,objid,refclassid,refobjid,deptype FROM pg_shdepend WHERE classid=1261 AND refobjid IN ($1::oid,$2::oid)",
		[]string{"dbid", "classid", "objid", "refclassid", "refobjid", "deptype"},
		[]string{"OID", "OID", "OID", "OID", "OID", "CHAR"},
		[][]any{
			{int64(0), int64(1261), idA, int64(1260), grantorA, "a"},
			{int64(0), int64(1261), idB, int64(1260), grantorA, "a"},
			{int64(0), int64(1261), idOther, int64(1260), grantorB, "a"},
		}, grantorA, grantorB)
	grantorDeps.Bag = true
	roleCatIdxBothAttachments(c, peer, grantorDeps)

	// Held prepared SET ROLE observes current committed membership on Execute.
	setRole := "SET ROLE rcidx_role_renamed"
	c.hold(setRole)
	c.exec("SET SESSION AUTHORIZATION rcidx_member_a")
	c.run(c.hold(setRole), fixture.Exec(setRole, 0))
	c.exec("RESET ROLE", "RESET SESSION AUTHORIZATION")

	for _, ep := range []*roleCatIdxCase{c, peer} {
		ep.count("SELECT count(*) AS n FROM pg_auth_members WHERE grantor=$1::oid", 2, grantorA)
		ep.count("SELECT count(*) AS n FROM pg_auth_members WHERE roleid=$1::oid AND member=$2::oid", 2, role, memberA)
	}
	c.exec("GRANT rcidx_role_renamed TO rcidx_member_b WITH INHERIT FALSE GRANTED BY rcidx_grantor_a")
	memRows[2][5] = false
	checkMem(memRows)
	c.exec("REVOKE rcidx_role_renamed FROM rcidx_member_a GRANTED BY rcidx_grantor_b")
	checkMem([][]any{memRows[0], memRows[2]})
	c.exec("REVOKE rcidx_role_renamed FROM rcidx_member_a,rcidx_member_b GRANTED BY rcidx_grantor_a")
	checkMem(nil)
	grantorDeps.Rows = nil
	roleCatIdxBothAttachments(c, peer, grantorDeps)

	// Same held SET ROLE now fails with 42501 after REVOKE.
	c.exec("SET SESSION AUTHORIZATION rcidx_member_a")
	c.run(c.hold(setRole), roleCatIdxFailure(setRole, "42501", `permission denied to set role "rcidx_role_renamed"`, "execute"))
	c.exec("RESET SESSION AUTHORIZATION")

	// pg_db_role_setting pair keys across role, database and (database, role).
	roleCatIdxSharedSettings(c, peer, role, "rcidx_role_renamed", "rcidx_shared_peer")

	// Cross-database pg_shdepend, ALTER DATABASE OWNER and GRANT CONNECT.
	roleCatIdxSharedDependencies(c, peer, role, memberA)

	c.exec("REVOKE rcidx_role_renamed FROM rcidx_grantor_a,rcidx_grantor_b", "ALTER ROLE rcidx_role_renamed NOLOGIN", "DROP ROLE rcidx_role_renamed")
	for _, ep := range []*roleCatIdxCase{c, peer} {
		ep.both(fixture.Select("SELECT oid,rolname,rolcanlogin FROM pg_authid WHERE oid=$1::oid",
			[]string{"oid", "rolname", "rolcanlogin"}, []string{"OID", "NAME", "BOOL"}, nil, role))
		ep.count("SELECT count(*) AS n FROM pg_auth_members WHERE roleid=$1::oid", 0, role)
	}
	c.exec("DROP ROLE rcidx_member_a,rcidx_member_b,rcidx_grantor_a,rcidx_grantor_b")
}

func roleCatIdxSharedSettings(c, peer *roleCatIdxCase, role int64, name, database string) {
	dbid := c.oid("SELECT oid FROM pg_database WHERE datname=$1", database)
	q := "SELECT setdatabase,setrole,setconfig FROM pg_db_role_setting WHERE setrole=$1::oid OR (setdatabase=$2::oid AND setrole=0) ORDER BY setdatabase,setrole"
	check := func(rows [][]any) {
		roleCatIdxBothAttachments(c, peer, fixture.Select(q, []string{"setdatabase", "setrole", "setconfig"}, []string{"OID", "OID", "_TEXT"}, rows, role, dbid))
	}
	check(nil)
	c.exec("ALTER ROLE " + name + " SET work_mem='64kB'")
	check([][]any{{int64(0), role, "{work_mem=64kB}"}})
	c.exec("ALTER ROLE " + name + " SET work_mem='128kB'")
	check([][]any{{int64(0), role, "{work_mem=128kB}"}})
	c.exec("ALTER ROLE " + name + " IN DATABASE " + database + " SET work_mem='96kB'")
	check([][]any{{int64(0), role, "{work_mem=128kB}"}, {dbid, role, "{work_mem=96kB}"}})
	c.exec("ALTER DATABASE " + database + " SET work_mem='256kB'")
	check([][]any{{int64(0), role, "{work_mem=128kB}"}, {dbid, int64(0), "{work_mem=256kB}"}, {dbid, role, "{work_mem=96kB}"}})
	c.exec("ALTER ROLE " + name + " RESET ALL")
	check([][]any{{dbid, int64(0), "{work_mem=256kB}"}, {dbid, role, "{work_mem=96kB}"}})
	c.exec("ALTER ROLE " + name + " IN DATABASE " + database + " RESET ALL")
	check([][]any{{dbid, int64(0), "{work_mem=256kB}"}})
	c.exec("ALTER DATABASE " + database + " RESET ALL")
	check(nil)
}

func roleCatIdxSharedDependencies(c, peer *roleCatIdxCase, role, member int64) {
	bootstrap := "postgres"
	if c.b.PG {
		bootstrap = "stuntgres"
	}
	localDB := c.oid("SELECT oid FROM pg_database WHERE datname=current_database()")
	peerDB := peer.oid("SELECT oid FROM pg_database WHERE datname=current_database()")
	c.exec("CREATE TABLE rcidx_owned_a(a int)", "CREATE TABLE rcidx_owned_b(a int)", "ALTER TABLE rcidx_owned_a OWNER TO rcidx_role_renamed", "ALTER TABLE rcidx_owned_b OWNER TO rcidx_role_renamed")
	peer.exec("CREATE TABLE rcidx_owned_peer(a int)", "ALTER TABLE rcidx_owned_peer OWNER TO rcidx_role_renamed")
	a := c.oid("SELECT oid FROM pg_class WHERE relname='rcidx_owned_a'")
	b := c.oid("SELECT oid FROM pg_class WHERE relname='rcidx_owned_b'")
	other := peer.oid("SELECT oid FROM pg_class WHERE relname='rcidx_owned_peer'")
	q := "SELECT dbid,classid,objid,objsubid,refclassid,refobjid,deptype FROM pg_shdepend WHERE classid=1259 AND refclassid=1260 AND refobjid=$1::oid AND deptype='o'"
	step := fixture.Select(q,
		[]string{"dbid", "classid", "objid", "objsubid", "refclassid", "refobjid", "deptype"},
		[]string{"OID", "OID", "OID", "INT4", "OID", "OID", "CHAR"},
		[][]any{
			{localDB, int64(1259), a, int64(0), int64(1260), role, "o"},
			{localDB, int64(1259), b, int64(0), int64(1260), role, "o"},
			{peerDB, int64(1259), other, int64(0), int64(1260), role, "o"},
		}, role)
	step.Bag = true
	roleCatIdxBothAttachments(c, peer, step)

	peerTable := peer.oid("SELECT oid FROM pg_class WHERE relname='rcidx_peer_rows'")
	c.exec("ALTER DATABASE rcidx_shared_peer OWNER TO rcidx_role_renamed", "GRANT CONNECT ON DATABASE rcidx_shared_peer TO rcidx_member_a")
	dq := "SELECT dbid,classid,objid,refclassid,refobjid,deptype FROM pg_shdepend WHERE classid=1262 AND objid=$1::oid AND refobjid IN ($2::oid,$3::oid) ORDER BY deptype"
	roleCatIdxBothAttachments(c, peer, fixture.Select(dq,
		[]string{"dbid", "classid", "objid", "refclassid", "refobjid", "deptype"},
		[]string{"OID", "OID", "OID", "OID", "OID", "CHAR"},
		[][]any{
			{int64(0), int64(1262), peerDB, int64(1260), member, "a"},
			{int64(0), int64(1262), peerDB, int64(1260), role, "o"},
		}, peerDB, role, member))
	roleCatIdxBothAttachments(c, peer, fixture.Select("SELECT oid,datdba FROM pg_database WHERE oid=$1::oid",
		[]string{"oid", "datdba"}, []string{"OID", "OID"}, [][]any{{peerDB, role}}, peerDB))
	for _, ep := range []*roleCatIdxCase{c, peer} {
		ep.count("SELECT count(*) AS n FROM pg_database d CROSS JOIN LATERAL aclexplode(d.datacl) a WHERE d.oid=$1::oid AND a.grantee=$2::oid AND a.privilege_type='CONNECT'", 1, peerDB, member)
	}
	c.exec("REVOKE CONNECT ON DATABASE rcidx_shared_peer FROM rcidx_member_a", "ALTER DATABASE rcidx_shared_peer OWNER TO "+bootstrap)
	roleCatIdxBothAttachments(c, peer, fixture.Select(dq,
		[]string{"dbid", "classid", "objid", "refclassid", "refobjid", "deptype"},
		[]string{"OID", "OID", "OID", "OID", "OID", "CHAR"}, nil, peerDB, role, member))
	for _, ep := range []*roleCatIdxCase{c, peer} {
		ep.count("SELECT count(*) AS n FROM pg_database d CROSS JOIN LATERAL aclexplode(d.datacl) a WHERE d.oid=$1::oid AND a.grantee=$2::oid AND a.privilege_type='CONNECT'", 0, peerDB, member)
	}
	c.exec("REASSIGN OWNED BY rcidx_role_renamed TO " + bootstrap)
	peer.exec("REASSIGN OWNED BY rcidx_role_renamed TO " + bootstrap)
	step.Rows = nil
	roleCatIdxBothAttachments(c, peer, step)
	roleCatIdxPeerRows(peer)
	peer.both(fixture.Select("SELECT oid,relname FROM pg_class WHERE oid=$1::oid", []string{"oid", "relname"}, []string{"OID", "NAME"}, [][]any{{peerTable, "rcidx_peer_rows"}}, peerTable))
	c.exec("DROP TABLE rcidx_owned_a,rcidx_owned_b")
	peer.exec("DROP TABLE rcidx_owned_peer")
}

// Local helpers for role catalog index reference tests in package reference_test (reference/roles).
type roleCatIdxCase struct {
	t        *testing.T
	p        *fixture.Pair
	b        fixture.Backend
	conn     *sql.Conn
	held     map[string]*sql.Stmt
	prepared bool
}

func roleCatIdxSharedCase(t *testing.T, database string, roles []string, body func(*roleCatIdxCase, *roleCatIdxCase)) {
	t.Helper()
	for _, prepared := range []bool{false, true} {
		route := "direct"
		if prepared {
			route = "held"
		}
		t.Run(route, func(t *testing.T) {
			fixture.RoleReferenceCleanup(t, roles)
			dbs := []string{database}
			fixture.DatabaseReferenceCleanup(t, &dbs)
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					conn, err := b.DB.Conn(p.Ctx)
					if err != nil {
						t.Fatal(err)
					}
					c := &roleCatIdxCase{t: t, p: p, b: b, conn: conn, held: make(map[string]*sql.Stmt), prepared: prepared}
					defer c.close()
					c.exec("CREATE DATABASE " + database)
					pool, _, rec := fixture.DatabaseScenarioPool(t, p, b.PG, database, "")
					peerConn, err := pool.Conn(p.Ctx)
					if err != nil {
						t.Fatal(err)
					}
					pb := b
					pb.DB, pb.Recorder = pool, rec
					peer := &roleCatIdxCase{t: t, p: p, b: pb, conn: peerConn, held: make(map[string]*sql.Stmt), prepared: prepared}
					defer peer.close()
					dbOID := c.oid("SELECT oid FROM pg_database WHERE datname=$1", database)
					roleCatIdxBothAttachments(c, peer, fixture.Select("SELECT oid,datname FROM pg_database WHERE datname=$1",
						[]string{"oid", "datname"}, []string{"OID", "NAME"}, [][]any{{dbOID, database}}, database))
					peer.exec("CREATE TABLE rcidx_peer_rows(a int)")
					peer.run(peer.conn, fixture.Exec("INSERT INTO rcidx_peer_rows VALUES(9)", 1))
					body(c, peer)
					roleCatIdxPeerRows(peer)
				})
			}
		})
	}
}

func (c *roleCatIdxCase) close() {
	for _, s := range c.held {
		if err := s.Close(); err != nil {
			c.t.Error(err)
		}
	}
	if err := c.conn.Close(); err != nil {
		c.t.Error(err)
	}
}

func (c *roleCatIdxCase) run(e fixture.Executor, s fixture.Step) {
	c.t.Helper()
	if s.SelectRows && c.b.PG {
		rows := make([][]any, len(s.Rows))
		for i, row := range s.Rows {
			rows[i] = append([]any(nil), row...)
			for j, v := range row {
				if s.Types[j] == "OID" && v != nil {
					rows[i][j] = strconv.FormatInt(v.(int64), 10)
				}
			}
		}
		s.Rows = rows
	}
	fixture.RunStep(c.t, c.p.Ctx, e, c.b.Recorder, s)
}

func (c *roleCatIdxCase) hold(q string) fixture.HeldStatement {
	c.t.Helper()
	s := c.held[q]
	if s == nil {
		var err error
		s, err = c.conn.PrepareContext(context.WithValue(c.p.Ctx, fixture.RecorderKey{}, c.b.Recorder), q)
		if err != nil {
			c.t.Fatal(err)
		}
		c.held[q] = s
	}
	return fixture.HeldStatement{Executor: c.conn, Statement: s, SQL: q}
}

func (c *roleCatIdxCase) exec(queries ...string) {
	c.t.Helper()
	for _, q := range queries {
		var e fixture.Executor = c.conn
		if c.prepared {
			e = c.hold(q)
		}
		c.run(e, fixture.Exec(q, 0))
	}
}

func (c *roleCatIdxCase) both(s fixture.Step) {
	c.t.Helper()
	c.run(c.conn, s)
	c.run(c.hold(s.Query), s)
}

func (c *roleCatIdxCase) duplicate(q, code, message string) {
	c.t.Helper()
	s := roleCatIdxFailure(q, code, message, "execute")
	c.run(c.conn, s)
	c.run(c.hold(q), s)
}

func (c *roleCatIdxCase) oid(q string, args ...any) int64 {
	c.t.Helper()
	var n int64
	if err := c.conn.QueryRowContext(c.p.Ctx, q, args...).Scan(&n); err != nil {
		c.t.Fatal(q, err)
	}
	if n <= 0 || n > 4294967295 {
		c.t.Fatalf("invalid generated OID %d: %s", n, q)
	}
	return n
}

func (c *roleCatIdxCase) count(q string, n int64, args ...any) {
	c.t.Helper()
	c.both(fixture.Select(q, []string{"n"}, []string{"INT8"}, [][]any{{n}}, args...))
}

func roleCatIdxFailure(q, code, message, stage string) fixture.Step {
	s := fixture.ImplicitError(q, fixture.Diagnostic{Code: code, Message: message})
	s.ErrorStage = stage
	return s
}

func roleCatIdxBothAttachments(a, b *roleCatIdxCase, s fixture.Step) { a.both(s); b.both(s) }

func roleCatIdxRoleRows(role int64, name string, login bool) fixture.Step {
	return fixture.Select("SELECT oid,rolname,rolcanlogin FROM pg_authid WHERE oid=$1::oid",
		[]string{"oid", "rolname", "rolcanlogin"}, []string{"OID", "NAME", "BOOL"}, [][]any{{role, name, login}}, role)
}

func roleCatIdxPeerRows(c *roleCatIdxCase) {
	c.both(fixture.Select("SELECT a FROM rcidx_peer_rows", []string{"a"}, []string{"INT4"}, [][]any{{int64(9)}}))
}

func roleCatIdxIndependent(c *roleCatIdxCase, role, database string) {
	c.t.Helper()
	if c.b.PG {
		return
	}
	driver := stuntgres.NewDriver()
	connector, err := driver.OpenConnector(c.p.NativeDSN)
	if err != nil {
		c.t.Fatal(err)
	}
	pool, rec := fixture.RecordedNativePool(c.t, connector)
	fixture.RunStep(c.t, c.p.Ctx, pool, rec, fixture.Select("SELECT count(*) AS n FROM pg_authid WHERE rolname=$1", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}, role))
	fixture.RunStep(c.t, c.p.Ctx, pool, rec, fixture.Select("SELECT count(*) AS n FROM pg_database WHERE datname=$1", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}, database))
}

type roleCatIdxRetained struct {
	rows         *sql.Rows
	names, types []string
}

func roleCatIdxRetain(c *roleCatIdxCase, q string, names, types []string, args ...any) *roleCatIdxRetained {
	c.t.Helper()
	rows, err := c.b.DB.QueryContext(context.WithValue(c.p.Ctx, fixture.RecorderKey{}, c.b.Recorder), q, args...)
	if err != nil {
		c.t.Fatal(err)
	}
	c.t.Cleanup(func() { rows.Close() })
	return &roleCatIdxRetained{rows: rows, names: names, types: types}
}

func (r *roleCatIdxRetained) consume(c *roleCatIdxCase, want [][]any) {
	c.t.Helper()
	var got [][]any
	for r.rows.Next() {
		row, dest := make([]any, len(r.types)), make([]any, len(r.types))
		for i := range dest {
			dest[i] = &row[i]
		}
		if err := r.rows.Scan(dest...); err != nil {
			c.t.Fatal(err)
		}
		for i, value := range row {
			fixture.AssertRawValue(c.t, c.b.PG, r.types[i], value)
			row[i] = fixture.Normalize(value)
			if c.b.PG && r.types[i] == "OID" {
				n, err := strconv.ParseInt(row[i].(string), 10, 64)
				if err != nil {
					c.t.Fatal(err)
				}
				row[i] = n
			}
		}
		got = append(got, row)
	}
	if err := r.rows.Err(); err != nil {
		c.t.Fatal(err)
	}
	if err := r.rows.Close(); err != nil {
		c.t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		c.t.Fatalf("retained rows got %#v want %#v", got, want)
	}
}
