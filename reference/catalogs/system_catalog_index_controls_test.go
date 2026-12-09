package reference_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

// TestReferenceSystemCatalogIndexNativeControls verifies retained snapshots,
// Dump/Restore/Reset isolation, failed/canceled controls and peer/cluster
// preservation across native control boundaries.
func TestReferenceSystemCatalogIndexNativeControls(t *testing.T) {
	sysIndexSharedCase(t, "sir_control_peer", []string{"sir_control_role", "sir_control_member"}, sysIndexNativeControls)
}

func sysIndexNativeControls(c, peer *sysIndexCase, _ *sql.DB) {
	// Retired source-only definitions distinguish imported target identity
	// remapping from either server's fresh allocator sequence.
	for i := range 12 {
		name := "sir_control_hole_" + sysIndexOID(int64(i))
		c.exec("CREATE TABLE "+name+"(a int)", "DROP TABLE "+name)
	}
	c.exec(
		"CREATE TABLE sir_control(a int,b text)",
		"CREATE INDEX sir_control_ix ON sir_control(a)",
		"CREATE FUNCTION sir_ctrl_f(int) RETURNS int LANGUAGE SQL IMMUTABLE AS 'SELECT $1 + 1'",
		"CREATE FUNCTION sir_ctrl_f(text) RETURNS int LANGUAGE SQL IMMUTABLE AS 'SELECT length($1)'",
		"CREATE ROLE sir_control_role",
		"CREATE ROLE sir_control_member",
		"GRANT sir_control_role TO sir_control_member",
		"ALTER ROLE sir_control_role SET work_mem='96kB'",
	)
	c.run(c.conn, fixture.Exec("INSERT INTO sir_control VALUES(7,'retained')", 1))

	role := c.oid("SELECT oid FROM pg_authid WHERE rolname='sir_control_role'")
	table := c.oid("SELECT oid FROM pg_class WHERE relname='sir_control'")
	peerTable := peer.oid("SELECT oid FROM pg_class WHERE relname='sir_peer_rows'")

	classQ := "SELECT oid,relname FROM pg_class WHERE relname IN ('sir_control','sir_control_renamed')"
	procQ := "SELECT proname,proargtypes FROM pg_proc WHERE proname='sir_ctrl_f' AND pronamespace='public'::regnamespace ORDER BY proargtypes"
	checkProcs := func() {
		c.both(fixture.Select(procQ, []string{"proname", "proargtypes"}, []string{"NAME", "OIDVECTOR"},
			[][]any{{"sir_ctrl_f", "23"}, {"sir_ctrl_f", "25"}}))
		c.both(fixture.Select("SELECT sir_ctrl_f(41) AS n,sir_ctrl_f('abc'::text) AS l",
			[]string{"n", "l"}, []string{"INT4", "INT4"}, [][]any{{int64(42), int64(3)}}))
	}
	c.both(fixture.Select(classQ, []string{"oid", "relname"}, []string{"OID", "NAME"}, [][]any{{table, "sir_control"}}))
	checkProcs()

	oldClass := sysIndexRetain(c, "SELECT oid,relname FROM pg_class WHERE oid=$1::oid", []string{"oid", "relname"}, []string{"OID", "NAME"}, table)
	defer oldClass.rows.Close()
	oldData := sysIndexRetain(c, "SELECT a,b FROM sir_control", []string{"a", "b"}, []string{"INT4", "TEXT"})
	defer oldData.rows.Close()

	c.exec("ALTER TABLE sir_control RENAME TO sir_control_renamed")
	c.both(fixture.Select(classQ, []string{"oid", "relname"}, []string{"OID", "NAME"}, [][]any{{table, "sir_control_renamed"}}))
	c.duplicate("CREATE TABLE sir_control_renamed(a int)", "42P07", `relation "sir_control_renamed" already exists`)
	sysIndexControlMetadata(c, table)

	cluster := func() {
		sysIndexBothAttachments(c, peer, sysIndexRoleRows(role, "sir_control_role", false))
		sysIndexBothAttachments(c, peer, fixture.Select("SELECT setdatabase,setrole,setconfig FROM pg_db_role_setting WHERE setrole=$1::oid",
			[]string{"setdatabase", "setrole", "setconfig"}, []string{"OID", "OID", "_TEXT"}, [][]any{{int64(0), role, "{work_mem=96kB}"}}, role))
		for _, endpoint := range []*sysIndexCase{c, peer} {
			endpoint.count("SELECT count(*) AS n FROM pg_auth_members WHERE roleid=$1::oid AND member=(SELECT oid FROM pg_authid WHERE rolname='sir_control_member')", 1, role)
		}
		sysIndexPeerRows(peer)
		peer.both(fixture.Select("SELECT oid,relname FROM pg_class WHERE oid=$1::oid", []string{"oid", "relname"}, []string{"OID", "NAME"}, [][]any{{peerTable, "sir_peer_rows"}}, peerTable))
	}
	cluster()

	if !c.b.PG {
		var dump bytes.Buffer
		if err := stuntgres.Dump(c.p.Ctx, c.p.Native, &dump); err != nil {
			c.t.Fatal(err)
		}
		text := dump.String()
		if !strings.Contains(text, "sir_control_renamed") || !strings.Contains(text, "sir_ctrl_f") || !strings.Contains(text, "retained") {
			c.t.Fatal("logical user snapshot missing definitions/overloads/data")
		}
		for _, d := range sysIndexDeclarations {
			if strings.Contains(text, d.name) {
				c.t.Fatal("dump serialized system catalog index", d.name)
			}
		}
		if strings.Contains(text, "CREATE TABLE pg_catalog.") || strings.Contains(text, `CREATE TABLE "pg_catalog".`) ||
			strings.Contains(text, "ON pg_catalog.") || strings.Contains(text, `ON "pg_catalog".`) {
			c.t.Fatal("dump serialized pg_catalog table or index DDL")
		}

		unchanged := func() {
			c.both(fixture.Select(classQ, []string{"oid", "relname"}, []string{"OID", "NAME"}, [][]any{{table, "sir_control_renamed"}}))
			c.both(fixture.Select("SELECT a,b FROM sir_control_renamed", []string{"a", "b"}, []string{"INT4", "TEXT"}, [][]any{{int64(7), "retained"}}))
			sysIndexControlMetadata(c, table)
			checkProcs()
			cluster()
		}

		// Failed Restore (reader error) preserves target and peer state.
		readFailure := errors.New("system catalog index restore reader failure")
		err := stuntgres.Restore(c.p.Ctx, c.p.Native, &sysIndexFailReader{prefix: []byte("CREATE TABLE sir_unpublished(a int);"), failure: readFailure})
		sysIndexOrdinary(c.t, err, readFailure)
		unchanged()
		c.count("SELECT count(*) AS n FROM pg_class WHERE relname='sir_unpublished'", 0)

		// Failed Restore (invalid SQL) preserves target and peer state.
		badPrefix := "CREATE TABLE sir_unpublished(a int); INSERT INTO sir_unpublished VALUES("
		bad := fixture.ControlsReferenceDiagnostic("22P02", `invalid input syntax for type integer: "bad"`)
		bad.Position = fixture.Position(len(badPrefix) + 1)
		fixture.AssertDiagnostic(c.t, stuntgres.Restore(c.p.Ctx, c.p.Native, strings.NewReader(badPrefix+"'bad');")), &bad)
		unchanged()
		c.count("SELECT count(*) AS n FROM pg_class WHERE relname='sir_unpublished'", 0)

		// Pre-canceled controls and held query return ordinary context.Canceled.
		ctx, cancel := context.WithCancel(c.p.Ctx)
		cancel()
		var canceledDump bytes.Buffer
		for _, err := range []error{
			stuntgres.Restore(ctx, c.p.Native, bytes.NewReader(dump.Bytes())),
			stuntgres.Reset(ctx, c.p.Native),
			stuntgres.Dump(ctx, c.p.Native, &canceledDump),
		} {
			sysIndexOrdinary(c.t, err, context.Canceled)
		}
		if canceledDump.Len() != 0 {
			c.t.Fatal("pre-canceled Dump wrote bytes")
		}
		rows, err := c.hold(classQ).QueryContext(ctx, classQ)
		if rows != nil {
			rows.Close()
			c.t.Fatal("pre-canceled held query exposed rows")
		}
		sysIndexOrdinary(c.t, err, context.Canceled)
		unchanged()

		// Dump -> Restore roundtrip produces fresh target-owned keys and preserves peer/cluster state.
		if err := stuntgres.Restore(c.p.Ctx, c.p.Native, bytes.NewReader(dump.Bytes())); err != nil {
			c.t.Fatal(err)
		}
		restored := c.oid("SELECT oid FROM pg_class WHERE relname='sir_control_renamed'")
		if restored == table {
			c.t.Fatal("source-only identity holes did not distinguish imported target authority")
		}
		c.both(fixture.Select(classQ, []string{"oid", "relname"}, []string{"OID", "NAME"}, [][]any{{restored, "sir_control_renamed"}}))
		c.both(fixture.Select("SELECT a,b FROM sir_control_renamed", []string{"a", "b"}, []string{"INT4", "TEXT"}, [][]any{{int64(7), "retained"}}))
		sysIndexControlMetadata(c, restored)
		checkProcs()
		cluster()

		// Subsequent ordinary DDL continues to maintain the restored catalog keys.
		c.exec("ALTER TABLE sir_control_renamed RENAME TO sir_control")
		c.both(fixture.Select(classQ, []string{"oid", "relname"}, []string{"OID", "NAME"}, [][]any{{restored, "sir_control"}}))

		// Reset clears target objects while retaining peer database data and cluster roles.
		if err := stuntgres.Reset(c.p.Ctx, c.p.Native); err != nil {
			c.t.Fatal(err)
		}
		c.both(fixture.Select(classQ, []string{"oid", "relname"}, []string{"OID", "NAME"}, nil))
		c.both(fixture.Select(procQ, []string{"proname", "proargtypes"}, []string{"NAME", "OIDVECTOR"}, nil))
		cluster()

		// Pre-restore / pre-reset retained results remain readable with intact metadata.
		oldClass.consume(c, [][]any{{table, "sir_control"}})
		oldData.consume(c, [][]any{{int64(7), "retained"}})
	} else {
		oldClass.consume(c, [][]any{{table, "sir_control"}})
		oldData.consume(c, [][]any{{int64(7), "retained"}})
		c.exec("DROP TABLE sir_control_renamed", "DROP FUNCTION sir_ctrl_f(int),sir_ctrl_f(text)")
		c.both(fixture.Select(classQ, []string{"oid", "relname"}, []string{"OID", "NAME"}, nil))
	}
	c.exec("ALTER ROLE sir_control_role RESET ALL", "REVOKE sir_control_role FROM sir_control_member", "DROP ROLE sir_control_role,sir_control_member")
}

func sysIndexControlMetadata(c *sysIndexCase, table int64) {
	c.both(fixture.Select("SELECT i.indrelid,c.relname,i.indkey,i.indisvalid,i.indisready,i.indislive FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid WHERE i.indrelid=$1::oid",
		[]string{"indrelid", "relname", "indkey", "indisvalid", "indisready", "indislive"},
		[]string{"OID", "NAME", "INT2VECTOR", "BOOL", "BOOL", "BOOL"},
		[][]any{{table, "sir_control_ix", "1", true, true, true}}, table))
	c.both(fixture.Select("SELECT attnum,attname,atttypid FROM pg_attribute WHERE attrelid=$1::oid AND attnum>0 ORDER BY attnum",
		[]string{"attnum", "attname", "atttypid"}, []string{"INT2", "NAME", "OID"},
		[][]any{{int64(1), "a", int64(23)}, {int64(2), "b", int64(25)}}, table))
}

type sysIndexFailReader struct {
	prefix  []byte
	failure error
}

func (r *sysIndexFailReader) Read(p []byte) (int, error) {
	if len(r.prefix) == 0 {
		return 0, r.failure
	}
	n := copy(p, r.prefix)
	r.prefix = r.prefix[n:]
	return n, nil
}

var _ io.Reader = (*sysIndexFailReader)(nil)

func sysIndexOrdinary(t *testing.T, err, want error) {
	t.Helper()
	var sqlstate interface{ SQLState() string }
	if !errors.Is(err, want) || errors.As(err, &sqlstate) {
		t.Fatalf("ordinary error got %T %v want %v", err, err, want)
	}
}
