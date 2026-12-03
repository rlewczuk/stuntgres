package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceRoutineLanguagesQuotedOperands(t *testing.T) {
	plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		for _, route := range []struct {
			name, suffix string
		}{
			{"direct", ""},
			{"prepared", "_prepared"},
		} {
			t.Run(route.name, func(t *testing.T) {
				run := func(step fixture.Step) fixture.Observed {
					t.Helper()
					if route.name == "prepared" {
						step = fixture.Prepared(step)
					}
					return fixture.RunStep(t, p.Ctx, c, b.Recorder, step)
				}
				exec := func(query string) {
					t.Helper()
					run(fixture.Exec(query, 0))
				}
				value := func(query, typ string, want any) {
					t.Helper()
					run(fixture.Select(query, []string{"v"}, []string{typ}, [][]any{{want}}))
				}
				missing := func(query, name string) {
					t.Helper()
					want := fixture.ControlsReferenceDiagnostic("42704", `language "`+name+`" does not exist`)
					if got := run(fixture.ErrorDiagnostic(query, want)); got.ErrorStage != "execute" {
						t.Errorf("%q: error stage got %q want execute", query, got.ErrorStage)
					}
				}

				fn := "quoted_func" + route.suffix
				exec("CREATE FUNCTION " + fn + "() RETURNS integer AS $$ BEGIN RETURN 11; END $$ LANGUAGE 'plpgsql';")
				value("SELECT "+fn+"() = 11 AS v", "BOOL", true)

				escaped := "quoted_escape" + route.suffix
				exec("CREATE FUNCTION " + escaped + `() RETURNS integer LANGUAGE E'plpg\x73ql' AS $$ BEGIN RETURN 11; END $$`)
				value("SELECT "+escaped+"() AS v", "INT4", int64(11))

				exec("CREATE OR REPLACE FUNCTION " + fn + "() RETURNS integer LANGUAGE 'plpgsql' AS $$ BEGIN RETURN 13; END $$")
				value("SELECT "+fn+"() AS v", "INT4", int64(13))

				effects := "quoted_effects" + route.suffix
				exec("CREATE TABLE " + effects + "(v integer)")
				insert := func(marker string) string {
					return "$$ BEGIN INSERT INTO " + effects + "(v) VALUES (" + marker + "); END $$"
				}
				proc := "quoted_proc" + route.suffix + "()"
				exec("CREATE PROCEDURE " + proc + " LANGUAGE 'plpgsql' AS " + insert("21"))
				exec("CALL " + proc)
				exec("CREATE OR REPLACE PROCEDURE " + proc + " AS " + insert("22") + " LANGUAGE 'plpgsql'")
				exec("CALL " + proc)
				exec("DO LANGUAGE 'plpgsql' " + insert("31"))
				exec("DO " + insert("32") + " LANGUAGE 'plpgsql'")
				exec("DO " + insert("33"))

				sqlFn := "quoted_sql" + route.suffix
				exec("CREATE FUNCTION " + sqlFn + "() RETURNS integer LANGUAGE 'sql' RETURN 19")
				value("SELECT "+sqlFn+"() AS v", "INT4", int64(19))

				folded := "quoted_folded" + route.suffix
				exec("CREATE FUNCTION " + folded + "() RETURNS integer AS $$ BEGIN RETURN 7; END $$ LANGUAGE PlPgSqL")
				value("SELECT "+folded+"() AS v", "INT4", int64(7))

				const plBody = "() RETURNS integer AS $$ BEGIN RETURN 13; END $$ LANGUAGE "
				missing("CREATE FUNCTION quoted_mixed_string"+route.suffix+plBody+"'PLpgSQL'", "PLpgSQL")
				missing("CREATE FUNCTION quoted_mixed_identifier"+route.suffix+plBody+`"PLpgSQL"`, "PLpgSQL")
				missing("DO "+insert("34")+" LANGUAGE ''", "")
				missing("CREATE FUNCTION quoted_empty"+route.suffix+"() RETURNS integer LANGUAGE '' RETURN 19", "")
				run(fixture.Select("SELECT v FROM "+effects+" ORDER BY v", []string{"v"}, []string{"INT4"},
					[][]any{{int64(21)}, {int64(22)}, {int64(31)}, {int64(32)}, {int64(33)}}))
			})
		}
	})
}
