package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceDomainCheckRoutineReplaceDefaultCoercion(t *testing.T) {
	domainReferenceScenario(t, func(t *testing.T, p *fixture.Pair, backend fixture.Backend, conn *sql.Conn, recorder *fixture.Recorder, notices *[]fixture.Diagnostic) {
		run := func(s fixture.Step) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, conn, recorder, s)
		}
		run(fixture.Exec("CREATE TYPE domain_s.src_label AS ENUM ('seed_old', 'seed_new')", 0))
		run(fixture.Exec("CREATE TYPE domain_s.dst_label AS ENUM ('old', 'new')", 0))
		run(fixture.Exec(`CREATE FUNCTION domain_s.to_dst(v domain_s.src_label) RETURNS domain_s.dst_label
LANGUAGE SQL STABLE AS $$ SELECT (CASE v::text WHEN 'seed_old' THEN 'old' ELSE 'new' END)::domain_s.dst_label $$`, 0))
		run(fixture.Exec(`CREATE CAST (domain_s.src_label AS domain_s.dst_label)
WITH FUNCTION domain_s.to_dst(domain_s.src_label) AS IMPLICIT`, 0))

		guard := func(command, cutoff string) string {
			return command + ` FUNCTION domain_s.guard(n anycompatible, cutoff anycompatible DEFAULT ` + cutoff + `)
RETURNS boolean LANGUAGE SQL STABLE AS $$ SELECT n = cutoff $$`
		}
		// The old source default calls to_dst itself. Its replacement does not,
		// but the omitted slot still needs the implicit cast to dst_label.
		const oldDefault = `(CASE WHEN domain_s.to_dst('seed_old'::domain_s.src_label) IS NULL
THEN 'seed_new'::domain_s.src_label ELSE 'seed_old'::domain_s.src_label END)`
		run(fixture.Exec(guard("CREATE", oldDefault), 0))
		run(fixture.Exec(`CREATE DOMAIN domain_s.checked_label AS domain_s.dst_label
CONSTRAINT label_guard CHECK (domain_s.guard(VALUE))`, 0))
		run(fixture.Exec("CREATE TABLE domain_s.label_rows (n domain_s.checked_label)", 0))
		run(fixture.Exec("INSERT INTO domain_s.label_rows VALUES ('old')", 1))

		const castSQL = "SELECT ($1::domain_s.dst_label)::domain_s.checked_label::text AS v FROM public.one"
		stored := fixture.Select("SELECT n::text AS n FROM domain_s.label_rows", []string{"n"}, []string{"TEXT"}, [][]any{{"old"}})
		run(fixture.Select(castSQL, []string{"v"}, []string{"TEXT"}, [][]any{{"old"}}, "old"))
		run(domainCheckFailure(castSQL, "checked_label", "label_guard", true, false, "new"))
		run(stored)

		run(fixture.Exec(guard("CREATE OR REPLACE", "'seed_new'::domain_s.src_label"), 0))
		// A fresh session initializes the CHECK without the writer's old default expansion.
		_, fresh, freshRecorder := fixture.NoticeReferencePool(t, p, backend.PG, notices)
		fixture.RunStep(t, p.Ctx, fresh, freshRecorder, fixture.Select(castSQL, []string{"v"}, []string{"TEXT"}, [][]any{{"new"}}, "new"))
		fixture.RunStep(t, p.Ctx, fresh, freshRecorder, domainCheckFailure(castSQL, "checked_label", "label_guard", true, false, "old"))
		fixture.RunStep(t, p.Ctx, fresh, freshRecorder, stored)

		// Fresh routine binding selects the same converter without a CHECK owner.
		const direct = "SELECT domain_s.guard($1::domain_s.dst_label) AS v FROM public.one"
		run(fixture.Select(direct, []string{"v"}, []string{"BOOL"}, [][]any{{true}}, "new"))
		run(fixture.Prepared(fixture.Select(direct, []string{"v"}, []string{"BOOL"}, [][]any{{false}}, "old")))
	})
}

func TestReferenceDomainCheckRoutineReplaceVariadic(t *testing.T) {
	domainReferenceScenario(t, func(t *testing.T, p *fixture.Pair, _ fixture.Backend, conn *sql.Conn, recorder *fixture.Recorder, _ *[]fixture.Diagnostic) {
		run := func(s fixture.Step) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, conn, recorder, s)
		}
		run(fixture.Exec(`CREATE FUNCTION domain_s.guard(VARIADIC n integer[]) RETURNS boolean
LANGUAGE plpgsql STRICT AS $$ BEGIN RETURN n[1] > 0 AND n[2] = 3; END; $$`, 0))
		const routineOID = "SELECT 'domain_s.guard(integer[])'::regprocedure::oid::bigint AS oid"
		before := domainAlterOID(t, p, conn, routineOID)

		const constraint = "tail_guard"
		checks := []struct {
			name string
			args string
			held fixture.HeldStatement
		}{
			{name: "expanded_tail", args: "VALUE, VALUE + 2"},
			{name: "explicit_tail", args: "VARIADIC ARRAY[VALUE, VALUE + 2]"},
		}
		for i := range checks {
			check := &checks[i]
			run(fixture.Exec("CREATE DOMAIN domain_s."+check.name+" AS integer CONSTRAINT "+constraint+" CHECK (domain_s.guard("+check.args+"))", 0))
			check.held = domainAlterHold(t, p, conn, "SELECT ($1::integer)::domain_s."+check.name+" AS v FROM public.one")
		}
		cast := func(v int64, accepted bool) {
			t.Helper()
			for _, check := range checks {
				var s fixture.Step
				if accepted {
					s = fixture.Select(check.held.SQL, []string{"v"}, []string{"INT4"}, [][]any{{v}}, v)
				} else {
					s = domainCheckFailure(check.held.SQL, check.name, constraint, true, false, v)
				}
				run(s)
				fixture.RunStep(t, p.Ctx, check.held, recorder, s)
			}
		}
		cast(1, true)
		cast(2, false)
		run(fixture.Exec("CREATE TABLE domain_s.tail_rows (n domain_s.expanded_tail)", 0))
		run(fixture.Exec("INSERT INTO domain_s.tail_rows VALUES (1)", 1))
		stored := fixture.Select("SELECT n FROM domain_s.tail_rows", []string{"n"}, []string{"INT4"}, [][]any{{int64(1)}})
		run(stored)

		// The new formal is an ordinary array. The expanded call must still pack
		// its two old inputs in order, while the explicit array stays packed once.
		run(fixture.Exec(`CREATE OR REPLACE FUNCTION domain_s.guard(n integer[]) RETURNS boolean
LANGUAGE plpgsql STRICT AS $$ BEGIN RETURN n[1] = 2 AND n[2] = 4; END; $$`, 0))
		run(fixture.Select(routineOID, []string{"oid"}, []string{"INT8"}, [][]any{{before}}))
		cast(1, false)
		cast(2, true)
		run(stored)
	})
}
