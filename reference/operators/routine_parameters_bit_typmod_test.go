package reference_test

import (
	"database/sql"
	"reflect"
	"testing"

	"stuntgres/reference/fixture"
)

const routineBitIsSet = "CREATE FUNCTION is_set(v bit(8)) RETURNS boolean LANGUAGE SQL IMMUTABLE AS $$SELECT get_bit(v,0)=1$$"

func TestReferenceRoutineParametersBitTypmodCalls(t *testing.T) {
	parametersScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(routineBitIsSet, 0))
		t.Run("cast", func(t *testing.T) {
			s := fixture.Select("SELECT is_set(B'10000000'::bit(8)) AS yes, is_set(B'00000000'::bit(8)) AS no",
				[]string{"yes", "no"}, []string{"BOOL", "BOOL"}, [][]any{{true, false}})
			s.CheckMetadata = fixture.AccessRoleMetadata(b, false)
			fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
			routineBitTypmodHeld(t, p, b, c, "SELECT is_set($1::bit(8)) AS v", "10000000", "00000000")
			parametersError(t, p, c, "CREATE FUNCTION is_set(v bit) RETURNS boolean LANGUAGE SQL IMMUTABLE AS $$SELECT false$$",
				false, "42723", `function "is_set" already exists with same argument types`, "", "")
			fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
		})
		t.Run("column", func(t *testing.T) {
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			run(fixture.Exec("CREATE TABLE routine_bit(id integer, bits bit(8))", 0))
			run(fixture.Exec("INSERT INTO routine_bit VALUES (1,B'10000000'),(2,B'00000000')", 2))
			s := fixture.Select("SELECT id,bits,is_set(bits) AS v FROM routine_bit ORDER BY id",
				[]string{"id", "bits", "v"}, []string{"INT4", "BIT", "BOOL"}, [][]any{
					{int64(1), "10000000", true}, {int64(2), "00000000", false},
				})
			s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
				t.Helper()
				cols, err := rows.ColumnTypes()
				if err != nil {
					t.Fatal(err)
				}
				bits := cols[1]
				if n, ok := bits.Length(); n != 8 || !ok {
					t.Fatalf("bits Length %d/%t, want 8/true", n, ok)
				}
				if bits.ScanType() != reflect.TypeFor[string]() || cols[2].ScanType() != reflect.TypeFor[bool]() {
					t.Fatalf("bits/v ScanType %v/%v, want string/bool", bits.ScanType(), cols[2].ScanType())
				}
			}
			run(s)
			routineBitTypmodHeld(t, p, b, c, "SELECT is_set(bits) AS v FROM routine_bit WHERE id=$1", 1, 2)

			run(fixture.Exec("CREATE FUNCTION bit_width(v bit(8)) RETURNS integer LANGUAGE SQL IMMUTABLE AS $$SELECT bit_length(v)$$", 0))
			parametersValue(t, p, b, c, "SELECT bit_width(B'10'::bit(8)) AS v", "v", "INT4", int64(8))
			parametersValue(t, p, b, c, "SELECT bit_width(B'10'::bit(2)) AS v", "v", "INT4", int64(2))
			parametersError(t, p, c, "INSERT INTO routine_bit VALUES (3,B'10')", false,
				"22026", "bit string length 2 does not match type bit(8)", "", "")
			run(fixture.Select("SELECT id,bit_width(bits) AS width FROM routine_bit ORDER BY id",
				[]string{"id", "width"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(8)}, {int64(2), int64(8)}}))
		})
	})
}

func routineBitTypmodHeld(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, q string, on, off any) {
	t.Helper()
	stmt, err := c.PrepareContext(p.Ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := stmt.Close(); err != nil {
			t.Errorf("statement close: %v", err)
		}
	}()
	held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: q}
	metadata := fixture.AccessRoleMetadata(b, false)
	for _, tc := range []struct {
		arg  any
		want bool
	}{{on, true}, {off, false}, {on, true}} {
		s := fixture.Select(q, []string{"v"}, []string{"BOOL"}, [][]any{{tc.want}}, tc.arg)
		s.CheckMetadata = metadata
		fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
	}
}

func TestReferenceRoutineParametersBitTypmodPredicate(t *testing.T) {
	parametersScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
		run(fixture.Exec(routineBitIsSet, 0))
		run(fixture.Exec("CREATE TABLE routine_bit(id integer, k integer, bits bit(8))", 0))
		run(fixture.Exec("INSERT INTO routine_bit VALUES (1,1,B'10000000'),(2,1,B'00000000')", 2))
		run(fixture.Exec("CREATE UNIQUE INDEX routine_bit_unique ON routine_bit (k) WHERE is_set(bits)", 0))

		dup := fixture.UniqueReferenceDuplicate("routine_bit", "routine_bit_unique", "Key (k)=(1) already exists.")
		reject := func(q string) {
			s := fixture.ErrorDiagnostic(q, dup)
			s.ErrorStage = "execute"
			run(s)
			run(fixture.Prepared(s))
		}
		run(fixture.Exec("INSERT INTO routine_bit VALUES (3,1,B'00000000')", 1))
		reject("INSERT INTO routine_bit VALUES (4,1,B'10000000')")
		rows := [][]any{{int64(1), int64(1), "10000000"}, {int64(2), int64(1), "00000000"}, {int64(3), int64(1), "00000000"}}
		check := func(c *sql.Conn, b fixture.Backend) {
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select("SELECT id,k,bits FROM routine_bit ORDER BY id",
				[]string{"id", "k", "bits"}, []string{"INT4", "INT4", "BIT"}, rows))
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.PartialIndexIDs("SELECT id FROM routine_bit WHERE is_set(bits) ORDER BY id", 1))
		}
		check(c, b)
		if !b.PG {
			parametersNativeReplayRound(t, p, b, c, check)
			run(fixture.Exec("INSERT INTO routine_bit VALUES (5,1,B'00000000')", 1))
			reject("INSERT INTO routine_bit VALUES (6,1,B'10000000')")
			rows = append(rows, []any{int64(5), int64(1), "00000000"})
			check(c, b)
		}
	})
}
