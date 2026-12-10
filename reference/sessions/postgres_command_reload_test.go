//go:build !noservertests

package reference_test

import (
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferencePostgresCommandReloadValidation(t *testing.T) {
	fixture.RunServerPostgresCommand(t, fixture.PostgresCommandOptions{
		User: fixture.ServerUser, Password: fixture.ServerPassword, Database: fixture.ServerDatabase,
		Config: "temp_tablespaces = 'pg_default'\n",
	}, func(t *testing.T, f *fixture.PostgresCommandFixture) {
		ctx := f.Ctx
		dsn := f.DSN(f.User, f.Password, f.Database)
		held := clusterPQ(t, ctx, dsn)
		observer := clusterPQ(t, ctx, dsn)
		postgresCommandSetting(t, ctx, held, "temp_tablespaces", "pg_default", "configuration file")

		f.Reload(t, fmt.Sprintf("port = %d\ntemp_tablespaces = 'pg_default,'\nwork_mem = '12MB'\n", f.Port),
			`invalid value for parameter "temp_tablespaces": "pg_default,"`)
		postgresCommandAwaitWorkMem(t, ctx, held, "12MB")
		postgresCommandSetting(t, ctx, held, "temp_tablespaces", "pg_default", "configuration file")
		clusterExec(t, ctx, held, "BEGIN", "CREATE TEMP TABLE pgcmd_before_reload (v int)")

		f.Reload(t, fmt.Sprintf("port = %d\ntemp_tablespaces = 'pg_global'\nwork_mem = '16MB'\n", f.Port), "")
		postgresCommandAwaitWorkMem(t, ctx, observer, "16MB")
		postgresCommandAwaitWorkMem(t, ctx, held, "16MB")
		postgresCommandSetting(t, ctx, held, "temp_tablespaces", "pg_global", "configuration file")
		_, err := held.ExecContext(ctx, "CREATE TEMP TABLE pgcmd_after_reload (v int)")
		fixture.AssertDiagnostic(t, err, &fixture.Diagnostic{
			Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "22023",
			Message: "only shared relations can be placed in pg_global tablespace",
		})
		clusterExec(t, ctx, held, "ROLLBACK")

		f.Reload(t, fmt.Sprintf("port = %d\nlog_parser_stats = on\nlog_statement_stats = on\nwork_mem = '20MB'\n", f.Port), "")
		postgresCommandAwaitWorkMem(t, ctx, observer, "20MB")
		postgresCommandSetting(t, ctx, observer, "log_parser_stats", "on", "configuration file")
		postgresCommandSetting(t, ctx, observer, "log_statement_stats", "off", "default")

		f.Reload(t, fmt.Sprintf("port = %d\nwork_mem = '24MB'\n", f.Port), "")
		postgresCommandAwaitWorkMem(t, ctx, held, "24MB")
		clusterExec(t, ctx, held, "SET log_parser_stats = on")
		f.Reload(t, fmt.Sprintf("port = %d\nlog_statement_stats = on\nwork_mem = '28MB'\n", f.Port), "")
		postgresCommandAwaitWorkMem(t, ctx, observer, "28MB")
		postgresCommandAwaitWorkMem(t, ctx, held, "28MB")
		postgresCommandSetting(t, ctx, observer, "log_statement_stats", "on", "configuration file")
		postgresCommandSetting(t, ctx, held, "log_parser_stats", "on", "session")
		postgresCommandSetting(t, ctx, held, "log_statement_stats", "off", "default")
		f.Stop(t)
	})
}
