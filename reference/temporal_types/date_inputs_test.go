package reference_test

import (
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferenceDateDecodedCivilInputs(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			run := func(s fixture.Step) { fixture.DateRunStep(t, p.Ctx, b.DB, b.Recorder, s) }
			run(fixture.Exec("CREATE TABLE d(v DATE)", 0))
			run(fixture.Exec("INSERT INTO d VALUES('2000-01-01')", 1))
			for _, tc := range []struct{ input, canonical string }{
				{"2001--01-01", "2001-01-01"},
				{"1999-01-08 23:59:59-08", "1999-01-08"},
				{"1999-01-08 24:00", "1999-01-08"},
				{"1999-01-08 250000", "1999-01-08"},
				{"1999-01-08 049900", "1999-01-08"},
				{"1999-01-08 040599", "1999-01-08"},
				{"1999-01-08 23:59:60", "1999-01-08"},
				{"1999-01-08 23:59:59.9999999", "1999-01-08"},
				{"J2451187.5", "1999-01-08"},
				{"1999.366", "2000-01-01"}, {"2000.366", "2000-12-31"},
				{"J0", "4714-11-24 BC"},
				{"1999-01-08 04:05 America/New_York", "1999-01-08"},
				{"1999-01-08 04:05:06.1e2", "1999-01-08"},
				{"1999-01-08 04:05 X0", "1999-01-08"},
				{"1999-01-08 04:05 X0Y0", "1999-01-08"},
				{"1999-01-08 04:05 X0Y", "1999-01-08"},
				{" EPOCH ", "1970-01-01"},
				{" InFiNiTy ", "infinity"}, {" -INFINITY ", "-infinity"},
				{"January 8, 99 BC", "0099-01-08 BC"}, {"01/02/03", "2003-01-02"},
				{"Jan 8 69", "2069-01-08"}, {"Jan 8 70", "1970-01-08"},
			} {
				value := fixture.DateExpected(tc.canonical)
				for _, prepared := range []bool{false, true} {
					s := fixture.Select("SELECT DATE '"+tc.input+"' FROM d", []string{"date"}, []string{"DATE"}, [][]any{{value}})
					s.Prepared = prepared
					run(s)
					// Each isolated destination supplies contextual type for both text
					// constants and execution-owned wire parameters.
					run(fixture.Exec("CREATE TABLE inputs(v DATE)", 0))
					s = fixture.Exec("INSERT INTO inputs VALUES($1)", 1, tc.input)
					s.Prepared = prepared
					run(s)
					s = fixture.Exec("INSERT INTO inputs VALUES('"+tc.input+"')", 1)
					s.Prepared = prepared
					run(s)
					run(fixture.Select("SELECT v FROM inputs", []string{"v"}, []string{"DATE"}, [][]any{{value}, {value}}))
					run(fixture.Exec("DROP TABLE inputs", 0))
				}
			}
			run(fixture.Exec(`CREATE TABLE date(date "date")`, 0))
			run(fixture.Exec("INSERT INTO date VALUES('1999-01-08')", 1))
			canonical := fixture.DateExpected("1999-01-08")
			for _, prepared := range []bool{false, true} {
				s := fixture.Select(`SELECT "date" '1999-01-08' FROM date`, []string{"date"}, []string{"DATE"}, [][]any{{canonical}})
				s.Prepared = prepared
				run(s)
				s = fixture.Select("SELECT date FROM date", []string{"date"}, []string{"DATE"}, [][]any{{canonical}})
				s.Prepared = prepared
				run(s)
			}
		})
	}
}

func TestReferenceDateRepeatedSeparatorsContextualAndBound(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			run := func(s fixture.Step) { fixture.DateRunStep(t, p.Ctx, b.DB, b.Recorder, s) }
			run(fixture.Exec("CREATE TABLE d(v DATE)", 0))
			for _, prepared := range []bool{false, true} {
				for _, query := range []string{"INSERT INTO d VALUES('2001--01-01')", "INSERT INTO d VALUES($1)"} {
					var args []any
					if query == "INSERT INTO d VALUES($1)" {
						args = []any{"2001--01-01"}
					}
					s := fixture.Exec(query, 1, args...)
					s.Prepared = prepared
					run(s)
				}
			}
			value := fixture.DateExpected("2001-01-01")
			run(fixture.Select("SELECT v FROM d WHERE v='2001--01-01'", []string{"v"}, []string{"DATE"}, [][]any{{value}, {value}, {value}, {value}}))
		})
	}
}
