package reference_test

import (
	"database/sql"
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferenceBitGroupingFeatureSmoke(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, backend := range p.Backends() {
		t.Run(backend.Name, func(t *testing.T) {
			for _, s := range []fixture.Step{
				fixture.Exec("CREATE TABLE bg_fixed(id integer, unique_states bit(8))", 0),
				fixture.Exec("INSERT INTO bg_fixed VALUES (1,B'00000001'),(2,NULL)", 2),
				fixture.Exec("CREATE TABLE bg_bits(id integer, v varbit(8))", 0),
				fixture.Exec("INSERT INTO bg_bits VALUES (1,B'01'),(2,B'01'),(3,B'1'),(4,B''),(5,NULL),(6,B'10'),(7,NULL)", 7),
			} {
				fixture.RunStep(t, p.Ctx, backend.DB, backend.Recorder, s)
			}

			withBitLength := func(s fixture.Step, wantLength int64) fixture.Step {
				wantName, wantType := s.Columns[0], s.Types[0]
				s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
					t.Helper()
					columns, err := rows.ColumnTypes()
					if err != nil {
						t.Fatal(err)
					}
					column := columns[0]
					length, known := column.Length()
					if column.Name() != wantName || column.DatabaseTypeName() != wantType || !known || length != wantLength {
						t.Fatalf("%s: first column got %q %s length (%d,%t), want %q %s length (%d,true)",
							s.Query, column.Name(), column.DatabaseTypeName(), length, known, wantName, wantType, wantLength)
					}
				}
				return s
			}

			const fixedArm = "SELECT unique_states FROM bg_fixed WHERE id <= $1"
			union := withBitLength(querySetOpsBag(fixedArm+" UNION "+fixedArm, "unique_states", "BIT", [][]any{{"00000001"}, {nil}}), 8)
			union.Args = []any{2}
			unionAll := withBitLength(querySetOpsBag(fixedArm+" UNION ALL "+fixedArm, "unique_states", "BIT", [][]any{{"00000001"}, {"00000001"}, {nil}, {nil}}), 8)
			unionAll.Args = []any{2}
			distinct := withBitLength(querySetOpsBag("SELECT DISTINCT v FROM bg_bits WHERE id <= $1", "v", "VARBIT", [][]any{{"01"}, {"1"}, {""}, {nil}}), 8)
			distinct.Args = []any{5}
			// The values 1 and 10 have the same padded byte but different bit lengths.
			grouped := withBitLength(fixture.Select("SELECT v, count(*) AS n FROM bg_bits GROUP BY v", []string{"v", "n"}, []string{"VARBIT", "INT8"},
				[][]any{{"01", int64(2)}, {"1", int64(1)}, {"10", int64(1)}, {"", int64(1)}, {nil, int64(2)}}), 8)
			grouped.Bag = true
			common := withBitLength(querySetOpsBag("SELECT B'10'::varbit(8) AS v UNION SELECT B'10'::bit(2)", "v", "VARBIT", [][]any{{"10"}}), -1)
			scalar := querySetOpsBag("SELECT unique_states = B'00000001' AS same FROM bg_fixed WHERE id=1", "same", "BOOL", [][]any{{true}})
			for _, s := range []fixture.Step{union, unionAll, distinct, grouped, common, scalar} {
				querySetOpsRoutes(t, p, backend, s)
			}

			type execution struct {
				arg  int
				rows [][]any
			}
			runHeld := func(s fixture.Step, executions ...execution) {
				held := fixture.ViewHold(t, p, backend, s.Query)
				for _, run := range executions {
					s.Args, s.Rows = []any{run.arg}, run.rows
					fixture.RunStep(t, p.Ctx, held, backend.Recorder, s)
				}
			}
			runHeld(union,
				execution{2, union.Rows},
				execution{1, [][]any{{"00000001"}}},
				execution{0, nil},
				execution{2, union.Rows},
			)
			runHeld(distinct,
				execution{5, distinct.Rows},
				execution{2, [][]any{{"01"}}},
				execution{5, distinct.Rows},
			)
		})
	}
}
