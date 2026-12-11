//go:build dockerimage

package docker_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "github.com/lib/pq"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	imageUser     = "image_admin"
	imageDB       = "image_app"
	imagePassword = "image-smoke-password"
)

func TestDockerImage(t *testing.T) {
	image := os.Getenv("DOCKER_IMAGE_UNDER_TEST")
	if image == "" {
		image = "stuntgres/postgres:18.6"
	}

	t.Run("initialization-and-restart", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
		defer cancel()
		dir := t.TempDir()
		first := writeImageFixture(t, dir, "10-first.sql", []byte(`
CREATE TABLE image_init (ordinal integer PRIMARY KEY, label text NOT NULL);
INSERT INTO image_init VALUES (1, 'sql');
`))
		var compressed bytes.Buffer
		writer := gzip.NewWriter(&compressed)
		if _, err := io.WriteString(writer, "INSERT INTO image_init VALUES (2, 'gzip');\n"); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		second := writeImageFixture(t, dir, "20-second.sql.gz", compressed.Bytes())
		executable := writeImageFixture(t, dir, "30-executable.sh", []byte(`#!/bin/bash
set -eu
test "$IMAGE_SMOKE_SOURCED" = yes
psql -v ON_ERROR_STOP=1 --no-password --no-psqlrc --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" <<'SQL'
INSERT INTO image_init VALUES (3, 'shell');
SQL
`))
		config := writeImageFixture(t, dir, "postgresql.conf", []byte("listen_addresses = '*'\nunix_socket_directories = '/var/run/postgresql'\nmax_connections = 61\n"))
		ctr := runModuleImage(t, ctx, image,
			postgres.WithInitScripts(first, second, executable),
			postgres.WithConfigFile(config),
			testcontainers.WithFiles(
				testcontainers.ContainerFile{
					Reader:            strings.NewReader("export IMAGE_SMOKE_SOURCED=yes\n"),
					ContainerFilePath: "/docker-entrypoint-initdb.d/25-source.sh",
					FileMode:          0o644,
				},
				testcontainers.ContainerFile{
					Reader:            strings.NewReader("this file is ignored\n"),
					ContainerFilePath: "/docker-entrypoint-initdb.d/99-ignored.txt",
					FileMode:          0o644,
				},
			),
		)

		dsn := moduleImageDSN(t, ctx, ctr)
		pgxDB := openImageDB(t, "pgx", dsn)
		assertImageRows(t, ctx, pgxDB, []string{"sql", "gzip", "shell"})
		assertImageScalar(t, ctx, pgxDB, "SHOW max_connections", "61")
		pqDB := openImageDB(t, "postgres", dsn)
		assertImageRows(t, ctx, pqDB, []string{"sql", "gzip", "shell"})
		imageExec(t, ctx, ctr, "accepting connections", "pg_isready", "-U", imageUser, "-d", "postgres")
		imageExec(t, ctx, ctr, "1", "psql", "-v", "ON_ERROR_STOP=1", "-U", imageUser, "-d", "postgres", "-Atc", "select 1")
		if _, err := pqDB.ExecContext(ctx, "INSERT INTO image_init VALUES (4, 'restart')"); err != nil {
			t.Fatal(err)
		}
		if err := pgxDB.Close(); err != nil {
			t.Fatal(err)
		}
		if err := pqDB.Close(); err != nil {
			t.Fatal(err)
		}

		beforeStop := imageLogs(t, ctx, ctr)
		requireImageLog(t, beforeStop, "PostgreSQL init process complete; ready for start up.")
		requireImageLog(t, beforeStop, "ignoring /docker-entrypoint-initdb.d/99-ignored.txt")
		timeout := 20 * time.Second
		if err := ctr.Stop(ctx, &timeout); err != nil {
			t.Fatal(err)
		}
		stoppedLogs := imageLogs(t, ctx, ctr)
		for _, line := range []string{"received fast shutdown request", "database system is shut down"} {
			if before, after := strings.Count(beforeStop, line), strings.Count(stoppedLogs, line); after != before+1 {
				t.Fatalf("stop logged %q %d times after %d prior occurrences:\n%s", line, after, before, stoppedLogs)
			}
		}
		assertImageExit(t, ctx, ctr, 0)
		if err := ctr.Start(ctx); err != nil {
			t.Fatal(err)
		}
		skip := "PostgreSQL Database directory appears to contain a database; Skipping initialization"
		if err := wait.ForLog(skip).WaitUntilReady(ctx, ctr); err != nil {
			t.Fatal(err)
		}
		ready := "database system is ready to accept connections"
		if err := wait.ForLog(ready).WithOccurrence(strings.Count(stoppedLogs, ready)+1).WaitUntilReady(ctx, ctr); err != nil {
			t.Fatal(err)
		}
		requireImageLog(t, imageLogs(t, ctx, ctr), skip)
		reopened := openImageDB(t, "pgx", moduleImageDSN(t, ctx, ctr))
		assertImageRows(t, ctx, reopened, []string{"sql", "gzip", "shell", "restart"})
	})

	t.Run("snapshot-and-restore", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
		defer cancel()
		ctr := runModuleImage(t, ctx, image)
		dsn := moduleImageDSN(t, ctx, ctr)
		withImageDB(t, dsn, func(db *sql.DB) {
			if _, err := db.ExecContext(ctx, "CREATE TABLE image_snapshot (value text)"); err != nil {
				t.Fatal(err)
			}
			if _, err := db.ExecContext(ctx, "INSERT INTO image_snapshot VALUES ('original')"); err != nil {
				t.Fatal(err)
			}
		})
		if err := ctr.Snapshot(ctx); err != nil {
			t.Fatalf("snapshot: %v", err)
		}
		withImageDB(t, dsn, func(db *sql.DB) {
			if _, err := db.ExecContext(ctx, "UPDATE image_snapshot SET value = 'changed'"); err != nil {
				t.Fatal(err)
			}
			assertImageScalar(t, ctx, db, "SELECT value FROM image_snapshot", "changed")
		})
		if err := ctr.Restore(ctx); err != nil {
			t.Fatalf("restore: %v", err)
		}
		withImageDB(t, dsn, func(db *sql.DB) {
			assertImageScalar(t, ctx, db, "SELECT value FROM image_snapshot", "original")
		})
	})

	t.Run("plain-entrypoint", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			env  map[string]string
			logs []string
		}{
			{
				name: "missing-password",
				logs: []string{"Error: Database is uninitialized and superuser password is not specified."},
			},
			{
				name: "exclusive-file-environment",
				env:  map[string]string{"POSTGRES_PASSWORD": imagePassword, "POSTGRES_PASSWORD_FILE": "/unused"},
				logs: []string{"error: both POSTGRES_PASSWORD and POSTGRES_PASSWORD_FILE are set (but are exclusive)"},
			},
			{
				name: "invalid-locale",
				env:  map[string]string{"POSTGRES_PASSWORD": imagePassword, "POSTGRES_INITDB_ARGS": "--locale=stuntgres_missing_locale"},
				logs: []string{"locale", "stuntgres_missing_locale"},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
				defer cancel()
				ctr := runPlainImage(t, ctx, image, testcontainers.WithEnv(tc.env),
					testcontainers.WithWaitStrategy(wait.ForExit().WithExitTimeout(time.Minute)))
				assertImageExit(t, ctx, ctr, 1)
				logs := imageLogs(t, ctx, ctr)
				for _, line := range tc.logs {
					requireImageLog(t, logs, line)
				}
			})
		}

		t.Run("trust", func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			ctr := runPlainImage(t, ctx, image,
				testcontainers.WithEnv(map[string]string{"POSTGRES_HOST_AUTH_METHOD": "trust"}),
				testcontainers.WithExposedPorts("5432/tcp"), postgres.BasicWaitStrategies())
			requireImageLog(t, imageLogs(t, ctx, ctr), "WARNING: POSTGRES_HOST_AUTH_METHOD has been set to \"trust\".")
			dsn := plainImageDSN(t, ctx, ctr, "postgres", "", "postgres")
			config, err := pgx.ParseConfig(dsn)
			if err != nil {
				t.Fatal(err)
			}
			config.Password = ""
			conn, err := pgx.ConnectConfig(ctx, config)
			if err != nil {
				t.Fatalf("passwordless TCP connection: %v", err)
			}
			defer conn.Close(ctx)
			var value int
			if err := conn.QueryRow(ctx, "SELECT 1").Scan(&value); err != nil || value != 1 {
				t.Fatalf("trusted TCP query got %d, %v", value, err)
			}
		})

		t.Run("secrets-and-explicit-locale", func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			files := []testcontainers.ContainerFile{
				{Reader: strings.NewReader(imageUser + "\n"), ContainerFilePath: "/run/image-user", FileMode: 0o644},
				{Reader: strings.NewReader(imagePassword + "\n"), ContainerFilePath: "/run/image-password", FileMode: 0o644},
				{Reader: strings.NewReader(imageDB + "\n"), ContainerFilePath: "/run/image-db", FileMode: 0o644},
			}
			ctr := runPlainImage(t, ctx, image,
				testcontainers.WithFiles(files...),
				testcontainers.WithEnv(map[string]string{
					"POSTGRES_USER_FILE":     "/run/image-user",
					"POSTGRES_PASSWORD_FILE": "/run/image-password",
					"POSTGRES_DB_FILE":       "/run/image-db",
					"POSTGRES_INITDB_ARGS":   "--encoding=UTF8 --locale=C",
				}),
				testcontainers.WithExposedPorts("5432/tcp"), postgres.BasicWaitStrategies())
			db := openImageDB(t, "postgres", plainImageDSN(t, ctx, ctr, imageUser, imagePassword, imageDB))
			assertImageScalar(t, ctx, db, "SELECT current_user::text", imageUser)
			assertImageScalar(t, ctx, db, "SELECT current_database()", imageDB)
			assertImageScalar(t, ctx, db, "SHOW server_encoding", "UTF8")
			assertImageScalar(t, ctx, db, "SELECT datcollate FROM pg_database WHERE datname = current_database()", "C")
		})

		t.Run("command-and-version", func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			ctr := runPlainImage(t, ctx, image,
				testcontainers.WithCmd("sh", "-ec", `test ! -e "$PGDATA/PG_VERSION"; printf '%s\n' "$1"`, "command", "two words"),
				testcontainers.WithWaitStrategy(wait.ForExit()))
			assertImageExit(t, ctx, ctr, 0)
			requireImageLog(t, imageLogs(t, ctx, ctr), "two words")
			ctr = runPlainImage(t, ctx, image,
				testcontainers.WithCmd("-V"), testcontainers.WithWaitStrategy(wait.ForExit()))
			assertImageExit(t, ctx, ctr, 0)
			wantVersion := "postgres (PostgreSQL) 18.0"
			if image == "postgres:18.6-bookworm@sha256:afc7e2d441324c0388fa80c3d24f733b4194a4eb7f47dd8ee2b08eb1a24a647c" {
				wantVersion = "postgres (PostgreSQL) 18.6"
			}
			requireImageLog(t, imageLogs(t, ctx, ctr), wantVersion)
		})
	})
}

func runModuleImage(t *testing.T, ctx context.Context, image string, options ...testcontainers.ContainerCustomizer) *postgres.PostgresContainer {
	t.Helper()
	opts := []testcontainers.ContainerCustomizer{
		postgres.WithUsername(imageUser), postgres.WithPassword(imagePassword),
		postgres.WithDatabase(imageDB), postgres.BasicWaitStrategies(),
	}
	ctr, err := postgres.Run(ctx, image, append(opts, options...)...)
	testcontainers.CleanupContainer(t, ctr)
	if err != nil {
		t.Fatalf("start %s: %v", image, err)
	}
	return ctr
}

func runPlainImage(t *testing.T, ctx context.Context, image string, options ...testcontainers.ContainerCustomizer) testcontainers.Container {
	t.Helper()
	ctr, err := testcontainers.Run(ctx, image, options...)
	testcontainers.CleanupContainer(t, ctr)
	if err != nil {
		t.Fatalf("start %s: %v", image, err)
	}
	return ctr
}

func moduleImageDSN(t *testing.T, ctx context.Context, ctr *postgres.PostgresContainer) string {
	t.Helper()
	dsn, err := ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	return dsn
}

func plainImageDSN(t *testing.T, ctx context.Context, ctr testcontainers.Container, user, password, database string) string {
	t.Helper()
	endpoint, err := ctr.PortEndpoint(ctx, "5432/tcp", "")
	if err != nil {
		t.Fatal(err)
	}
	userinfo := url.User(user)
	if password != "" {
		userinfo = url.UserPassword(user, password)
	}
	return (&url.URL{Scheme: "postgres", User: userinfo, Host: endpoint, Path: "/" + database, RawQuery: "sslmode=disable"}).String()
}

func openImageDB(t *testing.T, driver, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open(driver, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func withImageDB(t *testing.T, dsn string, fn func(*sql.DB)) {
	t.Helper()
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	fn(db)
}

func assertImageRows(t *testing.T, ctx context.Context, db *sql.DB, want []string) {
	t.Helper()
	rows, err := db.QueryContext(ctx, "SELECT label FROM image_init ORDER BY ordinal")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var label string
		if err := rows.Scan(&label); err != nil {
			t.Fatal(err)
		}
		got = append(got, label)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("initialization rows = %v, want %v", got, want)
	}
}

func assertImageScalar(t *testing.T, ctx context.Context, db *sql.DB, query, want string) {
	t.Helper()
	var got string
	if err := db.QueryRowContext(ctx, query).Scan(&got); err != nil || got != want {
		t.Fatalf("%s = %q, %v, want %q", query, got, err, want)
	}
}

func imageExec(t *testing.T, ctx context.Context, ctr testcontainers.Container, want string, command ...string) {
	t.Helper()
	code, output, err := ctr.Exec(ctx, command)
	if err != nil {
		t.Fatalf("exec %v: %v", command, err)
	}
	result, err := io.ReadAll(output)
	if err != nil || code != 0 || !strings.Contains(string(result), want) {
		t.Fatalf("exec %v = %d, %q, %v, want %q", command, code, result, err, want)
	}
}

func imageLogs(t *testing.T, ctx context.Context, ctr testcontainers.Container) string {
	t.Helper()
	logs, err := ctr.Logs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer logs.Close()
	result, err := io.ReadAll(logs)
	if err != nil {
		t.Fatal(err)
	}
	return string(result)
}

func requireImageLog(t *testing.T, logs, want string) {
	t.Helper()
	if !strings.Contains(logs, want) {
		t.Fatalf("missing log %q:\n%s", want, logs)
	}
}

func assertImageExit(t *testing.T, ctx context.Context, ctr testcontainers.Container, want int) {
	t.Helper()
	state, err := ctr.State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if state.Running || state.ExitCode != want {
		t.Fatalf("container running=%v, exit=%d, want stopped with exit %d:\n%s", state.Running, state.ExitCode, want, imageLogs(t, ctx, ctr))
	}
}

func writeImageFixture(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
