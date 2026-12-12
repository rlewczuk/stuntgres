package reference_test

import (
	"bytes"
	"database/sql"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

// TestReferenceSystemCatalogIndexFeatureSmoke executes the six public/native
// phases of the feature smoke contract; private root reconstruction and
// consumption proofs live in internal/engine/core/enginetests/catalogindexes.
func TestReferenceSystemCatalogIndexFeatureSmoke(t *testing.T) {
	sysIndexSharedCase(t, "sir_smoke_peer", []string{"sir_smoke_role", "sir_smoke_member"}, func(c, peer *sysIndexCase, _ *sql.DB) {
		// Phase 1: table/index creation, direct + held probes, retained result across RENAME, duplicate 42P07.
		c.exec("CREATE TABLE sir_smoke(a int)", "CREATE INDEX sir_smoke_ix ON sir_smoke(a)")
		c.run(c.conn, fixture.Exec("INSERT INTO sir_smoke VALUES(7)", 1))
		table := c.oid("SELECT oid FROM pg_class WHERE relname='sir_smoke'")
		classQ := "SELECT oid,relname FROM pg_class WHERE oid=$1::oid"
		c.both(fixture.Select(classQ, []string{"oid", "relname"}, []string{"OID", "NAME"}, [][]any{{table, "sir_smoke"}}, table))
		old := sysIndexRetain(c, classQ, []string{"oid", "relname"}, []string{"OID", "NAME"}, table)
		defer old.rows.Close()
		c.exec("ALTER TABLE sir_smoke RENAME TO sir_smoke_renamed")
		c.both(fixture.Select(classQ, []string{"oid", "relname"}, []string{"OID", "NAME"}, [][]any{{table, "sir_smoke_renamed"}}, table))
		c.duplicate("CREATE TABLE sir_smoke_renamed(a int)", "42P07", `relation "sir_smoke_renamed" already exists`)
		old.consume(c, [][]any{{table, "sir_smoke"}})

		// Phase 2: pg_proc overload selection through typed oidvector proargtypes.
		c.exec(
			"CREATE FUNCTION sir_f(int) RETURNS int LANGUAGE SQL IMMUTABLE AS 'SELECT 1'",
			"CREATE FUNCTION sir_f(text) RETURNS int LANGUAGE SQL IMMUTABLE AS 'SELECT 2'",
		)
		intFn := c.oid("SELECT oid FROM pg_proc WHERE proname='sir_f' AND proargtypes='23'::oidvector")
		textFn := c.oid("SELECT oid FROM pg_proc WHERE proname='sir_f' AND proargtypes='25'::oidvector")
		if intFn == textFn {
			c.t.Fatal("overloads collapsed to one pg_proc OID")
		}
		procQ := "SELECT oid FROM pg_proc WHERE proname='sir_f' AND proargtypes='23'::oidvector"
		c.both(fixture.Select(procQ, []string{"oid"}, []string{"OID"}, [][]any{{intFn}}))

		// Phase 3: system catalog index protection (42501) leaves pg_index valid.
		c.fail("DROP INDEX pg_class_oid_index", "42501", `permission denied: "pg_class_oid_index" is a system catalog`)
		c.both(fixture.Select("SELECT c.relname,i.indisvalid,i.indisready,i.indislive FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid WHERE i.indexrelid=2662::oid",
			[]string{"relname", "indisvalid", "indisready", "indislive"}, []string{"NAME", "BOOL", "BOOL", "BOOL"},
			[][]any{{"pg_class_oid_index", true, true, true}}))

		// Phase 4: shared role/membership/setting keys identical across both databases + duplicate 42710.
		c.exec(
			"CREATE ROLE sir_smoke_role",
			"CREATE ROLE sir_smoke_member",
			"GRANT sir_smoke_role TO sir_smoke_member",
			"ALTER ROLE sir_smoke_role SET work_mem='64kB'",
		)
		role := c.oid("SELECT oid FROM pg_authid WHERE rolname='sir_smoke_role'")
		c.duplicate("CREATE ROLE sir_smoke_role", "42710", `role "sir_smoke_role" already exists`)
		cluster := func() {
			sysIndexBothAttachments(c, peer, sysIndexRoleRows(role, "sir_smoke_role", false))
			for _, endpoint := range []*sysIndexCase{c, peer} {
				endpoint.both(fixture.Select("SELECT setdatabase,setrole,setconfig FROM pg_db_role_setting WHERE setrole=$1::oid",
					[]string{"setdatabase", "setrole", "setconfig"}, []string{"OID", "OID", "_TEXT"}, [][]any{{int64(0), role, "{work_mem=64kB}"}}, role))
				endpoint.count("SELECT count(*) AS n FROM pg_auth_members WHERE roleid=$1::oid AND member=(SELECT oid FROM pg_authid WHERE rolname='sir_smoke_member')", 1, role)
			}
			sysIndexPeerRows(peer)
		}
		cluster()

		// Phase 5: DROP + CREATE same name allocates a fresh OID; old OID probe is empty.
		c.exec("DROP TABLE sir_smoke_renamed", "CREATE TABLE sir_smoke_renamed(a int)", "CREATE INDEX sir_smoke_fresh_ix ON sir_smoke_renamed(a)")
		fresh := c.oid("SELECT oid FROM pg_class WHERE relname='sir_smoke_renamed'")
		if fresh == table {
			c.t.Fatal("drop/recreate reused retired identity")
		}
		c.both(fixture.Select(classQ, []string{"oid", "relname"}, []string{"OID", "NAME"}, nil, table))
		c.run(c.conn, fixture.Exec("INSERT INTO sir_smoke_renamed VALUES(7)", 1))
		currentQ := "SELECT c.oid,c.relname,i.indkey FROM pg_class c JOIN pg_index i ON i.indrelid=c.oid WHERE c.relname='sir_smoke_renamed'"
		c.both(fixture.Select(currentQ, []string{"oid", "relname", "indkey"}, []string{"OID", "NAME", "INT2VECTOR"}, [][]any{{fresh, "sir_smoke_renamed", "1"}}))

		// Phase 6: native-only Dump -> Restore roundtrip, Reset, retained pre-restore result.
		if !c.b.PG {
			retained := sysIndexRetain(c, "SELECT a FROM sir_smoke_renamed", []string{"a"}, []string{"INT4"})
			defer retained.rows.Close()
			var dump bytes.Buffer
			if err := stuntgres.Dump(c.p.Ctx, c.p.Native, &dump); err != nil {
				c.t.Fatal(err)
			}
			if err := stuntgres.Restore(c.p.Ctx, c.p.Native, bytes.NewReader(dump.Bytes())); err != nil {
				c.t.Fatal(err)
			}
			fresh = c.oid("SELECT oid FROM pg_class WHERE relname='sir_smoke_renamed'")
			restoredIntFn := c.oid("SELECT oid FROM pg_proc WHERE proname='sir_f' AND proargtypes='23'::oidvector")
			c.both(fixture.Select(currentQ, []string{"oid", "relname", "indkey"}, []string{"OID", "NAME", "INT2VECTOR"}, [][]any{{fresh, "sir_smoke_renamed", "1"}}))
			c.both(fixture.Select(procQ, []string{"oid"}, []string{"OID"}, [][]any{{restoredIntFn}}))
			c.both(fixture.Select("SELECT a FROM sir_smoke_renamed", []string{"a"}, []string{"INT4"}, [][]any{{int64(7)}}))
			cluster()
			if err := stuntgres.Reset(c.p.Ctx, c.p.Native); err != nil {
				c.t.Fatal(err)
			}
			c.both(fixture.Select(currentQ, []string{"oid", "relname", "indkey"}, []string{"OID", "NAME", "INT2VECTOR"}, nil))
			cluster()
			retained.consume(c, [][]any{{int64(7)}})
		} else {
			c.exec("DROP TABLE sir_smoke_renamed", "DROP FUNCTION sir_f(int),sir_f(text)")
			c.both(fixture.Select(currentQ, []string{"oid", "relname", "indkey"}, []string{"OID", "NAME", "INT2VECTOR"}, nil))
		}
		c.exec("REVOKE sir_smoke_role FROM sir_smoke_member")
		for _, endpoint := range []*sysIndexCase{c, peer} {
			endpoint.count("SELECT count(*) AS n FROM pg_auth_members WHERE roleid=$1::oid", 0, role)
		}
		c.exec("ALTER ROLE sir_smoke_role RESET ALL", "DROP ROLE sir_smoke_role,sir_smoke_member")
	})
}
