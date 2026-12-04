package reference_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

const formatSessionInitialSetting = "SET grind.label = '7'"

func TestReferenceFormatSessionArguments(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"format_session_reader"})
	fixture.SchemaReferenceCleanup(t, "format_session_trgm")
	formatReferenceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(formatSessionInitialSetting, 0))
		t.Run("settings", func(t *testing.T) {
			settingName := []any{"grind.label"}
			for _, tc := range []struct {
				name, child string
				args        []any
			}{
				{"literal", "current_setting('grind.label')", nil},
				{"cast_literal", "current_setting('grind.label')::bigint", nil},
				{"parameter", "current_setting($1::text)", settingName},
				{"cast_parameter", "current_setting($1::text)::bigint", settingName},
			} {
				t.Run(tc.name, func(t *testing.T) {
					step := formatReferenceText("format('%s',"+tc.child+")", "7")
					step.Args = tc.args
					formatReferenceBoth(t, p, b, c, step)
				})
			}
		})
		t.Run("held_setting", func(t *testing.T) {
			const q = "SELECT format('%s',pg_catalog.current_setting($1::text)::bigint) AS v"
			held := formatSessionHeld(t, p, c, q)
			fixture.RunStep(t, p.Ctx, held, b.Recorder, formatSessionValue(q, "7", "grind.label"))
			t.Cleanup(func() { formatSessionCleanup(t, c, formatSessionInitialSetting) })
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("SET grind.label = '8'", 0))
			fixture.RunStep(t, p.Ctx, held, b.Recorder, formatSessionValue(q, "8", "grind.label"))
		})
		t.Run("endpoints", func(t *testing.T) { formatSessionEndpoints(t, p, b, c) })
		t.Run("plpgsql", func(t *testing.T) {
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(`CREATE FUNCTION public.format_session_assignment(key text)
RETURNS text LANGUAGE plpgsql AS $$
DECLARE rendered text;
BEGIN
    rendered := format('%s',current_setting(key)::bigint);
    RETURN rendered;
END;
$$`, 0))
			formatReferenceBoth(t, p, b, c, formatSessionValue("SELECT public.format_session_assignment('grind.label') AS v", "7"))
		})
		t.Run("signatures", func(t *testing.T) { formatSessionSignatures(t, p, b, c) })
		t.Run("argument_order", func(t *testing.T) { formatSessionArgumentOrder(t, p, b, c) })
		t.Run("installed_routine", func(t *testing.T) {
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("CREATE SCHEMA format_session_trgm", 0))
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("CREATE EXTENSION pg_trgm SCHEMA format_session_trgm", 0))
			t.Cleanup(func() { formatSessionCleanup(t, c, "DROP EXTENSION pg_trgm") })
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("ALTER FUNCTION format_session_trgm.similarity(text,text) RENAME TO current_setting", 0))
			formatReferenceBoth(t, p, b, c, formatReferenceText("format('%s', format_session_trgm.current_setting('a'::text, 'aa'::text))", "0.25"))
			overLimit := "SELECT format('%s', format_session_trgm.current_setting(" + strings.Repeat("1,", 100) + "1) FILTER (WHERE "
			for _, tc := range []struct {
				name, filter, code, message string
				position                    int
			}{
				{"over_limit_missing_filter_column", "absent_column", "42703", `column "absent_column" does not exist`, 274},
				{"over_limit_valid_filter", "true", "54023", "cannot pass more than 100 arguments to a function", 21},
			} {
				t.Run(tc.name, func(t *testing.T) {
					d := fixture.ControlsReferenceDiagnostic(tc.code, tc.message)
					d.Position = fixture.Position(tc.position)
					formatReferenceFailure(t, p, b, c, overLimit+tc.filter+"))", d, true)
				})
			}
		})
	})
}

func formatSessionValue(query, want string, args ...any) fixture.Step {
	return fixture.Select(query, []string{"v"}, []string{"TEXT"}, [][]any{{want}}, args...)
}

func formatSessionHeld(t *testing.T, p *fixture.Pair, c *sql.Conn, query string) fixture.HeldStatement {
	t.Helper()
	stmt, err := c.PrepareContext(p.Ctx, query)
	fixture.State(t, err, "")
	t.Cleanup(func() {
		if err := stmt.Close(); err != nil {
			t.Error(err)
		}
	})
	return fixture.HeldStatement{Executor: c, Statement: stmt, SQL: query}
}

func formatSessionCleanup(t *testing.T, executor fixture.Executor, query string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), fixture.Liveness)
	defer cancel()
	if _, err := executor.ExecContext(ctx, query); err != nil {
		t.Errorf("cleanup %s: %v", query, err)
	}
}

func formatSessionEndpoints(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	// host matches inet output for the full-width addresses returned by the TCP endpoints.
	const baseline = "SELECT host(inet_client_addr()),inet_client_port()::text,host(inet_server_addr()),inet_server_port()::text"
	var clientAddr, clientPort, serverAddr, serverPort sql.NullString
	fixture.State(t, c.QueryRowContext(p.Ctx, baseline).Scan(&clientAddr, &clientPort, &serverAddr, &serverPort), "")
	for _, tc := range []struct {
		name  string
		value sql.NullString
	}{
		{"inet_client_addr", clientAddr}, {"inet_client_port", clientPort},
		{"inet_server_addr", serverAddr}, {"inet_server_port", serverPort},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.value.Valid != b.PG {
				t.Errorf("standalone %s: got SQL NULL = %t, want %t", tc.name, !tc.value.Valid, !b.PG)
			}
			want := "|NULL"
			if tc.value.Valid {
				want = tc.value.String + "|'" + tc.value.String + "'"
			}
			call := tc.name + "()"
			t.Run("typed_control", func(t *testing.T) {
				query := "SELECT format('%1$s|%1$L',v) AS v FROM (SELECT " + call + " AS v) e"
				fixture.RunStep(t, p.Ctx, c, b.Recorder, formatSessionValue(query, want))
			})
			query := "SELECT format('%1$s|%1$L'," + call + ") AS v"
			formatReferenceBoth(t, p, b, c, formatSessionValue(query, want))
		})
	}
	t.Run("cast_server_port", func(t *testing.T) {
		formatReferenceBoth(t, p, b, c, formatReferenceText("format('%s',inet_server_port()::text)", serverPort.String))
	})
	t.Run("authority", func(t *testing.T) { formatSessionAuthority(t, p, b, c, serverPort.String) })
}

func formatSessionAuthority(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, want string) {
	const (
		query     = "SELECT format('%s',pg_catalog.inet_server_port()) AS v"
		revoke    = "REVOKE EXECUTE ON FUNCTION pg_catalog.inet_server_port() FROM PUBLIC"
		grant     = "GRANT EXECUTE ON FUNCTION pg_catalog.inet_server_port() TO PUBLIC"
		setRole   = "SET ROLE format_session_reader"
		resetRole = "RESET ROLE"
	)
	run := func(query string) { fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(query, 0)) }
	held := formatSessionHeld(t, p, c, query)
	result := formatSessionValue(query, want)
	fixture.RunStep(t, p.Ctx, held, b.Recorder, result)
	run("CREATE ROLE format_session_reader")

	restoreGrant := true
	t.Cleanup(func() {
		if restoreGrant {
			// The pool can restore the catalog grant even if the role's session failed.
			formatSessionCleanup(t, b.DB, grant)
		}
		formatSessionCleanup(t, c, resetRole)
	})
	run(revoke)
	run(setRole)
	denied := fixture.ErrorDiagnostic(query, fixture.ControlsReferenceDiagnostic("42501", "permission denied for function inet_server_port"))
	denied.SelectRows, denied.ErrorStage = true, "execute"
	t.Run("denied_direct", func(t *testing.T) { fixture.RunStep(t, p.Ctx, c, b.Recorder, denied) })
	t.Run("denied_held", func(t *testing.T) { fixture.RunStep(t, p.Ctx, held, b.Recorder, denied) })

	run(resetRole)
	run(grant)
	restoreGrant = false
	run(setRole)
	fixture.RunStep(t, p.Ctx, held, b.Recorder, result)
}

func formatSessionSignatures(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	for _, tc := range []struct {
		name, prefix, child, signature string
		position                       int
	}{
		{"setting_boolean", "", "current_setting(true)", "current_setting(boolean)", 20},
		{"setting_boolean_multibyte", "/*é🙂*/ ", "current_setting(true)", "current_setting(boolean)", 27},
		{"address_integer", "", "inet_server_addr(1)", "inet_server_addr(integer)", 20},
		{"qualified_port_text", "", "pg_catalog.inet_server_port(NULL::text)", "pg_catalog.inet_server_port(text)", 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := fixture.ControlsReferenceDiagnostic("42883", "function "+tc.signature+" does not exist")
			d.Position = fixture.Position(tc.position)
			d.Hint = "No function matches the given name and argument types. You might need to add explicit type casts."
			formatReferenceFailure(t, p, b, c, tc.prefix+"SELECT format('%s',"+tc.child+")", d, true)
		})
	}
}

func formatSessionArgumentOrder(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	for _, tc := range []struct {
		name, arg, code, message string
		position                 int
	}{
		{"missing_child", "absent_column", "42703", `column "absent_column" does not exist`, 42},
		{"valid_child", "'grind.label'", "42601", "positional argument cannot follow named argument", 57},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := fixture.ControlsReferenceDiagnostic(tc.code, tc.message)
			d.Position = fixture.Position(tc.position)
			formatReferenceFailure(t, p, b, c, "SELECT format('%s', current_setting(x => "+tc.arg+", true))", d, true)
		})
	}
}
