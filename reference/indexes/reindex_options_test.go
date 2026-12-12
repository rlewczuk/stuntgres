package reference_test

import (
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferenceReindexOptions(t *testing.T) {
	t.Run("boolean_forms_and_duplicates", func(t *testing.T) {
		indexMaintenanceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			var notices []fixture.Diagnostic
			_, conn, rec := fixture.NoticeReferencePool(t, p, b.PG, &notices)
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, conn, rec, s) }
			run(fixture.Exec("CREATE TABLE rx_opt(n INT)", 0))
			run(fixture.Exec("INSERT INTO rx_opt VALUES (1),(2)", 2))
			run(fixture.Exec("CREATE INDEX rx_opt_ix ON rx_opt(n)", 0))

			// Valid quiet boolean forms (no INFO emitted).
			quiet := []string{
				"REINDEX (verbose false) INDEX rx_opt_ix",
				"REINDEX (verbose off) INDEX rx_opt_ix",
				"REINDEX (verbose 0) INDEX rx_opt_ix",
				"REINDEX (verbose 'false') INDEX rx_opt_ix",
				"REINDEX (verbose 'off') INDEX rx_opt_ix",
				"REINDEX (verbose true, verbose false) INDEX rx_opt_ix",
				"REINDEX (concurrently false) INDEX rx_opt_ix",
				"REINDEX (concurrently off) INDEX rx_opt_ix",
				"REINDEX (concurrently 0) INDEX rx_opt_ix",
				"REINDEX (concurrently true, concurrently false) INDEX rx_opt_ix",
			}
			for _, q := range quiet {
				notices = nil
				run(fixture.Exec(q, 0))
				reindexAssertNotices(t, b.PG, notices, nil, true)
				notices = nil
				run(fixture.Prepared(fixture.Exec(q, 0)))
				reindexAssertNotices(t, b.PG, notices, nil, true)
			}

			// Valid verbose boolean forms emit INFO.
			wantIdxInfo := []fixture.Diagnostic{{Severity: "INFO", SeverityUnlocalized: "INFO", Code: "00000", Message: `index "rx_opt_ix" was reindexed`}}
			verbose := []string{
				"REINDEX (verbose) INDEX rx_opt_ix",
				"REINDEX (verbose true) INDEX rx_opt_ix",
				"REINDEX (verbose on) INDEX rx_opt_ix",
				"REINDEX (verbose 1) INDEX rx_opt_ix",
				"REINDEX (verbose 'true') INDEX rx_opt_ix",
				"REINDEX (verbose 'on') INDEX rx_opt_ix",
				"REINDEX (verbose false, verbose true) INDEX rx_opt_ix",
			}
			for _, q := range verbose {
				notices = nil
				run(fixture.Exec(q, 0))
				reindexAssertNotices(t, b.PG, notices, wantIdxInfo, true)
			}

			// Concurrent boolean forms succeed outside transaction block.
			for _, q := range []string{
				"REINDEX (concurrently) INDEX rx_opt_ix",
				"REINDEX (concurrently true) INDEX rx_opt_ix",
				"REINDEX (concurrently on) INDEX rx_opt_ix",
				"REINDEX (concurrently 1) INDEX rx_opt_ix",
				"REINDEX (concurrently false, concurrently true) INDEX rx_opt_ix",
			} {
				notices = nil
				run(fixture.Exec(q, 0))
				reindexAssertNotices(t, b.PG, notices, nil, true)
			}
		})
	})

	t.Run("verbose_messages_by_target", func(t *testing.T) {
		fixture.SchemaReferenceCleanup(t, "rx_vsch")
		indexMaintenanceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			var notices []fixture.Diagnostic
			_, conn, rec := fixture.NoticeReferencePool(t, p, b.PG, &notices)
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, conn, rec, s) }
			run(fixture.Exec("CREATE SCHEMA rx_vsch", 0))
			run(fixture.Exec("CREATE TABLE rx_vsch.t(n INT)", 0))
			run(fixture.Exec("CREATE INDEX ix ON rx_vsch.t(n)", 0))

			notices = nil
			run(fixture.Exec("REINDEX (verbose) TABLE rx_vsch.t", 0))
			reindexAssertNotices(t, b.PG, notices, []fixture.Diagnostic{
				{Severity: "INFO", SeverityUnlocalized: "INFO", Code: "00000", Message: `index "ix" was reindexed`},
			}, true)

			notices = nil
			run(fixture.Exec("REINDEX (verbose) SCHEMA rx_vsch", 0))
			reindexAssertNotices(t, b.PG, notices, []fixture.Diagnostic{
				{Severity: "INFO", SeverityUnlocalized: "INFO", Code: "00000", Message: `index "ix" was reindexed`},
				{Severity: "INFO", SeverityUnlocalized: "INFO", Code: "00000", Message: `table "rx_vsch.t" was reindexed`},
			}, true)

			notices = nil
			run(fixture.Exec("REINDEX (verbose) INDEX CONCURRENTLY rx_vsch.ix", 0))
			reindexAssertNotices(t, b.PG, notices, []fixture.Diagnostic{
				{Severity: "INFO", SeverityUnlocalized: "INFO", Code: "00000", Message: `index "rx_vsch.ix" was reindexed`},
			}, true)

			notices = nil
			run(fixture.Exec("REINDEX (verbose) TABLE CONCURRENTLY rx_vsch.t", 0))
			reindexAssertNotices(t, b.PG, notices, []fixture.Diagnostic{
				{Severity: "INFO", SeverityUnlocalized: "INFO", Code: "00000", Message: `index "rx_vsch.ix" was reindexed`},
				{Severity: "INFO", SeverityUnlocalized: "INFO", Code: "00000", Message: `table "rx_vsch.t" was reindexed`},
			}, true)
		})
	})

	t.Run("malformed_and_unknown_options", func(t *testing.T) {
		cases := []struct {
			query string
			diag  fixture.Diagnostic
			parse bool
		}{
			{"REINDEX (verbose '0') INDEX rx_m_ix", fixture.Diagnostic{Code: "42601", Message: "verbose requires a Boolean value"}, false},
			{"REINDEX (verbose '1') INDEX rx_m_ix", fixture.Diagnostic{Code: "42601", Message: "verbose requires a Boolean value"}, false},
			{"REINDEX (verbose 'yes') INDEX rx_m_ix", fixture.Diagnostic{Code: "42601", Message: "verbose requires a Boolean value"}, false},
			{"REINDEX (verbose 'no') INDEX rx_m_ix", fixture.Diagnostic{Code: "42601", Message: "verbose requires a Boolean value"}, false},
			{"REINDEX (verbose 't') INDEX rx_m_ix", fixture.Diagnostic{Code: "42601", Message: "verbose requires a Boolean value"}, false},
			{"REINDEX (verbose 'f') INDEX rx_m_ix", fixture.Diagnostic{Code: "42601", Message: "verbose requires a Boolean value"}, false},
			{"REINDEX (verbose 2) INDEX rx_m_ix", fixture.Diagnostic{Code: "42601", Message: "verbose requires a Boolean value"}, false},
			{"REINDEX (concurrently 'yes') INDEX rx_m_ix", fixture.Diagnostic{Code: "42601", Message: "concurrently requires a Boolean value"}, false},
			{"REINDEX (tablespace) INDEX rx_m_ix", fixture.Diagnostic{Code: "42601", Message: "tablespace requires a parameter"}, false},
			{"REINDEX (parallel 2) INDEX rx_m_ix", fixture.Diagnostic{Code: "42601", Message: `unrecognized REINDEX option "parallel"`, Position: "10"}, false},
			{"REINDEX (verbose false, bogus) INDEX rx_m_ix", fixture.Diagnostic{Code: "42601", Message: `unrecognized REINDEX option "bogus"`, Position: "25"}, false},
			{"/* é */ REINDEX (bogus) INDEX rx_m_ix", fixture.Diagnostic{Code: "42601", Message: `unrecognized REINDEX option "bogus"`, Position: "18"}, false},
			{"REINDEX (verbose=true) INDEX rx_m_ix", fixture.Diagnostic{Code: "42601", Message: `syntax error at or near "="`, Position: "17"}, true},
		}
		indexMaintenanceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
			run(fixture.Exec("CREATE TABLE rx_m(n INT)", 0))
			run(fixture.Exec("CREATE INDEX rx_m_ix ON rx_m(n)", 0))
			for _, tc := range cases {
				s := fixture.ImplicitError(tc.query, tc.diag)
				if tc.parse {
					s.ErrorStage = "prepare"
					run(fixture.Prepared(s))
				} else {
					s.ErrorStage = "execute"
					run(s)
					run(fixture.Prepared(s))
				}
			}
		})
	})

	t.Run("tablespace_option", func(t *testing.T) {
		fixture.RoleReferenceCleanup(t, []string{"rx_ts_user"})
		indexMaintenanceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			var notices []fixture.Diagnostic
			_, conn, rec := fixture.NoticeReferencePool(t, p, b.PG, &notices)
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, conn, rec, s) }
			run(fixture.Exec("CREATE USER rx_ts_user", 0))
			run(fixture.Exec("CREATE TABLE rx_ts(n INT)", 0))
			run(fixture.Exec("INSERT INTO rx_ts VALUES (1)", 1))
			run(fixture.Exec("CREATE INDEX rx_ts_ix ON rx_ts(n)", 0))
			run(fixture.Exec("GRANT USAGE ON SCHEMA public TO rx_ts_user", 0))
			run(fixture.Exec("GRANT MAINTAIN ON rx_ts TO rx_ts_user", 0))

			// Missing tablespace -> 42704.
			run(fixture.ImplicitError("REINDEX (tablespace rx_no_such_ts) INDEX rx_ts_ix", fixture.Diagnostic{Code: "42704", Message: `tablespace "rx_no_such_ts" does not exist`}))

			// pg_default succeeds for superuser and non-superuser with MAINTAIN.
			run(fixture.Exec("REINDEX (tablespace pg_default) INDEX rx_ts_ix", 0))
			run(fixture.Prepared(fixture.Exec("REINDEX (tablespace pg_default) TABLE rx_ts", 0)))
			run(fixture.Exec("SET ROLE rx_ts_user", 0))
			run(fixture.Exec("REINDEX (tablespace pg_default) INDEX rx_ts_ix", 0))
			// Non-superuser lacks CREATE on pg_global -> 42501.
			run(fixture.ImplicitError("REINDEX (tablespace pg_global) INDEX rx_ts_ix", fixture.Diagnostic{Code: "42501", Message: "permission denied for tablespace pg_global"}))
			run(fixture.Exec("RESET ROLE", 0))

			// Superuser placing non-shared relation into pg_global -> 22023 (ordinary) / 0A000 (concurrent).
			run(fixture.ImplicitError("REINDEX (tablespace pg_global) INDEX rx_ts_ix", fixture.Diagnostic{Code: "22023", Message: "only shared relations can be placed in pg_global tablespace"}))
			run(fixture.ImplicitError("REINDEX (tablespace pg_global) INDEX CONCURRENTLY rx_ts_ix", fixture.Diagnostic{Code: "0A000", Message: `cannot move non-shared relation to tablespace "pg_global"`}))

			// System catalog with TABLESPACE: direct errors 0A000; global SYSTEM skips with WARNING 42501.
			run(fixture.ImplicitError("REINDEX (tablespace pg_default) INDEX pg_class_oid_index", fixture.Diagnostic{Code: "0A000", Message: `cannot move system relation "pg_class_oid_index"`}))
			run(fixture.ImplicitError("REINDEX (tablespace pg_default) TABLE pg_class", fixture.Diagnostic{Code: "0A000", Message: `cannot move system relation "pg_class_oid_index"`}))

			notices = nil
			run(fixture.Exec("REINDEX (tablespace pg_default) SYSTEM", 0))
			reindexAssertNotices(t, b.PG, notices, []fixture.Diagnostic{
				{Severity: "WARNING", SeverityUnlocalized: "WARNING", Code: "42501", Message: "cannot move system relations, skipping all"},
			}, false)
		})
	})
}
