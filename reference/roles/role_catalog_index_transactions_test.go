package reference_test

import (
	"context"
	"testing"

	"stuntgres/reference/fixture"
)

// TestReferenceRoleCatalogIndexTransactions verifies transaction-private
// visibility across local DDL/functions and shared role catalogs, atomic
// COMMIT, ROLLBACK and nested SAVEPOINT restoration, and concurrent same-name
// CREATE ROLE conflict semantics alongside disjoint commits.
func TestReferenceRoleCatalogIndexTransactions(t *testing.T) {
	for _, phase := range []string{"private_commit_rollback", "same_name_concurrency"} {
		t.Run(phase, func(t *testing.T) {
			roleCatIdxSharedCase(t, "rcidx_tx_peer",
				[]string{"rcidx_tx_role", "rcidx_tx_renamed", "rcidx_tx_nested", "rcidx_tx_rollback", "rcidx_tx_member", "rcidx_race_role", "rcidx_race_disjoint"},
				func(c, peer *roleCatIdxCase) {
					if phase == "same_name_concurrency" {
						roleCatIdxSameNameConcurrency(c, peer)
						return
					}
					roleCatIdxTransactionVisibility(c, peer)
				})
		})
	}
}

func roleCatIdxTransactionVisibility(c, peer *roleCatIdxCase) {
	observer, err := c.b.DB.Conn(c.p.Ctx)
	if err != nil {
		c.t.Fatal(err)
	}
	defer observer.Close()
	defer c.conn.ExecContext(c.p.Ctx, "ROLLBACK")

	classQ := "SELECT relname FROM pg_class WHERE relname IN ('rcidx_tx_table','rcidx_tx_table_renamed','rcidx_tx_nested_table') ORDER BY relname"
	roleQ := "SELECT rolname FROM pg_authid WHERE rolname IN ('rcidx_tx_role','rcidx_tx_renamed','rcidx_tx_nested') ORDER BY rolname"
	procQ := "SELECT proname,proargtypes FROM pg_proc WHERE proname IN ('rcidx_tx_fn','rcidx_tx_fn_renamed','rcidx_tx_nested_fn') AND pronamespace='public'::regnamespace ORDER BY proname"

	classes := func(e fixture.Executor, names ...string) {
		rows := [][]any{}
		for _, n := range names {
			rows = append(rows, []any{n})
		}
		c.run(e, fixture.Select(classQ, []string{"relname"}, []string{"NAME"}, rows))
	}
	roles := func(e fixture.Executor, names ...string) {
		rows := [][]any{}
		for _, n := range names {
			rows = append(rows, []any{n})
		}
		c.run(e, fixture.Select(roleQ, []string{"rolname"}, []string{"NAME"}, rows))
	}
	procs := func(e fixture.Executor, names ...string) {
		rows := [][]any{}
		for _, n := range names {
			rows = append(rows, []any{n, "23"})
		}
		c.run(e, fixture.Select(procQ, []string{"proname", "proargtypes"}, []string{"NAME", "OIDVECTOR"}, rows))
	}

	// Prepare once against the empty committed predecessor before any transaction DDL.
	classHeld, roleHeld, procHeld := c.hold(classQ), c.hold(roleQ), c.hold(procQ)
	classes(classHeld)
	roles(roleHeld)
	procs(procHeld)

	c.exec("CREATE ROLE rcidx_tx_member")
	member := c.oid("SELECT oid FROM pg_authid WHERE rolname='rcidx_tx_member'")

	c.exec(
		"BEGIN",
		"CREATE ROLE rcidx_tx_role",
		"CREATE TABLE rcidx_tx_table(a int)",
		"CREATE FUNCTION rcidx_tx_fn(int) RETURNS int LANGUAGE SQL IMMUTABLE AS 'SELECT $1'",
	)
	table := c.oid("SELECT oid FROM pg_class WHERE relname='rcidx_tx_table'")
	role := c.oid("SELECT oid FROM pg_authid WHERE rolname='rcidx_tx_role'")
	fn := c.oid("SELECT oid FROM pg_proc WHERE proname='rcidx_tx_fn' AND proargtypes='23'::oidvector")
	c.exec("GRANT rcidx_tx_role TO rcidx_tx_member", "ALTER ROLE rcidx_tx_role SET work_mem='64kB'")
	membership := c.oid("SELECT oid FROM pg_auth_members WHERE roleid=$1::oid AND member=$2::oid", role, member)

	memberQ := "SELECT oid,roleid,member FROM pg_auth_members WHERE roleid=$1::oid AND member=$2::oid"
	settingQ := "SELECT setdatabase,setrole,setconfig FROM pg_db_role_setting WHERE setrole=$1::oid"
	ownShared := func(present bool, config string) {
		var rows [][]any
		if present {
			rows = [][]any{{membership, role, member}}
		}
		c.both(fixture.Select(memberQ, []string{"oid", "roleid", "member"}, []string{"OID", "OID", "OID"}, rows, role, member))
		c.both(fixture.Select(settingQ, []string{"setdatabase", "setrole", "setconfig"}, []string{"OID", "OID", "_TEXT"}, [][]any{{int64(0), role, config}}, role))
	}
	peerShared := func(committed bool) {
		var edges, settings [][]any
		if committed {
			edges = [][]any{{membership, role, member}}
			settings = [][]any{{int64(0), role, "{work_mem=64kB}"}}
		}
		for _, step := range []fixture.Step{
			fixture.Select(memberQ, []string{"oid", "roleid", "member"}, []string{"OID", "OID", "OID"}, edges, role, member),
			fixture.Select(settingQ, []string{"setdatabase", "setrole", "setconfig"}, []string{"OID", "OID", "_TEXT"}, settings, role),
		} {
			c.run(observer, step)
			peer.both(step)
		}
	}

	// Owner sees private table, role, function, membership and setting; peers see predecessor.
	ownShared(true, "{work_mem=64kB}")
	peerShared(false)
	classes(c.conn, "rcidx_tx_table")
	classes(classHeld, "rcidx_tx_table")
	roles(c.conn, "rcidx_tx_role")
	roles(roleHeld, "rcidx_tx_role")
	procs(c.conn, "rcidx_tx_fn")
	procs(procHeld, "rcidx_tx_fn")
	classes(observer)
	roles(observer)
	procs(observer)
	peer.both(fixture.Select(roleQ, []string{"rolname"}, []string{"NAME"}, nil))

	// Nested savepoints and ROLLBACK TO SAVEPOINT restore exact predecessor probes.
	c.exec(
		"SAVEPOINT outer_mark",
		"ALTER ROLE rcidx_tx_role RENAME TO rcidx_tx_renamed",
		"ALTER TABLE rcidx_tx_table RENAME TO rcidx_tx_table_renamed",
		"ALTER FUNCTION rcidx_tx_fn(int) RENAME TO rcidx_tx_fn_renamed",
		"SAVEPOINT inner_mark",
		"CREATE ROLE rcidx_tx_nested",
		"CREATE TABLE rcidx_tx_nested_table(a int)",
		"CREATE FUNCTION rcidx_tx_nested_fn(int) RETURNS int LANGUAGE SQL IMMUTABLE AS 'SELECT 2'",
	)
	roles(roleHeld, "rcidx_tx_nested", "rcidx_tx_renamed")
	classes(classHeld, "rcidx_tx_nested_table", "rcidx_tx_table_renamed")
	procs(procHeld, "rcidx_tx_fn_renamed", "rcidx_tx_nested_fn")
	c.exec("REVOKE rcidx_tx_renamed FROM rcidx_tx_member", "ALTER ROLE rcidx_tx_renamed SET work_mem='256kB'")
	ownShared(false, "{work_mem=256kB}")
	peerShared(false)

	c.exec("ROLLBACK TO inner_mark")
	roles(roleHeld, "rcidx_tx_renamed")
	classes(classHeld, "rcidx_tx_table_renamed")
	procs(procHeld, "rcidx_tx_fn_renamed")
	ownShared(true, "{work_mem=64kB}")
	peerShared(false)

	c.exec("RELEASE inner_mark", "ROLLBACK TO outer_mark")
	roles(roleHeld, "rcidx_tx_role")
	classes(classHeld, "rcidx_tx_table")
	procs(procHeld, "rcidx_tx_fn")
	c.both(roleCatIdxRoleRows(role, "rcidx_tx_role", false))
	c.both(fixture.Select("SELECT oid FROM pg_class WHERE relname='rcidx_tx_table'", []string{"oid"}, []string{"OID"}, [][]any{{table}}))
	c.both(fixture.Select("SELECT oid FROM pg_proc WHERE proname='rcidx_tx_fn' AND proargtypes='23'::oidvector", []string{"oid"}, []string{"OID"}, [][]any{{fn}}))
	c.exec("RELEASE outer_mark")

	// Disjoint peer commits before our COMMIT survive atomic publication.
	peer.exec("CREATE ROLE rcidx_tx_rollback", "CREATE TABLE rcidx_peer_disjoint(a int)")
	peer.run(peer.conn, fixture.Exec("INSERT INTO rcidx_peer_disjoint VALUES(9)", 1))
	c.exec("COMMIT")

	roles(observer, "rcidx_tx_role")
	classes(observer, "rcidx_tx_table")
	procs(observer, "rcidx_tx_fn")
	roleCatIdxBothAttachments(c, peer, roleCatIdxRoleRows(role, "rcidx_tx_role", false))
	ownShared(true, "{work_mem=64kB}")
	peerShared(true)
	peer.count("SELECT count(*) AS n FROM pg_authid WHERE rolname='rcidx_tx_rollback'", 1)
	peer.both(fixture.Select("SELECT a FROM rcidx_peer_disjoint", []string{"a"}, []string{"INT4"}, [][]any{{int64(9)}}))

	// Full ROLLBACK restores exact predecessor probes with zero leakage.
	c.exec(
		"BEGIN",
		"ALTER ROLE rcidx_tx_role RENAME TO rcidx_tx_renamed",
		"ALTER TABLE rcidx_tx_table RENAME TO rcidx_tx_table_renamed",
		"ALTER FUNCTION rcidx_tx_fn(int) RENAME TO rcidx_tx_fn_renamed",
	)
	roles(roleHeld, "rcidx_tx_renamed")
	classes(classHeld, "rcidx_tx_table_renamed")
	procs(procHeld, "rcidx_tx_fn_renamed")
	c.exec("REVOKE rcidx_tx_renamed FROM rcidx_tx_member", "ALTER ROLE rcidx_tx_renamed SET work_mem='512kB'")
	ownShared(false, "{work_mem=512kB}")
	peerShared(true)
	roles(observer, "rcidx_tx_role")
	classes(observer, "rcidx_tx_table")
	procs(observer, "rcidx_tx_fn")

	c.exec("ROLLBACK")
	roles(roleHeld, "rcidx_tx_role")
	classes(classHeld, "rcidx_tx_table")
	procs(procHeld, "rcidx_tx_fn")
	ownShared(true, "{work_mem=64kB}")
	peerShared(true)
	c.both(roleCatIdxRoleRows(role, "rcidx_tx_role", false))
	c.both(fixture.Select("SELECT oid FROM pg_class WHERE relname='rcidx_tx_table'", []string{"oid"}, []string{"OID"}, [][]any{{table}}))
	c.both(fixture.Select("SELECT oid FROM pg_proc WHERE proname='rcidx_tx_fn' AND proargtypes='23'::oidvector", []string{"oid"}, []string{"OID"}, [][]any{{fn}}))

	c.exec(
		"ALTER ROLE rcidx_tx_role RESET ALL",
		"REVOKE rcidx_tx_role FROM rcidx_tx_member",
		"DROP FUNCTION rcidx_tx_fn(int)",
		"DROP TABLE rcidx_tx_table",
		"DROP ROLE rcidx_tx_role,rcidx_tx_rollback,rcidx_tx_member",
	)
	peer.exec("DROP TABLE rcidx_peer_disjoint")
}

func roleCatIdxSameNameConcurrency(c, peer *roleCatIdxCase) {
	// Deterministic role-lock observer gates the waiter; no sleeps or race order.
	holderPID := fixture.RoleTransactionPID(c.t, c.p, c.b, c.conn)
	workerPID := fixture.RoleTransactionPID(c.t, c.p, peer.b, peer.conn)
	q := "CREATE ROLE rcidx_race_role LOGIN"
	statement := peer.hold(q).Statement
	defer c.conn.ExecContext(c.p.Ctx, "ROLLBACK")
	defer peer.conn.ExecContext(c.p.Ctx, "ROLLBACK")

	c.exec("BEGIN", "CREATE ROLE rcidx_race_role")
	winner := c.oid("SELECT oid FROM pg_authid WHERE rolname='rcidx_race_role'")
	peer.exec("BEGIN")

	ctx, cancel := context.WithCancel(c.p.Ctx)
	defer cancel()
	completed := make(chan struct{})
	join := fixture.LockOperation(c.t, ctx, func(ctx context.Context) fixture.RelationOutcome {
		defer close(completed)
		r, err := statement.ExecContext(ctx)
		return fixture.RelationOutcome{Result: r, Err: err}
	})
	joined := false
	defer func() {
		cancel()
		if !joined {
			joined = true
			join()
		}
	}()

	fixture.RoleTransactionWait(c.t, c.p, c.b, workerPID, holderPID, completed)
	// Disjoint commits while the waiter is blocked both survive.
	fixture.RunStep(c.t, c.p.Ctx, c.b.DB, c.b.Recorder, fixture.Exec("CREATE ROLE rcidx_race_disjoint CREATEDB", 0))
	fixture.RunStep(c.t, c.p.Ctx, peer.b.DB, peer.b.Recorder, fixture.Exec("INSERT INTO rcidx_peer_rows VALUES(10)", 1))
	c.exec("COMMIT")

	outcome := join()
	joined = true
	if outcome.Rows != nil {
		outcome.Rows.Close()
		c.t.Fatal("failed CREATE ROLE exposed rows")
	}
	if outcome.Result != nil {
		c.t.Fatal("failed CREATE ROLE exposed result")
	}
	want := fixture.ControlsReferenceDiagnostic("23505", `duplicate key value violates unique constraint "pg_authid_rolname_index"`)
	want.Detail, want.Schema, want.Table, want.Constraint = "Key (rolname)=(rcidx_race_role) already exists.", "pg_catalog", "pg_authid", "pg_authid_rolname_index"
	fixture.AssertDiagnostic(c.t, outcome.Err, &want)

	peer.run(peer.conn, fixture.ErrorDiagnostic("SELECT 1", fixture.ControlsReferenceDiagnostic("25P02", "current transaction is aborted, commands ignored until end of transaction block")))
	peer.exec("ROLLBACK")

	roleCatIdxBothAttachments(c, peer, roleCatIdxRoleRows(winner, "rcidx_race_role", false))
	for _, ep := range []*roleCatIdxCase{c, peer} {
		ep.count("SELECT count(*) AS n FROM pg_authid WHERE rolname='rcidx_race_role'", 1)
		ep.both(fixture.Select("SELECT rolname,rolcreatedb FROM pg_authid WHERE rolname='rcidx_race_disjoint'",
			[]string{"rolname", "rolcreatedb"}, []string{"NAME", "BOOL"}, [][]any{{"rcidx_race_disjoint", true}}))
	}
	peer.both(fixture.Select("SELECT a FROM rcidx_peer_rows ORDER BY a", []string{"a"}, []string{"INT4"}, [][]any{{int64(9)}, {int64(10)}}))
	peer.run(peer.conn, fixture.Exec("DELETE FROM rcidx_peer_rows WHERE a=10", 1))
	c.exec("DROP ROLE rcidx_race_role,rcidx_race_disjoint")
}
