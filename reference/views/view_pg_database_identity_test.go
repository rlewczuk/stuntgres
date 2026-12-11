package reference_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

func vpgdbOID(b fixture.Backend, oid int64) any {
	if b.PG {
		return fmt.Sprint(oid)
	}
	return oid
}

func vpgdbExecError(t *testing.T, p *fixture.Pair, b fixture.Backend, x fixture.Executor, query string, diag fixture.Diagnostic, prepared bool, stage string, args ...any) {
	t.Helper()
	s := fixture.ImplicitError(query, diag, args...)
	s.Prepared = prepared
	s.ErrorStage = stage
	fixture.RunStep(t, p.Ctx, x, b.Recorder, s)
}

func vpgdbAssertCheckOption(t *testing.T, ctx context.Context, conn *sql.Conn, view, badName, query string, prepared bool, args ...any) {
	t.Helper()
	var err error
	if prepared {
		var stmt *sql.Stmt
		stmt, err = conn.PrepareContext(ctx, query)
		if err != nil {
			t.Fatalf("unexpected prepare error for %q: %v", query, err)
		}
		defer stmt.Close()
		_, err = stmt.ExecContext(ctx, args...)
	} else {
		_, err = conn.ExecContext(ctx, query, args...)
	}
	if err == nil {
		t.Fatalf("expected 44000 for %q (prepared=%v); got success", query, prepared)
	}
	got := fixture.ExtractDiagnostic(t, err)
	detail := got.Detail
	got.Detail = ""
	want := fixture.Diagnostic{
		Severity:            "ERROR",
		SeverityUnlocalized: "ERROR",
		Code:                "44000",
		Message:             "new row violates check option for view \"" + view + "\"",
	}
	if got != want {
		t.Fatalf("44000 diagnostic got %#v want %#v", got, want)
	}
	if !strings.HasPrefix(detail, "Failing row contains (") ||
		!strings.Contains(detail, badName) ||
		!strings.HasSuffix(detail, ").") {
		t.Fatalf("unexpected 44000 detail %q for view %q", detail, view)
	}
}

func TestReferenceViewPGDatabaseIdentityDML(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"vpgdb_owner", "vpgdb_actor", "vpgdb_plain"})
	names := []string{"vpgdb_a", "vpgdb_b"}
	fixture.DatabaseReferenceCleanup(t, &names)
	p := fixture.NewScenario(t)

	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			conn, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			peer, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer peer.Close()

			defer func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				for _, q := range []string{
					"ROLLBACK",
					"RESET SESSION AUTHORIZATION",
					"RESET ROLE",
					"REVOKE UPDATE, DELETE ON pg_catalog.pg_database FROM vpgdb_owner, vpgdb_actor, vpgdb_plain",
				} {
					_, _ = conn.ExecContext(ctx, q)
				}
			}()

			run := func(x fixture.Executor, s fixture.Step) {
				t.Helper()
				fixture.RunStep(t, p.Ctx, x, b.Recorder, s)
			}

			// Provision roles, disposable databases, sentinel table, and simple view.
			for _, q := range []string{
				"CREATE ROLE vpgdb_owner LOGIN",
				"CREATE ROLE vpgdb_actor LOGIN",
				"CREATE ROLE vpgdb_plain LOGIN",
			} {
				run(conn, fixture.Exec(q, 0))
			}
			if b.PG {
				run(conn, fixture.Exec("GRANT USAGE ON SCHEMA public TO vpgdb_owner, vpgdb_actor, vpgdb_plain", 0))
			}

			run(conn, fixture.Exec("CREATE DATABASE vpgdb_a", 0))
			run(conn, fixture.Exec("CREATE DATABASE vpgdb_b", 0))
			var oidA, oidB int64
			if err := conn.QueryRowContext(p.Ctx, "SELECT oid FROM pg_catalog.pg_database WHERE datname = 'vpgdb_a'").Scan(&oidA); err != nil {
				t.Fatal(err)
			}
			if err := conn.QueryRowContext(p.Ctx, "SELECT oid FROM pg_catalog.pg_database WHERE datname = 'vpgdb_b'").Scan(&oidB); err != nil {
				t.Fatal(err)
			}
			run(conn, fixture.Exec("CREATE TABLE public.vpgdb_sentinel(v integer)", 0))
			run(conn, fixture.Exec("INSERT INTO public.vpgdb_sentinel VALUES (37)", 1))

			run(conn, fixture.Exec(
				"CREATE VIEW public.vpgdb_view AS SELECT oid AS datid, datname, (oid::bigint + 1) AS confl FROM pg_catalog.pg_database",
				0,
			))

			// 1. Direct and SAME held-prepared UPDATE/DELETE with OLD/NEW RETURNING,
			// computed output in RETURNING, base-table visibility, SAVEPOINT, and ROLLBACK.
			run(conn, fixture.Exec("BEGIN", 0))
			run(conn, fixture.Select(
				"UPDATE public.vpgdb_view SET datname = 'vpgdb_a_ren' WHERE datname = 'vpgdb_a' RETURNING OLD.datname AS old_name, NEW.datname AS new_name, NEW.confl AS new_confl",
				[]string{"old_name", "new_name", "new_confl"},
				[]string{"NAME", "NAME", "INT8"},
				[][]any{{"vpgdb_a", "vpgdb_a_ren", oidA + 1}},
			))
			run(conn, fixture.Select(
				"SELECT oid, datname FROM pg_catalog.pg_database WHERE oid = $1",
				[]string{"oid", "datname"}, []string{"OID", "NAME"},
				[][]any{{vpgdbOID(b, oidA), "vpgdb_a_ren"}}, oidA,
			))

			run(conn, fixture.Select(
				"UPDATE public.vpgdb_view SET datid = 990101 WHERE datname = 'vpgdb_a_ren' RETURNING OLD.datid AS old_id, NEW.datid AS new_id, OLD.confl AS old_c, NEW.confl AS new_c",
				[]string{"old_id", "new_id", "old_c", "new_c"},
				[]string{"OID", "OID", "INT8", "INT8"},
				[][]any{{vpgdbOID(b, oidA), vpgdbOID(b, 990101), oidA + 1, int64(990102)}},
			))
			run(conn, fixture.Select(
				"SELECT oid, datname FROM pg_catalog.pg_database WHERE oid = 990101",
				[]string{"oid", "datname"}, []string{"OID", "NAME"},
				[][]any{{vpgdbOID(b, 990101), "vpgdb_a_ren"}},
			))

			updQ := "UPDATE public.vpgdb_view SET datname = $1, datid = $2 WHERE datid = $3 RETURNING OLD.datid AS old_id, NEW.datid AS new_id, NEW.datname AS new_name"
			updStmt, err := conn.PrepareContext(p.Ctx, updQ)
			if err != nil {
				t.Fatal(err)
			}
			heldUpd := fixture.HeldStatement{Executor: conn, Statement: updStmt, SQL: updQ}
			run(heldUpd, fixture.Select(
				updQ, []string{"old_id", "new_id", "new_name"}, []string{"OID", "OID", "NAME"},
				[][]any{{vpgdbOID(b, 990101), vpgdbOID(b, 990102), "vpgdb_a_p1"}},
				"vpgdb_a_p1", int64(990102), int64(990101),
			))
			run(heldUpd, fixture.Select(
				updQ, []string{"old_id", "new_id", "new_name"}, []string{"OID", "OID", "NAME"},
				[][]any{{vpgdbOID(b, 990102), vpgdbOID(b, 990103), "vpgdb_a_p2"}},
				"vpgdb_a_p2", int64(990103), int64(990102),
			))
			if err := updStmt.Close(); err != nil {
				t.Fatal(err)
			}

			run(conn, fixture.Exec("SAVEPOINT sp1", 0))
			delQ := "DELETE FROM public.vpgdb_view WHERE datid = $1 RETURNING OLD.datid AS old_id, OLD.datname AS old_name, OLD.confl AS old_c"
			delStmt, err := conn.PrepareContext(p.Ctx, delQ)
			if err != nil {
				t.Fatal(err)
			}
			heldDel := fixture.HeldStatement{Executor: conn, Statement: delStmt, SQL: delQ}
			run(heldDel, fixture.Select(
				delQ, []string{"old_id", "old_name", "old_c"}, []string{"OID", "NAME", "INT8"},
				[][]any{{vpgdbOID(b, 990103), "vpgdb_a_p2", int64(990104)}},
				int64(990103),
			))
			run(heldDel, fixture.Select(
				delQ, []string{"old_id", "old_name", "old_c"}, []string{"OID", "NAME", "INT8"},
				nil, int64(990103),
			))
			if err := delStmt.Close(); err != nil {
				t.Fatal(err)
			}
			run(conn, fixture.Select("SELECT oid FROM pg_catalog.pg_database WHERE oid = 990103", []string{"oid"}, []string{"OID"}, nil))
			run(peer, fixture.Select(
				"SELECT oid, datname FROM pg_catalog.pg_database WHERE oid = $1",
				[]string{"oid", "datname"}, []string{"OID", "NAME"},
				[][]any{{vpgdbOID(b, oidA), "vpgdb_a"}}, oidA,
			))

			run(conn, fixture.Exec("ROLLBACK TO SAVEPOINT sp1", 0))
			run(conn, fixture.Select(
				"SELECT datid, datname FROM public.vpgdb_view WHERE datid = 990103",
				[]string{"datid", "datname"}, []string{"OID", "NAME"},
				[][]any{{vpgdbOID(b, 990103), "vpgdb_a_p2"}},
			))
			run(conn, fixture.Exec("ROLLBACK", 0))
			run(conn, fixture.Select(
				"SELECT oid, datname FROM pg_catalog.pg_database WHERE oid = $1",
				[]string{"oid", "datname"}, []string{"OID", "NAME"},
				[][]any{{vpgdbOID(b, oidA), "vpgdb_a"}}, oidA,
			))

			// 2. WITH CHECK OPTION enforcement (direct and prepared).
			run(conn, fixture.Exec(
				"CREATE VIEW public.vpgdb_checked AS SELECT oid AS datid, datname FROM pg_catalog.pg_database WHERE datname LIKE 'vpgdb_%' WITH LOCAL CHECK OPTION",
				0,
			))
			run(conn, fixture.Exec("BEGIN", 0))
			run(conn, fixture.Exec("UPDATE public.vpgdb_checked SET datname = 'vpgdb_ok' WHERE datname = 'vpgdb_a'", 1))
			for _, prepared := range []bool{false, true} {
				run(conn, fixture.Exec("SAVEPOINT chk", 0))
				vpgdbAssertCheckOption(t, p.Ctx, conn, "vpgdb_checked", "other_bad",
					"UPDATE public.vpgdb_checked SET datname = $1 WHERE datname = $2", prepared, "other_bad", "vpgdb_ok")
				run(conn, fixture.Exec("ROLLBACK TO SAVEPOINT chk", 0))
			}
			run(conn, fixture.Exec("ROLLBACK", 0))

			// 3. Computed column UPDATE and INSERT rejected at prepare time with exact 0A000.
			for _, s := range []fixture.Step{
				viewWriteComputed("UPDATE public.vpgdb_view SET confl = 1 WHERE FALSE", "UPDATE", "vpgdb_view", "confl"),
				viewWriteComputed("INSERT INTO public.vpgdb_view (confl) VALUES (1)", "INSERT", "vpgdb_view", "confl"),
			} {
				s.ErrorStage = "execute"
				run(conn, s)
				ps := fixture.Prepared(s)
				ps.ErrorStage = "prepare"
				run(conn, ps)
			}

			// 4. View + base privileges (security_invoker = false vs true) and held re-check.
			run(conn, fixture.Exec("CREATE VIEW public.vpgdb_sec_definer AS SELECT oid AS datid, datname FROM pg_catalog.pg_database", 0))
			run(conn, fixture.Exec("ALTER VIEW public.vpgdb_sec_definer OWNER TO vpgdb_owner", 0))
			run(conn, fixture.Exec("GRANT SELECT, UPDATE, DELETE ON public.vpgdb_sec_definer TO vpgdb_actor", 0))

			run(conn, fixture.Exec("CREATE VIEW public.vpgdb_sec_invoker WITH (security_invoker = true) AS SELECT oid AS datid, datname FROM pg_catalog.pg_database", 0))
			run(conn, fixture.Exec("GRANT SELECT, UPDATE, DELETE ON public.vpgdb_sec_invoker TO vpgdb_actor", 0))

			viewDenied := fixture.Diagnostic{Code: "42501", Message: "permission denied for view vpgdb_sec_definer"}
			baseDenied := fixture.Diagnostic{Code: "42501", Message: "permission denied for table pg_database"}

			// vpgdb_plain lacks view privileges -> denied on view first.
			run(conn, fixture.Exec("SET ROLE vpgdb_plain", 0))
			for _, prepared := range []bool{false, true} {
				vpgdbExecError(t, p, b, conn, "UPDATE public.vpgdb_sec_definer SET datname = 'x' WHERE FALSE", viewDenied, prepared, "execute")
				vpgdbExecError(t, p, b, conn, "DELETE FROM public.vpgdb_sec_definer WHERE FALSE", viewDenied, prepared, "execute")
			}
			run(conn, fixture.Exec("RESET ROLE", 0))

			// vpgdb_actor has view privileges, but vpgdb_owner lacks pg_database privileges.
			secUpdQ := "UPDATE public.vpgdb_sec_definer SET datname = $1 WHERE datname = $2"
			secStmt, err := conn.PrepareContext(p.Ctx, secUpdQ)
			if err != nil {
				t.Fatal(err)
			}
			defer secStmt.Close()
			heldSec := fixture.HeldStatement{Executor: conn, Statement: secStmt, SQL: secUpdQ}

			run(conn, fixture.Exec("SET ROLE vpgdb_actor", 0))
			vpgdbExecError(t, p, b, conn, "UPDATE public.vpgdb_sec_definer SET datname = 'x' WHERE FALSE", baseDenied, false, "execute")
			vpgdbExecError(t, p, b, heldSec, secUpdQ, baseDenied, false, "execute", "vpgdb_denied", "vpgdb_a")
			run(conn, fixture.Exec("RESET ROLE", 0))

			// Granting pg_database UPDATE (datname) to vpgdb_owner enables vpgdb_actor;
			// revoking denies the SAME held statement again.
			run(conn, fixture.Exec("GRANT UPDATE (datname) ON pg_catalog.pg_database TO vpgdb_owner", 0))
			run(conn, fixture.Exec("SET ROLE vpgdb_actor", 0))
			run(conn, fixture.Exec("BEGIN", 0))
			run(heldSec, fixture.Exec(secUpdQ, 1, "vpgdb_def_ok", "vpgdb_a"))
			run(conn, fixture.Exec("ROLLBACK", 0))
			run(conn, fixture.Exec("RESET ROLE", 0))

			run(conn, fixture.Exec("REVOKE UPDATE (datname) ON pg_catalog.pg_database FROM vpgdb_owner", 0))
			run(conn, fixture.Exec("SET ROLE vpgdb_actor", 0))
			vpgdbExecError(t, p, b, heldSec, secUpdQ, baseDenied, false, "execute", "vpgdb_denied", "vpgdb_a")
			run(conn, fixture.Exec("RESET ROLE", 0))

			// security_invoker = true checks caller (vpgdb_actor) on pg_database even
			// though the view is owned by superuser.
			run(conn, fixture.Exec("SET ROLE vpgdb_actor", 0))
			vpgdbExecError(t, p, b, conn, "UPDATE public.vpgdb_sec_invoker SET datname = 'x' WHERE FALSE", baseDenied, false, "execute")
			run(conn, fixture.Exec("RESET ROLE", 0))

			run(conn, fixture.Exec("GRANT UPDATE (datname) ON pg_catalog.pg_database TO vpgdb_actor", 0))
			run(conn, fixture.Exec("SET ROLE vpgdb_actor", 0))
			run(conn, fixture.Exec("BEGIN", 0))
			run(conn, fixture.Exec("UPDATE public.vpgdb_sec_invoker SET datname = 'vpgdb_inv_ok' WHERE datname = 'vpgdb_a'", 1))
			run(conn, fixture.Exec("ROLLBACK", 0))
			run(conn, fixture.Exec("RESET ROLE", 0))
			run(conn, fixture.Exec("REVOKE UPDATE (datname) ON pg_catalog.pg_database FROM vpgdb_actor", 0))

			// Final atomicity witness: original rows and sentinel table intact.
			run(conn, fixture.Select(
				"SELECT oid, datname FROM pg_catalog.pg_database WHERE oid = $1",
				[]string{"oid", "datname"}, []string{"OID", "NAME"},
				[][]any{{vpgdbOID(b, oidA), "vpgdb_a"}}, oidA,
			))
			run(conn, fixture.Select(
				"SELECT oid, datname FROM pg_catalog.pg_database WHERE oid = $1",
				[]string{"oid", "datname"}, []string{"OID", "NAME"},
				[][]any{{vpgdbOID(b, oidB), "vpgdb_b"}}, oidB,
			))
			run(conn, fixture.Select("SELECT v FROM public.vpgdb_sentinel", []string{"v"}, []string{"INT4"}, [][]any{{int64(37)}}))
		})
	}
}
