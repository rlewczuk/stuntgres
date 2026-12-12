package reference_test

import (
	"context"
	"database/sql"
	"strings"
	"stuntgres"
	"stuntgres/reference/fixture"
	"testing"
)

func reindexQuoteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

func reindexCurrentDB(t *testing.T, ctx context.Context, x interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (name, owner string) {
	t.Helper()
	if err := x.QueryRowContext(ctx, "SELECT datname, pg_get_userbyid(datdba) FROM pg_database WHERE datname = current_database()").Scan(&name, &owner); err != nil {
		t.Fatal(err)
	}
	return name, owner
}

func reindexAssertNotices(t *testing.T, pg bool, got, want []fixture.Diagnostic, ignoreDetail bool) {
	t.Helper()
	var filtered []fixture.Diagnostic
	for _, d := range got {
		if pg && d.Severity == "DEBUG" && d.Code == "00000" {
			continue
		}
		if ignoreDetail {
			d.Detail = ""
		}
		filtered = append(filtered, d)
	}
	if len(filtered) != len(want) {
		t.Fatalf("notices got %#v, want %#v", filtered, want)
	}
	for i := range want {
		w := want[i]
		if ignoreDetail {
			w.Detail = ""
		}
		if filtered[i] != w {
			t.Errorf("notice %d: got %#v, want %#v", i, filtered[i], w)
		}
	}
}

func TestReferenceReindexOrdinary(t *testing.T) {
	t.Run("kinds_and_keys", func(t *testing.T) {
		indexMaintenanceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
			run(fixture.Exec("CREATE TABLE rx_t(n INT, s TEXT, tag TEXT)", 0))
			run(fixture.Exec("INSERT INTO rx_t VALUES (2,'b','x'),(1,'a','y'),(2,'B','z'),(NULL,NULL,NULL),(3,'c','w')", 5))
			for _, q := range []string{
				"CREATE INDEX rx_bt ON rx_t(n)",
				"CREATE INDEX rx_hash ON rx_t USING hash (n)",
				"CREATE INDEX rx_expr ON rx_t(lower(s), (n + 1))",
				"CREATE INDEX rx_part ON rx_t(n) WHERE n IS NOT NULL",
				"CREATE INDEX rx_inc ON rx_t(n) INCLUDE (tag)",
				`CREATE INDEX rx_ops ON rx_t(s COLLATE "C" text_pattern_ops)`,
			} {
				run(fixture.Exec(q, 0))
			}
			run(fixture.Exec("CREATE MATERIALIZED VIEW rx_mv AS SELECT n, s FROM rx_t", 5))
			run(fixture.Exec("CREATE INDEX rx_mv_ix ON rx_mv(n)", 0))

			var btOID int64
			if err := b.DB.QueryRowContext(p.Ctx, "SELECT oid::bigint FROM pg_class WHERE relname='rx_bt'").Scan(&btOID); err != nil {
				t.Fatal(err)
			}

			for _, q := range []string{
				"REINDEX INDEX rx_bt",
				"REINDEX INDEX rx_hash",
				"REINDEX INDEX rx_expr",
				"REINDEX INDEX rx_part",
				"REINDEX INDEX rx_inc",
				"REINDEX INDEX rx_ops",
				"REINDEX TABLE rx_t",
				"REINDEX INDEX rx_mv_ix",
				"REINDEX TABLE rx_mv",
			} {
				run(fixture.Exec(q, 0))
				run(fixture.Prepared(fixture.Exec(q, 0)))
			}

			run(fixture.Select("SELECT oid::bigint FROM pg_class WHERE relname='rx_bt'", []string{"oid"}, []string{"INT8"}, [][]any{{btOID}}))
			run(fixture.Select("SELECT n FROM rx_t ORDER BY n ASC NULLS LAST", []string{"n"}, []string{"INT4"}, [][]any{
				{int64(1)}, {int64(2)}, {int64(2)}, {int64(3)}, {nil},
			}))
			run(fixture.Select("SELECT count(*) FROM rx_t WHERE n = 2", []string{"count"}, []string{"INT8"}, [][]any{{int64(2)}}))
			run(fixture.Select("SELECT count(*) FROM rx_t WHERE n IS NULL", []string{"count"}, []string{"INT8"}, [][]any{{int64(1)}}))
			run(fixture.Select("SELECT n FROM rx_mv ORDER BY n ASC NULLS LAST", []string{"n"}, []string{"INT4"}, [][]any{
				{int64(1)}, {int64(2)}, {int64(2)}, {int64(3)}, {nil},
			}))
		})
	})

	t.Run("indexless_notice", func(t *testing.T) {
		indexMaintenanceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			var notices []fixture.Diagnostic
			_, conn, rec := fixture.NoticeReferencePool(t, p, b.PG, &notices)
			fixture.RunStep(t, p.Ctx, conn, rec, fixture.Exec("CREATE TABLE rx_noix(n INT)", 0))
			notices = nil
			fixture.RunStep(t, p.Ctx, conn, rec, fixture.Exec("REINDEX TABLE rx_noix", 0))
			want := []fixture.Diagnostic{{Severity: "NOTICE", SeverityUnlocalized: "NOTICE", Code: "00000", Message: `table "rx_noix" has no indexes to reindex`}}
			reindexAssertNotices(t, b.PG, notices, want, false)
			notices = nil
			fixture.RunStep(t, p.Ctx, conn, rec, fixture.Prepared(fixture.Exec("REINDEX TABLE rx_noix", 0)))
			reindexAssertNotices(t, b.PG, notices, want, false)
		})
	})

	t.Run("foreign_temp_rejected", func(t *testing.T) {
		indexMaintenanceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			a, c := fixture.LockConnections(t, p.Ctx, b.DB)
			fixture.LockExec(t, p.Ctx, a, "CREATE TEMP TABLE rx_tmp(n INT)", 0)
			fixture.LockExec(t, p.Ctx, a, "CREATE INDEX rx_tmp_ix ON rx_tmp(n)", 0)
			var tempNS string
			if err := a.QueryRowContext(p.Ctx, "SELECT n.nspname FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE c.relname='rx_tmp'").Scan(&tempNS); err != nil {
				t.Fatal(err)
			}
			want := fixture.Diagnostic{Code: "0A000", Message: "cannot reindex temporary tables of other sessions"}
			for _, q := range []string{
				"REINDEX INDEX " + reindexQuoteIdent(tempNS) + ".rx_tmp_ix",
				"REINDEX TABLE " + reindexQuoteIdent(tempNS) + ".rx_tmp",
			} {
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.ImplicitError(q, want))
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Prepared(fixture.ImplicitError(q, want)))
			}
			// Owner session can reindex its own temp index and table.
			fixture.RunStep(t, p.Ctx, a, b.Recorder, fixture.Exec("REINDEX INDEX rx_tmp_ix", 0))
			fixture.RunStep(t, p.Ctx, a, b.Recorder, fixture.Exec("REINDEX TABLE rx_tmp", 0))
		})
	})

	t.Run("active_cursor_in_use", func(t *testing.T) {
		indexMaintenanceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			a, _ := fixture.LockConnections(t, p.Ctx, b.DB)
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, a, b.Recorder, s) }
			run(fixture.Exec("CREATE TABLE rx_cur(n INT)", 0))
			run(fixture.Exec("INSERT INTO rx_cur VALUES (1),(2),(3)", 3))
			run(fixture.Exec("CREATE INDEX rx_cur_ix ON rx_cur(n)", 0))
			run(fixture.Exec("BEGIN", 0))
			run(fixture.Exec("DECLARE c CURSOR FOR SELECT n FROM rx_cur ORDER BY n", 0))
			run(fixture.Select("FETCH 1 FROM c", []string{"n"}, []string{"INT4"}, [][]any{{int64(1)}}))
			run(fixture.Exec("REINDEX TABLE rx_cur", 0))
			run(fixture.Select("FETCH 1 FROM c", []string{"n"}, []string{"INT4"}, [][]any{{int64(2)}}))
			run(fixture.Exec("ROLLBACK", 0))
		})
	})
}

func TestReferenceReindexInvalidRepair(t *testing.T) {
	for _, target := range []string{"index", "table"} {
		t.Run("repair_via_"+target, func(t *testing.T) {
			indexMaintenanceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				c := fixture.ConcurrentIndexConn(t, p, b)
				run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
				run(fixture.Exec("CREATE TABLE rx_inv(id INT, n INT)", 0))
				run(fixture.Exec("INSERT INTO rx_inv VALUES (1, 10), (2, 10), (3, NULL)", 3))

				dupBuild := fixture.ConcurrentIndexUnique("rx_inv", "rx_inv_u", "Key (n)=(10) is duplicated.", true)
				fixture.ConcurrentIndexError(t, p, b, c, "CREATE UNIQUE INDEX CONCURRENTLY rx_inv_u ON rx_inv(n)", dupBuild)

				st, found := fixture.ConcurrentIndexState(t, p, b, "rx_inv_u")
				if !found || st.Valid || st.Ready || !st.Live {
					t.Fatalf("expected invalid/not-ready/live index, got found=%v state=%+v", found, st)
				}

				reindexSQL := "REINDEX INDEX rx_inv_u"
				if target == "table" {
					reindexSQL = "REINDEX TABLE rx_inv"
				}
				// Reindex while duplicate exists must fail 23505 and retain invalid flags.
				fixture.ConcurrentIndexError(t, p, b, c, reindexSQL, dupBuild)
				st, found = fixture.ConcurrentIndexState(t, p, b, "rx_inv_u")
				if !found || st.Valid || st.Ready || !st.Live {
					t.Fatalf("failed reindex altered invalid flags: found=%v state=%+v", found, st)
				}

				// Deduplicate and repair.
				run(fixture.Exec("DELETE FROM rx_inv WHERE id = 2", 1))
				run(fixture.Prepared(fixture.Exec(reindexSQL, 0)))

				st, found = fixture.ConcurrentIndexState(t, p, b, "rx_inv_u")
				if !found || !st.Valid || !st.Ready || !st.Live {
					t.Fatalf("repaired index not valid/ready/live: found=%v state=%+v", found, st)
				}

				// Repaired unique index enforces 23505 on INSERT and UPDATE.
				dupInsert := fixture.UniqueReferenceDuplicate("rx_inv", "rx_inv_u", "Key (n)=(10) already exists.")
				run(fixture.ErrorDiagnostic("INSERT INTO rx_inv VALUES (4, 10)", dupInsert))
				run(fixture.Exec("INSERT INTO rx_inv VALUES (4, 20)", 1))
				run(fixture.ErrorDiagnostic("UPDATE rx_inv SET n = 10 WHERE id = 4", dupInsert))
				run(fixture.Exec("INSERT INTO rx_inv VALUES (5, NULL)", 1))
				run(fixture.Select("SELECT id, n FROM rx_inv ORDER BY id", []string{"id", "n"}, []string{"INT4", "INT4"}, [][]any{
					{int64(1), int64(10)}, {int64(3), nil}, {int64(4), int64(20)}, {int64(5), nil},
				}))
			})
		})
	}

	t.Run("nulls_not_distinct_repair", func(t *testing.T) {
		indexMaintenanceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			c := fixture.ConcurrentIndexConn(t, p, b)
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			run(fixture.Exec("CREATE TABLE rx_nnd(id INT, n INT)", 0))
			run(fixture.Exec("INSERT INTO rx_nnd VALUES (1, NULL), (2, NULL), (3, 1)", 3))

			dupNull := fixture.ConcurrentIndexUnique("rx_nnd", "rx_nnd_u", "Key (n)=(null) is duplicated.", true)
			fixture.ConcurrentIndexError(t, p, b, c, "CREATE UNIQUE INDEX CONCURRENTLY rx_nnd_u ON rx_nnd(n) NULLS NOT DISTINCT", dupNull)

			fixture.ConcurrentIndexError(t, p, b, c, "REINDEX INDEX rx_nnd_u", dupNull)
			st, found := fixture.ConcurrentIndexState(t, p, b, "rx_nnd_u")
			if !found || st.Valid || st.Ready || !st.Live {
				t.Fatalf("expected invalid index after failed NND repair, got found=%v state=%+v", found, st)
			}

			run(fixture.Exec("DELETE FROM rx_nnd WHERE id = 2", 1))
			run(fixture.Exec("REINDEX INDEX rx_nnd_u", 0))
			st, found = fixture.ConcurrentIndexState(t, p, b, "rx_nnd_u")
			if !found || st != (stuntgres.IndexState{Ready: true, Valid: true, Live: true}) {
				t.Fatalf("expected valid NND index, got found=%v state=%+v", found, st)
			}
			run(fixture.ErrorDiagnostic("INSERT INTO rx_nnd VALUES (4, NULL)", fixture.UniqueReferenceDuplicate("rx_nnd", "rx_nnd_u", "Key (n)=(null) already exists.")))
		})
	})
}
