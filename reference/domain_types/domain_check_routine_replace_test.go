package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceDomainCheckRoutineReplace(t *testing.T) {
	domainReferenceScenario(t, func(t *testing.T, p *fixture.Pair, _ fixture.Backend, conn *sql.Conn, recorder *fixture.Recorder, _ *[]fixture.Diagnostic) {
		run := func(s fixture.Step) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, conn, recorder, s)
		}
		const declaration = `FUNCTION domain_s.valid_number(n integer) RETURNS boolean LANGUAGE plpgsql AS $$
BEGIN
	RETURN n > `
		define := func(command, threshold string) {
			t.Helper()
			run(fixture.Exec(command+" "+declaration+threshold+`; END; $$`, 0))
		}
		define("CREATE", "0")
		run(fixture.Exec(`CREATE DOMAIN domain_s.verified_number AS integer
DEFAULT (CASE WHEN domain_s.valid_number(1) THEN 1 ELSE 2 END)
CONSTRAINT positive CHECK (domain_s.valid_number(VALUE))`, 0))
		run(fixture.Exec("CREATE TABLE domain_s.domain_rows (n domain_s.verified_number)", 0))
		run(fixture.Exec("INSERT INTO domain_s.domain_rows (n) VALUES (1)", 1))
		stored := fixture.Select("SELECT n FROM domain_s.domain_rows", []string{"n"}, []string{"INT4"}, [][]any{{int64(1)}})
		run(stored)

		const constraintSQL = `SELECT oid::bigint AS oid, contypid::bigint AS contypid, convalidated FROM pg_catalog.pg_constraint
WHERE contypid='domain_s.verified_number'::regtype::oid AND conname='positive'`
		const routineSQL = "SELECT 'domain_s.valid_number(integer)'::regprocedure::oid::bigint AS oid"
		const edgeSQL = `SELECT refobjid::bigint AS refobjid, objsubid, refobjsubid, deptype FROM pg_catalog.pg_depend
WHERE classid='pg_catalog.pg_constraint'::regclass::oid AND objid=$1::oid AND refclassid='pg_catalog.pg_proc'::regclass::oid`
		var constraintID, domainID int64
		var validated bool
		if err := conn.QueryRowContext(p.Ctx, constraintSQL).Scan(&constraintID, &domainID, &validated); err != nil {
			t.Fatal(err)
		}
		if constraintID <= 0 || domainID <= 0 || !validated {
			t.Fatalf("initial constraint=%d domain=%d validated=%t", constraintID, domainID, validated)
		}
		routineID := domainAlterOID(t, p, conn, routineSQL)
		checkIdentity := func() {
			t.Helper()
			run(fixture.Select(constraintSQL, []string{"oid", "contypid", "convalidated"}, []string{"INT8", "INT8", "BOOL"}, [][]any{{constraintID, domainID, true}}))
			run(fixture.Select(routineSQL, []string{"oid"}, []string{"INT8"}, [][]any{{routineID}}))
			// Check the complete routine dependency bag, including stray overload edges.
			run(fixture.Select(edgeSQL, []string{"refobjid", "objsubid", "refobjsubid", "deptype"}, []string{"INT8", "INT4", "INT4", "CHAR"}, [][]any{{routineID, int64(0), int64(0), "n"}}, constraintID))
		}
		checkIdentity()

		const castSQL = "SELECT ($1::integer)::domain_s.verified_number AS v FROM public.one"
		held := domainAlterHold(t, p, conn, castSQL)
		cast := func(s fixture.Step) {
			t.Helper()
			run(s)
			fixture.RunStep(t, p.Ctx, held, recorder, s)
		}
		one := fixture.Select(castSQL, []string{"v"}, []string{"INT4"}, [][]any{{int64(1)}}, int64(1))
		two := fixture.Select(castSQL, []string{"v"}, []string{"INT4"}, [][]any{{int64(2)}}, int64(2))
		rejectOne := domainCheckFailure(castSQL, "verified_number", "positive", true, false, int64(1))
		cast(one)

		define("CREATE OR REPLACE", "1")
		cast(two)
		cast(rejectOne)
		run(stored)
		cast(two)
		checkIdentity()

		run(fixture.Exec("BEGIN", 0))
		committed := false
		defer func() {
			if !committed {
				if _, err := conn.ExecContext(p.Ctx, "ROLLBACK"); err != nil {
					t.Error(err)
				}
			}
		}()
		run(fixture.Exec("SAVEPOINT before_replace", 0))
		define("CREATE OR REPLACE", "0")
		cast(one)
		checkIdentity()
		run(fixture.Exec("ROLLBACK TO SAVEPOINT before_replace", 0))
		run(fixture.Exec("RELEASE SAVEPOINT before_replace", 0))
		run(fixture.Exec("COMMIT", 0))
		committed = true

		cast(two)
		cast(rejectOne)
		run(stored)
		checkIdentity()

		run(fixture.Select("INSERT INTO domain_s.domain_rows DEFAULT VALUES RETURNING n", []string{"n"}, []string{"INT4"}, [][]any{{int64(2)}}))
		run(fixture.Select("SELECT n FROM domain_s.domain_rows ORDER BY n", []string{"n"}, []string{"INT4"}, [][]any{{int64(1)}, {int64(2)}}))
	})
}

func TestReferenceDomainCheckRoutineReplaceDefaults(t *testing.T) {
	domainReferenceScenario(t, func(t *testing.T, p *fixture.Pair, backend fixture.Backend, conn *sql.Conn, recorder *fixture.Recorder, notices *[]fixture.Diagnostic) {
		run := func(s fixture.Step) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, conn, recorder, s)
		}
		guard := func(command, cutoff string) string {
			return command + ` FUNCTION domain_s.guard(n integer, cutoff integer DEFAULT ` + cutoff + `)
RETURNS boolean LANGUAGE plpgsql AS $$ BEGIN RETURN n > cutoff; END; $$`
		}
		const seed = ` FUNCTION domain_s.seed() RETURNS integer LANGUAGE plpgsql AS $$ BEGIN RETURN `
		run(fixture.Exec("CREATE FUNCTION domain_s.old_cutoff() RETURNS integer LANGUAGE plpgsql AS $$ BEGIN RETURN 0; END; $$", 0))
		run(fixture.Exec("CREATE FUNCTION domain_s.new_cutoff() RETURNS integer LANGUAGE plpgsql AS $$ BEGIN RETURN 1; END; $$", 0))
		run(fixture.Exec(guard("CREATE", "domain_s.old_cutoff()"), 0))
		run(fixture.Exec("CREATE"+seed+`1; END; $$`, 0))
		run(fixture.Exec(`CREATE DOMAIN domain_s.checked_number AS integer DEFAULT domain_s.seed()
CONSTRAINT positive CHECK (domain_s.guard(VALUE) AND 'public.one'::regclass IS NOT NULL)`, 0))
		run(fixture.Exec("CREATE DOMAIN domain_s.child_number AS domain_s.checked_number", 0))
		run(fixture.Exec("CREATE TABLE domain_s.domain_rows (n domain_s.checked_number)", 0))
		const insertDefault = "INSERT INTO domain_s.domain_rows DEFAULT VALUES RETURNING n"
		run(fixture.Select(insertDefault, []string{"n"}, []string{"INT4"}, [][]any{{int64(1)}}))

		run(fixture.Exec("CREATE OR REPLACE"+seed+`2; END; $$`, 0))
		run(fixture.Exec("BEGIN", 0))
		committed := false
		defer func() {
			if !committed {
				if _, err := conn.ExecContext(p.Ctx, "ROLLBACK"); err != nil {
					t.Error(err)
				}
			}
		}()
		run(fixture.Exec(guard("CREATE OR REPLACE", "domain_s.new_cutoff()"), 0))
		run(fixture.Exec("COMMIT", 0))
		committed = true

		// PostgreSQL can cache the old expansion of omitted arguments in the writer.
		_, fresh, freshRecorder := fixture.NoticeReferencePool(t, p, backend.PG, notices)
		const cast = "SELECT ($1::integer)::domain_s.checked_number AS n FROM public.one"
		fixture.RunStep(t, p.Ctx, fresh, freshRecorder, fixture.Select(cast, []string{"n"}, []string{"INT4"}, [][]any{{int64(2)}}, int64(2)))
		fixture.RunStep(t, p.Ctx, fresh, freshRecorder, domainCheckFailure(cast, "checked_number", "positive", true, false, int64(1)))
		fixture.RunStep(t, p.Ctx, fresh, freshRecorder, fixture.Select("SELECT n FROM domain_s.domain_rows", []string{"n"}, []string{"INT4"}, [][]any{{int64(1)}}))
		fixture.RunStep(t, p.Ctx, fresh, freshRecorder, fixture.Select(insertDefault, []string{"n"}, []string{"INT4"}, [][]any{{int64(2)}}))
	})
}

func TestReferenceDomainCheckRoutineReplaceFeatureSmoke(t *testing.T) {
	domainReferenceScenario(t, func(t *testing.T, p *fixture.Pair, _ fixture.Backend, conn *sql.Conn, recorder *fixture.Recorder, _ *[]fixture.Diagnostic) {
		run := func(s fixture.Step) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, conn, recorder, s)
		}
		const declaration = `FUNCTION domain_s.split_sample(s text, OUT a integer, OUT b integer)
RETURNS record LANGUAGE plpgsql STRICT AS $$
BEGIN
	IF s = `
		define := func(command, accepted string) {
			t.Helper()
			run(fixture.Exec(command+" "+declaration+accepted+` THEN
		a := 1;
		b := 2;
	END IF;
END; $$`, 0))
		}
		define("CREATE", "'old'")
		run(fixture.Exec("CREATE DOMAIN domain_s.cron_sample AS text", 0))
		run(fixture.Exec("ALTER DOMAIN domain_s.cron_sample ADD CONSTRAINT cron_guard CHECK (domain_s.split_sample(VALUE) IS NOT NULL)", 0))
		run(fixture.Exec("CREATE TABLE domain_s.cron_rows (sample domain_s.cron_sample)", 0))
		run(fixture.Exec("INSERT INTO domain_s.cron_rows (sample) VALUES ('old')", 1))

		const castSQL = "SELECT ($1::text)::domain_s.cron_sample AS v FROM public.one"
		held := domainAlterHold(t, p, conn, castSQL)
		cast := func(s fixture.Step) {
			t.Helper()
			run(s)
			fixture.RunStep(t, p.Ctx, held, recorder, s)
		}
		cast(fixture.Select(castSQL, []string{"v"}, []string{"TEXT"}, [][]any{{"old"}}, "old"))

		define("CREATE OR REPLACE", "'new'")
		cast(fixture.Select(castSQL, []string{"v"}, []string{"TEXT"}, [][]any{{"new"}}, "new"))
		cast(domainCheckFailure(castSQL, "cron_sample", "cron_guard", true, false, "old"))
		run(fixture.Select("SELECT sample FROM domain_s.cron_rows", []string{"sample"}, []string{"TEXT"}, [][]any{{"old"}}))
	})
}
