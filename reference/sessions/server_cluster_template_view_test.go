//go:build !noservertests

package reference_test

import (
	"context"
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceServerClusterTemplateViewTypeRetirement(t *testing.T) {
	clusterCase(t, fixture.ServerClusterOptions{}, func(t *testing.T, ctx context.Context, c *fixture.ServerCluster) {
		const sourceDB = "template_view_source"
		const cloneDB = "template_view_clone"
		admin := clusterPQ(t, ctx, c.DSN(c.User, c.Password, "postgres"))
		clusterExec(t, ctx, admin, "CREATE DATABASE "+sourceDB)
		source := clusterWire(t, ctx, c.DSN(c.User, c.Password, sourceDB))
		for _, sql := range []string{
			"CREATE TYPE reason AS ENUM ('start', 'stop')",
			"CREATE TABLE builds(id integer, status reason)",
			"CREATE TABLE projects(id integer)",
			"INSERT INTO builds VALUES (17, 'start')",
			"INSERT INTO projects VALUES (17)",
			"CREATE VIEW build_ids AS SELECT builds.id FROM builds JOIN projects ON builds.id = projects.id",
			"ALTER TYPE reason RENAME TO old_reason",
			"CREATE TYPE reason AS ENUM ('start')",
			"ALTER TABLE builds ALTER COLUMN status TYPE reason USING status::text::reason",
			"DROP TYPE old_reason",
		} {
			serverWantCode(t, source.query(t, sql), "")
		}
		const selectID = "SELECT id FROM build_ids"
		serverScalar(t, source, selectID, "17")
		pid := clusterBackendPID(t, source)
		statDatabaseWireTerminate(t, source)
		clusterAwaitBackendRetired(t, ctx, c, admin, source, pid)
		clusterExec(t, ctx, admin, "CREATE DATABASE "+cloneDB+" TEMPLATE "+sourceDB)
		clone := clusterPQ(t, ctx, c.DSN(c.User, c.Password, cloneDB))
		stmt, err := clone.PrepareContext(ctx, selectID)
		if err != nil {
			t.Fatal(err)
		}
		defer stmt.Close()
		for _, query := range []func() *sql.Row{
			func() *sql.Row { return clone.QueryRowContext(ctx, selectID) },
			func() *sql.Row { return stmt.QueryRowContext(ctx) },
		} {
			var id int
			if err := query().Scan(&id); err != nil || id != 17 {
				t.Fatalf("cloned view ID = %d, %v; want 17", id, err)
			}
		}
	})
}
