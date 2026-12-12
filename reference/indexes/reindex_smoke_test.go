package reference_test

import (
	"bytes"
	"context"
	"stuntgres"
	"stuntgres/reference/fixture"
	"testing"
)

// S1: Ordinary rebuild + invalid unique repair + options + native Dump/Restore.
func TestReferenceReindexFeatureSmoke(t *testing.T) {
	indexMaintenanceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		c := fixture.ConcurrentIndexConn(t, p, b)
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }

		run(fixture.Exec("CREATE TABLE rx_s1(id INT, n INT)", 0))
		run(fixture.Exec("INSERT INTO rx_s1 VALUES (1,10),(2,10),(3,NULL)", 3))
		dup := fixture.ConcurrentIndexUnique("rx_s1", "rx_s1_u", "Key (n)=(10) is duplicated.", true)
		fixture.ConcurrentIndexError(t, p, b, c, "CREATE UNIQUE INDEX CONCURRENTLY rx_s1_u ON rx_s1(n)", dup)

		// Failed repair retains invalid flags.
		fixture.ConcurrentIndexError(t, p, b, c, "REINDEX INDEX rx_s1_u", dup)
		st, found := fixture.ConcurrentIndexState(t, p, b, "rx_s1_u")
		if !found || st.Valid || st.Ready || !st.Live {
			t.Fatalf("S1 failed repair flags: found=%v state=%+v", found, st)
		}

		// Deduplicate and repair with options.
		run(fixture.Exec("DELETE FROM rx_s1 WHERE id = 2", 1))
		run(fixture.Exec("REINDEX (verbose false, concurrently false) TABLE rx_s1", 0))
		st, found = fixture.ConcurrentIndexState(t, p, b, "rx_s1_u")
		if !found || st != (stuntgres.IndexState{Ready: true, Valid: true, Live: true}) {
			t.Fatalf("S1 repaired flags: found=%v state=%+v", found, st)
		}
		run(fixture.ErrorDiagnostic("INSERT INTO rx_s1 VALUES (4,10)", fixture.UniqueReferenceDuplicate("rx_s1", "rx_s1_u", "Key (n)=(10) already exists.")))

		if !b.PG {
			var dump bytes.Buffer
			if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
				t.Fatal(err)
			}
			if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump.Bytes())); err != nil {
				t.Fatal(err)
			}
		}
		run(fixture.Select("SELECT id, n FROM rx_s1 ORDER BY id", []string{"id", "n"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(10)}, {int64(3), nil}}))
	})
}

// S2: Global SCHEMA & DATABASE reindex, ownership, per-table commit boundary.
func TestReferenceReindexGlobalFeatureSmoke(t *testing.T) {
	fixture.SchemaReferenceCleanup(t, "rx_s2a")
	fixture.SchemaReferenceCleanup(t, "rx_s2b")
	fixture.RoleReferenceCleanup(t, []string{"rx_s2_owner", "rx_s2_tbl"})
	indexMaintenanceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		c := fixture.ConcurrentIndexConn(t, p, b)
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }

		dbName, _ := reindexCurrentDB(t, p.Ctx, c)
		for _, q := range []string{
			"CREATE ROLE rx_s2_owner",
			"CREATE ROLE rx_s2_tbl",
			"CREATE SCHEMA rx_s2a AUTHORIZATION rx_s2_owner",
			"CREATE SCHEMA rx_s2b",
			"GRANT USAGE, CREATE ON SCHEMA rx_s2a TO rx_s2_tbl",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Exec("SET ROLE rx_s2_tbl", 0))
		run(fixture.Exec("CREATE TABLE rx_s2a.t(n INT)", 0))
		run(fixture.Exec("CREATE INDEX ix ON rx_s2a.t(n)", 0))
		run(fixture.Exec("RESET ROLE", 0))

		// Schema owner rebuilds another user's table.
		run(fixture.Exec("SET ROLE rx_s2_owner", 0))
		run(fixture.Exec("REINDEX SCHEMA rx_s2a", 0))
		run(fixture.Exec("RESET ROLE", 0))

		// Omitted and named DATABASE succeed.
		run(fixture.Exec("REINDEX DATABASE", 0))
		run(fixture.Exec("REINDEX DATABASE "+reindexQuoteIdent(dbName), 0))

		// Per-table commit boundary in rx_s2b.
		run(fixture.Exec("CREATE TABLE rx_s2b.a(id INT, n INT)", 0))
		run(fixture.Exec("INSERT INTO rx_s2b.a VALUES (1,1),(2,1)", 2))
		dupA := fixture.ControlsReferenceDiagnostic("23505", `could not create unique index "ua"`)
		dupA.Detail, dupA.Schema, dupA.Table, dupA.Constraint = "Key (n)=(1) is duplicated.", "rx_s2b", "a", "ua"
		fixture.ConcurrentIndexError(t, p, b, c, "CREATE UNIQUE INDEX CONCURRENTLY ua ON rx_s2b.a(n)", dupA)
		run(fixture.Exec("DELETE FROM rx_s2b.a WHERE id = 2", 1))

		run(fixture.Exec("CREATE TABLE rx_s2b.b(id INT, n INT)", 0))
		run(fixture.Exec("INSERT INTO rx_s2b.b VALUES (1,2),(2,2)", 2))
		dupB := fixture.ControlsReferenceDiagnostic("23505", `could not create unique index "ub"`)
		dupB.Detail, dupB.Schema, dupB.Table, dupB.Constraint = "Key (n)=(2) is duplicated.", "rx_s2b", "b", "ub"
		fixture.ConcurrentIndexError(t, p, b, c, "CREATE UNIQUE INDEX CONCURRENTLY ub ON rx_s2b.b(n)", dupB)

		fixture.ConcurrentIndexError(t, p, b, c, "REINDEX SCHEMA rx_s2b", dupB)
		run(fixture.Select("SELECT indisvalid FROM pg_index WHERE indexrelid='rx_s2b.ua'::regclass", []string{"indisvalid"}, []string{"BOOL"}, [][]any{{true}}))
		run(fixture.Select("SELECT indisvalid FROM pg_index WHERE indexrelid='rx_s2b.ub'::regclass", []string{"indisvalid"}, []string{"BOOL"}, [][]any{{false}}))

		// Drop schemas owned by test roles before role cleanup.
		run(fixture.Exec("DROP SCHEMA rx_s2a, rx_s2b CASCADE", 0))
	})
}

// S3: REINDEX SYSTEM + direct system catalog + shared privilege boundary + post-rebuild mutations.
func TestReferenceReindexSystemFeatureSmoke(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"rx_s3_owner", "rx_s3_after"})
	indexMaintenanceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		a, _ := fixture.LockConnections(t, p.Ctx, b.DB)
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, a, b.Recorder, s) }

		dbName, origOwner := reindexCurrentDB(t, p.Ctx, a)
		restoreOwner := "ALTER DATABASE " + reindexQuoteIdent(dbName) + " OWNER TO " + reindexQuoteIdent(origOwner)
		ownerRestored := true
		t.Cleanup(func() {
			if ownerRestored {
				return
			}
			_, _ = a.ExecContext(context.Background(), "RESET ROLE")
			_, _ = a.ExecContext(context.Background(), restoreOwner)
		})

		run(fixture.Exec("CREATE ROLE rx_s3_owner", 0))
		run(fixture.Exec("REINDEX SYSTEM", 0))
		run(fixture.Exec("REINDEX INDEX pg_class_oid_index", 0))
		run(fixture.ImplicitError("REINDEX SYSTEM CONCURRENTLY", fixture.Diagnostic{Code: "0A000", Message: "cannot reindex system catalogs concurrently"}))

		ownerRestored = false
		run(fixture.Exec("ALTER DATABASE "+reindexQuoteIdent(dbName)+" OWNER TO rx_s3_owner", 0))
		run(fixture.Exec("SET ROLE rx_s3_owner", 0))
		run(fixture.Exec("REINDEX SYSTEM", 0))
		run(fixture.Exec("RESET ROLE", 0))
		run(fixture.Exec(restoreOwner, 0))
		ownerRestored = true

		run(fixture.Exec("CREATE TABLE rx_s3_t(n INT)", 0))
		run(fixture.Exec("CREATE ROLE rx_s3_after", 0))
		run(fixture.Select("SELECT relname FROM pg_class WHERE relname='rx_s3_t'", []string{"relname"}, []string{"NAME"}, [][]any{{"rx_s3_t"}}))
		run(fixture.Select("SELECT rolname FROM pg_roles WHERE rolname='rx_s3_after'", []string{"rolname"}, []string{"NAME"}, [][]any{{"rx_s3_after"}}))
	})
}

// S4: Transactions, savepoint invalid-repair rollback, BEGIN READ ONLY, 25001 vs (concurrently false).
func TestReferenceReindexTransactionFeatureSmoke(t *testing.T) {
	indexMaintenanceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		c := fixture.ConcurrentIndexConn(t, p, b)
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }

		run(fixture.Exec("CREATE TABLE rx_s4(id INT, n INT)", 0))
		run(fixture.Exec("INSERT INTO rx_s4 VALUES (1,1),(2,1)", 2))
		dup := fixture.ConcurrentIndexUnique("rx_s4", "rx_s4_u", "Key (n)=(1) is duplicated.", true)
		fixture.ConcurrentIndexError(t, p, b, c, "CREATE UNIQUE INDEX CONCURRENTLY rx_s4_u ON rx_s4(n)", dup)
		run(fixture.Exec("DELETE FROM rx_s4 WHERE id = 2", 1))

		run(fixture.Exec("BEGIN", 0))
		run(fixture.Exec("INSERT INTO rx_s4 VALUES (3,2)", 1))
		run(fixture.Exec("SAVEPOINT sp", 0))
		run(fixture.Exec("REINDEX (concurrently false) INDEX rx_s4_u", 0))
		run(fixture.Select("SELECT indisvalid FROM pg_index WHERE indexrelid='rx_s4_u'::regclass", []string{"indisvalid"}, []string{"BOOL"}, [][]any{{true}}))
		run(fixture.Exec("ROLLBACK TO SAVEPOINT sp", 0))
		run(fixture.Select("SELECT indisvalid FROM pg_index WHERE indexrelid='rx_s4_u'::regclass", []string{"indisvalid"}, []string{"BOOL"}, [][]any{{false}}))
		run(fixture.Exec("REINDEX TABLE rx_s4", 0))
		run(fixture.Exec("COMMIT", 0))

		run(fixture.Exec("BEGIN READ ONLY", 0))
		run(fixture.Exec("REINDEX INDEX rx_s4_u", 0))
		run(fixture.Exec("COMMIT", 0))

		run(fixture.Exec("BEGIN", 0))
		run(fixture.ImplicitError("REINDEX INDEX CONCURRENTLY rx_s4_u", fixture.Diagnostic{Code: "25001", Message: "REINDEX CONCURRENTLY cannot run inside a transaction block"}))
		run(fixture.Exec("ROLLBACK", 0))
	})
}

// S5: Concurrent writer cohort + atomic swap + pre-swap cancel artifact + invalid-skip warning.
func TestReferenceReindexConcurrentFeatureSmoke(t *testing.T) {
	fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		a := fixture.ConcurrentIndexConn(t, p, b)
		c := fixture.ConcurrentIndexConn(t, p, b)
		builder := fixture.ConcurrentIndexConn(t, p, b)
		ap, bp := fixture.ConcurrentIndexPID(t, p, b, a), fixture.ConcurrentIndexPID(t, p, b, builder)

		fixture.ConcurrentIndexExec(t, p, b, c, "CREATE TABLE rx_s5(id INT CONSTRAINT rx_s5_pk PRIMARY KEY)", 0)
		fixture.ConcurrentIndexExec(t, p, b, c, "INSERT INTO rx_s5 VALUES (1)", 1)
		var oldOID int64
		if err := c.QueryRowContext(p.Ctx, "SELECT oid::bigint FROM pg_class WHERE relname='rx_s5_pk'").Scan(&oldOID); err != nil {
			t.Fatal(err)
		}

		fixture.ConcurrentIndexExec(t, p, b, a, "BEGIN", 0)
		fixture.ConcurrentIndexExec(t, p, b, a, "INSERT INTO rx_s5 VALUES (2)", 1)
		w := fixture.ConcurrentIndexStart(t, p, builder, "REINDEX INDEX CONCURRENTLY rx_s5_pk", false)
		fixture.ConcurrentIndexWait(t, p, b, "rx_s5_pk_ccnew", stuntgres.IndexState{Live: true}, bp, ap, "waiting for writers before build")
		fixture.ConcurrentIndexExec(t, p, b, c, "INSERT INTO rx_s5 VALUES (3)", 1)
		fixture.ConcurrentIndexExec(t, p, b, a, "COMMIT", 0)
		if err := w.Join(t, p); err != nil {
			t.Fatal(err)
		}

		var newOID int64
		if err := c.QueryRowContext(p.Ctx, "SELECT oid::bigint FROM pg_class WHERE relname='rx_s5_pk'").Scan(&newOID); err != nil {
			t.Fatal(err)
		}
		if newOID == oldOID {
			t.Fatalf("S5 expected new PK OID after swap, still %d", newOID)
		}
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select("SELECT conindid::bigint FROM pg_constraint WHERE conname='rx_s5_pk'", []string{"conindid"}, []string{"INT8"}, [][]any{{newOID}}))

		// Pre-swap cancel leaves invalid _ccnew; broad TABLE CONCURRENTLY emits WARNING 55000.
		fixture.ConcurrentIndexExec(t, p, b, a, "BEGIN", 0)
		fixture.ConcurrentIndexExec(t, p, b, a, "INSERT INTO rx_s5 VALUES (4)", 1)
		w2 := fixture.ConcurrentIndexStart(t, p, builder, "REINDEX INDEX CONCURRENTLY rx_s5_pk", false)
		fixture.ConcurrentIndexWait(t, p, b, "rx_s5_pk_ccnew", stuntgres.IndexState{Live: true}, bp, ap, "waiting for writers before build")
		if b.PG {
			var canceled bool
			if err := fixture.Admin.QueryRowContext(p.Ctx, "SELECT pg_cancel_backend($1)", bp).Scan(&canceled); err != nil || !canceled {
				t.Fatalf("pg_cancel_backend: canceled=%v err=%v", canceled, err)
			}
			_ = w2.Join(t, p)
		} else {
			w2.Cancel()
			_ = w2.Join(t, p)
		}
		fixture.ConcurrentIndexExec(t, p, b, a, "ROLLBACK", 0)

		var notices []fixture.Diagnostic
		_, nc, nrec := fixture.NoticeReferencePool(t, p, b.PG, &notices)
		fixture.RunStep(t, p.Ctx, nc, nrec, fixture.Exec("REINDEX TABLE CONCURRENTLY rx_s5", 0))
		reindexAssertNotices(t, b.PG, notices, []fixture.Diagnostic{
			{Severity: "WARNING", SeverityUnlocalized: "WARNING", Code: "55000", Message: `skipping reindex of invalid index "public.rx_s5_pk_ccnew"`, Hint: "Use DROP INDEX or REINDEX INDEX."},
		}, false)
	})
}
