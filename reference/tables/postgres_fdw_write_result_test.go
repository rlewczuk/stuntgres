package reference_test

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferencePostgresFDWWriteResult(t *testing.T) {
	p, provider := postgresFDWPhysicalScenario(t)
	const source = `"pf source ""quoted".write_result`
	const trigger = `"pf source ""quoted".write_result_trigger`
	provider.ConfigureFaults(func(f *fixture.ExternalSQLFaults) {
		f.MutateResult = func(results []stuntgres.ExternalSQLResult) {
			for i := range results {
				if strings.HasPrefix(results[i].CommandTag, "INSERT ") && results[i].RowsAffected == 1 && !results[i].Tuple {
					results[i].RowsAffected = -1
				}
			}
		}
	})
	remote := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, p.Postgres, p.PostgresRecord, s) }
	remote(fixture.Exec("CREATE TABLE "+source+"(id integer PRIMARY KEY, payload text)", 0))
	remote(fixture.Exec(`CREATE FUNCTION `+trigger+`() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.payload := CASE NEW.id WHEN 1 THEN E'\\xGG' ELSE E'\\x6162' END;
    RETURN NEW;
END;
$$`, 0))
	remote(fixture.Exec("CREATE TRIGGER returned_data BEFORE INSERT ON "+source+" FOR EACH ROW EXECUTE FUNCTION "+trigger+"()", 0))
	postgresFDWEach(t, p, func(t *testing.T, b fixture.Backend, c *sql.Conn, prepared bool, run func(fixture.Step)) {
		defer postgresFDWRemoteCleanup(t, p, c, "DELETE FROM "+source)
		postgresFDWPhysicalInstall(t, b, run)
		run(fixture.Exec(`CREATE FOREIGN TABLE wp_decode(id integer, bytes bytea OPTIONS(column_name 'payload')) SERVER pf_server OPTIONS(schema_name 'pf source "quoted', table_name 'write_result')`, 0))
		outside := func(rows ...[]any) {
			remote(fixture.Select("SELECT id,payload FROM "+source+" ORDER BY id", []string{"id", "payload"}, []string{"INT4", "TEXT"}, rows))
		}
		const insert = "INSERT INTO wp_decode AS answer (id) VALUES ($1) RETURNING answer.bytes AS payload"
		execute, closeStmt := postgresFDWWriteHeld(t, p, b, c, prepared, insert, run)
		defer closeStmt()
		d := fdwDiagnostic("22023", `invalid hexadecimal digit: "G"`)
		d.Context = `column "bytes" of foreign table "wp_decode"`
		bad := fixture.ErrorDiagnostic(insert, d, 1)
		bad.ErrorStage, bad.SelectRows = "execute", true
		execute(bad)
		outside()
		execute(fixture.Select(insert, []string{"payload"}, []string{"BYTEA"}, [][]any{{"ab"}}, 2))
		outside([]any{int64(2), `\x6162`})

		if b.PG {
			return // Host transports do not have a PostgreSQL-side substitute.
		}
		const malformed = "INSERT INTO wp_decode (id) VALUES (3)"
		var result sql.Result
		var err error
		if prepared {
			stmt, prepareErr := c.PrepareContext(p.Ctx, malformed)
			if prepareErr != nil {
				t.Fatal(prepareErr)
			}
			defer stmt.Close()
			result, err = stmt.ExecContext(p.Ctx)
		} else {
			result, err = c.ExecContext(p.Ctx, malformed)
		}
		var state interface{ SQLState() string }
		if result != nil || err == nil || err.Error() != "stuntgres: malformed external SQL result" || errors.As(err, &state) {
			t.Fatalf("invalid owned host count: result=%v error=%T %v", result, err, err)
		}
		outside([]any{int64(2), `\x6162`})
	})
}
