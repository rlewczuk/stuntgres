package reference_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

func pgDatabaseTemplateIs(c *databaseCreateCase, x fixture.Executor, name string, want bool) {
	c.t.Helper()
	databaseAlterRun(c, x, c.backend.Recorder, fixture.Select(
		"SELECT datistemplate FROM pg_catalog.pg_database WHERE datname = $1",
		[]string{"datistemplate"},
		[]string{"BOOL"},
		[][]any{{want}},
		name,
	))
}

func pgDatabaseRunDirectAndPrepared(c *databaseCreateCase, step fixture.Step) {
	c.t.Helper()
	c.run(step)
	c.run(fixture.Prepared(step))
}

func pgDatabaseAssertNotNull(c *databaseCreateCase, dbName, query string, prepared bool, args ...any) {
	c.t.Helper()
	var err error
	if prepared {
		var stmt *sql.Stmt
		stmt, err = c.conn.PrepareContext(c.p.Ctx, query)
		if err != nil {
			c.t.Fatalf("unexpected prepare error for %q: %v", query, err)
		}
		defer stmt.Close()
		_, err = stmt.ExecContext(c.p.Ctx, args...)
	} else {
		_, err = c.conn.ExecContext(c.p.Ctx, query, args...)
	}
	if err == nil {
		c.t.Fatalf("expected 23502 for %q (prepared=%v); got success", query, prepared)
	}
	got := fixture.ExtractDiagnostic(c.t, err)
	detail := got.Detail
	got.Detail = ""
	want := fixture.Diagnostic{
		Severity:            "ERROR",
		SeverityUnlocalized: "ERROR",
		Code:                "23502",
		Message:             "null value in column \"datistemplate\" of relation \"pg_database\" violates not-null constraint",
		Schema:              "pg_catalog",
		Table:               "pg_database",
		Column:              "datistemplate",
	}
	if got != want {
		c.t.Fatalf("23502 diagnostic got %#v want %#v", got, want)
	}
	if !strings.HasPrefix(detail, "Failing row contains (") ||
		!strings.Contains(detail, ", "+dbName+", ") ||
		!strings.Contains(detail, ", null, ") ||
		!strings.HasSuffix(detail, ").") {
		c.t.Fatalf("unexpected 23502 detail %q for database %q", detail, dbName)
	}
}

func TestReferencePGDatabaseUpdateDatistemplateBasic(t *testing.T) {
	databaseAlterScenario(t, func(c *databaseCreateCase) {
		c.create("du_a", "OWNER da_owner", false)
		c.create("du_b", "OWNER da_owner", false)

		// Zero-row matches: unqualified, qualified, and RETURNING.
		pgDatabaseRunDirectAndPrepared(c, fixture.Exec(
			"UPDATE pg_database SET datistemplate = FALSE WHERE datname = 'migrated_template'", 0,
		))
		pgDatabaseRunDirectAndPrepared(c, fixture.Exec(
			"UPDATE pg_catalog.pg_database SET datistemplate = FALSE WHERE datname = $1", 0, "migrated_template",
		))
		pgDatabaseRunDirectAndPrepared(c, fixture.Select(
			"UPDATE pg_database SET datistemplate = FALSE WHERE datname = $1 RETURNING datname, datistemplate",
			[]string{"datname", "datistemplate"},
			[]string{"NAME", "BOOL"},
			nil,
			"migrated_template",
		))

		// Single-row FALSE -> TRUE (direct) and TRUE -> FALSE (prepared with $1/$2).
		c.run(fixture.Exec("UPDATE pg_database SET datistemplate = TRUE WHERE datname = 'du_a'", 1))
		pgDatabaseTemplateIs(c, c.conn, "du_a", true)
		c.run(fixture.Prepared(fixture.Exec(
			"UPDATE pg_catalog.pg_database SET datistemplate = $1 WHERE datname = $2", 1, false, "du_a",
		)))
		pgDatabaseTemplateIs(c, c.conn, "du_a", false)

		// Boolean expression NOT datistemplate with RETURNING (direct and prepared).
		c.run(fixture.Select(
			"UPDATE pg_database SET datistemplate = NOT datistemplate WHERE datname = $1 RETURNING datname, datistemplate",
			[]string{"datname", "datistemplate"},
			[]string{"NAME", "BOOL"},
			[][]any{{"du_a", true}},
			"du_a",
		))
		pgDatabaseTemplateIs(c, c.conn, "du_a", true)
		c.run(fixture.Prepared(fixture.Select(
			"UPDATE pg_database SET datistemplate = NOT datistemplate WHERE datname = $1 RETURNING datname, datistemplate",
			[]string{"datname", "datistemplate"},
			[]string{"NAME", "BOOL"},
			[][]any{{"du_a", false}},
			"du_a",
		)))
		pgDatabaseTemplateIs(c, c.conn, "du_a", false)

		// UPDATE ... FROM (VALUES (...)) join (direct and prepared).
		c.run(fixture.Select(
			"UPDATE pg_database AS d SET datistemplate = v.flag FROM (VALUES ('du_a', true)) AS v(name, flag) WHERE d.datname = v.name RETURNING d.datname, d.datistemplate",
			[]string{"datname", "datistemplate"},
			[]string{"NAME", "BOOL"},
			[][]any{{"du_a", true}},
		))
		pgDatabaseTemplateIs(c, c.conn, "du_a", true)
		c.run(fixture.Prepared(fixture.Select(
			"UPDATE pg_database AS d SET datistemplate = v.flag FROM (VALUES ($1::text, $2::bool)) AS v(name, flag) WHERE d.datname = v.name RETURNING d.datname, d.datistemplate",
			[]string{"datname", "datistemplate"},
			[]string{"NAME", "BOOL"},
			[][]any{{"du_a", false}},
			"du_a", false,
		)))
		pgDatabaseTemplateIs(c, c.conn, "du_a", false)

		// Unchanged-value update still counts 1 and emits RETURNING row.
		pgDatabaseRunDirectAndPrepared(c, fixture.Exec(
			"UPDATE pg_database SET datistemplate = FALSE WHERE datname = $1", 1, "du_a",
		))
		pgDatabaseRunDirectAndPrepared(c, fixture.Select(
			"UPDATE pg_database SET datistemplate = FALSE WHERE datname = $1 RETURNING datname, datistemplate",
			[]string{"datname", "datistemplate"},
			[]string{"NAME", "BOOL"},
			[][]any{{"du_a", false}},
			"du_a",
		))

		// Multi-row update matching 2 databases.
		c.run(fixture.Exec("UPDATE pg_database SET datistemplate = TRUE WHERE datname IN ('du_a', 'du_b')", 2))
		pgDatabaseTemplateIs(c, c.conn, "du_a", true)
		pgDatabaseTemplateIs(c, c.conn, "du_b", true)
		multi := fixture.Select(
			"UPDATE pg_database SET datistemplate = FALSE WHERE datname IN ($1, $2) RETURNING datname, datistemplate",
			[]string{"datname", "datistemplate"},
			[]string{"NAME", "BOOL"},
			[][]any{{"du_a", false}, {"du_b", false}},
			"du_a", "du_b",
		)
		multi.Bag = true
		c.run(fixture.Prepared(multi))
		pgDatabaseTemplateIs(c, c.conn, "du_a", false)
		pgDatabaseTemplateIs(c, c.conn, "du_b", false)

		// RETURNING OLD / NEW values and grouped assignment SET (datistemplate) = ROW(...).
		c.run(fixture.Select(
			"UPDATE pg_database SET datistemplate = TRUE WHERE datname = $1 RETURNING OLD.datistemplate AS old_t, NEW.datistemplate AS new_t",
			[]string{"old_t", "new_t"},
			[]string{"BOOL", "BOOL"},
			[][]any{{false, true}},
			"du_a",
		))
		c.run(fixture.Prepared(fixture.Select(
			"UPDATE pg_database SET (datistemplate) = ROW($1) WHERE datname = $2 RETURNING OLD.datistemplate AS old_t, NEW.datistemplate AS new_t",
			[]string{"old_t", "new_t"},
			[]string{"BOOL", "BOOL"},
			[][]any{{true, false}},
			false, "du_a",
		)))
		pgDatabaseTemplateIs(c, c.conn, "du_a", false)

		// Writable CTE (direct and prepared).
		c.run(fixture.Select(
			"WITH u AS (UPDATE pg_database SET datistemplate = $1 WHERE datname = $2 RETURNING datname, datistemplate) SELECT datname, datistemplate FROM u",
			[]string{"datname", "datistemplate"},
			[]string{"NAME", "BOOL"},
			[][]any{{"du_a", true}},
			true, "du_a",
		))
		pgDatabaseTemplateIs(c, c.conn, "du_a", true)
		c.run(fixture.Prepared(fixture.Select(
			"WITH u AS (UPDATE pg_database SET datistemplate = $1 WHERE datname = $2 RETURNING datname, datistemplate) SELECT datname, datistemplate FROM u",
			[]string{"datname", "datistemplate"},
			[]string{"NAME", "BOOL"},
			[][]any{{"du_a", false}},
			false, "du_a",
		)))
		pgDatabaseTemplateIs(c, c.conn, "du_a", false)
	})
}

func TestReferencePGDatabaseUpdateDatistemplateSnapshotAndDDL(t *testing.T) {
	databaseAlterScenario(t, func(c *databaseCreateCase) {
		c.create("du_src", "OWNER da_owner", false)
		c.remember("du_snap")
		c.remember("du_clone")

		// Testcontainers Snapshot sequence — first run (du_snap absent).
		c.run(fixture.Exec("UPDATE pg_database SET datistemplate = FALSE WHERE datname = 'du_snap'", 0))
		c.run(fixture.Exec(`DROP DATABASE IF EXISTS "du_snap"`, 0))
		c.run(fixture.Exec(`CREATE DATABASE "du_snap" WITH TEMPLATE "du_src" OWNER "da_owner"`, 0))
		c.run(fixture.Exec(`ALTER DATABASE "du_snap" WITH is_template = TRUE`, 0))
		pgDatabaseTemplateIs(c, c.conn, "du_snap", true)

		// DROP DATABASE refuses template database (direct and prepared).
		pgDatabaseRunDirectAndPrepared(c, fixture.ImplicitError(
			`DROP DATABASE "du_snap"`,
			fixture.Diagnostic{Code: "42809", Message: "cannot drop a template database"},
		))

		// Testcontainers Snapshot sequence — second run (du_snap already template).
		c.run(fixture.Exec("UPDATE pg_database SET datistemplate = FALSE WHERE datname = 'du_snap'", 1))
		c.run(fixture.Exec(`DROP DATABASE IF EXISTS "du_snap"`, 0))
		c.run(fixture.Exec(`CREATE DATABASE "du_snap" WITH TEMPLATE "du_src" OWNER "da_owner"`, 0))
		c.run(fixture.Exec(`ALTER DATABASE "du_snap" WITH is_template = TRUE`, 0))
		pgDatabaseTemplateIs(c, c.conn, "du_snap", true)

		// Non-owner CREATEDB role cannot copy non-template du_src until UPDATE sets datistemplate = TRUE.
		c.run(fixture.Exec("SET ROLE da_actor", 0))
		c.run(fixture.ImplicitError(
			`CREATE DATABASE "du_clone" WITH TEMPLATE "du_src"`,
			fixture.Diagnostic{Code: "42501", Message: `permission denied to copy database "du_src"`},
		))
		c.run(fixture.Exec("RESET ROLE", 0))

		// Setting datistemplate = TRUE via UPDATE blocks DROP and enables non-owner template copy.
		c.run(fixture.Exec("UPDATE pg_database SET datistemplate = TRUE WHERE datname = 'du_src'", 1))
		pgDatabaseTemplateIs(c, c.conn, "du_src", true)
		c.run(fixture.ImplicitError(
			`DROP DATABASE "du_src"`,
			fixture.Diagnostic{Code: "42809", Message: "cannot drop a template database"},
		))
		c.run(fixture.Exec("SET ROLE da_actor", 0))
		c.run(fixture.Exec(`CREATE DATABASE "du_clone" WITH TEMPLATE "du_src"`, 0))
		c.run(fixture.Exec("RESET ROLE", 0))

		// Clearing datistemplate via prepared UPDATE unblocks DROP DATABASE.
		c.run(fixture.Prepared(fixture.Exec(
			"UPDATE pg_database SET datistemplate = FALSE WHERE datname = $1", 1, "du_src",
		)))
		c.run(fixture.Exec(`DROP DATABASE "du_clone"`, 0))
		c.run(fixture.Exec(`DROP DATABASE "du_src"`, 0))
		c.absent("du_src")
	})
}

func TestReferencePGDatabaseUpdateDatistemplateTransactions(t *testing.T) {
	databaseAlterScenario(t, func(c *databaseCreateCase) {
		c.create("du_tx", "OWNER da_owner", false)

		peer, err := c.backend.DB.Conn(c.p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer peer.Close()

		// Uncommitted update visible in own session, hidden from peer, restored by ROLLBACK.
		c.run(fixture.Exec("BEGIN", 0))
		c.run(fixture.Exec("UPDATE pg_database SET datistemplate = TRUE WHERE datname = $1", 1, "du_tx"))
		pgDatabaseTemplateIs(c, c.conn, "du_tx", true)
		pgDatabaseTemplateIs(c, peer, "du_tx", false)
		c.run(fixture.Exec("ROLLBACK", 0))
		pgDatabaseTemplateIs(c, c.conn, "du_tx", false)
		pgDatabaseTemplateIs(c, peer, "du_tx", false)

		// Savepoint rollback restores prior datistemplate; COMMIT publishes to peer and DDL.
		c.run(fixture.Exec("BEGIN", 0))
		c.run(fixture.Exec("UPDATE pg_database SET datistemplate = TRUE WHERE datname = $1", 1, "du_tx"))
		c.run(fixture.Exec("SAVEPOINT s1", 0))
		c.run(fixture.Prepared(fixture.Exec(
			"UPDATE pg_database SET datistemplate = FALSE WHERE datname = $1", 1, "du_tx",
		)))
		pgDatabaseTemplateIs(c, c.conn, "du_tx", false)
		c.run(fixture.Exec("ROLLBACK TO SAVEPOINT s1", 0))
		pgDatabaseTemplateIs(c, c.conn, "du_tx", true)
		pgDatabaseTemplateIs(c, peer, "du_tx", false)
		c.run(fixture.Exec("COMMIT", 0))
		pgDatabaseTemplateIs(c, peer, "du_tx", true)
		databaseAlterRun(c, peer, c.backend.Recorder, fixture.ImplicitError(
			`DROP DATABASE "du_tx"`,
			fixture.Diagnostic{Code: "42809", Message: "cannot drop a template database"},
		))

		// Writable CTE inside BEGIN + ROLLBACK restores datistemplate.
		c.run(fixture.Exec("BEGIN", 0))
		c.run(fixture.Select(
			"WITH u AS (UPDATE pg_database SET datistemplate = FALSE WHERE datname = $1 RETURNING datname, datistemplate) SELECT datname, datistemplate FROM u",
			[]string{"datname", "datistemplate"},
			[]string{"NAME", "BOOL"},
			[][]any{{"du_tx", false}},
			"du_tx",
		))
		pgDatabaseTemplateIs(c, c.conn, "du_tx", false)
		pgDatabaseTemplateIs(c, peer, "du_tx", true)
		c.run(fixture.Exec("ROLLBACK", 0))
		pgDatabaseTemplateIs(c, c.conn, "du_tx", true)

		// Clear template flag before teardown.
		c.run(fixture.Exec("UPDATE pg_database SET datistemplate = FALSE WHERE datname = 'du_tx'", 1))
	})
}

func TestReferencePGDatabaseUpdateDatistemplateErrors(t *testing.T) {
	databaseAlterScenario(t, func(c *databaseCreateCase) {
		c.create("du_err", "OWNER da_owner", false)

		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			for _, q := range []string{
				"ROLLBACK",
				"RESET ROLE",
				"REVOKE UPDATE (datistemplate) ON pg_catalog.pg_database FROM da_plain",
			} {
				if _, err := c.conn.ExecContext(ctx, q); err != nil {
					c.t.Errorf("pg_database ACL cleanup %s: %v", q, err)
				}
			}
		}()

		// NOT NULL (23502) on matched row (direct and prepared).
		for _, prepared := range []bool{false, true} {
			pgDatabaseAssertNotNull(c, "du_err", "UPDATE pg_database SET datistemplate = NULL WHERE datname = $1", prepared, "du_err")
			pgDatabaseAssertNotNull(c, "du_err", "UPDATE pg_database SET datistemplate = DEFAULT WHERE datname = $1", prepared, "du_err")
			pgDatabaseAssertNotNull(c, "du_err", "UPDATE pg_database SET datistemplate = $1 WHERE datname = $2", prepared, nil, "du_err")
		}
		// Zero-match predicate does not trigger NOT NULL.
		pgDatabaseRunDirectAndPrepared(c, fixture.Exec("UPDATE pg_database SET datistemplate = NULL WHERE FALSE", 0))
		pgDatabaseRunDirectAndPrepared(c, fixture.Exec("UPDATE pg_database SET datistemplate = DEFAULT WHERE FALSE", 0))

		// Read-only transaction (25006) as superuser: direct, prepared, held, zero-match, and writable CTE.
		roErr := fixture.Diagnostic{Code: "25006", Message: "cannot execute UPDATE in a read-only transaction"}
		roSelectErr := fixture.Diagnostic{Code: "25006", Message: "cannot execute SELECT in a read-only transaction"}
		matchQ := "UPDATE pg_database SET datistemplate = TRUE WHERE datname = $1"
		zeroQ := "UPDATE pg_database SET datistemplate = FALSE WHERE FALSE"
		databaseAlterHeld(c, c.conn, matchQ, func(heldMatch fixture.HeldStatement) {
			databaseAlterHeld(c, c.conn, zeroQ, func(heldZero fixture.HeldStatement) {
				c.run(fixture.Exec("BEGIN READ ONLY", 0))
				for _, s := range []fixture.Step{
					fixture.ImplicitError(matchQ, roErr, "du_err"),
					fixture.Prepared(fixture.ImplicitError(matchQ, roErr, "du_err")),
					fixture.ImplicitError(zeroQ, roErr),
					fixture.Prepared(fixture.ImplicitError(zeroQ, roErr)),
					{
						Query:      "WITH u AS (UPDATE pg_database SET datistemplate = TRUE WHERE datname = $1 RETURNING datname) SELECT datname FROM u",
						Args:       []any{"du_err"},
						SelectRows: true,
						State:      "25006",
						Diagnostic: &fixture.Diagnostic{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: roSelectErr.Code, Message: roSelectErr.Message},
					},
				} {
					c.run(fixture.Exec("SAVEPOINT ro", 0))
					c.run(s)
					c.run(fixture.Exec("ROLLBACK TO SAVEPOINT ro", 0))
				}
				c.run(fixture.Exec("SAVEPOINT ro", 0))
				databaseAlterRun(c, heldMatch, c.backend.Recorder, fixture.ImplicitError(matchQ, roErr, "du_err"))
				c.run(fixture.Exec("ROLLBACK TO SAVEPOINT ro", 0))
				c.run(fixture.Exec("SAVEPOINT ro", 0))
				databaseAlterRun(c, heldZero, c.backend.Recorder, fixture.ImplicitError(zeroQ, roErr))
				c.run(fixture.Exec("ROLLBACK TO SAVEPOINT ro", 0))
				c.run(fixture.Exec("ROLLBACK", 0))
			})
		})

		// Privileges (42501): denied without grant (direct, prepared, held, zero-match),
		// allowed after column-level GRANT, denied again on held statement after REVOKE.
		privErr := fixture.Diagnostic{Code: "42501", Message: "permission denied for table pg_database"}
		privQ := "UPDATE pg_database SET datistemplate = $1 WHERE datname = $2"
		databaseAlterHeld(c, c.conn, privQ, func(heldPriv fixture.HeldStatement) {
			databaseAlterHeld(c, c.conn, zeroQ, func(heldZero fixture.HeldStatement) {
				c.run(fixture.Exec("SET ROLE da_plain", 0))
				pgDatabaseRunDirectAndPrepared(c, fixture.ImplicitError(privQ, privErr, true, "du_err"))
				pgDatabaseRunDirectAndPrepared(c, fixture.ImplicitError(zeroQ, privErr))
				databaseAlterRun(c, heldPriv, c.backend.Recorder, fixture.ImplicitError(privQ, privErr, true, "du_err"))
				databaseAlterRun(c, heldZero, c.backend.Recorder, fixture.ImplicitError(zeroQ, privErr))
				c.run(fixture.Exec("RESET ROLE", 0))

				c.run(fixture.Exec("GRANT UPDATE (datistemplate) ON pg_catalog.pg_database TO da_plain", 0))
				c.run(fixture.Exec("SET ROLE da_plain", 0))
				databaseAlterRun(c, heldPriv, c.backend.Recorder, fixture.Exec(privQ, 1, true, "du_err"))
				pgDatabaseTemplateIs(c, c.conn, "du_err", true)
				c.run(fixture.Exec("UPDATE pg_database SET datistemplate = FALSE WHERE datname = $1", 1, "du_err"))
				pgDatabaseTemplateIs(c, c.conn, "du_err", false)
				c.run(fixture.Exec("RESET ROLE", 0))

				c.run(fixture.Exec("REVOKE UPDATE (datistemplate) ON pg_catalog.pg_database FROM da_plain", 0))
				c.run(fixture.Exec("SET ROLE da_plain", 0))
				databaseAlterRun(c, heldPriv, c.backend.Recorder, fixture.ImplicitError(privQ, privErr, true, "du_err"))
				c.run(fixture.Exec("RESET ROLE", 0))
			})
		})
		pgDatabaseTemplateIs(c, c.conn, "du_err", false)

		if c.backend.PG {
			return
		}
		// Native catalog-mutation boundaries: mixed columns and WHERE CURRENT OF stay rejected at prepare time.
		c.run(fixture.Exec("UPDATE pg_database SET datistemplate = TRUE WHERE datname = $1", 1, "du_err"))
		for _, q := range []string{
			"UPDATE pg_database SET datistemplate = false, datname = 'x'",
			"UPDATE pg_database SET datistemplate = false, datname = 'x' WHERE FALSE",
			"UPDATE pg_database SET datistemplate = false WHERE CURRENT OF c",
		} {
			for _, prepared := range []bool{false, true} {
				s := fixture.ImplicitError(q, fixture.Diagnostic{Code: "0A000", Message: "catalog source mutation is unsupported"})
				s.Prepared, s.ErrorStage = prepared, "execute"
				if prepared {
					s.ErrorStage = "prepare"
				}
				c.run(s)
			}
		}
		pgDatabaseTemplateIs(c, c.conn, "du_err", true)
		c.run(fixture.Exec("UPDATE pg_database SET datistemplate = FALSE WHERE datname = $1", 1, "du_err"))
	})
}
