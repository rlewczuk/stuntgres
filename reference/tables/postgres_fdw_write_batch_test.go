package reference_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

const postgresFDWBatchSchema = `"pf source ""quoted"`

func postgresFDWBatchSource(t *testing.T, p *fixture.Pair) func(fixture.Step) {
	t.Helper()
	return func(s fixture.Step) {
		t.Helper()
		fixture.RunStep(t, p.Ctx, p.Postgres, p.PostgresRecord, s)
	}
}

func postgresFDWBatchMap(run func(fixture.Step), table string) {
	run(fixture.Exec(`CREATE FOREIGN TABLE `+table+`(id integer, v text) SERVER pf_server OPTIONS(schema_name 'pf source "quoted', table_name '`+table+`')`, 0))
}

func postgresFDWBatchRows(q string, rows ...[]any) fixture.Step {
	return fixture.Select(q, []string{"id", "v"}, []string{"INT4", "TEXT"}, rows)
}

func postgresFDWBatchError(q, code, message, detail, remoteSQL string, args ...any) fixture.Step {
	d := fdwDiagnostic(code, message)
	d.Detail = detail
	d.Context = "remote SQL command: " + remoteSQL
	s := fixture.ErrorDiagnostic(q, d, args...)
	s.ErrorStage = "execute"
	return s
}

func TestReferencePostgresFDWWriteBatch(t *testing.T) {
	p, _ := postgresFDWPhysicalScenario(t)
	postgresFDWEach(t, p, func(t *testing.T, b fixture.Backend, c *sql.Conn, prepared bool, run func(fixture.Step)) {
		const table = postgresFDWBatchSchema + ".pfw_batch"
		const audit = postgresFDWBatchSchema + ".pfw_batch_audit"
		const triggerFunc = postgresFDWBatchSchema + ".pfw_record_batch"
		const remoteInsert = "INSERT INTO " + table + "(id, v) VALUES ($1, $2)"
		source := postgresFDWBatchSource(t, p)
		defer postgresFDWRemoteCleanup(t, p, c, "DROP TABLE IF EXISTS "+table+", "+audit, "DROP FUNCTION IF EXISTS "+triggerFunc+"()")
		source(fixture.Exec("CREATE TABLE "+table+"(id integer PRIMARY KEY, v text NOT NULL, CONSTRAINT pfw_positive_id CHECK (id > 0))", 0))
		source(fixture.Exec("CREATE TABLE "+audit+"(first_id integer, batch_count integer)", 0))
		source(fixture.Exec(`CREATE FUNCTION `+triggerFunc+`() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  INSERT INTO `+audit+` SELECT min(id), count(*)::integer FROM inserted;
  RETURN NULL;
END
$$`, 0))
		source(fixture.Exec("CREATE TRIGGER pfw_audit AFTER INSERT ON "+table+" REFERENCING NEW TABLE AS inserted FOR EACH STATEMENT EXECUTE FUNCTION "+triggerFunc+"()", 0))
		postgresFDWPhysicalInstall(t, b, run)
		postgresFDWBatchMap(run, "pfw_batch")

		observeBatches := func(rows ...[]any) {
			t.Helper()
			source(fixture.Select("SELECT first_id, batch_count FROM "+audit+" ORDER BY first_id", []string{"first_id", "batch_count"}, []string{"INT4", "INT4"}, rows))
		}
		clear := func() { source(fixture.Exec("TRUNCATE "+table+", "+audit, 0)) }
		const three = "INSERT INTO pfw_batch VALUES (1,'one'),(2,'two'),(3,'three')"
		const five = three + ",(4,'four'),(5,'five')"
		run(fixture.Exec(three, 3))
		observeBatches([]any{int64(1), int64(1)}, []any{int64(2), int64(1)}, []any{int64(3), int64(1)})
		clear()

		run(fixture.Exec("ALTER SERVER pf_server OPTIONS(ADD batch_size '2')", 0))
		run(fixture.Exec(five, 5))
		observeBatches([]any{int64(1), int64(2)}, []any{int64(3), int64(2)}, []any{int64(5), int64(1)})
		clear()

		run(fixture.Exec("ALTER FOREIGN TABLE pfw_batch OPTIONS(ADD batch_size '3')", 0))
		run(fixture.Exec(five, 5))
		observeBatches([]any{int64(1), int64(3)}, []any{int64(4), int64(2)})
		clear()

		// Even a RETURNING expression that requests no endpoint columns prevents batching.
		run(fixture.Select(five+" RETURNING 1 AS inserted", []string{"inserted"}, []string{"INT4"}, [][]any{{int64(1)}, {int64(1)}, {int64(1)}, {int64(1)}, {int64(1)}}))
		initial := [][]any{{int64(1), "one"}, {int64(2), "two"}, {int64(3), "three"}, {int64(4), "four"}, {int64(5), "five"}}
		singletons := [][]any{{int64(1), int64(1)}, {int64(2), int64(1)}, {int64(3), int64(1)}, {int64(4), int64(1)}, {int64(5), int64(1)}}
		observeInitial := func() {
			t.Helper()
			source(postgresFDWBatchRows("SELECT id, v FROM "+table+" ORDER BY id", initial...))
			observeBatches(singletons...)
		}
		observeInitial()

		run(fixture.Exec("ALTER FOREIGN TABLE pfw_batch OPTIONS(DROP batch_size)", 0))
		const retrySQL = "INSERT INTO pfw_batch VALUES (11,'ok'),(12,'ok'),($1,$2)"
		execute := run
		if prepared {
			stmt, err := c.PrepareContext(p.Ctx, retrySQL)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close()
			held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: retrySQL}
			execute = func(s fixture.Step) { fixture.RunStep(t, p.Ctx, held, b.Recorder, s) }
		}
		lateCheck := postgresFDWBatchError(retrySQL, "23514", `new row for relation "pfw_batch" violates check constraint "pfw_positive_id"`, "Failing row contains (-1, bad).", remoteInsert, int64(-1), "bad")
		execute(lateCheck)
		run(postgresFDWBatchError("INSERT INTO pfw_batch VALUES (11, NULL)", "23502", `null value in column "v" of relation "pfw_batch" violates not-null constraint`, "Failing row contains (11, null).", remoteInsert))
		observeInitial()

		run(fixture.Exec("BEGIN", 0))
		run(fixture.Exec("INSERT INTO pfw_batch VALUES (10,'before mark')", 1))
		run(fixture.Exec("SAVEPOINT before_tail", 0))
		execute(lateCheck)
		run(fixture.Exec("ROLLBACK TO SAVEPOINT before_tail", 0))
		observeInitial()
		execute(fixture.Exec(retrySQL, 3, int64(13), "fixed"))
		run(fixture.Exec("RELEASE SAVEPOINT before_tail", 0))
		run(fixture.Exec("COMMIT", 0))
		source(postgresFDWBatchRows("SELECT id, v FROM "+table+" ORDER BY id", append(initial,
			[]any{int64(10), "before mark"}, []any{int64(11), "ok"}, []any{int64(12), "ok"}, []any{int64(13), "fixed"})...))
		observeBatches(append(singletons, []any{int64(10), int64(1)}, []any{int64(11), int64(2)}, []any{int64(13), int64(1)})...)
	})
}

func TestReferencePostgresFDWWriteConflict(t *testing.T) {
	t.Run("admission", func(t *testing.T) {
		postgresFDWScenario(t, func(t *testing.T, _ *fixture.Pair, _ fixture.Backend, _ *sql.Conn, prepared bool, run func(fixture.Step)) {
			postgresFDWInstall(run)
			postgresFDWBatchMap(run, "pfw_conflict")
			const noArbiter = "there is no unique or exclusion constraint matching the ON CONFLICT specification"
			for _, q := range []string{
				"INSERT INTO pfw_conflict VALUES (1,'inferred') ON CONFLICT (id) DO NOTHING",
				"INSERT INTO pfw_conflict VALUES (1,'inferred') ON CONFLICT (id) DO UPDATE SET v=excluded.v",
				"INSERT INTO pfw_conflict SELECT 1,'no rows' WHERE false ON CONFLICT (id) DO NOTHING",
			} {
				s := fixture.ErrorDiagnostic(q, fdwDiagnostic("42P10", noArbiter))
				s.ErrorStage = "execute"
				run(s)
			}
			named := fixture.ErrorDiagnostic("INSERT INTO pfw_conflict VALUES (1,'named') ON CONFLICT ON CONSTRAINT pfw_conflict_pkey DO NOTHING",
				fdwDiagnostic("42704", `constraint "pfw_conflict_pkey" for table "pfw_conflict" does not exist`))
			const noTarget = "INSERT INTO pfw_conflict VALUES (1,'no target') ON CONFLICT DO UPDATE SET v=excluded.v"
			d := fdwDiagnostic("42601", "ON CONFLICT DO UPDATE requires inference specification or constraint name")
			d.Hint = "For example, ON CONFLICT (column_name)."
			d.Position = fixture.Position(strings.Index(noTarget, "ON CONFLICT") + 1)
			syntax := fixture.ErrorDiagnostic(noTarget, d)
			if prepared {
				named.ErrorStage, syntax.ErrorStage = "prepare", "prepare"
			}
			run(named)
			run(syntax)
		})
	})

	t.Run("physical", func(t *testing.T) {
		p, _ := postgresFDWPhysicalScenario(t)
		postgresFDWEach(t, p, func(t *testing.T, b fixture.Backend, c *sql.Conn, _ bool, run func(fixture.Step)) {
			const table = postgresFDWBatchSchema + ".pfw_conflict"
			const remoteInsert = "INSERT INTO " + table + "(id, v) VALUES ($1, $2)"
			const doNothing = " ON CONFLICT DO NOTHING"
			source := postgresFDWBatchSource(t, p)
			defer postgresFDWRemoteCleanup(t, p, c, "DROP TABLE IF EXISTS "+table)
			source(fixture.Exec("CREATE TABLE "+table+"(id integer PRIMARY KEY, v text UNIQUE, CONSTRAINT pfw_conflict_positive CHECK (id > 0))", 0))
			source(fixture.Exec("INSERT INTO "+table+" VALUES (1,'pk'),(2,'unique')", 2))
			postgresFDWPhysicalInstall(t, b, run)
			postgresFDWBatchMap(run, "pfw_conflict")
			run(fixture.Exec("ALTER SERVER pf_server OPTIONS(ADD batch_size '2')", 0))

			run(postgresFDWBatchError("INSERT INTO pfw_conflict VALUES (1,'duplicate')", "23505", `duplicate key value violates unique constraint "pfw_conflict_pkey"`, "Key (id)=(1) already exists.", remoteInsert))
			run(fixture.Exec("INSERT INTO pfw_conflict VALUES (1,'duplicate')"+doNothing, 0))
			run(postgresFDWBatchRows("INSERT INTO pfw_conflict VALUES (6,'unique')" + doNothing + " RETURNING id, v"))
			run(postgresFDWBatchRows("INSERT INTO pfw_conflict VALUES (3,'new')"+doNothing+" RETURNING id, v", []any{int64(3), "new"}))
			run(fixture.Exec("INSERT INTO pfw_conflict SELECT 9,'no rows' WHERE false"+doNothing, 0))
			run(fixture.Exec("INSERT INTO pfw_conflict VALUES (1,'different'),(4,NULL),(6,'unique'),(7,NULL),(7,'duplicate input'),(2,'duplicate key'),(8,'tail')"+doNothing, 3))
			want := postgresFDWBatchRows("SELECT id, v FROM "+table+" ORDER BY id", []any{int64(1), "pk"}, []any{int64(2), "unique"}, []any{int64(3), "new"}, []any{int64(4), nil}, []any{int64(7), nil}, []any{int64(8), "tail"})
			source(want)

			// A skip in the first batch must not swallow a CHECK error in the tail.
			run(postgresFDWBatchError("INSERT INTO pfw_conflict VALUES (9,'earlier'),(1,'pk-again'),(-1,'bad')"+doNothing, "23514",
				`new row for relation "pfw_conflict" violates check constraint "pfw_conflict_positive"`, "Failing row contains (-1, bad).", remoteInsert+doNothing))
			source(want)
		})
	})
}

func TestReferencePostgresFDWWritePermissions(t *testing.T) {
	t.Run("admission", func(t *testing.T) {
		postgresFDWScenario(t, func(t *testing.T, _ *fixture.Pair, _ fixture.Backend, _ *sql.Conn, _ bool, run func(fixture.Step)) {
			postgresFDWInstall(run)
			postgresFDWBatchMap(run, "pfw_admission")
			run(fixture.Exec("CREATE USER MAPPING FOR CURRENT_USER SERVER pf_server", 0))
			run(fixture.Exec("ALTER SERVER pf_server OPTIONS(ADD updatable 'false')", 0))
			commands := []struct{ sql, verb, ability string }{
				{"INSERT INTO pfw_admission SELECT 1,'no rows' WHERE false", "INSERT", "inserts"},
				{"UPDATE pfw_admission SET v='no rows' WHERE false", "UPDATE", "updates"},
				{"DELETE FROM pfw_admission WHERE false", "DELETE", "deletes"},
			}
			denied := func() {
				for _, cmd := range commands {
					s := fixture.ErrorDiagnostic(cmd.sql, fdwDiagnostic("55000", `foreign table "pfw_admission" does not allow `+cmd.ability))
					s.ErrorStage = "execute"
					run(s)
				}
			}
			denied()
			run(fixture.Exec("ALTER SERVER pf_server OPTIONS(SET updatable 'true')", 0))
			run(fixture.Exec("ALTER FOREIGN TABLE pfw_admission OPTIONS(ADD updatable 'false')", 0))
			denied()
			run(fixture.Exec("ALTER FOREIGN TABLE pfw_admission OPTIONS(SET updatable 'true')", 0))
			for _, cmd := range commands {
				run(fixture.Exec("BEGIN READ ONLY", 0))
				s := fixture.ErrorDiagnostic(cmd.sql, fdwDiagnostic("25006", "cannot execute "+cmd.verb+" in a read-only transaction"))
				s.ErrorStage = "execute"
				run(s)
				run(fixture.Exec("ROLLBACK", 0))
			}
		})
	})

	t.Run("physical", func(t *testing.T) {
		fixture.RoleReferenceCleanup(t, []string{"pfw_acl_actor", "pfw_acl_remote"})
		p, provider := postgresFDWPhysicalScenario(t)
		source := postgresFDWBatchSource(t, p)
		source(fixture.Exec("CREATE ROLE pfw_acl_remote LOGIN PASSWORD 'pfw-acl-secret'", 0))
		source(fixture.Exec("GRANT USAGE ON SCHEMA "+postgresFDWBatchSchema+" TO pfw_acl_remote", 0))
		fixture.ExternalSQLPasswordAuthentication(t, p, "pfw_acl_remote", "pfw-acl-secret")
		postgresFDWEach(t, p, func(t *testing.T, b fixture.Backend, c *sql.Conn, prepared bool, run func(fixture.Step)) {
			const table = postgresFDWBatchSchema + ".pfw_acl"
			const audit = postgresFDWBatchSchema + ".pfw_acl_update_audit"
			const auditFunction = postgresFDWBatchSchema + ".pfw_acl_record_update"
			const failedCalls = postgresFDWBatchSchema + ".pfw_acl_failed_calls"
			const failFunction = postgresFDWBatchSchema + ".pfw_acl_fail_update"
			const remoteInsert = "INSERT INTO " + table + "(id, v) VALUES ($1, $2)"
			source := postgresFDWBatchSource(t, p)
			run(fixture.Exec("CREATE ROLE pfw_acl_actor", 0))
			defer postgresFDWImportCleanup(t, c, "RESET ROLE", "DROP OWNED BY pfw_acl_actor CASCADE", "DROP ROLE pfw_acl_actor")
			defer postgresFDWRemoteCleanup(t, p, c, "DROP TABLE IF EXISTS "+table+", "+audit,
				"DROP FUNCTION IF EXISTS "+auditFunction+"(), "+failFunction+"()", "DROP SEQUENCE IF EXISTS "+failedCalls)
			source(fixture.Exec("CREATE TABLE "+table+"(id integer PRIMARY KEY, v text NOT NULL, writer text DEFAULT current_user::text)", 0))
			source(fixture.Exec("CREATE TABLE "+audit+"(affected integer)", 0))
			source(fixture.Exec(`CREATE FUNCTION `+auditFunction+`() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER AS $$
BEGIN
  INSERT INTO `+audit+` SELECT count(*)::integer FROM changed;
  RETURN NULL;
END;
$$`, 0))
			source(fixture.Exec("CREATE TRIGGER audit_update AFTER UPDATE ON "+table+" REFERENCING NEW TABLE AS changed FOR EACH STATEMENT EXECUTE FUNCTION "+auditFunction+"()", 0))
			source(fixture.Exec("GRANT INSERT ON "+table+" TO pfw_acl_remote", 0))
			postgresFDWPhysicalInstall(t, b, run)
			postgresFDWBatchMap(run, "pfw_acl")
			for _, q := range []string{
				"ALTER SERVER pf_server OPTIONS(ADD updatable 'false')",
				"ALTER FOREIGN TABLE pfw_acl OPTIONS(ADD updatable 'true')",
				"GRANT USAGE ON SCHEMA public TO pfw_acl_actor",
				"GRANT USAGE ON FOREIGN SERVER pf_server TO pfw_acl_actor",
				"GRANT INSERT, SELECT, UPDATE ON pfw_acl TO pfw_acl_actor",
				"CREATE USER MAPPING FOR pfw_acl_actor SERVER pf_server OPTIONS(user 'pfw_acl_remote', password 'pfw-acl-secret')",
				"SET ROLE pfw_acl_actor",
			} {
				run(fixture.Exec(q, 0))
			}
			run(fixture.Exec("INSERT INTO pfw_acl VALUES (1,'write only')", 1))
			const returning = "INSERT INTO pfw_acl VALUES (2,'id only') RETURNING id"
			s := postgresFDWBatchError(returning, "42501", "permission denied for table pfw_acl", "", remoteInsert+" RETURNING id")
			s.SelectRows = true
			run(s)
			source(fixture.Exec("GRANT SELECT (id) ON "+table+" TO pfw_acl_remote", 0))
			run(fixture.Select(returning, []string{"id"}, []string{"INT4"}, [][]any{{int64(2)}}))

			source(fixture.Exec("GRANT SELECT (v), UPDATE (v) ON "+table+" TO pfw_acl_remote", 0))
			run(fixture.Exec("UPDATE pfw_acl SET v='changed' WHERE id=1", 1))
			// The endpoint's statement trigger distinguishes a single direct
			// UPDATE from row-at-a-time execution, including the empty match.
			const update = "UPDATE pfw_acl SET v=$1 WHERE id<=$2"
			execute, closeStmt := postgresFDWWriteHeld(t, p, b, c, prepared, update, run)
			defer closeStmt()
			execute(fixture.Exec(update, 2, "two rows", 2))
			execute(fixture.Exec(update, 0, "no rows", 0))
			// Planner-pruned constant-false/NULL predicates must not fire the remote trigger.
			run(fixture.Exec("UPDATE pfw_acl SET v=v WHERE false", 0))
			run(fixture.Exec("UPDATE pfw_acl SET v=v WHERE NULL::boolean", 0))
			source(fixture.Select("SELECT affected FROM "+audit+" ORDER BY affected", []string{"affected"}, []string{"INT4"}, [][]any{{int64(0)}, {int64(1)}, {int64(2)}}))

			// Sequence increments survive the failing statement. Unlike a
			// rolled-back audit row, exactly one increment rules out retry.
			source(fixture.Exec("CREATE SEQUENCE "+failedCalls, 0))
			source(fixture.Exec(`CREATE FUNCTION `+failFunction+`() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER AS $$
BEGIN
  PERFORM pg_catalog.nextval('`+failedCalls+`');
  RAISE EXCEPTION USING ERRCODE='23514', MESSAGE='endpoint rejected direct update', DETAIL='write attempted once';
END;
$$`, 0))
			source(fixture.Exec("CREATE TRIGGER reject_update BEFORE UPDATE ON "+table+" FOR EACH ROW EXECUTE FUNCTION "+failFunction+"()", 0))
			failed := postgresFDWBatchError("UPDATE pfw_acl SET v=v", "23514", "endpoint rejected direct update", "write attempted once", "UPDATE "+table+" SET v = v")
			failed.Diagnostic.Context = "PL/pgSQL function "+failFunction+"() line 4 at RAISE\n" + failed.Diagnostic.Context
			run(failed)
			source(fixture.Select("SELECT last_value,is_called FROM "+failedCalls, []string{"last_value", "is_called"}, []string{"INT8", "BOOL"}, [][]any{{int64(1), true}}))
			run(fixture.Exec("RESET ROLE", 0))
			run(fixture.Exec("REVOKE INSERT ON pfw_acl FROM pfw_acl_actor", 0))
			run(fixture.Exec("SET ROLE pfw_acl_actor", 0))
			opens := provider.OpenCalls()
			var wire *fixture.ExternalSQLWire
			var activity fixture.ExternalSQLActivity
			if wires := provider.Snapshot(); !b.PG && len(wires) > 0 {
				wire = wires[len(wires)-1]
				activity = wire.Activity()
			}
			local := fixture.ErrorDiagnostic("INSERT INTO pfw_acl VALUES (3,'local denial')", fdwDiagnostic("42501", "permission denied for foreign table pfw_acl"))
			local.ErrorStage = "execute"
			run(local)
			if !b.PG && (provider.OpenCalls() != opens || wire == nil || wire.Activity() != activity) {
				t.Fatal("local write ACL must deny before entering the endpoint transport")
			}
			run(fixture.Exec("RESET ROLE", 0))
			source(fixture.Select("SELECT id, v, writer FROM "+table+" ORDER BY id", []string{"id", "v", "writer"}, []string{"INT4", "TEXT", "TEXT"},
				[][]any{{int64(1), "two rows", "pfw_acl_remote"}, {int64(2), "two rows", "pfw_acl_remote"}}))

			// Direct DELETE succeeds with endpoint SELECT + DELETE and no UPDATE privilege.
			source(fixture.Exec("REVOKE UPDATE (v) ON "+table+" FROM pfw_acl_remote", 0))
			source(fixture.Exec("GRANT SELECT, DELETE ON "+table+" TO pfw_acl_remote", 0))
			run(fixture.Exec("GRANT DELETE ON pfw_acl TO pfw_acl_actor", 0))
			run(fixture.Exec("SET ROLE pfw_acl_actor", 0))
			run(fixture.Exec("DELETE FROM pfw_acl WHERE false", 0))
			run(fixture.Exec("DELETE FROM pfw_acl WHERE id=1", 1))
			run(fixture.Exec("RESET ROLE", 0))
			source(fixture.Select("SELECT id, v, writer FROM "+table+" ORDER BY id", []string{"id", "v", "writer"}, []string{"INT4", "TEXT", "TEXT"},
				[][]any{{int64(2), "two rows", "pfw_acl_remote"}}))
		})
	})
}

func TestReferencePostgresFDWWriteUnavailable(t *testing.T) {
	p := fixture.NewFixture(t, false, false)
	b := externalSQLNativeBackend(p)
	run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
	postgresFDWInstall(run)
	run(fixture.Exec("CREATE USER MAPPING FOR CURRENT_USER SERVER pf_server", 0))
	postgresFDWBatchMap(run, "pfw_unavailable")
	assertUnavailable := func(t *testing.T, err error) {
		t.Helper()
		var unavailable *stuntgres.ExternalSQLUnavailableError
		if !errors.As(err, &unavailable) || unavailable.Capability != "postgres_fdw external SQL provider binding" {
			t.Fatalf("wanted the ordinary stock binding error, got %T: %v", err, err)
		}
		var state interface{ SQLState() string }
		if errors.As(err, &state) {
			t.Fatalf("unbound write fabricated SQLSTATE %s", state.SQLState())
		}
	}
	for _, name := range []string{"direct", "prepared"} {
		t.Run(name, func(t *testing.T) {
			for _, returning := range []bool{false, true} {
				q := "INSERT INTO pfw_unavailable VALUES (1,'unbound')"
				if returning {
					q += " RETURNING id"
				}
				var executor fixture.Executor = b.DB
				if name == "prepared" {
					stmt, err := executor.PrepareContext(p.Ctx, q)
					if err != nil {
						t.Fatal("unbound provider blocked declaration-only preparation:", err)
					}
					defer stmt.Close()
					executor = fixture.HeldStatement{Executor: executor, Statement: stmt, SQL: q}
				}
				if returning {
					rows, err := executor.QueryContext(p.Ctx, q)
					if rows != nil {
						rows.Close()
						t.Fatal("unbound write exposed a cursor")
					}
					assertUnavailable(t, err)
				} else {
					result, err := executor.ExecContext(p.Ctx, q)
					if result != nil {
						t.Fatal("unbound write exposed an execution result")
					}
					assertUnavailable(t, err)
				}
			}
		})
	}
	t.Run("no_handler_conflict", func(t *testing.T) {
		run(fixture.Exec("CREATE FOREIGN DATA WRAPPER pfw_no_handler NO HANDLER NO VALIDATOR", 0))
		run(fixture.Exec("CREATE SERVER pfw_no_handler_srv FOREIGN DATA WRAPPER pfw_no_handler", 0))
		run(fixture.Exec("CREATE FOREIGN TABLE pfw_no_handler_tbl(id integer) SERVER pfw_no_handler_srv", 0))
		for _, prepared := range []bool{false, true} {
			s := fixture.ErrorDiagnostic(
				"INSERT INTO pfw_no_handler_tbl VALUES (1) ON CONFLICT DO NOTHING",
				fdwDiagnostic("0A000", "ON CONFLICT on foreign tables is unsupported in embedded mode"),
			)
			s.Prepared, s.ErrorStage = prepared, "execute"
			run(s)
		}
	})
	t.Run("legacy_physical", postgresFDWLegacyWriteUnavailable)
}

// Embedding only the original connection interface leaves the real host reader
// usable without exposing its optional parameter-execution capability.
type postgresFDWLegacyConnection struct{ stuntgres.ExternalSQLConnection }
type postgresFDWLegacyProvider struct{ *fixture.ExternalSQLProvider }

func (p postgresFDWLegacyProvider) Open(ctx context.Context, request stuntgres.ExternalSQLConnectRequest) (stuntgres.ExternalSQLConnection, error) {
	c, err := p.ExternalSQLProvider.Open(ctx, request)
	if c == nil {
		return nil, err
	}
	return postgresFDWLegacyConnection{c}, err
}

func postgresFDWLegacyWriteUnavailable(t *testing.T) {
	p, provider := postgresFDWPhysicalScenario(t)
	d := stuntgres.NewDriver()
	if err := d.RegisterExternalSQLProvider(stuntgres.ExternalSQLProviderDefinition{
		Name: postgresFDWProviderName, Version: fixture.ExternalSQLFixtureVersion,
		Provider: postgresFDWLegacyProvider{provider},
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.BindPostgresFDWExternalSQLProvider(postgresFDWProviderName); err != nil {
		t.Fatal(err)
	}
	connector, err := d.OpenConnector(t.Name())
	if err != nil {
		t.Fatal(err)
	}
	db, recorder := fixture.RecordedNativePool(t, connector)
	defer db.Close()
	c, err := db.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, recorder, s) }
	postgresFDWPhysicalInstall(t, fixture.Backend{}, run)
	read := fixture.Select("SELECT count(*) FROM pf_table", []string{"count"}, []string{"INT8"}, [][]any{{int64(4)}})
	run(read)
	for _, query := range []string{
		"INSERT INTO pf_table (id) VALUES (888)",
		"INSERT INTO pf_table (id) SELECT 888 WHERE false",
	} {
		for _, prepared := range []bool{false, true} {
			var result sql.Result
			var err error
			if prepared {
				stmt, prepareErr := c.PrepareContext(p.Ctx, query)
				if prepareErr != nil {
					t.Fatal(prepareErr)
				}
				result, err = stmt.ExecContext(p.Ctx)
				if closeErr := stmt.Close(); closeErr != nil {
					t.Fatal(closeErr)
				}
			} else {
				result, err = c.ExecContext(p.Ctx, query)
			}
			if result != nil {
				t.Fatal("legacy provider returned an execution result")
			}
			var unavailable *stuntgres.ExternalSQLUnavailableError
			if !errors.As(err, &unavailable) || unavailable.Capability != "postgres_fdw parameterized remote execution" {
				t.Fatalf("legacy provider write returned %T: %v", err, err)
			}
		}
	}
	run(read)
	postgresFDWBatchSource(t, p)(fixture.Select(`SELECT count(*) FROM "pf source ""quoted"."data table" WHERE "Remote ID"=888`,
		[]string{"count"}, []string{"INT8"}, [][]any{{int64(0)}}))
}
