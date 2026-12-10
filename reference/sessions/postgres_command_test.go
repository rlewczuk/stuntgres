//go:build !noservertests

package reference_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/lib/pq"

	"stuntgres/reference/fixture"
)

func TestReferencePostgresCommandSettings(t *testing.T) {
	fixture.RunServerPostgresCommand(t, fixture.PostgresCommandOptions{
		User: fixture.ServerUser, Password: fixture.ServerPassword, Database: fixture.ServerDatabase,
		Args: []string{"-c", "fsync=off", "-N", "45", "--max-connections=50", "-c", "custom.x=1"},
		Config: `work_mem = '6MB'
work_mem '8MB' # last file assignment wins
max_connections = 23
DateStyle = 'German, DMY'
maintenance_work_mem = '32MB'
pg_trgm.similarity_threshold = 0.4
client_encoding = 'LATIN1'
temp_buffers = '4MB'
`,
	}, func(t *testing.T, f *fixture.PostgresCommandFixture) {
		ctx := f.Ctx
		dsn := f.DSN(f.User, f.Password, f.Database)
		cfg, err := pq.NewConfig(dsn)
		if err != nil {
			t.Fatal(err)
		}
		// Observe server defaults rather than the driver's usual startup overrides.
		cfg.Datestyle, cfg.ClientEncoding = "", ""
		connector, err := pq.NewConnectorConfig(cfg)
		if err != nil {
			t.Fatal(err)
		}
		pool := sql.OpenDB(connector)
		t.Cleanup(func() { pool.Close() })
		connect := func() *sql.Conn {
			conn, err := pool.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { conn.Close() })
			return conn
		}
		start := connect()
		preparedInput := connect()
		postgresCommandSetting(t, ctx, preparedInput, "client_encoding", "LATIN1", "configuration file")
		postgresCommandSetting(t, ctx, start, "fsync", "off", "command line")
		postgresCommandSetting(t, ctx, start, "max_connections", "50", "command line")
		postgresCommandSetting(t, ctx, start, "work_mem", "8MB", "configuration file")
		postgresCommandSetting(t, ctx, start, "DateStyle", "German, DMY", "configuration file")
		clusterExec(t, ctx, start, "SET maintenance_work_mem = '40MB'", "CREATE EXTENSION pg_trgm",
			"CREATE TEMP TABLE pgcmd_temp (n integer)", "INSERT INTO pgcmd_temp VALUES (1)")
		postgresCommandSetting(t, ctx, start, "pg_trgm.similarity_threshold", "0.4", "configuration file")
		postgresCommandSetting(t, ctx, start, "temp_buffers", "4MB", "configuration file")
		postgresCommandSetting(t, ctx, start, "client_encoding", "LATIN1", "configuration file")
		var encoded string
		if err := start.QueryRowContext(ctx, `SELECT chr(233)`).Scan(&encoded); err != nil || encoded != "\xe9" {
			t.Fatalf("LATIN1 text on the wire = %q, %v; want %q", encoded, err, "\xe9")
		}
		var file string
		var line int
		if err := start.QueryRowContext(ctx, `SELECT sourcefile,sourceline FROM pg_settings WHERE name='work_mem'`).Scan(&file, &line); err != nil || file != f.ConfigFile || line != 3 {
			t.Fatalf("work_mem file origin = (%q, %d), %v; want (%q, 3)", file, line, err, f.ConfigFile)
		}
		if err := start.QueryRowContext(ctx, `SELECT sourcefile,sourceline FROM pg_settings WHERE name='pg_trgm.similarity_threshold'`).Scan(&file, &line); err != nil || file != f.ConfigFile || line != 7 {
			t.Fatalf("pg_trgm.similarity_threshold file origin = (%q, %d), %v; want (%q, 7)", file, line, err, f.ConfigFile)
		}
		var custom string
		if err := start.QueryRowContext(ctx, `SELECT current_setting('custom.x')`).Scan(&custom); err != nil || custom != "1" {
			t.Fatalf("custom.x = %q, %v; want 1", custom, err)
		}
		const loadTime = `SELECT (extract(epoch FROM pg_conf_load_time()) * 1000000)::bigint`
		var before, after int64
		if err := start.QueryRowContext(ctx, loadTime).Scan(&before); err != nil {
			t.Fatal(err)
		}

		// Use a file-sourced port so reload must reject a restart-only change,
		// not merely leave a higher-priority command-line port in effect.
		reload := fmt.Sprintf(`port = %d
work_mem = '12MB'
max_connections = 24
DateStyle = YMD
maintenance_work_mem = '56MB'
pg_trgm.similarity_threshold = 0.5
client_encoding = 'UTF8'
temp_buffers = '16MB'
`, f.Port-1)
		f.Reload(t, reload, "")
		// Synchronize on another backend so the non-ASCII input really is the
		// first post-SIGHUP frame on both held sessions.
		reloaded := connect()
		postgresCommandAwaitWorkMem(t, ctx, reloaded, "12MB")
		const roundTrip = `SELECT 'é'::text`
		if err := start.QueryRowContext(ctx, roundTrip).Scan(&encoded); err != nil || encoded != "é" {
			t.Fatalf("first simple input after reload = %q, %v; want %q", encoded, err, "é")
		}
		stmt, err := preparedInput.PrepareContext(ctx, roundTrip)
		if err != nil {
			t.Fatal(err)
		}
		defer stmt.Close()
		if err := stmt.QueryRowContext(ctx).Scan(&encoded); err != nil || encoded != "é" {
			t.Fatalf("first extended input after reload = %q, %v; want %q", encoded, err, "é")
		}
		postgresCommandSetting(t, ctx, start, "work_mem", "12MB", "configuration file")
		postgresCommandSetting(t, ctx, start, "DateStyle", "German, YMD", "configuration file")
		postgresCommandSetting(t, ctx, start, "maintenance_work_mem", "40MB", "session")
		clusterExec(t, ctx, start, "RESET maintenance_work_mem")
		postgresCommandSetting(t, ctx, start, "maintenance_work_mem", "56MB", "configuration file")
		postgresCommandSetting(t, ctx, start, "pg_trgm.similarity_threshold", "0.5", "configuration file")
		postgresCommandSetting(t, ctx, start, "temp_buffers", "4MB", "configuration file")
		postgresCommandSetting(t, ctx, start, "client_encoding", "UTF8", "configuration file")
		if err := start.QueryRowContext(ctx, `SELECT chr(233)`).Scan(&encoded); err != nil || encoded != "é" {
			t.Fatalf("UTF8 text on the wire = %q, %v; want %q", encoded, err, "é")
		}
		if err := start.QueryRowContext(ctx, loadTime).Scan(&after); err != nil || after <= before {
			t.Fatalf("pg_conf_load_time after reload = %d, %v; want later than %d", after, err, before)
		}
		postgresCommandSetting(t, ctx, reloaded, "work_mem", "12MB", "configuration file")
		postgresCommandSetting(t, ctx, reloaded, "DateStyle", "German, YMD", "configuration file")
		postgresCommandSetting(t, ctx, reloaded, "temp_buffers", "16MB", "configuration file")
		postgresCommandSetting(t, ctx, reloaded, "max_connections", "50", "command line")
		postgresCommandSetting(t, ctx, reloaded, "port", strconv.Itoa(f.Port), "configuration file")

		// The valid line preceding the syntax error must not take effect.
		f.Reload(t, fmt.Sprintf("port = %d\nwork_mem = '20MB'\nfsync = =\n", f.Port),
			fmt.Sprintf("syntax error in file %q line 3", f.ConfigFile))
		rejected := connect()
		postgresCommandSetting(t, ctx, rejected, "work_mem", "12MB", "configuration file")
		postgresCommandSetting(t, ctx, rejected, "port", strconv.Itoa(f.Port), "configuration file")

		f.Reload(t, fmt.Sprintf("port = %d\n", f.Port), "")
		postgresCommandAwaitWorkMem(t, ctx, start, "4MB")
		postgresCommandSetting(t, ctx, start, "pg_trgm.similarity_threshold", "0.3", "default")
		reset := connect()
		postgresCommandSetting(t, ctx, reset, "work_mem", "4MB", "default")
		postgresCommandSetting(t, ctx, reset, "max_connections", "50", "command line")

		if err := start.QueryRowContext(ctx, loadTime).Scan(&before); err != nil {
			t.Fatal(err)
		}
		f.Reload(t, fmt.Sprintf("port = %d\n", f.Port), "")
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			if err := start.QueryRowContext(ctx, loadTime).Scan(&after); err != nil {
				t.Fatal(err)
			}
			if after > before {
				break
			}
			select {
			case <-ticker.C:
			case <-ctx.Done():
				t.Fatalf("pg_conf_load_time after identical reload = %d; want later than %d", after, before)
			}
		}
		fresh := connect()
		var freshLoad int64
		if err := fresh.QueryRowContext(ctx, loadTime).Scan(&freshLoad); err != nil || freshLoad <= before {
			t.Fatalf("fresh session pg_conf_load_time after identical reload = %d, %v; want later than %d", freshLoad, err, before)
		}
		f.Stop(t)
	})
}

func postgresCommandSetting(t *testing.T, ctx context.Context, conn *sql.Conn, name, show, source string) {
	t.Helper()
	var got string
	if err := conn.QueryRowContext(ctx, "SHOW "+name).Scan(&got); err != nil || got != show {
		t.Fatalf("SHOW %s = %q, %v; want %q", name, got, err, show)
	}
	stmt, err := conn.PrepareContext(ctx, `SELECT source FROM pg_settings WHERE name=$1`)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	if err := stmt.QueryRowContext(ctx, name).Scan(&got); err != nil || got != source {
		t.Fatalf("%s source = %q, %v; want %q", name, got, err, source)
	}
}

func postgresCommandAwaitWorkMem(t *testing.T, ctx context.Context, conn *sql.Conn, want string) {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	var got string
	for {
		if err := conn.QueryRowContext(ctx, "SHOW work_mem").Scan(&got); err != nil {
			t.Fatalf("waiting for work_mem = %q: %v", want, err)
		}
		if got == want {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("work_mem = %q; want %q after SIGHUP: %v", got, want, ctx.Err())
		case <-ticker.C:
		}
	}
}

func TestReferencePostgresCommandTransport(t *testing.T) {
	fixture.RunServerPostgresCommand(t, fixture.PostgresCommandOptions{
		User: fixture.ServerUser, Password: fixture.ServerPassword, Database: fixture.ServerDatabase,
	}, func(t *testing.T, f *fixture.PostgresCommandFixture) {
		ctx := f.Ctx
		clusterSocketFile(t, f.SocketPath(), os.ModeSocket)
		unix := clusterAuthConnect(t, ctx, f.UnixDSN(f.User, "", f.Database), "none")
		clusterAuthExec(t, ctx, unix, `CREATE TABLE pgcmd_rows (v integer); INSERT INTO pgcmd_rows VALUES (7)`)
		clusterAuthScalar(t, ctx, unix, `SELECT (inet_client_addr() IS NULL AND inet_server_addr() IS NULL)::text`, "true")

		dsn := f.DSN(f.User, f.Password, f.Database)
		tcp := clusterPQ(t, ctx, dsn)
		var row int
		if err := tcp.QueryRowContext(ctx, `SELECT v FROM pgcmd_rows WHERE v=$1 AND inet_client_addr() IS NOT NULL`, 7).Scan(&row); err != nil || row != 7 {
			t.Fatalf("TCP read of Unix insert = %d, %v; want 7", row, err)
		}
		postgresCommandFastStop(t, f, dsn)
		clusterPathsGone(t, f.SocketPath(), f.SocketPath()+".lock")
	})
}

func postgresCommandFastStop(t *testing.T, f *fixture.PostgresCommandFixture, dsn string) {
	t.Helper()
	// Use an authenticated TCP wire owner for the terminal response: a pooled
	// database/sql reconnection or EOF alone cannot prove administrative FATAL.
	victim := clusterAuthConnect(t, f.Ctx, dsn, "scram-sha-256")
	clusterAuthExec(t, f.Ctx, victim, `BEGIN; INSERT INTO pgcmd_rows VALUES (8)`)
	clusterAuthScalar(t, f.Ctx, victim, `SELECT v FROM pgcmd_rows WHERE v=8`, "8")
	if victim.TxStatus() != 'T' {
		t.Fatalf("victim transaction status = %q; want T", victim.TxStatus())
	}
	f.Signal(t, syscall.SIGINT)
	msg, err := victim.ReceiveMessage(f.Ctx)
	if err == nil {
		t.Fatalf("received %T, want an administrative FATAL", msg)
	}
	fixture.AssertDiagnostic(t, err, &fixture.Diagnostic{
		Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: "57P01",
		Message: "terminating connection due to administrator command",
	})
	f.WaitStopped(t)
}
