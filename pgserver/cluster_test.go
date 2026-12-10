package pgserver

import (
	"bufio"
	"context"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"stuntgres/internal/engine/session"
	"stuntgres/internal/pgsession"
	"stuntgres/internal/serverref"
	"stuntgres/internal/sqlstate"
)

func TestServerClusterStablePrincipal(t *testing.T) {
	const user = "proof_role"
	inner := md5.Sum([]byte("fixture-password" + user))
	verifier := hex.EncodeToString(inner[:])
	create := "CREATE ROLE " + user + " LOGIN PASSWORD 'md5" + verifier + "'"
	for _, tc := range []struct {
		name    string
		changes []string
		message string
	}{
		{"DroppedRecreated", []string{"DROP ROLE " + user, create}, `role "proof_role" does not exist`},
		{"LoginRevoked", []string{"ALTER ROLE " + user + " NOLOGIN"}, `role "proof_role" is not permitted to log in`},
		{"Renamed", []string{"ALTER ROLE " + user + " RENAME TO renamed", create}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := embeddedStart(t, Config{Listen: "127.0.0.1:0", Cluster: &ClusterConfig{
				HBA: []HBARule{{Type: "host", Address: "all", Method: "md5"}},
			}})
			mutateClusterRoles(t, s.cluster, create)
			conn, reader := clusterDial(t, s.Addr())
			clusterStartupPacket(t, conn, "user", user, "database", "postgres")
			tag, body := nextClusterFrame(t, reader)
			if tag != 'R' || len(body) != 8 || binary.BigEndian.Uint32(body) != 5 {
				t.Fatalf("expected an MD5 challenge, got %c (%d bytes)", tag, len(body))
			}

			// R(5) proves the auth snapshot preceded this mutation. The role changes
			// are committed and the bootstrap lease ended before the old proof is sent.
			mutateClusterRoles(t, s.cluster, tc.changes...)
			outer := md5.Sum(append([]byte(verifier), body[4:]...))
			msg := appendString(nil, "md5"+hex.EncodeToString(outer[:]))
			if _, err := conn.Write(append(appendInt32([]byte{'p'}, uint32(4+len(msg))), msg...)); err != nil {
				t.Fatal(err)
			}
			if tc.message != "" {
				expectClusterStartupFatal(t, reader, "28000", tc.message)
				return
			}
			expectClusterAuthOK(t, reader)
			settings := clusterReadReady(t, reader)
			if got := settings["session_authorization"]; got != "renamed" {
				t.Fatalf("password proof admitted %q instead of the original principal after rename", got)
			}
		})
	}
}

func TestServerClusterAdmissionOrder(t *testing.T) {
	s := embeddedStart(t, Config{Listen: "127.0.0.1:0", Cluster: &ClusterConfig{
		HBA: []HBARule{{Type: "host", Address: "all", Method: "trust"}},
	}})
	mutateClusterRoles(t, s.cluster,
		"CREATE ROLE limited_user LOGIN",
		"CREATE DATABASE limited_db CONNECTION LIMIT 1",
	)
	for _, tc := range []struct{ user, db, code, message string }{
		{"missing_user", "missing_db", "28000", `role "missing_user" does not exist`},
		{"postgres", "missing_db", "3D000", `database "missing_db" does not exist`},
		{"limited_user", "limited_db", "08P01", "missing setting in startup options"},
	} {
		conn, reader := clusterDial(t, s.Addr())
		clusterStartupPacket(t, conn, "user", tc.user, "database", tc.db, "options", "-c")
		expectClusterStartupFatal(t, reader, tc.code, tc.message)
	}
	// A rejected packet must not retain the single non-superuser admission.
	conn, reader := clusterDial(t, s.Addr())
	clusterStartupPacket(t, conn, "user", "limited_user", "database", "limited_db")
	expectClusterAuthOK(t, reader)
	clusterReadReady(t, reader)
}

func TestServerClusterStaleInitialRole(t *testing.T) {
	s := embeddedStart(t, Config{Cluster: &ClusterConfig{}})
	mutateClusterRoles(t, s.cluster,
		"CREATE ROLE startup_login LOGIN",
		"CREATE ROLE startup_target",
		"GRANT startup_target TO startup_login",
		"ALTER ROLE startup_login SET role = 'startup_target'",
	)
	ctx, cancel := context.WithTimeout(context.Background(), testLiveness)
	defer cancel()
	login, err := s.cluster.engine.ResolveLogin("startup_login")
	if err != nil {
		t.Fatal(err)
	}
	native, _, err := pgsession.Start(ctx, pgsession.StartConfig{
		Engine: s.cluster.engine, ID: 2, Principal: login, Role: "startup_login",
		LoadDefaults: func() (map[string]string, error) {
			// Admission has already captured the prior role default. Retire only
			// the default target, leaving the authenticated principal live.
			mutateClusterRoles(t, s.cluster,
				"ALTER ROLE startup_login RESET role",
				"DROP ROLE startup_target",
			)
			return nil, nil
		},
	})
	if native != nil {
		native.RequestEnd(session.CleanClose)
		_ = native.WaitEnd(ctx)
	}
	var d *sqlstate.Error
	if !errors.As(err, &d) || d.Code != "22023" || d.Message != `role "startup_target" does not exist` {
		t.Fatalf("stale role default misidentified as the authenticated login: %v", err)
	}
}

func TestServerClusterReferenceCredentials(t *testing.T) {
	const secret = "private-reference-value"
	for _, raw := range []string{
		"postgres://ref:" + secret + "@127.0.0.1:bad",
		"postgresql://ref:" + secret + "@127.0.0.1/forbidden",
		"postgres://ref:" + secret + "@127.0.0.1?" + secret + "=1",
	} {
		_, err := serverref.ParseCluster(raw)
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Fatalf("expected a redacted cluster-reference error, got %v", err)
		}
	}
	ref, err := serverref.ParseCluster("postgresql://ref:" + secret + "@127.0.0.1/?sslmode=require")
	if err != nil {
		t.Fatal(err)
	}
	app := ref.ForDatabase("app")
	if got := app.Display(); got != "postgres://ref@127.0.0.1:5432/app" {
		t.Fatalf("unexpected display reference %q", got)
	}
	password, found, err := referencePassword(&app)
	if err != nil || !found || password != secret {
		t.Fatal("mapping lost the configured URL password")
	}
	if ref.DBName != "" || ref.Database != "" || ref.Spec != "" {
		t.Fatal("cluster authority captured the connection's target or raw URL")
	}
	file := filepath.Join(t.TempDir(), "passfile")
	if err := os.WriteFile(file, []byte("127.0.0.1:5432:app:ref:first\n127.0.0.1:5432:postgres:ref:second\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PGPASSFILE", file)
	ref, err = serverref.ParseCluster("postgres://ref@127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ db, want string }{{"app", "first"}, {"postgres", "second"}} {
		selected := ref.ForDatabase(tc.db)
		got, found, err := referencePassword(&selected)
		if err != nil || !found || got != tc.want {
			t.Fatalf("passfile did not follow reference database %q", tc.db)
		}
	}
}

func mutateClusterRoles(t *testing.T, c *cluster, commands ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testLiveness)
	defer cancel()
	err := withBootstrapSession(ctx, c.engine, c.engine.Roles().BootstrapRef(), nil, func(boot *session.Session) error {
		for _, sql := range commands {
			if err := bootstrapExecute(ctx, c.engine, boot, sql); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func clusterDial(t *testing.T, addr net.Addr) (net.Conn, *bufio.Reader) {
	t.Helper()
	conn, err := net.DialTimeout(addr.Network(), addr.String(), testLiveness)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(testLiveness)); err != nil {
		t.Fatal(err)
	}
	return conn, bufio.NewReader(conn)
}

func clusterStartupPacket(t *testing.T, conn net.Conn, fields ...string) {
	t.Helper()
	body := appendInt32(nil, protocolVersion3)
	for _, field := range fields {
		body = appendString(body, field)
	}
	body = append(body, 0)
	if _, err := conn.Write(append(appendInt32(nil, uint32(len(body)+4)), body...)); err != nil {
		t.Fatal(err)
	}
}

func nextClusterFrame(t *testing.T, reader *bufio.Reader) (byte, []byte) {
	t.Helper()
	tag, body, err := readBackendMessage(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	return tag, body
}

func expectClusterAuthOK(t *testing.T, reader *bufio.Reader) {
	t.Helper()
	tag, body := nextClusterFrame(t, reader)
	if tag != 'R' || len(body) != 4 || binary.BigEndian.Uint32(body) != 0 {
		t.Fatalf("expected AuthenticationOk, got %c", tag)
	}
}

func expectClusterStartupFatal(t *testing.T, reader *bufio.Reader, code, message string) {
	t.Helper()
	expectClusterAuthOK(t, reader)
	tag, body := nextClusterFrame(t, reader)
	if tag != 'E' {
		t.Fatalf("expected ErrorResponse immediately after AuthenticationOk, got %c", tag)
	}
	fields := errorFields(body)
	if fields["code"] != code || fields["severity"] != "FATAL" || fields["message"] != message || fields["detail"] != "" {
		t.Fatalf("unexpected startup diagnostic: %v", fields)
	}
	if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected EOF after startup FATAL, got %v", err)
	}
}

func clusterReadReady(t *testing.T, reader *bufio.Reader) map[string]string {
	t.Helper()
	parameters := make(map[string]string)
	for {
		tag, body := nextClusterFrame(t, reader)
		switch tag {
		case 'S':
			name, value, _ := strings.Cut(string(body), "\x00")
			parameters[name] = strings.TrimSuffix(value, "\x00")
		case 'Z':
			return parameters
		case 'E':
			t.Fatalf("startup failed before ReadyForQuery: %v", errorFields(body))
		}
	}
}
