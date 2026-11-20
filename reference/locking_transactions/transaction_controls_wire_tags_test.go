package reference_test

import (
	"context"
	"testing"
	"time"
	"github.com/jackc/pgx/v5/pgconn"
	"stuntgres/pgserver"
	"stuntgres/reference/fixture"
)

func TestReferenceTransactionControlsWireTags(t *testing.T) {
	sequence := []struct{ sql, tag string }{
		{"start transaction", "START TRANSACTION"},
		{"rollback", "ROLLBACK"},
		{"start transaction isolation level serializable, read only", "START TRANSACTION"},
		{"commit", "COMMIT"},
		{"start transaction read write, not deferrable", "START TRANSACTION"},
		{"rollback", "ROLLBACK"},
		{"start transaction isolation level serializable, read only, deferrable", "START TRANSACTION"},
		{"commit", "COMMIT"},
		{"begin", "BEGIN"},
		{"end", "COMMIT"},
		{"begin work", "BEGIN"},
		{"abort", "ROLLBACK"},
		{"begin", "BEGIN"},
		{"commit and chain", "COMMIT"},
		{"rollback", "ROLLBACK"},
	}
	cfg := pgserver.Config{Accounts: []pgserver.Account{{Username: fixture.ServerUser, Password: fixture.ServerPassword, Databases: []string{fixture.ServerDatabase}}}}
	f := fixture.NewEmbeddedServerFixture(t, cfg, fixture.ServerUser, fixture.ServerPassword, fixture.ServerDatabase)
	for _, backend := range f.Backends() {
		t.Run(backend.Name, func(t *testing.T) {
			config, err := pgconn.ParseConfig(backend.DSN)
			if err != nil {
				t.Fatal(err)
			}
			if backend.DialFunc != nil {
				config.DialFunc = backend.DialFunc
			}
			conn, err := pgconn.ConnectConfig(f.Ctx, config)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := conn.Close(ctx); err != nil {
					t.Errorf("close: %v", err)
				}
			})
			read := func(sql string, extended bool) []*pgconn.Result {
				if extended {
					return []*pgconn.Result{conn.ExecParams(f.Ctx, sql, nil, nil, nil, nil).Read()}
				}
				results, err := conn.Exec(f.Ctx, sql).ReadAll()
				if err != nil {
					t.Fatalf("%q: %v", sql, err)
				}
				return results
			}
			for _, extended := range []bool{false, true} {
				for _, step := range sequence {
					results := read(step.sql, extended)
					if len(results) != 1 || results[0].Err != nil || results[0].CommandTag.String() != step.tag || len(results[0].Rows) != 0 {
						t.Fatalf("extended=%v %q: want %q and no rows, got %+v", extended, step.sql, step.tag, results)
					}
				}
			}
			results := read("start transaction; select 1", false)
			if len(results) != 2 || results[0].Err != nil || results[1].Err != nil || results[0].CommandTag.String() != "START TRANSACTION" || len(results[0].Rows) != 0 || results[1].CommandTag.String() != "SELECT 1" || len(results[1].Rows) != 1 || len(results[1].Rows[0]) != 1 || string(results[1].Rows[0][0]) != "1" {
				t.Fatalf("batch: want START TRANSACTION then SELECT 1 with row 1, got %+v", results)
			}
			results = read("rollback", false)
			if len(results) != 1 || results[0].Err != nil || results[0].CommandTag.String() != "ROLLBACK" || len(results[0].Rows) != 0 {
				t.Fatalf("batch rollback: %+v", results)
			}
		})
	}
}
