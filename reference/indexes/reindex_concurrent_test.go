package reference_test

import (
	"bytes"
	"stuntgres"
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferenceReindexConcurrent(t *testing.T) {
	t.Run("writer_cohort_and_atomic_swap", func(t *testing.T) {
		fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			a := fixture.ConcurrentIndexConn(t, p, b)
			c := fixture.ConcurrentIndexConn(t, p, b)
			builder := fixture.ConcurrentIndexConn(t, p, b)
			ap, bp := fixture.ConcurrentIndexPID(t, p, b, a), fixture.ConcurrentIndexPID(t, p, b, builder)

			for _, q := range []string{
				"CREATE TABLE rx_cc_p(id INT CONSTRAINT rx_cc_pk PRIMARY KEY, k INT CONSTRAINT rx_cc_uk UNIQUE)",
				"CREATE TABLE rx_cc_c(pid INT CONSTRAINT rx_cc_fk REFERENCES rx_cc_p(id))",
				"CREATE INDEX rx_cc_ix ON rx_cc_p(k)",
				"COMMENT ON INDEX rx_cc_ix IS 'kept across swap'",
			} {
				fixture.ConcurrentIndexExec(t, p, b, c, q, 0)
			}
			fixture.ConcurrentIndexExec(t, p, b, c, "INSERT INTO rx_cc_p VALUES (1, 10)", 1)
			fixture.ConcurrentIndexExec(t, p, b, c, "INSERT INTO rx_cc_c VALUES (1)", 1)

			var oldIxOID, oldPkOID, oldUkOID int64
			if err := c.QueryRowContext(p.Ctx, "SELECT oid::bigint FROM pg_class WHERE relname='rx_cc_ix'").Scan(&oldIxOID); err != nil {
				t.Fatal(err)
			}
			if err := c.QueryRowContext(p.Ctx, "SELECT oid::bigint FROM pg_class WHERE relname='rx_cc_pk'").Scan(&oldPkOID); err != nil {
				t.Fatal(err)
			}
			if err := c.QueryRowContext(p.Ctx, "SELECT oid::bigint FROM pg_class WHERE relname='rx_cc_uk'").Scan(&oldUkOID); err != nil {
				t.Fatal(err)
			}

			// Session A holds uncommitted write; builder waits for writers while C proceeds.
			fixture.ConcurrentIndexExec(t, p, b, a, "BEGIN", 0)
			fixture.ConcurrentIndexExec(t, p, b, a, "INSERT INTO rx_cc_p VALUES (2, 20)", 1)
			w := fixture.ConcurrentIndexStart(t, p, builder, "REINDEX INDEX CONCURRENTLY rx_cc_ix", true)
			fixture.ConcurrentIndexWait(t, p, b, "rx_cc_ix_ccnew", stuntgres.IndexState{Live: true}, bp, ap, "waiting for writers before build")

			fixture.ConcurrentIndexExec(t, p, b, c, "INSERT INTO rx_cc_p VALUES (3, 30)", 1)
			fixture.ConcurrentIndexExec(t, p, b, a, "COMMIT", 0)
			if err := w.Join(t, p); err != nil {
				t.Fatal(err)
			}

			var newIxOID int64
			if err := c.QueryRowContext(p.Ctx, "SELECT oid::bigint FROM pg_class WHERE relname='rx_cc_ix'").Scan(&newIxOID); err != nil {
				t.Fatal(err)
			}
			if newIxOID == oldIxOID {
				t.Fatalf("expected new OID after concurrent swap, still %d", newIxOID)
			}
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select("SELECT obj_description('rx_cc_ix'::regclass, 'pg_class')", []string{"obj_description"}, []string{"TEXT"}, [][]any{{"kept across swap"}}))
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select("SELECT relname FROM pg_class WHERE relname LIKE 'rx_cc_ix_cc%'", []string{"relname"}, []string{"NAME"}, nil))

			// REINDEX TABLE CONCURRENTLY swaps PK and UNIQUE indexes and remaps conindid including FK.
			fixture.ConcurrentIndexExec(t, p, b, c, "REINDEX TABLE CONCURRENTLY rx_cc_p", 0)
			var newPkOID, newUkOID int64
			if err := c.QueryRowContext(p.Ctx, "SELECT oid::bigint FROM pg_class WHERE relname='rx_cc_pk'").Scan(&newPkOID); err != nil {
				t.Fatal(err)
			}
			if err := c.QueryRowContext(p.Ctx, "SELECT oid::bigint FROM pg_class WHERE relname='rx_cc_uk'").Scan(&newUkOID); err != nil {
				t.Fatal(err)
			}
			if newPkOID == oldPkOID || newUkOID == oldUkOID {
				t.Fatalf("expected swapped PK/UK OIDs: pk %d->%d uk %d->%d", oldPkOID, newPkOID, oldUkOID, newUkOID)
			}
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select("SELECT conindid::bigint FROM pg_constraint WHERE conname='rx_cc_pk'", []string{"conindid"}, []string{"INT8"}, [][]any{{newPkOID}}))
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select("SELECT conindid::bigint FROM pg_constraint WHERE conname='rx_cc_uk'", []string{"conindid"}, []string{"INT8"}, [][]any{{newUkOID}}))
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select("SELECT conindid::bigint FROM pg_constraint WHERE conname='rx_cc_fk'", []string{"conindid"}, []string{"INT8"}, [][]any{{newPkOID}}))

			// Unique & FK enforcement remain intact after swap.
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.ErrorDiagnostic("INSERT INTO rx_cc_p VALUES (4, 10)", fixture.UniqueReferenceDuplicate("rx_cc_p", "rx_cc_uk", "Key (k)=(10) already exists.")))
			fixture.ConcurrentIndexExec(t, p, b, c, "INSERT INTO rx_cc_c VALUES (2)", 1)
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select("SELECT id, k FROM rx_cc_p ORDER BY id", []string{"id", "k"}, []string{"INT4", "INT4"}, [][]any{
				{int64(1), int64(10)}, {int64(2), int64(20)}, {int64(3), int64(30)},
			}))
		})
	})

	t.Run("older_snapshot_wait", func(t *testing.T) {
		fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			reader := fixture.ConcurrentIndexConn(t, p, b)
			c := fixture.ConcurrentIndexConn(t, p, b)
			builder := fixture.ConcurrentIndexConn(t, p, b)
			rp, bp := fixture.ConcurrentIndexPID(t, p, b, reader), fixture.ConcurrentIndexPID(t, p, b, builder)

			fixture.ConcurrentIndexExec(t, p, b, c, "CREATE TABLE rx_snap(n INT)", 0)
			fixture.ConcurrentIndexExec(t, p, b, c, "INSERT INTO rx_snap VALUES (1),(2)", 2)
			fixture.ConcurrentIndexExec(t, p, b, c, "CREATE INDEX rx_snap_ix ON rx_snap(n)", 0)

			fixture.ConcurrentIndexExec(t, p, b, reader, "BEGIN ISOLATION LEVEL REPEATABLE READ", 0)
			fixture.RunStep(t, p.Ctx, reader, b.Recorder, fixture.Select("SELECT count(*) FROM rx_snap", []string{"count"}, []string{"INT8"}, [][]any{{int64(2)}}))

			w := fixture.ConcurrentIndexStart(t, p, builder, "REINDEX INDEX CONCURRENTLY rx_snap_ix", false)
			fixture.ConcurrentIndexWait(t, p, b, "rx_snap_ix_ccnew", stuntgres.IndexState{Ready: true, Live: true}, bp, rp, "waiting for old snapshots")

			fixture.ConcurrentIndexExec(t, p, b, reader, "COMMIT", 0)
			if err := w.Join(t, p); err != nil {
				t.Fatal(err)
			}
			fixture.ConcurrentIndexWait(t, p, b, "rx_snap_ix", stuntgres.IndexState{Ready: true, Valid: true, Live: true}, 0, 0, "")
		})
	})

	t.Run("invalid_exclusion_and_temp", func(t *testing.T) {
		indexMaintenanceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			var notices []fixture.Diagnostic
			_, conn, rec := fixture.NoticeReferencePool(t, p, b.PG, &notices)
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, conn, rec, s) }

			// Invalid unique index: TABLE CONCURRENTLY skips with WARNING 55000 + Hint; direct INDEX CONCURRENTLY repairs.
			run(fixture.Exec("CREATE TABLE rx_ci(id INT, n INT)", 0))
			run(fixture.Exec("INSERT INTO rx_ci VALUES (1,10),(2,10)", 2))
			dup := fixture.ConcurrentIndexUnique("rx_ci", "rx_ci_u", "Key (n)=(10) is duplicated.", true)
			fixture.ConcurrentIndexError(t, p, b, conn, "CREATE UNIQUE INDEX CONCURRENTLY rx_ci_u ON rx_ci(n)", dup)
			run(fixture.Exec("DELETE FROM rx_ci WHERE id = 2", 1))

			notices = nil
			run(fixture.Exec("REINDEX TABLE CONCURRENTLY rx_ci", 0))
			reindexAssertNotices(t, b.PG, notices, []fixture.Diagnostic{
				{Severity: "WARNING", SeverityUnlocalized: "WARNING", Code: "55000", Message: `skipping reindex of invalid index "public.rx_ci_u"`, Hint: "Use DROP INDEX or REINDEX INDEX."},
				{Severity: "NOTICE", SeverityUnlocalized: "NOTICE", Code: "00000", Message: `table "rx_ci" has no indexes that can be reindexed concurrently`},
			}, false)

			// Direct REINDEX INDEX CONCURRENTLY repairs the invalid index!
			notices = nil
			run(fixture.Exec("REINDEX INDEX CONCURRENTLY rx_ci_u", 0))
			st, found := fixture.ConcurrentIndexState(t, p, b, "rx_ci_u")
			if !found || st != (stuntgres.IndexState{Ready: true, Valid: true, Live: true}) {
				t.Fatalf("direct concurrent reindex did not repair invalid index: found=%v state=%+v", found, st)
			}

			// Exclusion constraint index: direct errors 0A000; TABLE CONCURRENTLY skips with WARNING 0A000.
			run(fixture.Exec("CREATE TABLE rx_cex(n INT, CONSTRAINT rx_cex_excl EXCLUDE USING btree (n WITH =))", 0))
			run(fixture.ImplicitError("REINDEX INDEX CONCURRENTLY rx_cex_excl", fixture.Diagnostic{Code: "0A000", Message: "concurrent index creation for exclusion constraints is not supported"}))

			notices = nil
			run(fixture.Exec("REINDEX TABLE CONCURRENTLY rx_cex", 0))
			reindexAssertNotices(t, b.PG, notices, []fixture.Diagnostic{
				{Severity: "WARNING", SeverityUnlocalized: "WARNING", Code: "0A000", Message: `cannot reindex exclusion constraint index "public.rx_cex_excl" concurrently, skipping`},
				{Severity: "NOTICE", SeverityUnlocalized: "NOTICE", Code: "00000", Message: `table "rx_cex" has no indexes that can be reindexed concurrently`},
			}, false)

			// TEMP table with CONCURRENTLY outside transaction falls back to ordinary rebuild.
			run(fixture.Exec("CREATE TEMP TABLE rx_ctmp(n INT)", 0))
			run(fixture.Exec("CREATE INDEX rx_ctmp_ix ON rx_ctmp(n)", 0))
			run(fixture.Exec("REINDEX INDEX CONCURRENTLY rx_ctmp_ix", 0))
			run(fixture.Exec("REINDEX TABLE CONCURRENTLY rx_ctmp", 0))
		})
	})

	t.Run("preswap_cancel_and_dump_controls", func(t *testing.T) {
		fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			a := fixture.ConcurrentIndexConn(t, p, b)
			c := fixture.ConcurrentIndexConn(t, p, b)
			builder := fixture.ConcurrentIndexConn(t, p, b)
			ap, bp := fixture.ConcurrentIndexPID(t, p, b, a), fixture.ConcurrentIndexPID(t, p, b, builder)

			fixture.ConcurrentIndexExec(t, p, b, c, "CREATE TABLE rx_can(n INT)", 0)
			fixture.ConcurrentIndexExec(t, p, b, c, "INSERT INTO rx_can VALUES (1)", 1)
			fixture.ConcurrentIndexExec(t, p, b, c, "CREATE INDEX rx_can_ix ON rx_can(n)", 0)

			fixture.ConcurrentIndexExec(t, p, b, a, "BEGIN", 0)
			fixture.ConcurrentIndexExec(t, p, b, a, "INSERT INTO rx_can VALUES (2)", 1)
			w := fixture.ConcurrentIndexStart(t, p, builder, "REINDEX INDEX CONCURRENTLY rx_can_ix", false)
			fixture.ConcurrentIndexWait(t, p, b, "rx_can_ix_ccnew", stuntgres.IndexState{Live: true}, bp, ap, "waiting for writers before build")

			if b.PG {
				var canceled bool
				if err := fixture.Admin.QueryRowContext(p.Ctx, "SELECT pg_cancel_backend($1)", bp).Scan(&canceled); err != nil || !canceled {
					t.Fatalf("pg_cancel_backend: canceled=%v err=%v", canceled, err)
				}
				err := w.Join(t, p)
				want := fixture.ControlsReferenceDiagnostic("57014", "canceling statement due to user request")
				fixture.AssertDiagnostic(t, err, &want)
			} else {
				w.Cancel()
				if err := w.Join(t, p); err == nil {
					t.Fatal("expected cancellation error on native")
				}
			}
			fixture.ConcurrentIndexExec(t, p, b, a, "ROLLBACK", 0)

			// Original index remains valid; _ccnew leftover is invalid.
			orig, found := fixture.ConcurrentIndexState(t, p, b, "rx_can_ix")
			if !found || orig != (stuntgres.IndexState{Ready: true, Valid: true, Live: true}) {
				t.Fatalf("original index damaged after cancel: found=%v state=%+v", found, orig)
			}
			ccnew, found := fixture.ConcurrentIndexState(t, p, b, "rx_can_ix_ccnew")
			if !found || ccnew.Valid {
				t.Fatalf("expected invalid _ccnew leftover: found=%v state=%+v", found, ccnew)
			}

			if !b.PG {
				fixture.ConcurrentIndexDumpInvalid(t, p, "rx_can_ix_ccnew")
			}

			fixture.ConcurrentIndexExec(t, p, b, c, "DROP INDEX rx_can_ix_ccnew", 0)
			if !b.PG {
				var dump bytes.Buffer
				if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
					t.Fatal(err)
				}
				if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump.Bytes())); err != nil {
					t.Fatal(err)
				}
			}
			fixture.ConcurrentIndexRows(t, p, b, c, "SELECT n FROM rx_can ORDER BY n", 1)
		})
	})
}
