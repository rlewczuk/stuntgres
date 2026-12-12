package reference_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func statioSysPair(t *testing.T, p *fixture.Pair, c *sql.Conn, name string) [2]int64 {
	t.Helper()
	var pair [2]int64
	if err := c.QueryRowContext(p.Ctx, "SELECT idx_blks_read,idx_blks_hit FROM pg_statio_sys_indexes WHERE indexrelname=$1", name).Scan(&pair[0], &pair[1]); err != nil {
		t.Fatal(name, err)
	}
	if pair[0] < 0 || pair[1] < 0 {
		t.Fatal("negative typed counters", pair)
	}
	return pair
}

func TestReferenceStatioSysIndexesCounters(t *testing.T) {
	copyProgressScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		c := vacuumConn(t, p, b)
		t.Cleanup(func() {
			copyProgressExec(t, p.Ctx, c, "ROLLBACK")
			copyProgressExec(t, p.Ctx, c, "DROP TABLE IF EXISTS information_schema.statio_sys_cnt CASCADE")
			copyProgressExec(t, p.Ctx, c, "DROP TABLE IF EXISTS information_schema.statio_sys_off CASCADE")
		})
		statioExec(t, p, b, c,
			"SET stats_fetch_consistency='none'",
			"CREATE TABLE statio_sys_usr(k integer)",
			"CREATE TABLE information_schema.statio_sys_cnt(k integer)",
		)
		vacuumRun(t, p, b, c, fixture.Exec("INSERT INTO statio_sys_usr VALUES(1),(2)", 2))
		vacuumRun(t, p, b, c, fixture.Exec("INSERT INTO information_schema.statio_sys_cnt VALUES(1),(2)", 2))
		statioExec(t, p, b, c,
			"CREATE INDEX statio_sys_usr_hash ON statio_sys_usr USING hash(k)",
			"CREATE INDEX statio_sys_usr_unused ON statio_sys_usr(k)",
			"CREATE INDEX statio_sys_cnt_hash ON information_schema.statio_sys_cnt USING hash(k)",
			"CREATE INDEX statio_sys_cnt_unused ON information_schema.statio_sys_cnt(k)",
		)

		// User object access: ALL and USER share identical counters; SYS excludes it.
		statioSysNames(t, p, b, c, "relname='statio_sys_usr'")
		for hit := int64(0); hit < 3; hit++ {
			statioUserTouch(t, p, b, "statio_sys_usr", "SET track_io_timing=off")
			got := statioUserPair(t, p, c, "statio_sys_usr_hash")
			if !b.PG && got != ([2]int64{1, hit}) {
				t.Fatal("native user cold/hit sequence", hit, got)
			}
			if !b.PG && statioUserPair(t, p, c, "statio_sys_usr_unused") != ([2]int64{}) {
				t.Fatal("unused user index counted")
			}
			if rows := statioUserShared(t, p, b, c, "relname='statio_sys_usr'"); len(rows) != 2 {
				t.Fatal("shared ALL/USER pairs", rows)
			}
			statioSysNames(t, p, b, c, "relname='statio_sys_usr'")
		}

		// information_schema index access: ALL and SYS share identical counters in both read directions; USER excludes it.
		statioUserNames(t, p, b, c, "relname='statio_sys_cnt'")
		if !b.PG && statioSysPair(t, p, c, "statio_sys_cnt_hash") != ([2]int64{}) {
			t.Fatal("DDL manufactured system index access")
		}
		for hit := int64(0); hit < 3; hit++ {
			statioUserTouch(t, p, b, "information_schema.statio_sys_cnt", "SET track_io_timing=off")
			got := statioSysPair(t, p, c, "statio_sys_cnt_hash")
			if !b.PG && got != ([2]int64{1, hit}) {
				t.Fatal("native sys cold/hit sequence", hit, got)
			}
			if !b.PG && statioSysPair(t, p, c, "statio_sys_cnt_unused") != ([2]int64{}) {
				t.Fatal("unused sys index counted")
			}
			if rows := statioSysShared(t, p, b, c, "relname='statio_sys_cnt'"); len(rows) != 2 {
				t.Fatal("shared ALL/SYS pairs", rows)
			}
		}

		// Prepare/describe and stat-view reads add no counts.
		before := statioSysPair(t, p, c, "statio_sys_cnt_hash")
		stmt, err := c.PrepareContext(p.Ctx, "SELECT k FROM information_schema.statio_sys_cnt WHERE k=$1")
		if err != nil {
			t.Fatal(err)
		}
		stmt.Close()
		for range 3 {
			if got := statioSysPair(t, p, c, "statio_sys_cnt_hash"); got != before {
				t.Fatal("prepare/describe/stat read collected", got, before)
			}
		}

		// Shared Reader across snapshot and cache modes and pg_stat_clear_snapshot().
		for _, mode := range []string{"snapshot", "cache"} {
			statioExec(t, p, b, c, "SET stats_fetch_consistency='"+mode+"'", "BEGIN")
			first := statioSysPair(t, p, c, "statio_sys_cnt_hash")
			statioUserTouch(t, p, b, "information_schema.statio_sys_cnt", "SET track_io_timing=off")
			if got := statioSysPair(t, p, c, "statio_sys_cnt_hash"); got != first {
				t.Fatal("retained "+mode+" changed after peer touch", got, first)
			}
			if all := statioPair(t, p, c, "statio_sys_cnt_hash"); all != first {
				t.Fatal("ALL/SYS disagreed under "+mode, all, first)
			}
			if _, err := c.ExecContext(p.Ctx, "SELECT pg_stat_clear_snapshot()"); err != nil {
				t.Fatal("pg_stat_clear_snapshot", err)
			}
			after := statioSysPair(t, p, c, "statio_sys_cnt_hash")
			if !b.PG && after != ([2]int64{first[0], first[1] + 1}) {
				t.Fatal("clear snapshot did not refresh "+mode, after, first)
			}
			if all := statioPair(t, p, c, "statio_sys_cnt_hash"); all != after {
				t.Fatal("ALL/SYS disagreed after clear snapshot", all, after)
			}
			statioExec(t, p, b, c, "ROLLBACK", "SET stats_fetch_consistency='none'")
		}

		if b.PG {
			return
		}
		// Native track_counts=off warms cache without counting.
		statioExec(t, p, b, c, "CREATE TABLE information_schema.statio_sys_off(k integer)")
		vacuumRun(t, p, b, c, fixture.Exec("INSERT INTO information_schema.statio_sys_off VALUES(1)", 1))
		statioExec(t, p, b, c, "CREATE INDEX statio_sys_off_hash ON information_schema.statio_sys_off USING hash(k)")
		statioUserTouch(t, p, b, "information_schema.statio_sys_off", "SET track_counts=off", "SET track_io_timing=on")
		if got := statioSysPair(t, p, c, "statio_sys_off_hash"); got != ([2]int64{}) {
			t.Fatal("counts-off collected", got)
		}
		statioUserTouch(t, p, b, "information_schema.statio_sys_off", "SET track_counts=on", "SET track_io_timing=off")
		if got := statioSysPair(t, p, c, "statio_sys_off_hash"); got != ([2]int64{0, 1}) {
			t.Fatal("counts-off failed to warm cache", got)
		}
		statioSysShared(t, p, b, c, "relname='statio_sys_off'")

		// Native Dump/Reset/Restore: view identity survives, ephemeral counters are not dumped.
		var dump bytes.Buffer
		if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(dump.String(), "\n") {
			if strings.Contains(line, "CREATE VIEW") && strings.Contains(line, "pg_statio_sys_indexes") {
				t.Fatal("virtual view serialized", line)
			}
		}
		if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
			t.Fatal(err)
		}
		statioSysNames(t, p, b, c, "indexrelname='pg_class_oid_index'", "pg_class_oid_index")
		if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump.Bytes())); err != nil {
			t.Fatal(err)
		}
		statioSysNames(t, p, b, c, "indexrelname='pg_class_oid_index'", "pg_class_oid_index")
		if got := statioSysPair(t, p, c, "pg_class_oid_index"); got != ([2]int64{}) {
			t.Fatal("Restore serialized ephemeral counters", got)
		}
		vacuumRun(t, p, b, c, fixture.Select("SELECT c.reltype=t.oid AS row_link,a.typelem=t.oid AS array_link FROM pg_class c JOIN pg_type t ON t.typrelid=c.oid JOIN pg_type a ON a.oid=t.typarray WHERE c.oid='pg_catalog.pg_statio_sys_indexes'::regclass", []string{"row_link", "array_link"}, []string{"BOOL", "BOOL"}, [][]any{{true, true}}))
	})
}

func TestReferenceStatioSysIndexesPrivilegesAndDiagnostics(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"statio_sys_reader"})
	copyProgressScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		admin, reader, peer := vacuumConn(t, p, b), vacuumConn(t, p, b), vacuumConn(t, p, b)
		statioExec(t, p, b, admin,
			"CREATE ROLE statio_sys_reader",
			"CREATE TABLE information_schema.statio_sys_priv(k integer)",
			"CREATE INDEX statio_sys_priv_i ON information_schema.statio_sys_priv(k)",
			"REVOKE ALL ON TABLE information_schema.statio_sys_priv FROM PUBLIC",
		)
		t.Cleanup(func() {
			copyProgressExec(t, p.Ctx, admin, "GRANT SELECT ON pg_catalog.pg_statio_sys_indexes TO PUBLIC")
			copyProgressExec(t, p.Ctx, admin, "DROP TABLE IF EXISTS information_schema.statio_sys_priv CASCADE")
		})
		q := "SELECT * FROM pg_catalog.pg_statio_sys_indexes WHERE relname='statio_sys_priv'"
		before := statioRows(t, p, b, admin, q)
		if len(before) != 1 {
			t.Fatal("system priv index missing", before)
		}
		for _, c := range []*sql.Conn{reader, peer} {
			statioExec(t, p, b, c, "SET ROLE statio_sys_reader")
			vacuumRun(t, p, b, c, fixture.ImplicitError("SELECT k FROM information_schema.statio_sys_priv", fixture.Diagnostic{Code: "42501", Message: "permission denied for table statio_sys_priv"}))
			for _, view := range []string{"pg_statio_sys_indexes", "pg_statio_all_indexes"} {
				if got := statioRows(t, p, b, c, "SELECT * FROM "+view+" WHERE relname='statio_sys_priv'"); !reflect.DeepEqual(got, before) {
					t.Fatal("underlying ACL redacted", view, got, before)
				}
			}
		}
		stmt, err := reader.PrepareContext(p.Ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		defer stmt.Close()
		statioExec(t, p, b, admin, "REVOKE SELECT ON pg_catalog.pg_statio_sys_indexes FROM PUBLIC")
		wantDenied := fixture.Diagnostic{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42501", Message: "permission denied for view pg_statio_sys_indexes"}
		rows, err := stmt.QueryContext(p.Ctx)
		if rows != nil {
			rows.Close()
			t.Fatal("denied prepared returned rows")
		}
		fixture.AssertDiagnostic(t, err, &wantDenied)
		for _, c := range []*sql.Conn{reader, peer} {
			vacuumRun(t, p, b, c, fixture.ImplicitError(q, wantDenied))
		}
		statioExec(t, p, b, admin, "GRANT SELECT ON pg_catalog.pg_statio_sys_indexes TO PUBLIC")
		rows, err = stmt.QueryContext(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got := statioConsumeRows(t, rows, b.PG); !reflect.DeepEqual(got, before) {
			t.Fatal("restored prepared execution", got, before)
		}
		statioExec(t, p, b, reader, "RESET ROLE")
		statioExec(t, p, b, peer, "RESET ROLE")

		// Read-only mutations reject with exact SQLSTATE and English diagnostics; facts unchanged.
		for _, tc := range []struct{ q, verb, action, gerund string }{
			{"INSERT INTO pg_statio_sys_indexes DEFAULT VALUES", "insert into", "INSERT", "inserting into"},
			{"INSERT INTO pg_statio_sys_indexes(relid) VALUES(1)", "insert into", "INSERT", "inserting into"},
			{"INSERT INTO pg_statio_sys_indexes(relid) SELECT relid FROM pg_statio_sys_indexes WHERE false", "insert into", "INSERT", "inserting into"},
			{"INSERT INTO pg_statio_sys_indexes(relid) SELECT relid FROM pg_statio_sys_indexes", "insert into", "INSERT", "inserting into"},
			{"UPDATE pg_statio_sys_indexes SET idx_blks_hit=0 WHERE false", "update", "UPDATE", "updating"},
			{"UPDATE pg_statio_sys_indexes SET idx_blks_hit=0 WHERE relname='statio_sys_priv'", "update", "UPDATE", "updating"},
			{"DELETE FROM pg_statio_sys_indexes WHERE false", "delete from", "DELETE", "deleting from"},
			{"DELETE FROM pg_statio_sys_indexes", "delete from", "DELETE", "deleting from"},
			{"TRUNCATE pg_statio_sys_indexes", "", "", ""},
		} {
			want := fixture.Diagnostic{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "55000", Message: "cannot " + tc.verb + " view \"pg_statio_all_indexes\"", Detail: "Views that do not select from a single table or view are not automatically updatable.", Hint: "To enable " + tc.gerund + " the view, provide an INSTEAD OF " + tc.action + " trigger or an unconditional ON " + tc.action + " DO INSTEAD rule."}
			if tc.verb == "" {
				want = fixture.Diagnostic{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42809", Message: "\"pg_statio_sys_indexes\" is not a table"}
			}
			for _, qualified := range []bool{false, true} {
				for _, prepared := range []bool{false, true} {
					mq := tc.q
					if qualified {
						mq = strings.ReplaceAll(mq, "pg_statio_sys_indexes", "pg_catalog.pg_statio_sys_indexes")
					}
					s := fixture.ImplicitError(mq, want)
					s.Prepared = prepared
					s.ErrorStage = "execute"
					if prepared && tc.verb != "" {
						s.ErrorStage = "prepare"
					}
					vacuumRun(t, p, b, admin, s)
					if got := statioRows(t, p, b, admin, q); !reflect.DeepEqual(got, before) {
						t.Fatal("rejected mutation changed facts", got, before)
					}
				}
			}
		}

		// COPY FROM STDIN rejects with 42809 (native streamless Prepare/Exec -> 0A000).
		pool := fixture.CopyScenarioPool(t, p, b.PG, "", "")
		copyConn, err := pool.Conn(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer copyConn.Close()
		const copySQL = "COPY pg_catalog.pg_statio_sys_indexes FROM STDIN"
		wantCopy := fixture.ControlsReferenceDiagnostic("42809", "cannot copy to view \"pg_statio_sys_indexes\"")
		wantCopy.Hint = "To enable copying to a view, provide an INSTEAD OF INSERT trigger."
		_, err = fixture.CopyFrom(p.Ctx, copyConn, b.PG, copySQL, strings.NewReader(""))
		fixture.AssertDiagnostic(t, err, &wantCopy)
		cstmt, err := copyConn.PrepareContext(p.Ctx, copySQL)
		if b.PG {
			if err != nil {
				t.Fatal(err)
			}
			_, err = cstmt.ExecContext(p.Ctx)
			cstmt.Close()
			fixture.AssertDiagnostic(t, err, &wantCopy)
		} else {
			if cstmt != nil {
				cstmt.Close()
				t.Fatal("streamless COPY admitted")
			}
			boundary := fixture.ControlsReferenceDiagnostic("0A000", "COPY FROM STDIN requires stuntgres.CopyFrom")
			fixture.AssertDiagnostic(t, err, &boundary)
			_, err = copyConn.ExecContext(p.Ctx, copySQL)
			fixture.AssertDiagnostic(t, err, &boundary)
		}

		// Pre-canceled context returns context.Canceled with no SQLSTATE.
		ctx, cancel := context.WithCancel(p.Ctx)
		cancel()
		crows, err := b.DB.QueryContext(ctx, "SELECT * FROM pg_statio_sys_indexes")
		if crows != nil {
			crows.Close()
			t.Fatal("precanceled read exposed rows")
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatal("ordinary cancellation", err)
		}
		var state interface{ SQLState() string }
		if errors.As(err, &state) {
			t.Fatal("ordinary cancellation acquired SQLSTATE", state.SQLState())
		}
	})
}

func TestReferenceStatioSysIndexesSmoke(t *testing.T) {
	copyProgressScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		c := vacuumConn(t, p, b)
		t.Cleanup(func() {
			copyProgressExec(t, p.Ctx, c, "DROP TABLE IF EXISTS information_schema.statio_sys_smoke_s CASCADE")
		})
		vacuumRun(t, p, b, c, fixture.Select("SELECT pg_get_viewdef('pg_catalog.pg_statio_sys_indexes'::regclass) AS definition", []string{"definition"}, []string{"TEXT"}, [][]any{{statioSysViewDef}}))
		statioSysNames(t, p, b, c, "indexrelname='pg_class_oid_index'", "pg_class_oid_index")
		statioExec(t, p, b, c,
			"SET stats_fetch_consistency='none'",
			"CREATE TABLE information_schema.statio_sys_smoke_s(k integer)",
			"CREATE TABLE statio_sys_smoke_u(k integer)",
		)
		vacuumRun(t, p, b, c, fixture.Exec("INSERT INTO information_schema.statio_sys_smoke_s VALUES(1)", 1))
		vacuumRun(t, p, b, c, fixture.Exec("INSERT INTO statio_sys_smoke_u VALUES(1)", 1))
		statioExec(t, p, b, c,
			"CREATE INDEX statio_sys_smoke_s_i ON information_schema.statio_sys_smoke_s USING hash(k)",
			"CREATE INDEX statio_sys_smoke_u_i ON statio_sys_smoke_u USING hash(k)",
		)
		statioUserTouch(t, p, b, "information_schema.statio_sys_smoke_s", "SET track_io_timing=off")
		if rows := statioSysShared(t, p, b, c, "relname='statio_sys_smoke_s'"); len(rows) != 1 {
			t.Fatal("smoke ALL/SYS match", rows)
		}
		statioUserNames(t, p, b, c, "relname='statio_sys_smoke_s'")
		statioUserTouch(t, p, b, "statio_sys_smoke_u", "SET track_io_timing=off")
		if rows := statioUserShared(t, p, b, c, "relname='statio_sys_smoke_u'"); len(rows) != 1 {
			t.Fatal("smoke ALL/USER match", rows)
		}
		statioSysNames(t, p, b, c, "relname='statio_sys_smoke_u'")
		statioExec(t, p, b, c, "DROP TABLE information_schema.statio_sys_smoke_s", "DROP TABLE statio_sys_smoke_u")
		statioSysNames(t, p, b, c, "relname='statio_sys_smoke_s'")
		statioNamesFor(t, p, b, c, "relname IN ('statio_sys_smoke_s','statio_sys_smoke_u')")
		vacuumRun(t, p, b, c, fixture.ImplicitError("UPDATE pg_statio_sys_indexes SET idx_blks_hit=0 WHERE false", fixture.Diagnostic{Code: "55000", Message: "cannot update view \"pg_statio_all_indexes\"", Detail: "Views that do not select from a single table or view are not automatically updatable.", Hint: "To enable updating the view, provide an INSTEAD OF UPDATE trigger or an unconditional ON UPDATE DO INSTEAD rule."}))
		vacuumRun(t, p, b, c, fixture.ImplicitError("TRUNCATE pg_statio_sys_indexes", fixture.Diagnostic{Code: "42809", Message: "\"pg_statio_sys_indexes\" is not a table"}))
	})
}
