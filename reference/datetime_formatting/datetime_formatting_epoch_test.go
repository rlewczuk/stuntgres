package reference_test

import (
	"context"
	"database/sql"
	"math"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"stuntgres/pgserver"
	"stuntgres/reference/fixture"
)

func TestReferenceDatetimeFormattingEpoch(t *testing.T) {
	t.Run("sql", func(t *testing.T) {
		datetimeFormattingScenario(t, datetimeFormattingEpochSQL)
	})
	t.Run("migration", datetimeFormattingEpochMigration)
}

func datetimeFormattingEpochSQL(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn) {
	run := func(s fixture.Step) {
		t.Helper()
		fixture.RunStep(t, p.Ctx, conn, b.Recorder, s)
	}
	runBoth := func(s fixture.Step) {
		t.Helper()
		run(s)
		run(fixture.Prepared(s))
	}
	withHeld := func(query string, body func(fixture.HeldStatement)) {
		t.Helper()
		stmt, err := conn.PrepareContext(p.Ctx, query)
		if err != nil {
			t.Fatalf("prepare %q: %v", query, err)
		}
		defer func() {
			if err := stmt.Close(); err != nil {
				t.Errorf("close %q: %v", query, err)
			}
		}()
		body(fixture.HeldStatement{Executor: conn, Statement: stmt, SQL: query})
	}

	run(fixture.Exec("SET DateStyle TO 'ISO, MDY'", 0))
	run(fixture.Exec("SET search_path TO public", 0))
	epoch := time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)
	fraction := time.Date(1970, 1, 1, 0, 0, 0, 125000000, time.UTC)
	negative := time.Date(1969, 12, 31, 23, 59, 58, 750000000, time.UTC)
	for _, tc := range []struct {
		call string
		want any
	}{
		{"to_timestamp(0)", epoch},
		{"pg_catalog.to_timestamp(0)", epoch},
		{"to_timestamp(-1.25)", negative},
		{"to_timestamp(0.125::numeric)", fraction},
		{"to_timestamp('0.125')", fraction},
		{"to_timestamp(0::smallint)", epoch},
		{"to_timestamp(0::integer)", epoch},
		{"to_timestamp(0::bigint)", epoch},
		{"to_timestamp(0.125::real)", fraction},
		{"to_timestamp(-1.25::double precision)", negative},
		{"to_timestamp(NULL)", nil},
		{"to_timestamp(NULL::double precision)", nil},
		{"to_timestamp('1970-01-01','YYYY-MM-DD')", epoch},
	} {
		runBoth(fixture.Select("SELECT "+tc.call+" AS result", []string{"result"}, []string{"TIMESTAMPTZ"}, [][]any{{tc.want}}))
	}

	for _, q := range []string{
		"SELECT to_timestamp($1) AS result, pg_typeof($1)::text AS parameter_type",
		"SELECT to_timestamp($1::double precision) AS result, pg_typeof($1)::text AS parameter_type",
	} {
		withHeld(q, func(held fixture.HeldStatement) {
			// The first held execution has no Go value from which to infer $1.
			for _, tc := range []struct{ arg, want any }{
				{nil, nil}, {0.125, fraction}, {-1.25, negative},
			} {
				s := fixture.Select(q, []string{"result", "parameter_type"}, []string{"TIMESTAMPTZ", "TEXT"}, [][]any{{tc.want, "double precision"}}, tc.arg)
				fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
				run(s)
			}
		})
	}

	const renderedType = "SELECT pg_typeof(result)::text AS result_type, result::text AS rendered FROM (SELECT "
	for _, tc := range []struct {
		literal, rendered string
		arg               float64
	}{
		{"'Infinity'", "infinity", math.Inf(1)},
		{"'-Infinity'", "-infinity", math.Inf(-1)},
	} {
		columns := []string{"result_type", "rendered"}
		types := []string{"TEXT", "TEXT"}
		want := [][]any{{"timestamp with time zone", tc.rendered}}
		run(fixture.Select(renderedType+"to_timestamp("+tc.literal+"::float8) AS result) AS epoch", columns, types, want))
		runBoth(fixture.Select(renderedType+"to_timestamp($1::float8) AS result) AS epoch", columns, types, want, tc.arg))
	}

	// Render large/BC years by SQL, not through the client's timestamp decoder.
	for _, tc := range []struct{ arg, rendered string }{
		{"946684800.0078125", "2000-01-01 00:00:00.007812+00"},
		{"946684800.0234375", "2000-01-01 00:00:00.023438+00"},
		{"946684799.9921875", "1999-12-31 23:59:59.992188+00"},
		{"946684799.9765625", "1999-12-31 23:59:59.976562+00"},
		{"'-210866803200'", "4714-11-24 00:00:00+00 BC"},
		{"'9224318015999.998'", "294276-12-31 23:59:59.997952+00"},
	} {
		run(fixture.Select("SELECT to_timestamp("+tc.arg+")::text AS rendered", []string{"rendered"}, []string{"TEXT"}, [][]any{{tc.rendered}}))
	}

	const typed = "SELECT to_timestamp($1::double precision) AS result"
	withHeld(typed, func(held fixture.HeldStatement) {
		for _, tc := range []struct {
			arg     float64
			message string
		}{
			{math.NaN(), "timestamp cannot be NaN"},
			{1e20, `timestamp out of range: "1e+20"`},
			{-210866803200.00003, `timestamp out of range: "-2.10867e+11"`},
			{9224318016000, `timestamp out of range: "9.22432e+12"`},
		} {
			s := fixture.ImplicitError(typed, fixture.Diagnostic{Code: "22008", Message: tc.message}, tc.arg)
			s.SelectRows, s.ErrorStage = true, "execute"
			run(s)
			fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
		}
		fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Select(typed, []string{"result"}, []string{"TIMESTAMPTZ"}, [][]any{{epoch}}, float64(0)))
	})
	for _, tc := range []struct{ typ, name string }{{"text", "text"}, {"varchar", "character varying"}} {
		s := fixture.ImplicitError("SELECT to_timestamp(0::"+tc.typ+")", fixture.Diagnostic{
			Code:     "42883",
			Message:  "function to_timestamp(" + tc.name + ") does not exist",
			Hint:     "No function matches the given name and argument types. You might need to add explicit type casts.",
			Position: "8",
		})
		s.SelectRows, s.ErrorStage = true, "execute"
		run(s)
		s.ErrorStage = "prepare"
		run(fixture.Prepared(s))
	}

	for _, tc := range []struct {
		query string
		want  fixture.Diagnostic
	}{
		{"SELECT to_timestamp(0) FILTER (WHERE false)", fixture.Diagnostic{
			Code:     "42809",
			Message:  "FILTER specified, but to_timestamp is not an aggregate function",
			Position: "8",
		}},
		{"SELECT to_timestamp(0) FILTER (WHERE missing_epoch_filter)", fixture.Diagnostic{
			Code:     "42703",
			Message:  `column "missing_epoch_filter" does not exist`,
			Position: "38",
		}},
	} {
		s := fixture.ImplicitError(tc.query, tc.want)
		s.SelectRows, s.ErrorStage = true, "execute"
		run(s)
		s.ErrorStage = "prepare"
		run(fixture.Prepared(s))
	}

	const zoned = "SELECT result, result::text AS rendered FROM (SELECT to_timestamp(0) AS result) AS epoch"
	withHeld(zoned, func(held fixture.HeldStatement) {
		s := fixture.Select(zoned, []string{"result", "rendered"}, []string{"TIMESTAMPTZ", "TEXT"}, [][]any{{epoch, "1970-01-01 00:00:00+00"}})
		fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
		run(fixture.Exec("SET TIME ZONE 'America/New_York'", 0))
		s.Rows = [][]any{{epoch, "1969-12-31 19:00:00-05"}}
		fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
	})
	run(fixture.Exec("SET TIME ZONE 'UTC'", 0))

	run(fixture.Select(`SELECT oid::bigint AS oid, proargtypes::text AS inputs, prorettype::bigint AS result,
       proisstrict, provolatile::text AS volatility, proparallel::text AS parallel, prosrc
FROM pg_catalog.pg_proc WHERE oid IN (1158,1778) ORDER BY oid`,
		[]string{"oid", "inputs", "result", "proisstrict", "volatility", "parallel", "prosrc"},
		[]string{"INT8", "TEXT", "INT8", "BOOL", "TEXT", "TEXT", "TEXT"},
		[][]any{
			{int64(1158), "701", int64(1184), true, "i", "s", "float8_timestamptz"},
			{int64(1778), "25 25", int64(1184), true, "s", "s", "to_timestamp"},
		}))

	run(fixture.Exec("CREATE FUNCTION public.to_timestamp(integer) RETURNS text LANGUAGE SQL IMMUTABLE AS 'SELECT ''shadow''::text'", 0))
	runBoth(fixture.Select("SELECT to_timestamp(0) AS shadowed, pg_catalog.to_timestamp(0) AS builtin",
		[]string{"shadowed", "builtin"}, []string{"TEXT", "TIMESTAMPTZ"}, [][]any{{"shadow", epoch}}))
}

func datetimeFormattingEpochMigration(t *testing.T) {
	cfg := pgserver.Config{Accounts: []pgserver.Account{{Username: fixture.ServerUser, Password: fixture.ServerPassword, Databases: []string{fixture.ServerDatabase}}}}
	f := fixture.NewEmbeddedServerFixture(t, cfg, fixture.ServerUser, fixture.ServerPassword, fixture.ServerDatabase)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			config, err := pgconn.ParseConfig(b.DSN)
			if err != nil {
				t.Fatal(err)
			}
			if b.DialFunc != nil {
				config.DialFunc = b.DialFunc
			}
			conn, err := pgconn.ConnectConfig(f.Ctx, config)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := conn.Close(ctx); err != nil {
					t.Errorf("close: %v", err)
				}
			})
			read := func(q string) *pgconn.Result {
				t.Helper()
				results, err := conn.Exec(f.Ctx, q).ReadAll()
				if err != nil || len(results) != 1 || results[0].Err != nil {
					t.Fatalf("%q: want one successful result, got %+v, %v", q, results, err)
				}
				return results[0]
			}
			assertInsert := func() {
				t.Helper()
				// SpiceDB migration 1eaeba4b8a73 issues this exact INSERT.
				result := read("INSERT INTO relation_tuple_transaction (timestamp) VALUES (to_timestamp(0));")
				if tag := result.CommandTag.String(); tag != "INSERT 0 1" || len(result.FieldDescriptions) != 0 || len(result.Rows) != 0 {
					t.Fatalf("want INSERT 0 1 without a rowset, got tag %q, fields %+v, rows %q", tag, result.FieldDescriptions, result.Rows)
				}
			}
			assertWallTime := func(want string) {
				t.Helper()
				result := read("SELECT timestamp FROM relation_tuple_transaction")
				if fields := result.FieldDescriptions; len(fields) != 1 || fields[0].DataTypeOID != 1114 {
					t.Fatalf("want one timestamp without time zone column, got %+v", fields)
				}
				if rows := result.Rows; len(rows) != 1 || len(rows[0]) != 1 || string(rows[0][0]) != want {
					t.Fatalf("want one stored timestamp %q, got %q", want, rows)
				}
			}
			read("SET DateStyle TO 'ISO, MDY'")
			read("SET search_path TO public")
			read("SET TIME ZONE 'UTC'")
			read("CREATE TABLE relation_tuple_transaction (timestamp timestamp NOT NULL)")
			assertInsert()
			assertWallTime("1970-01-01 00:00:00")
			read("DELETE FROM relation_tuple_transaction")
			read("SET TIME ZONE 'America/New_York'")
			assertInsert()
			const nyWallTime = "1969-12-31 19:00:00"
			assertWallTime(nyWallTime)

			// Evaluate varying source rows, with a distinct valid time before NaN.
			results, err := conn.Exec(f.Ctx, `INSERT INTO relation_tuple_transaction (timestamp)
SELECT to_timestamp(epoch_seconds)
FROM (VALUES (1,60::float8),(2,'NaN'::float8)) AS inputs(seq,epoch_seconds)
ORDER BY seq`).ReadAll()
			if err == nil || len(results) != 0 {
				t.Fatalf("want a failed INSERT without result or tag, got %+v, %v", results, err)
			}
			want := fixture.ControlsReferenceDiagnostic("22008", "timestamp cannot be NaN")
			fixture.AssertDiagnostic(t, err, &want)
			assertWallTime(nyWallTime)

			// database/sql checks SQL type names; the wire exposes OID and typmod.
			fields := read("SELECT to_timestamp(0) AS unqualified_epoch, pg_catalog.to_timestamp(0) AS qualified_epoch").FieldDescriptions
			names := []string{"unqualified_epoch", "qualified_epoch"}
			if len(fields) != len(names) {
				t.Fatalf("want two epoch columns, got %+v", fields)
			}
			for i, field := range fields {
				if field.Name != names[i] || field.DataTypeOID != 1184 || field.TypeModifier != -1 {
					t.Fatalf("want %s of OID 1184 with typmod -1, got %+v", names[i], field)
				}
			}
		})
	}
}
