package reference_test

import (
	"bytes"
	"database/sql"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

const (
	hashtextTenantHash    int64 = -2050647389
	hashtextAccentHash    int64 = -983094517
	hashtextBlockHash     int64 = -1586087212
	hashtextCombiningHash int64 = 1243804939
	hashtextComposedHash  int64 = -1106439370
	hashtextCombiningText       = "ZITADEL/e\u0301/🧪"
	hashtextComposedText        = "ZITADEL/é/🧪"
)

func TestReferenceHashtextValues(t *testing.T) {
	advisoryXactScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		c := advisorySessionConn(t, p, b)
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
		both := func(s fixture.Step) { run(s); run(fixture.Prepared(s)) }

		literal := fixture.Select("SELECT hashtext('tenant'::text)", []string{"hashtext"}, []string{"INT4"}, [][]any{{hashtextTenantHash}})
		both(literal)
		both(fixture.Select(`SELECT HASHTEXT('tenant') AS unquoted,
			pg_catalog.hashtext('tenant'::varchar) AS implicit_text,
			"pg_catalog"."hashtext"('tenant'::text) AS quoted,
			hashtext(VARIADIC 'tenant') AS variadic_marker,
			hashtext(NULL) AS bare_null, hashtext(NULL::text) AS typed_null,
			pg_typeof(hashtext('tenant'::text))::text AS result_type`,
			[]string{"unquoted", "implicit_text", "quoted", "variadic_marker", "bare_null", "typed_null", "result_type"},
			[]string{"INT4", "INT4", "INT4", "INT4", "INT4", "INT4", "TEXT"},
			[][]any{{hashtextTenantHash, hashtextTenantHash, hashtextTenantHash, hashtextTenantHash, nil, nil, "integer"}}))

		// Use one retained statement across all vectors, including an untyped Go nil.
		const inferred = "SELECT hashtext($1) AS h, pg_typeof($1)::text AS input_type"
		held := advisoryXactHeld(t, p, c, inferred)
		for _, v := range []struct{ input, hash any }{
			{"", int64(-1477818771)},
			{"tenant", hashtextTenantHash},
			{"é", hashtextAccentHash},
			{"abcdefghijk", int64(-1483803693)},
			{"abcdefghijkl", hashtextBlockHash},
			{"abcdefghijklm", int64(405849808)},
			{"abcdefghijklé", int64(2043547687)},
			{hashtextCombiningText, hashtextCombiningHash},
			{hashtextComposedText, hashtextComposedHash},
			{nil, nil},
		} {
			s := fixture.Select(inferred, []string{"h", "input_type"}, []string{"INT4", "TEXT"}, [][]any{{v.hash, "text"}}, v.input)
			run(s)
			fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
		}

		run(fixture.Exec("PREPARE hashtext_infer AS SELECT hashtext($1) AS h", 0))
		signature := fixture.Select(`SELECT parameter_types::text, result_types::text
			FROM pg_catalog.pg_prepared_statements WHERE name='hashtext_infer'`,
			[]string{"parameter_types", "result_types"}, []string{"TEXT", "TEXT"}, [][]any{{"{text}", "{integer}"}})
		run(signature)
		run(fixture.Select("EXECUTE hashtext_infer('tenant')", []string{"h"}, []string{"INT4"}, [][]any{{hashtextTenantHash}}))
		run(fixture.Exec("DEALLOCATE hashtext_infer", 0))
		signature.Rows = nil
		run(signature)

		missing := fixture.ImplicitError("SELECT hashtext(42::integer)", fixture.Diagnostic{
			Code: "42883", Message: "function hashtext(integer) does not exist", Position: "8",
			Hint: "No function matches the given name and argument types. You might need to add explicit type casts.",
		})
		missing.SelectRows, missing.ErrorStage = true, "execute"
		run(missing)
		missing.ErrorStage = "prepare"
		run(fixture.Prepared(missing))

		run(fixture.Exec("CREATE FUNCTION public.hashtext(integer) RETURNS integer LANGUAGE SQL RETURN 101", 0))
		both(fixture.Select(`SELECT hashtext(42::integer) AS overload, pg_catalog.hashtext('tenant'::text) AS builtin`,
			[]string{"overload", "builtin"}, []string{"INT4", "INT4"}, [][]any{{int64(101), hashtextTenantHash}}))
		run(fixture.Exec("CREATE FUNCTION public.hashtext(text) RETURNS integer LANGUAGE SQL RETURN 102", 0))
		run(fixture.Exec("SET search_path TO public, pg_catalog", 0))
		both(fixture.Select(`SELECT hashtext('tenant'::text) AS shadow, pg_catalog.hashtext('tenant'::text) AS builtin`,
			[]string{"shadow", "builtin"}, []string{"INT4", "INT4"}, [][]any{{int64(102), hashtextTenantHash}}))
		run(fixture.Exec("RESET search_path", 0))
	})
}

func TestReferenceHashtextCollation(t *testing.T) {
	advisoryXactScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		c := advisorySessionConn(t, p, b)
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
		both := func(s fixture.Step) { run(s); run(fixture.Prepared(s)) }

		run(fixture.Exec(`CREATE COLLATION hashtext_c FROM pg_catalog."C"`, 0))
		both(fixture.Select(`SELECT hashtext('é'::text COLLATE pg_catalog."C") AS c,
			hashtext('é'::text COLLATE "POSIX") AS posix,
			hashtext('é'::text COLLATE pg_c_utf8) AS utf8,
			hashtext('é'::text COLLATE pg_unicode_fast) AS unicode_fast,
			hashtext('é'::text COLLATE hashtext_c) AS copied,
			hashtext($1::text COLLATE pg_unicode_fast) AS combining,
			hashtext($2::text COLLATE pg_unicode_fast) AS composed`,
			[]string{"c", "posix", "utf8", "unicode_fast", "copied", "combining", "composed"},
			[]string{"INT4", "INT4", "INT4", "INT4", "INT4", "INT4", "INT4"},
			[][]any{{hashtextAccentHash, hashtextAccentHash, hashtextAccentHash, hashtextAccentHash, hashtextAccentHash, hashtextCombiningHash, hashtextComposedHash}},
			hashtextCombiningText, hashtextComposedText))

		run(fixture.Exec(`CREATE TABLE hashtext_conflict (id int,a text COLLATE "C",b text COLLATE "POSIX")`, 0))
		run(fixture.Exec(`INSERT INTO hashtext_conflict VALUES (1,'tenant',''),(2,NULL,'tenant')`, 2))
		const conflict = "SELECT hashtext(a||b) FROM hashtext_conflict WHERE id="
		q := conflict + "1"
		held := advisoryXactHeld(t, p, c, q) // The conflicting row is not demanded by Prepare.
		want := fixture.ControlsReferenceDiagnostic("42P22", "could not determine which collation to use for string hashing")
		want.Hint = "Use the COLLATE clause to set the collation explicitly."
		advisorySessionError(t, p.Ctx, c, q, want)
		advisorySessionError(t, p.Ctx, held, q, want)
		both(fixture.Select(conflict+"2", []string{"hashtext"}, []string{"INT4"}, [][]any{{nil}}))
		both(fixture.Select(conflict+"0", []string{"hashtext"}, []string{"INT4"}, nil))
		both(fixture.Select(`SELECT hashtext((a||b) COLLATE "C") FROM hashtext_conflict WHERE id=1`,
			[]string{"hashtext"}, []string{"INT4"}, [][]any{{hashtextTenantHash}}))

		for _, provider := range []string{"builtin", "libc"} {
			name := "hashtext_nd_" + provider
			run(fixture.ImplicitError("CREATE COLLATION "+name+" (provider="+provider+",locale='C',deterministic=false)", fixture.Diagnostic{
				Code: "0A000", Message: "nondeterministic collations not supported with this provider",
			}))
			fixture.CollationAbsent(t, p, b, name)
		}
	})
}

func TestReferenceHashtextStored(t *testing.T) {
	advisoryXactScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
		run(fixture.Exec(`CREATE COLLATION hashtext_stored_c FROM pg_catalog."C"`, 0))
		run(fixture.Exec(`CREATE TABLE hashtext_stored(id integer,v text,
			g integer GENERATED ALWAYS AS (pg_catalog.hashtext(v COLLATE hashtext_stored_c)) STORED)`, 0))
		run(fixture.Exec(`CREATE VIEW hashtext_stored_v AS
			SELECT id,g,pg_catalog.hashtext(v COLLATE hashtext_stored_c) AS h FROM hashtext_stored`, 0))
		run(fixture.Exec(`INSERT INTO hashtext_stored(id,v) VALUES (1,'tenant'),(2,'é'),(3,NULL)`, 3))
		check := fixture.Select("SELECT id,g,h FROM hashtext_stored_v ORDER BY id",
			[]string{"id", "g", "h"}, []string{"INT4", "INT4", "INT4"}, [][]any{
				{int64(1), hashtextTenantHash, hashtextTenantHash},
				{int64(2), hashtextAccentHash, hashtextAccentHash},
				{int64(3), nil, nil},
			})
		run(check)
		run(fixture.Prepared(check))
		if b.PG {
			return // Dump and Restore are native controls, not PostgreSQL SQL operations.
		}

		var dump bytes.Buffer
		if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
			t.Fatal("dump hashtext stored expressions:", err)
		}
		connector, err := stuntgres.NewDriver().OpenConnector(t.Name() + "/restored")
		if err != nil {
			t.Fatal(err)
		}
		raw := sql.OpenDB(connector)
		defer raw.Close()
		restored, recorder := fixture.RecordedNativePool(t, connector)
		if err := stuntgres.Restore(p.Ctx, raw, &dump); err != nil {
			t.Fatal("restore hashtext stored expressions:", err)
		}
		replay := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, restored, recorder, s) }
		replay(check)
		replay(fixture.Prepared(check))
		replay(fixture.Exec(`INSERT INTO hashtext_stored(id,v) VALUES (4,'abcdefghijkl')`, 1))
		replay(fixture.Prepared(fixture.Select("SELECT id,g,h FROM hashtext_stored_v WHERE id=4",
			check.Columns, check.Types, [][]any{{int64(4), hashtextBlockHash, hashtextBlockHash}})))
		run(check) // A write to the restored engine cannot affect the source.
	})
}

func TestReferenceHashtextAdvisory(t *testing.T) {
	advisoryXactScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		owner, peer := advisoryXactConn(t, p, b), advisoryXactConn(t, p, b)
		advisorySessionExec(t, p.Ctx, owner, "BEGIN", 0)
		const q = "SELECT pg_catalog.pg_advisory_xact_lock_shared(42::integer, hashtext($1))"
		held := advisoryXactHeld(t, p, owner, q)
		s := fixture.Select(q, []string{"pg_advisory_xact_lock_shared"}, []string{"VOID"}, [][]any{{""}}, "tenant")
		s.CheckMetadata = func(t *testing.T, rows *sql.Rows) { advisorySessionMetadata(t, rows, b.PG) }
		fixture.RunStep(t, p.Ctx, held, b.Recorder, s)

		// The peer never hashes its key. Each successful probe releases its hold.
		key := advisorySessionKey{args: "42::integer,(-2050647389)::integer", high: 42, low: 2244319907, space: 2}
		advisoryXactProbe(t, p, peer, key, true, true)
		advisoryXactProbe(t, p, peer, key, false, false)
		advisorySessionExec(t, p.Ctx, owner, "ROLLBACK", 0)
		advisoryXactProbe(t, p, peer, key, false, true)
	})
}
