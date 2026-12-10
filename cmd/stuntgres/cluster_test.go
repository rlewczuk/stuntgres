package main

import (
	"io"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"stuntgres/pgserver"
)

func TestServerCLIClusterSources(t *testing.T) {
	clearConfigEnvironment(t)
	path := writeCLIConfig(t, t.TempDir(), "cluster.yaml", `cluster: true
listen: ""
socket-dir: cfg/socket
bootstrap-user: config_admin
bootstrap-password: config-bootstrap-secret
bootstrap-database: initial
hba:
  - local all all trust
  - host all all 127.0.0.1/32 md5
setting:
  - search_path=public, pg_catalog
  - app.tag=before=after
`)
	o := clusterOptions(t, "serve", "--config", path)
	wantDir, err := filepath.Abs("cfg/socket")
	if err != nil {
		t.Fatal(err)
	}
	if o.listen != "" || o.cluster.SocketDir != wantDir || o.cluster.BootstrapUser != "config_admin" ||
		o.cluster.BootstrapPassword != "config-bootstrap-secret" || o.cluster.BootstrapDatabase != "initial" {
		t.Fatal("config did not resolve Unix-only bootstrap options")
	}
	if want := []pgserver.HBARule{
		{Type: "local", Method: "trust"},
		{Type: "host", Address: "127.0.0.1/32", Method: "md5"},
	}; !slices.Equal(o.cluster.HBA, want) {
		t.Fatalf("config hba = %#v; want %#v", o.cluster.HBA, want)
	}
	if want := []string{"search_path=public, pg_catalog", "app.tag=before=after"}; !slices.Equal(o.cluster.Settings, want) {
		t.Fatalf("config settings = %#v; want %#v", o.cluster.Settings, want)
	}

	t.Setenv("STUNTGRES_LISTEN", "[::1]:")
	t.Setenv("STUNTGRES_BOOTSTRAP_USER", "env_admin")
	t.Setenv("STUNTGRES_BOOTSTRAP_PASSWORD", "env-bootstrap-secret")
	t.Setenv("STUNTGRES_HBA", "host\tall all ::1/128 scram-sha-256")
	t.Setenv("STUNTGRES_SETTING", "fsync=off app.tag=env")
	o = clusterOptions(t, "serve", "--config", path)
	if o.listen != "[::1]:" || o.cluster.BootstrapUser != "env_admin" || o.cluster.BootstrapPassword != "env-bootstrap-secret" {
		t.Fatal("environment did not override file options")
	}
	if want := []pgserver.HBARule{{Type: "host", Address: "::1/128", Method: "scram-sha-256"}}; !slices.Equal(o.cluster.HBA, want) {
		t.Fatalf("env hba = %#v; want %#v", o.cluster.HBA, want)
	}
	if want := []string{"fsync=off", "app.tag=env"}; !slices.Equal(o.cluster.Settings, want) {
		t.Fatalf("env settings = %#v; want %#v", o.cluster.Settings, want)
	}

	const password = "flag bootstrap=secret"
	const reference = "postgresql://oracle:ref-secret@localhost?sslmode=verify-full"
	o = clusterOptions(t, "start", "--config", path, "--listen=", "--bootstrap-password", password,
		"--bootstrap-user", "flag_admin", "-L", "logs", "-q", "--reference-timeout", "2s", "--reference-cluster", reference,
		"--hba", "local all all scram-sha-256", "--hba", "host all all all password",
		"-c", "app.tag=first, value", "--setting", "app.tag=second=value")
	if o.listen != "" || !o.background || !o.querylog || o.referenceTimeout != 2*time.Second ||
		o.cluster.BootstrapUser != "flag_admin" || o.cluster.BootstrapPassword != password || o.cluster.Reference != reference {
		t.Fatal("flags did not override environment options")
	}
	if want := []pgserver.HBARule{
		{Type: "local", Method: "scram-sha-256"},
		{Type: "host", Address: "all", Method: "password"},
	}; !slices.Equal(o.cluster.HBA, want) {
		t.Fatalf("flag hba = %#v; want %#v", o.cluster.HBA, want)
	}
	if want := []string{"app.tag=first, value", "app.tag=second=value"}; !slices.Equal(o.cluster.Settings, want) {
		t.Fatalf("flag settings = %#v; want %#v", o.cluster.Settings, want)
	}

	argv := serveArguments(o)
	for _, arg := range argv {
		if strings.Contains(arg, password) || strings.Contains(arg, "ref-secret") || arg == "--config" {
			t.Fatal("daemon arguments contain secrets or a config file dependency")
		}
	}
	environment := serveEnvironment([]string{
		"PGPASSFILE=/private/pgpass", "STUNTGRES_LISTEN=4444", "STUNTGRES_BOOTSTRAP_USER=stale",
		"STUNTGRES_HBA=garbage", "STUNTGRES_BOOTSTRAP_PASSWORD=stale", "STUNTGRES_REFERENCE_CLUSTER=stale",
	}, o)
	if len(environment) != 3 || !slices.Contains(environment, "PGPASSFILE=/private/pgpass") ||
		!slices.Contains(environment, "STUNTGRES_BOOTSTRAP_PASSWORD="+password) ||
		!slices.Contains(environment, "STUNTGRES_REFERENCE_CLUSTER="+reference) {
		t.Fatal("daemon environment did not preserve the passfile and replace inherited config with resolved secrets")
	}
	clearConfigEnvironment(t)
	for _, entry := range environment {
		key, value, _ := strings.Cut(entry, "=")
		t.Setenv(key, value)
	}
	o.background = false
	if child := clusterOptions(t, argv...); !reflect.DeepEqual(child, o) {
		t.Fatal("daemon re-exec did not reconstruct the resolved cluster")
	}
}

func TestServerCLIClusterTransportsAndHBA(t *testing.T) {
	clearConfigEnvironment(t)
	if o := clusterOptions(t, "serve", "--cluster"); o.listen != "127.0.0.1:" || o.cluster.HBA != nil {
		t.Fatal("cluster did not select default TCP and password policy")
	}
	if o := clusterOptions(t, "serve", "--cluster", "--listen=", "-c", "UNIX_SOCKET_DIRECTORIES=/tmp"); o.listen != "" || o.cluster.SocketDir != "" {
		t.Fatal("Unix-only startup with directory GUC did not preserve the transport selection")
	}
	path := writeCLIConfig(t, t.TempDir(), "deny.yaml", "cluster: true\nhba: []\n")
	for _, args := range [][]string{{"start", "--config", path}, {"serve", "--cluster", "--hba="}} {
		o := clusterOptions(t, args...)
		if o.cluster.HBA == nil || len(o.cluster.HBA) != 0 {
			t.Fatal("explicit deny-all HBA was interpreted as the default policy")
		}
		assertReexec(t, o)
	}
}

func TestServerCLIClusterRejects(t *testing.T) {
	clearConfigEnvironment(t)
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"dump", []string{"serve", "--cluster", "-d", "dumps"}, "cluster mode does not support dump or restore"},
		{"restore", []string{"start", "--cluster", "-r"}, "cluster mode does not support dump or restore"},
		{"userfile", []string{"serve", "--cluster", "-u", "users"}, "cluster mode does not support a userfile"},
		{"legacy reference", []string{"serve", "--cluster", "--reference", "app=postgres://u@h"}, "use --reference-cluster"},
		{"reference needs query log", []string{"serve", "--cluster", "--reference-cluster", "postgres://u@h"}, "reference-cluster requires querylog"},
		{"query log needs directory", []string{"serve", "--cluster", "-q"}, "querylog requires a log directory"},
		{"no endpoint", []string{"start", "--cluster", "--listen=", "-c", "unix_socket_directories=/tmp", "-c", "unix_socket_directories="}, "requires a TCP or Unix listen address"},
		{"database column", []string{"serve", "--cluster", "--hba", "local app all trust"}, "invalid hba rule 1"},
		{"user column", []string{"serve", "--cluster", "--hba", "host all me 127.0.0.1/32 trust"}, "invalid hba rule 1"},
		{"mixed empty hba", []string{"serve", "--cluster", "--hba", "local all all trust", "--hba="}, "invalid hba rule 2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseCLI(tc.args, io.Discard); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v; want %q", err, tc.want)
			}
		})
	}
	for _, option := range []string{"bootstrap-user=app", "bootstrap-password=", "bootstrap-database=app", "socket-dir=socket",
		"hba=", "setting=fsync=off", "reference-cluster=postgres://u@h"} {
		if _, err := parseCLI([]string{"serve", "-u", "users", "--" + option}, io.Discard); err == nil || !strings.Contains(err.Error(), "requires --cluster") {
			t.Fatalf("unexpected result for %q without cluster: %v", option, err)
		}
	}
}

func clusterOptions(t *testing.T, args ...string) serveOptions {
	t.Helper()
	command, err := parseCLI(args, io.Discard)
	if err != nil || command.options.cluster == nil {
		t.Fatalf("resolve cluster options: %v", err)
	}
	return command.options
}
