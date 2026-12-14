package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceDefaultWithOids(t *testing.T) {
	physicalCases(t, nil, func(s *physicalCase) {
		unsupported := physicalDiagnostic("0A000", "tables declared WITH OIDS are not supported")
		invalidBool := physicalDiagnostic("22023", `parameter "default_with_oids" requires a Boolean value`)

		checkOff := func(prepared bool) {
			s.t.Helper()
			step := fixture.Select("SHOW default_with_oids", []string{"default_with_oids"}, []string{"TEXT"}, [][]any{{"off"}})
			step.Prepared = prepared
			s.run(step)

			step = clientText("SELECT current_setting('default_with_oids')", "current_setting", "off")
			step.Prepared = prepared
			s.run(step)
		}

		for _, prepared := range []bool{false, true} {
			checkOff(prepared)

			for _, stmt := range []string{
				"SET default_with_oids = false",
				"SET default_with_oids = off",
				"SET default_with_oids = DEFAULT",
				"SET LOCAL default_with_oids = off",
				"RESET default_with_oids",
				"RESET ALL",
			} {
				step := fixture.Exec(stmt, 0)
				step.Prepared = prepared
				s.run(step)
				checkOff(prepared)
			}

			step := clientText("SELECT set_config('default_with_oids', 'off', false)", "set_config", "off")
			step.Prepared = prepared
			s.run(step)
			checkOff(prepared)

			for _, stmt := range []string{
				"SET default_with_oids = true",
				"SET default_with_oids = on",
			} {
				s.run(physicalError(stmt, unsupported, prepared, false))
				checkOff(prepared)
			}

			s.run(physicalError("SELECT set_config('default_with_oids', 'true', false)", unsupported, prepared, true))
			checkOff(prepared)

			s.run(physicalError("SET default_with_oids = 'broken'", invalidBool, prepared, false))
			s.run(physicalError("SELECT set_config('default_with_oids', 'broken', false)", invalidBool, prepared, true))
			checkOff(prepared)

			step = fixture.Select(
				"SELECT name, setting, context FROM pg_settings WHERE name = 'default_with_oids'",
				[]string{"name", "setting", "context"},
				[]string{"TEXT", "TEXT", "TEXT"},
				nil,
			)
			step.Prepared = prepared
			s.run(step)

			step = clientText("SELECT pg_settings_get_flags('default_with_oids')::text", "pg_settings_get_flags", "{NO_SHOW_ALL,NOT_IN_SAMPLE}")
			step.Prepared = prepared
			s.run(step)

			func() {
				var rows *sql.Rows
				var err error
				if prepared {
					stmt, e := s.conn.PrepareContext(s.p.Ctx, "SHOW ALL")
					if e != nil {
						s.t.Fatal(e)
					}
					defer stmt.Close()
					rows, err = stmt.QueryContext(s.p.Ctx)
				} else {
					rows, err = s.conn.QueryContext(s.p.Ctx, "SHOW ALL")
				}
				if err != nil {
					s.t.Fatal(err)
				}
				defer rows.Close()
				for rows.Next() {
					var name, setting, desc string
					if err := rows.Scan(&name, &setting, &desc); err != nil {
						s.t.Fatal(err)
					}
					if name == "default_with_oids" || name == "is_superuser" {
						s.t.Fatalf("SHOW ALL returned hidden setting %q", name)
					}
				}
				if err := rows.Err(); err != nil {
					s.t.Fatal(err)
				}
			}()
		}
	})
}
