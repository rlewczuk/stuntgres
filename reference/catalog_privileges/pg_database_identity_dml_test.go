package reference_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func pgDBIdentityOID(c *databaseCreateCase, conn *sql.Conn, datname string) int64 {
	c.t.Helper()
	var oid int64
	if err := conn.QueryRowContext(c.p.Ctx, "SELECT oid FROM pg_catalog.pg_database WHERE datname = $1", datname).Scan(&oid); err != nil {
		c.t.Fatalf("lookup oid for %q: %v", datname, err)
	}
	return oid
}

func pgDBIdentityOIDVal(c *databaseCreateCase, oid int64) any {
	if c.backend.PG {
		return fmt.Sprint(oid)
	}
	return oid
}

func pgDBIdentityRow(c *databaseCreateCase, x fixture.Executor, oid int64, datname string) {
	c.t.Helper()
	databaseAlterRun(c, x, c.backend.Recorder, fixture.Select(
		"SELECT oid, datname FROM pg_catalog.pg_database WHERE oid = $1",
		[]string{"oid", "datname"},
		[]string{"OID", "NAME"},
		[][]any{{pgDBIdentityOIDVal(c, oid), datname}},
		oid,
	))
}

func pgDBIdentityAbsentOID(c *databaseCreateCase, x fixture.Executor, oid int64) {
	c.t.Helper()
	databaseAlterRun(c, x, c.backend.Recorder, fixture.Select(
		"SELECT oid FROM pg_catalog.pg_database WHERE oid = $1",
		[]string{"oid"},
		[]string{"OID"},
		nil,
		oid,
	))
}

func pgDBIdentityExecError(c *databaseCreateCase, x fixture.Executor, query string, diag fixture.Diagnostic, prepared bool, stage string, args ...any) {
	c.t.Helper()
	s := fixture.ImplicitError(query, diag, args...)
	s.Prepared = prepared
	s.ErrorStage = stage
	databaseAlterRun(c, x, c.backend.Recorder, s)
}

func pgDBIdentityAssertNotNull(c *databaseCreateCase, dbName, col, query string, prepared bool, args ...any) {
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
		Message:             fmt.Sprintf("null value in column %q of relation \"pg_database\" violates not-null constraint", col),
		Schema:              "pg_catalog",
		Table:               "pg_database",
		Column:              col,
	}
	if got != want {
		c.t.Fatalf("23502 diagnostic got %#v want %#v", got, want)
	}
	if !strings.HasPrefix(detail, "Failing row contains (") ||
		!strings.Contains(detail, "null") ||
		!strings.HasSuffix(detail, ").") {
		c.t.Fatalf("unexpected 23502 detail %q for database %q col %q", detail, dbName, col)
	}
}

func pgDBIdentityAssertSwapUnique(c *databaseCreateCase, query string, prepared bool) {
	c.t.Helper()
	var err error
	if prepared {
		var stmt *sql.Stmt
		stmt, err = c.conn.PrepareContext(c.p.Ctx, query)
		if err != nil {
			c.t.Fatalf("unexpected prepare error for %q: %v", query, err)
		}
		defer stmt.Close()
		_, err = stmt.ExecContext(c.p.Ctx)
	} else {
		_, err = c.conn.ExecContext(c.p.Ctx, query)
	}
	if err == nil {
		c.t.Fatalf("expected 23505 swap error for %q (prepared=%v); got success", query, prepared)
	}
	got := fixture.ExtractDiagnostic(c.t, err)
	detail := got.Detail
	got.Detail = ""
	want := fixture.Diagnostic{
		Severity:            "ERROR",
		SeverityUnlocalized: "ERROR",
		Code:                "23505",
		Message:             "duplicate key value violates unique constraint \"pg_database_datname_index\"",
		Schema:              "pg_catalog",
		Table:               "pg_database",
		Constraint:          "pg_database_datname_index",
	}
	if got != want {
		c.t.Fatalf("23505 swap diagnostic got %#v want %#v", got, want)
	}
	if detail != "Key (datname)=(id_tx1) already exists." && detail != "Key (datname)=(id_tx2) already exists." {
		c.t.Fatalf("unexpected 23505 swap detail %q", detail)
	}
}

func TestReferencePGDatabaseIdentityDMLDirectAndPrepared(t *testing.T) {
	databaseAlterScenario(t, func(c *databaseCreateCase) {
		c.create("id_a", "OWNER da_owner", false)
		c.create("id_b", "OWNER da_owner", false)
		c.create("id_c", "OWNER da_owner", false)
		oidA := pgDBIdentityOID(c, c.conn, "id_a")
		oidB := pgDBIdentityOID(c, c.conn, "id_b")
		oidC := pgDBIdentityOID(c, c.conn, "id_c")

		// All mutating identity checks run inside a rolled-back transaction so
		// oid=0, datname='', and DELETE never leave dirty state on the oracle.
		c.run(fixture.Exec("BEGIN", 0))

		// Direct datname UPDATE with OLD/NEW RETURNING and OID/NAME types.
		c.run(fixture.Select(
			"UPDATE pg_catalog.pg_database SET datname = 'id_a_ren' WHERE oid = $1 RETURNING OLD.datname AS old_name, NEW.datname AS new_name, oid",
			[]string{"old_name", "new_name", "oid"},
			[]string{"NAME", "NAME", "OID"},
			[][]any{{"id_a", "id_a_ren", pgDBIdentityOIDVal(c, oidA)}},
			oidA,
		))
		pgDBIdentityRow(c, c.conn, oidA, "id_a_ren")

		// SAME held-prepared datname UPDATE: empty string '' and 63-byte NAME truncation.
		longIn := strings.Repeat("x", 64)
		longOut := strings.Repeat("x", 63)
		nameQ := "UPDATE pg_catalog.pg_database SET datname = $1 WHERE oid = $2 RETURNING OLD.datname AS old_name, NEW.datname AS new_name"
		databaseAlterHeld(c, c.conn, nameQ, func(held fixture.HeldStatement) {
			databaseAlterRun(c, held, c.backend.Recorder, fixture.Select(
				nameQ, []string{"old_name", "new_name"}, []string{"NAME", "NAME"},
				[][]any{{"id_a_ren", ""}}, "", oidA,
			))
			pgDBIdentityRow(c, c.conn, oidA, "")
			databaseAlterRun(c, held, c.backend.Recorder, fixture.Select(
				nameQ, []string{"old_name", "new_name"}, []string{"NAME", "NAME"},
				[][]any{{"", longOut}}, longIn, oidA,
			))
			pgDBIdentityRow(c, c.conn, oidA, longOut)
			databaseAlterRun(c, held, c.backend.Recorder, fixture.Select(
				nameQ, []string{"old_name", "new_name"}, []string{"NAME", "NAME"},
				[][]any{{longOut, "id_a"}}, "id_a", oidA,
			))
		})

		// Direct and SAME held-prepared OID UPDATE, including oid = 0.
		c.run(fixture.Select(
			"UPDATE pg_database SET oid = 990001 WHERE datname = 'id_a' RETURNING OLD.oid AS old_oid, NEW.oid AS new_oid, datname",
			[]string{"old_oid", "new_oid", "datname"},
			[]string{"OID", "OID", "NAME"},
			[][]any{{pgDBIdentityOIDVal(c, oidA), pgDBIdentityOIDVal(c, 990001), "id_a"}},
		))
		pgDBIdentityRow(c, c.conn, 990001, "id_a")
		pgDBIdentityAbsentOID(c, c.conn, oidA)

		oidQ := "UPDATE pg_database SET oid = $1 WHERE datname = $2 RETURNING OLD.oid AS old_oid, NEW.oid AS new_oid"
		databaseAlterHeld(c, c.conn, oidQ, func(held fixture.HeldStatement) {
			databaseAlterRun(c, held, c.backend.Recorder, fixture.Select(
				oidQ, []string{"old_oid", "new_oid"}, []string{"OID", "OID"},
				[][]any{{pgDBIdentityOIDVal(c, 990001), pgDBIdentityOIDVal(c, 0)}}, int64(0), "id_a",
			))
			pgDBIdentityRow(c, c.conn, 0, "id_a")
			databaseAlterRun(c, held, c.backend.Recorder, fixture.Select(
				oidQ, []string{"old_oid", "new_oid"}, []string{"OID", "OID"},
				[][]any{{pgDBIdentityOIDVal(c, 0), pgDBIdentityOIDVal(c, 990002)}}, int64(990002), "id_a",
			))
			pgDBIdentityRow(c, c.conn, 990002, "id_a")
		})

		// Combined oid + datname + datistemplate UPDATE and self-referencing RHS.
		c.run(fixture.Select(
			"UPDATE pg_database SET oid = 990003, datname = datname || '_v2', datistemplate = TRUE WHERE oid = 990002 RETURNING OLD.oid AS old_oid, NEW.oid AS new_oid, OLD.datname AS old_name, NEW.datname AS new_name, NEW.datistemplate AS new_t",
			[]string{"old_oid", "new_oid", "old_name", "new_name", "new_t"},
			[]string{"OID", "OID", "NAME", "NAME", "BOOL"},
			[][]any{{pgDBIdentityOIDVal(c, 990002), pgDBIdentityOIDVal(c, 990003), "id_a", "id_a_v2", true}},
		))
		c.run(fixture.Prepared(fixture.Select(
			"UPDATE pg_database SET datname = datname || '_v3', datistemplate = FALSE WHERE oid = $1 RETURNING OLD.datname AS old_name, NEW.datname AS new_name",
			[]string{"old_name", "new_name"},
			[]string{"NAME", "NAME"},
			[][]any{{"id_a_v2", "id_a_v2_v3"}},
			int64(990003),
		)))

		// Same-value UPDATE counts 1; no-match and WHERE FALSE count 0.
		pgDatabaseRunDirectAndPrepared(c, fixture.Exec("UPDATE pg_database SET datname = datname, oid = oid WHERE oid = $1", 1, int64(990003)))
		pgDatabaseRunDirectAndPrepared(c, fixture.Exec("UPDATE pg_database SET datname = 'id_nomatch' WHERE datname = 'id_absent_row'", 0))
		pgDatabaseRunDirectAndPrepared(c, fixture.Exec("UPDATE pg_database SET oid = 990099 WHERE FALSE", 0))
		pgDatabaseRunDirectAndPrepared(c, fixture.Exec("DELETE FROM pg_database WHERE datname = 'id_absent_row'", 0))
		pgDatabaseRunDirectAndPrepared(c, fixture.Exec("DELETE FROM pg_database WHERE FALSE", 0))

		// Multi-row UPDATE and DELETE with bag comparison (no invented order).
		multiUpd := fixture.Select(
			"UPDATE pg_database SET datname = datname || '_m' WHERE datname IN ('id_b', 'id_c') RETURNING OLD.datname AS old_name, NEW.datname AS new_name",
			[]string{"old_name", "new_name"},
			[]string{"NAME", "NAME"},
			[][]any{{"id_b", "id_b_m"}, {"id_c", "id_c_m"}},
		)
		multiUpd.Bag = true
		c.run(multiUpd)

		multiDel := fixture.Select(
			"DELETE FROM pg_database WHERE datname IN ('id_b_m', 'id_c_m') RETURNING oid, datname",
			[]string{"oid", "datname"},
			[]string{"OID", "NAME"},
			[][]any{{pgDBIdentityOIDVal(c, oidB), "id_b_m"}, {pgDBIdentityOIDVal(c, oidC), "id_c_m"}},
		)
		multiDel.Bag = true
		c.run(multiDel)
		pgDBIdentityAbsentOID(c, c.conn, oidB)
		pgDBIdentityAbsentOID(c, c.conn, oidC)

		// SAME held-prepared DELETE (count 1 then count 0 on repeat).
		delQ := "DELETE FROM pg_catalog.pg_database WHERE oid = $1 RETURNING OLD.oid AS old_oid, OLD.datname AS old_name"
		databaseAlterHeld(c, c.conn, delQ, func(held fixture.HeldStatement) {
			databaseAlterRun(c, held, c.backend.Recorder, fixture.Select(
				delQ, []string{"old_oid", "old_name"}, []string{"OID", "NAME"},
				[][]any{{pgDBIdentityOIDVal(c, 990003), "id_a_v2_v3"}}, int64(990003),
			))
			databaseAlterRun(c, held, c.backend.Recorder, fixture.Select(
				delQ, []string{"old_oid", "old_name"}, []string{"OID", "NAME"},
				nil, int64(990003),
			))
		})
		pgDBIdentityAbsentOID(c, c.conn, 990003)
		c.run(fixture.Exec("ROLLBACK", 0))

		// Retained open *sql.Rows keeps original metadata/values across a committed
		// rename, while a held statement observes the updated name.
		peer, err := c.backend.DB.Conn(c.p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer peer.Close()

		selQ := "SELECT oid, datname FROM pg_catalog.pg_database WHERE oid = $1"
		heldSel, err := peer.PrepareContext(c.p.Ctx, selQ)
		if err != nil {
			t.Fatal(err)
		}
		defer heldSel.Close()

		openRows, err := peer.QueryContext(c.p.Ctx, selQ, oidA)
		if err != nil {
			t.Fatal(err)
		}
		defer openRows.Close()
		savedTypes, err := openRows.ColumnTypes()
		if err != nil || len(savedTypes) != 2 || savedTypes[0].DatabaseTypeName() != "OID" || savedTypes[1].DatabaseTypeName() != "NAME" {
			t.Fatalf("saved column types: %v %v", savedTypes, err)
		}

		c.run(fixture.Exec("UPDATE pg_database SET datname = 'id_a_pub' WHERE oid = $1", 1, oidA))
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = c.conn.ExecContext(ctx, "UPDATE pg_database SET datname = 'id_a' WHERE oid = $1", oidA)
		}()

		if !openRows.Next() {
			t.Fatalf("retained rows missing: %v", openRows.Err())
		}
		var gotOID int64
		var gotName string
		if err := openRows.Scan(&gotOID, &gotName); err != nil || gotOID != oidA || gotName != "id_a" {
			t.Fatalf("retained row got (%d, %q) want (%d, \"id_a\"): %v", gotOID, gotName, oidA, err)
		}
		if openRows.Next() || openRows.Err() != nil {
			t.Fatalf("unexpected extra retained row: %v", openRows.Err())
		}
		if err := openRows.Close(); err != nil {
			t.Fatal(err)
		}

		heldWrap := fixture.HeldStatement{Executor: peer, Statement: heldSel, SQL: selQ}
		databaseAlterRun(c, heldWrap, c.backend.Recorder, fixture.Select(
			selQ, []string{"oid", "datname"}, []string{"OID", "NAME"},
			[][]any{{pgDBIdentityOIDVal(c, oidA), "id_a_pub"}}, oidA,
		))
		c.run(fixture.Exec("UPDATE pg_database SET datname = 'id_a' WHERE oid = $1", 1, oidA))
		pgDBIdentityRow(c, peer, oidA, "id_a")
	})
}

func TestReferencePGDatabaseIdentityDMLTransactionsAndErrors(t *testing.T) {
	databaseAlterScenario(t, func(c *databaseCreateCase) {
		c.create("id_tx1", "OWNER da_owner", false)
		c.create("id_tx2", "OWNER da_owner", false)
		oid1 := pgDBIdentityOID(c, c.conn, "id_tx1")
		oid2 := pgDBIdentityOID(c, c.conn, "id_tx2")
		c.run(fixture.Exec("CREATE TABLE public.id_sentinel(v integer)", 0))
		c.run(fixture.Exec("INSERT INTO public.id_sentinel VALUES (37)", 1))

		peer, err := c.backend.DB.Conn(c.p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer peer.Close()

		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			for _, q := range []string{
				"ROLLBACK",
				"RESET ROLE",
				"REVOKE UPDATE, DELETE ON pg_catalog.pg_database FROM da_plain",
			} {
				if _, err := c.conn.ExecContext(ctx, q); err != nil {
					c.t.Errorf("pg_database identity ACL cleanup %s: %v", q, err)
				}
			}
		}()

		// Own-tx visibility vs peer committed visibility, SAVEPOINT/ROLLBACK TO, ROLLBACK.
		c.run(fixture.Exec("BEGIN", 0))
		c.run(fixture.Exec("UPDATE pg_database SET oid = 990011, datname = 'id_tx1_priv' WHERE datname = 'id_tx1'", 1))
		pgDBIdentityRow(c, c.conn, 990011, "id_tx1_priv")
		pgDBIdentityRow(c, peer, oid1, "id_tx1")
		c.run(fixture.Exec("SAVEPOINT sp1", 0))
		c.run(fixture.Exec("DELETE FROM pg_database WHERE oid = 990011", 1))
		pgDBIdentityAbsentOID(c, c.conn, 990011)
		pgDBIdentityRow(c, peer, oid1, "id_tx1")
		c.run(fixture.Exec("ROLLBACK TO SAVEPOINT sp1", 0))
		pgDBIdentityRow(c, c.conn, 990011, "id_tx1_priv")
		c.run(fixture.Exec("ROLLBACK", 0))
		pgDBIdentityRow(c, c.conn, oid1, "id_tx1")
		pgDBIdentityRow(c, peer, oid1, "id_tx1")

		// COMMIT publishes to peer; restore immediately.
		c.run(fixture.Exec("BEGIN", 0))
		c.run(fixture.Exec("UPDATE pg_database SET datname = 'id_tx1_pub' WHERE datname = 'id_tx1'", 1))
		pgDBIdentityRow(c, peer, oid1, "id_tx1")
		c.run(fixture.Exec("COMMIT", 0))
		pgDBIdentityRow(c, peer, oid1, "id_tx1_pub")
		c.run(fixture.Exec("UPDATE pg_database SET datname = 'id_tx1' WHERE datname = 'id_tx1_pub'", 1))

		// Unique key violations (23505): single-row datname, single-row oid,
		// multi-row duplicate datname, and two-row swap.
		dupNameDiag := fixture.Diagnostic{
			Code:       "23505",
			Message:    "duplicate key value violates unique constraint \"pg_database_datname_index\"",
			Detail:     "Key (datname)=(id_tx2) already exists.",
			Schema:     "pg_catalog",
			Table:      "pg_database",
			Constraint: "pg_database_datname_index",
		}
		dupOIDDiag := fixture.Diagnostic{
			Code:       "23505",
			Message:    "duplicate key value violates unique constraint \"pg_database_oid_index\"",
			Detail:     fmt.Sprintf("Key (oid)=(%d) already exists.", oid2),
			Schema:     "pg_catalog",
			Table:      "pg_database",
			Constraint: "pg_database_oid_index",
		}
		multiDupDiag := fixture.Diagnostic{
			Code:       "23505",
			Message:    "duplicate key value violates unique constraint \"pg_database_datname_index\"",
			Detail:     "Key (datname)=(id_dup) already exists.",
			Schema:     "pg_catalog",
			Table:      "pg_database",
			Constraint: "pg_database_datname_index",
		}
		for _, prepared := range []bool{false, true} {
			pgDBIdentityExecError(c, c.conn, "UPDATE pg_database SET datname = 'id_tx2' WHERE datname = 'id_tx1'", dupNameDiag, prepared, "execute")
			pgDBIdentityExecError(c, c.conn, "UPDATE pg_database SET oid = $1 WHERE datname = 'id_tx1'", dupOIDDiag, prepared, "execute", oid2)
			pgDBIdentityExecError(c, c.conn, "UPDATE pg_database SET datname = 'id_dup' WHERE datname IN ('id_tx1', 'id_tx2')", multiDupDiag, prepared, "execute")
			pgDBIdentityAssertSwapUnique(c, "UPDATE pg_database SET datname = CASE WHEN datname = 'id_tx1' THEN 'id_tx2' ELSE 'id_tx1' END WHERE datname IN ('id_tx1', 'id_tx2')", prepared)
		}

		// NOT NULL (23502) on oid and datname.
		for _, prepared := range []bool{false, true} {
			pgDBIdentityAssertNotNull(c, "id_tx1", "oid", "UPDATE pg_database SET oid = NULL WHERE datname = $1", prepared, "id_tx1")
			pgDBIdentityAssertNotNull(c, "id_tx1", "datname", "UPDATE pg_database SET datname = NULL WHERE datname = $1", prepared, "id_tx1")
		}

		// Invalid OID cast/overflow (22P02 / 22003), prepare vs execute phase.
		for _, prepared := range []bool{false, true} {
			stage := "execute"
			if prepared {
				stage = "prepare"
			}
			pgDBIdentityExecError(c, c.conn, "UPDATE pg_database SET oid = 'bad'::oid WHERE datname = 'id_tx1'",
				fixture.Diagnostic{Code: "22P02", Message: "invalid input syntax for type oid: \"bad\"", Position: "30"}, prepared, stage)
			pgDBIdentityExecError(c, c.conn, "UPDATE pg_database SET oid = '4294967296'::oid WHERE datname = 'id_tx1'",
				fixture.Diagnostic{Code: "22003", Message: "value \"4294967296\" is out of range for type oid", Position: "30"}, prepared, stage)
			pgDBIdentityExecError(c, c.conn, "UPDATE pg_database SET oid = $1::oid WHERE datname = $2",
				fixture.Diagnostic{Code: "22P02", Message: "invalid input syntax for type oid: \"bad\"", Context: "unnamed portal parameter $1 = '...'"}, prepared, "execute", "bad", "id_tx1")
		}

		// Read-only transaction (25006): direct, prepared, held, including WHERE FALSE.
		roUpd := fixture.Diagnostic{Code: "25006", Message: "cannot execute UPDATE in a read-only transaction"}
		roDel := fixture.Diagnostic{Code: "25006", Message: "cannot execute DELETE in a read-only transaction"}
		updQ := "UPDATE pg_database SET datname = $1 WHERE datname = $2"
		delQ := "DELETE FROM pg_database WHERE datname = $1"
		databaseAlterHeld(c, c.conn, updQ, func(heldUpd fixture.HeldStatement) {
			databaseAlterHeld(c, c.conn, delQ, func(heldDel fixture.HeldStatement) {
				c.run(fixture.Exec("BEGIN READ ONLY", 0))
				for _, tc := range []struct {
					x    fixture.Executor
					q    string
					diag fixture.Diagnostic
					prep bool
					args []any
				}{
					{c.conn, updQ, roUpd, false, []any{"id_ro", "id_tx1"}},
					{c.conn, updQ, roUpd, true, []any{"id_ro", "id_tx1"}},
					{heldUpd, updQ, roUpd, false, []any{"id_ro", "id_tx1"}},
					{c.conn, "UPDATE pg_database SET oid = 990012 WHERE FALSE", roUpd, false, nil},
					{c.conn, delQ, roDel, false, []any{"id_tx1"}},
					{c.conn, delQ, roDel, true, []any{"id_tx1"}},
					{heldDel, delQ, roDel, false, []any{"id_tx1"}},
					{c.conn, "DELETE FROM pg_database WHERE FALSE", roDel, false, nil},
				} {
					c.run(fixture.Exec("SAVEPOINT ro", 0))
					pgDBIdentityExecError(c, tc.x, tc.q, tc.diag, tc.prep, "execute", tc.args...)
					c.run(fixture.Exec("ROLLBACK TO SAVEPOINT ro", 0))
				}
				c.run(fixture.Exec("ROLLBACK", 0))
			})
		})

		// Authorization (42501) and held re-check across GRANT / REVOKE.
		privErr := fixture.Diagnostic{Code: "42501", Message: "permission denied for table pg_database"}
		databaseAlterHeld(c, c.conn, updQ, func(heldUpd fixture.HeldStatement) {
			databaseAlterHeld(c, c.conn, delQ, func(heldDel fixture.HeldStatement) {
				c.run(fixture.Exec("SET ROLE da_plain", 0))
				pgDBIdentityExecError(c, c.conn, updQ, privErr, false, "execute", "id_denied", "id_tx1")
				pgDBIdentityExecError(c, c.conn, updQ, privErr, true, "execute", "id_denied", "id_tx1")
				pgDBIdentityExecError(c, heldUpd, updQ, privErr, false, "execute", "id_denied", "id_tx1")
				pgDBIdentityExecError(c, heldDel, delQ, privErr, false, "execute", "id_tx1")
				pgDBIdentityExecError(c, c.conn, "DELETE FROM pg_database WHERE FALSE", privErr, false, "execute")
				c.run(fixture.Exec("RESET ROLE", 0))

				// Column-level GRANT UPDATE (datname) permits datname UPDATE, not oid or DELETE.
				c.run(fixture.Exec("GRANT UPDATE (datname) ON pg_catalog.pg_database TO da_plain", 0))
				c.run(fixture.Exec("SET ROLE da_plain", 0))
				c.run(fixture.Exec("BEGIN", 0))
				databaseAlterRun(c, heldUpd, c.backend.Recorder, fixture.Exec(updQ, 1, "id_tx1_ok", "id_tx1"))
				c.run(fixture.Exec("SAVEPOINT p1", 0))
				pgDBIdentityExecError(c, c.conn, "UPDATE pg_database SET oid = 990015 WHERE datname = 'id_tx1_ok'", privErr, false, "execute")
				c.run(fixture.Exec("ROLLBACK TO SAVEPOINT p1", 0))
				c.run(fixture.Exec("SAVEPOINT p2", 0))
				pgDBIdentityExecError(c, heldDel, delQ, privErr, false, "execute", "id_tx1_ok")
				c.run(fixture.Exec("ROLLBACK TO SAVEPOINT p2", 0))
				c.run(fixture.Exec("ROLLBACK", 0))
				c.run(fixture.Exec("RESET ROLE", 0))

				// REVOKE denies the SAME held statement again.
				c.run(fixture.Exec("REVOKE UPDATE (datname) ON pg_catalog.pg_database FROM da_plain", 0))
				c.run(fixture.Exec("SET ROLE da_plain", 0))
				pgDBIdentityExecError(c, heldUpd, updQ, privErr, false, "execute", "id_denied", "id_tx1")
				c.run(fixture.Exec("RESET ROLE", 0))

				// Table-level GRANT UPDATE, DELETE on a non-view system catalog is
				// stripped for non-superusers (pg_class_aclmask_ext); superuser
				// executes the same held DELETE cleanly.
				c.run(fixture.Exec("GRANT UPDATE, DELETE ON pg_catalog.pg_database TO da_plain", 0))
				c.run(fixture.Exec("SET ROLE da_plain", 0))
				pgDBIdentityExecError(c, c.conn, updQ, privErr, false, "execute", "id_denied", "id_tx1")
				pgDBIdentityExecError(c, heldUpd, updQ, privErr, false, "execute", "id_denied", "id_tx1")
				pgDBIdentityExecError(c, c.conn, delQ, privErr, false, "execute", "id_tx1")
				pgDBIdentityExecError(c, heldDel, delQ, privErr, false, "execute", "id_tx1")
				c.run(fixture.Exec("RESET ROLE", 0))
				c.run(fixture.Exec("BEGIN", 0))
				databaseAlterRun(c, heldDel, c.backend.Recorder, fixture.Exec(delQ, 1, "id_tx1"))
				c.run(fixture.Exec("ROLLBACK", 0))
				c.run(fixture.Exec("REVOKE UPDATE, DELETE ON pg_catalog.pg_database FROM da_plain", 0))
			})
		})

		// Pre-canceled context (direct and held) preserves prior state.
		canceled, cancel := context.WithCancel(c.p.Ctx)
		cancel()
		if _, err := c.backend.DB.ExecContext(canceled, "UPDATE pg_database SET datname = 'id_cancel' WHERE datname = 'id_tx1'"); !errors.Is(err, context.Canceled) {
			c.t.Fatalf("expected context.Canceled for direct UPDATE, got %v", err)
		}
		heldCancelDel, err := c.backend.DB.PrepareContext(c.p.Ctx, delQ)
		if err != nil {
			c.t.Fatal(err)
		}
		defer heldCancelDel.Close()
		if _, err := heldCancelDel.ExecContext(canceled, "id_tx1"); !errors.Is(err, context.Canceled) {
			c.t.Fatalf("expected context.Canceled for held DELETE, got %v", err)
		}
		if !c.backend.PG {
			cancelConn, err := c.backend.DB.Conn(c.p.Ctx)
			if err != nil {
				c.t.Fatal(err)
			}
			defer cancelConn.Close()
			if _, err := cancelConn.ExecContext(canceled, "UPDATE pg_database SET datname = 'id_cancel' WHERE datname = 'id_tx1'"); !errors.Is(err, context.Canceled) {
				c.t.Fatalf("expected context.Canceled for native conn UPDATE, got %v", err)
			}
		}

		// Verify all committed rows and unrelated sentinel remain intact.
		pgDBIdentityRow(c, c.conn, oid1, "id_tx1")
		pgDBIdentityRow(c, c.conn, oid2, "id_tx2")
		c.run(fixture.Select("SELECT v FROM public.id_sentinel", []string{"v"}, []string{"INT4"}, [][]any{{int64(37)}}))
	})
}

func TestReferencePGDatabaseIdentityDMLLifecycleIsolation(t *testing.T) {
	databaseAlterScenario(t, func(c *databaseCreateCase) {
		c.create("id_life_a", "OWNER da_owner", false)
		c.create("id_life_b", "OWNER da_owner", false)
		oidA := pgDBIdentityOID(c, c.conn, "id_life_a")
		oidB := pgDBIdentityOID(c, c.conn, "id_life_b")

		// Seed user tables in both disposable databases.
		poolA, rawA, recA := c.pool("id_life_a", "")
		defer poolA.Close()
		defer rawA.Close()
		databaseAlterRun(c, poolA, recA, fixture.Exec("CREATE TABLE public.life_t(v integer)", 0))
		databaseAlterRun(c, poolA, recA, fixture.Exec("INSERT INTO public.life_t VALUES (37)", 1))

		poolB, rawB, recB := c.pool("id_life_b", "")
		defer poolB.Close()
		defer rawB.Close()
		databaseAlterRun(c, poolB, recB, fixture.Exec("CREATE TABLE public.life_b(v integer)", 0))
		databaseAlterRun(c, poolB, recB, fixture.Exec("INSERT INTO public.life_b VALUES (99)", 1))

		// Mutate and DELETE the attached disposable database's own pg_database row
		// inside a rolled-back transaction (never calling current_database() on PG).
		// Existing user tables and DML stay intact — raw DML does not DROP/migrate.
		connA, err := poolA.Conn(c.p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer connA.Close()
		defer connA.ExecContext(c.p.Ctx, "ROLLBACK")

		databaseAlterRun(c, connA, recA, fixture.Exec("BEGIN", 0))
		databaseAlterRun(c, connA, recA, fixture.Exec("UPDATE pg_database SET oid = 990031, datname = 'id_life_a_raw' WHERE datname = 'id_life_a'", 1))
		databaseAlterRun(c, connA, recA, fixture.Select(
			"SELECT oid, datname FROM pg_catalog.pg_database WHERE oid = 990031",
			[]string{"oid", "datname"}, []string{"OID", "NAME"}, [][]any{{pgDBIdentityOIDVal(c, 990031), "id_life_a_raw"}},
		))
		databaseAlterRun(c, connA, recA, fixture.Select("SELECT v FROM public.life_t", []string{"v"}, []string{"INT4"}, [][]any{{int64(37)}}))
		databaseAlterRun(c, connA, recA, fixture.Exec("DELETE FROM pg_database WHERE oid = 990031", 1))
		databaseAlterRun(c, connA, recA, fixture.Select("SELECT oid FROM pg_catalog.pg_database WHERE oid = 990031", []string{"oid"}, []string{"OID"}, nil))
		databaseAlterRun(c, connA, recA, fixture.Select("SELECT v FROM public.life_t", []string{"v"}, []string{"INT4"}, [][]any{{int64(37)}}))
		databaseAlterRun(c, connA, recA, fixture.Exec("INSERT INTO public.life_t VALUES (38)", 1))
		databaseAlterRun(c, connA, recA, fixture.Exec("ROLLBACK", 0))
		databaseAlterRun(c, connA, recA, fixture.Select("SELECT v FROM public.life_t", []string{"v"}, []string{"INT4"}, [][]any{{int64(37)}}))
		pgDBIdentityRow(c, c.conn, oidA, "id_life_a")

		// Peer database isolation: deleting id_life_a in default db's tx does not affect id_life_b.
		c.run(fixture.Exec("BEGIN", 0))
		c.run(fixture.Exec("DELETE FROM pg_database WHERE datname = 'id_life_a'", 1))
		databaseAlterRun(c, poolB, recB, fixture.Select("SELECT v FROM public.life_b", []string{"v"}, []string{"INT4"}, [][]any{{int64(99)}}))
		pgDBIdentityRow(c, poolB, oidB, "id_life_b")
		c.run(fixture.Exec("ROLLBACK", 0))

		if c.backend.PG {
			return
		}
		// Native-only isolation and Reset/Restore phase.
		otherConn, err := stuntgres.NewDriver().OpenConnector("id_life_isolated_driver")
		if err != nil {
			t.Fatal(err)
		}
		otherDB := sql.OpenDB(otherConn)
		defer otherDB.Close()
		var cnt int
		if err := otherDB.QueryRowContext(c.p.Ctx, "SELECT count(*) FROM pg_database WHERE datname IN ('id_life_a', 'id_life_b')").Scan(&cnt); err != nil || cnt != 0 {
			t.Fatalf("independent Driver saw fixture databases: count=%d err=%v", cnt, err)
		}

		// Dump default DB, mutate pg_database, then Reset + Restore: destination
		// pg_database rows (including deletions/renames) are preserved without
		// implicitly creating or resurrecting databases.
		c.run(fixture.Exec("CREATE TABLE public.life_portable(v integer)", 0))
		c.run(fixture.Exec("INSERT INTO public.life_portable VALUES (77)", 1))
		dump := fixture.ViewDump(t, c.p)

		c.run(fixture.Exec("DELETE FROM pg_database WHERE datname = 'id_life_a'", 1))
		c.run(fixture.Exec("UPDATE pg_database SET datname = 'id_life_b_kept' WHERE datname = 'id_life_b'", 1))
		if err := stuntgres.Reset(c.p.Ctx, c.p.Native); err != nil {
			t.Fatal(err)
		}
		if err := stuntgres.Restore(c.p.Ctx, c.p.Native, bytes.NewReader(dump)); err != nil {
			t.Fatal(err)
		}
		c.absent("id_life_a")
		pgDBIdentityRow(c, c.conn, oidB, "id_life_b_kept")
		c.run(fixture.Select("SELECT v FROM public.life_portable", []string{"v"}, []string{"INT4"}, [][]any{{int64(77)}}))
		c.run(fixture.Exec("UPDATE pg_database SET datname = 'id_life_b' WHERE datname = 'id_life_b_kept'", 1))
	})
}

func TestReferencePGDatabaseIdentityDMLFeatureSmoke(t *testing.T) {
	databaseAlterScenario(t, func(c *databaseCreateCase) {
		c.create("id_smoke", "OWNER da_owner", false)
		oidSmoke := pgDBIdentityOID(c, c.conn, "id_smoke")
		c.run(fixture.Exec("CREATE TABLE public.id_smoke_sentinel(v integer)", 0))
		c.run(fixture.Exec("INSERT INTO public.id_smoke_sentinel VALUES (37)", 1))

		// Direct route: UPDATE datname, UPDATE oid, DELETE, typed RETURNING, ROLLBACK.
		c.run(fixture.Exec("BEGIN", 0))
		c.run(fixture.Select(
			"UPDATE pg_database SET datname = 'id_smoke_d' WHERE datname = 'id_smoke' RETURNING OLD.datname AS old_name, NEW.datname AS new_name",
			[]string{"old_name", "new_name"}, []string{"NAME", "NAME"},
			[][]any{{"id_smoke", "id_smoke_d"}},
		))
		c.run(fixture.Select(
			"UPDATE pg_database SET oid = 990041 WHERE datname = 'id_smoke_d' RETURNING OLD.oid AS old_oid, NEW.oid AS new_oid",
			[]string{"old_oid", "new_oid"}, []string{"OID", "OID"},
			[][]any{{pgDBIdentityOIDVal(c, oidSmoke), pgDBIdentityOIDVal(c, 990041)}},
		))
		c.run(fixture.Select(
			"DELETE FROM pg_database WHERE oid = 990041 RETURNING oid, datname",
			[]string{"oid", "datname"}, []string{"OID", "NAME"},
			[][]any{{pgDBIdentityOIDVal(c, 990041), "id_smoke_d"}},
		))
		pgDBIdentityAbsentOID(c, c.conn, 990041)
		c.run(fixture.Exec("ROLLBACK", 0))
		pgDBIdentityRow(c, c.conn, oidSmoke, "id_smoke")
		c.run(fixture.Select("SELECT v FROM public.id_smoke_sentinel", []string{"v"}, []string{"INT4"}, [][]any{{int64(37)}}))

		// Prepared route: UPDATE datname, UPDATE oid, DELETE, typed RETURNING, ROLLBACK.
		c.run(fixture.Exec("BEGIN", 0))
		c.run(fixture.Prepared(fixture.Select(
			"UPDATE pg_database SET datname = $1 WHERE datname = $2 RETURNING OLD.datname AS old_name, NEW.datname AS new_name",
			[]string{"old_name", "new_name"}, []string{"NAME", "NAME"},
			[][]any{{"id_smoke", "id_smoke_p"}},
			"id_smoke_p", "id_smoke",
		)))
		c.run(fixture.Prepared(fixture.Select(
			"UPDATE pg_database SET oid = $1 WHERE datname = $2 RETURNING OLD.oid AS old_oid, NEW.oid AS new_oid",
			[]string{"old_oid", "new_oid"}, []string{"OID", "OID"},
			[][]any{{pgDBIdentityOIDVal(c, oidSmoke), pgDBIdentityOIDVal(c, 990042)}},
			int64(990042), "id_smoke_p",
		)))
		c.run(fixture.Prepared(fixture.Select(
			"DELETE FROM pg_database WHERE oid = $1 RETURNING oid, datname",
			[]string{"oid", "datname"}, []string{"OID", "NAME"},
			[][]any{{pgDBIdentityOIDVal(c, 990042), "id_smoke_p"}},
			int64(990042),
		)))
		pgDBIdentityAbsentOID(c, c.conn, 990042)
		c.run(fixture.Exec("ROLLBACK", 0))
		pgDBIdentityRow(c, c.conn, oidSmoke, "id_smoke")
		c.run(fixture.Select("SELECT v FROM public.id_smoke_sentinel", []string{"v"}, []string{"INT4"}, [][]any{{int64(37)}}))
	})
}
