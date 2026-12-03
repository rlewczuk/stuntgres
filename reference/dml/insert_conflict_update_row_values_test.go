package reference_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"stuntgres/pgserver"
	"stuntgres/reference/fixture"
)

const (
	insertConflictRowCreate = "CREATE TABLE t(id int PRIMARY KEY,a int,b int)"
	insertConflictRowSeed   = "INSERT INTO t VALUES(1,10,20)"
	insertConflictRowSQL    = "INSERT INTO t VALUES(1,7,8) ON CONFLICT(id) DO UPDATE SET (a,b)=(t.b,excluded.a)"
)

func runInsertConflictRowSteps(t *testing.T, p *fixture.Pair, b fixture.Backend, setup []fixture.Step, heldSQL string, steps ...fixture.Step) {
	t.Helper()
	conn, err := b.DB.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// The backend fixture is shared by the route subtests; give each fresh tables.
	defer func() {
		if _, err := conn.ExecContext(p.Ctx, "DROP TABLE IF EXISTS t,src"); err != nil {
			t.Errorf("drop route tables: %v", err)
		}
	}()
	for _, s := range setup {
		fixture.RunStep(t, p.Ctx, conn, b.Recorder, s)
	}
	var executor fixture.Executor = conn
	if heldSQL != "" {
		stmt, err := conn.PrepareContext(p.Ctx, heldSQL)
		if err != nil {
			t.Fatal(err)
		}
		defer stmt.Close()
		executor = fixture.HeldStatement{Executor: conn, Statement: stmt, SQL: heldSQL}
	}
	for _, s := range steps {
		fixture.RunStep(t, p.Ctx, executor, b.Recorder, s)
	}
}

func TestReferenceInsertConflictUpdateRowValues(t *testing.T) {
	insertConflictScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		setup := []fixture.Step{fixture.Exec(insertConflictRowCreate, 0), fixture.Exec(insertConflictRowSeed, 1)}
		firstValues := updateRowSnapshot([][]any{{int64(1), int64(20), int64(7)}})
		t.Run("values_direct", func(t *testing.T) {
			runInsertConflictRowSteps(t, p, b, setup, "", fixture.Exec(insertConflictRowSQL, 1), firstValues)
		})
		t.Run("values_held", func(t *testing.T) {
			q := "INSERT INTO t VALUES(1,$1,$2) ON CONFLICT(id) DO UPDATE SET (a,b)=(t.b,excluded.a)"
			runInsertConflictRowSteps(t, p, b, setup, q,
				fixture.Exec(q, 1, int64(7), int64(8)), firstValues,
				fixture.Exec(q, 1, int64(30), int64(9)), updateRowSnapshot([][]any{{int64(1), int64(7), int64(30)}}))
		})

		selectSetup := []fixture.Step{setup[0], setup[1], fixture.Exec("CREATE TABLE src(id int,a int,b int)", 0), fixture.Exec("INSERT INTO src VALUES(1,7,8),(2,30,40)", 2)}
		q := "INSERT INTO t SELECT id,a,b FROM src WHERE src.id=$1 ON CONFLICT(id) DO UPDATE SET (a,b)=($2,excluded.a+t.a)"
		selectSteps := []fixture.Step{
			fixture.Exec(q, 1, int64(1), int64(33)), updateRowSnapshot([][]any{{int64(1), int64(33), int64(17)}}),
			fixture.Exec(q, 1, int64(1), int64(44)), updateRowSnapshot([][]any{{int64(1), int64(44), int64(40)}}),
			fixture.Exec(q, 1, int64(2), int64(55)), updateRowSnapshot([][]any{{int64(1), int64(44), int64(40)}, {int64(2), int64(30), int64(40)}}),
		}
		t.Run("select_direct", func(t *testing.T) {
			runInsertConflictRowSteps(t, p, b, selectSetup, "", selectSteps[:2]...)
		})
		t.Run("select_held", func(t *testing.T) {
			runInsertConflictRowSteps(t, p, b, selectSetup, q, selectSteps...)
		})
		t.Run("mixed_scalar_row", func(t *testing.T) {
			setup := []fixture.Step{fixture.Exec("CREATE TABLE t(id int PRIMARY KEY,a int,b int,p int)", 0), fixture.Exec("INSERT INTO t VALUES(1,10,20,30)", 1)}
			runInsertConflictRowSteps(t, p, b, setup, "",
				fixture.Exec("INSERT INTO t VALUES(1,7,8,9),(2,70,80,90) ON CONFLICT(id) DO UPDATE SET p=t.a+excluded.p,(a,b)=ROW(t.p,t.a+excluded.b)", 2),
				fixture.Select("SELECT id,a,b,p FROM t ORDER BY id", []string{"id", "a", "b", "p"}, []string{"INT4", "INT4", "INT4", "INT4"},
					[][]any{{int64(1), int64(30), int64(18), int64(19)}, {int64(2), int64(70), int64(80), int64(90)}}))
		})
	})
}

func TestReferenceInsertConflictUpdateRowDiagnostics(t *testing.T) {
	insertConflictScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		setup := []fixture.Step{fixture.Exec(insertConflictRowCreate, 0), fixture.Exec(insertConflictRowSeed, 1)}
		unchanged := updateRowSnapshot([][]any{{int64(1), int64(10), int64(20)}})
		const prefix = "INSERT INTO t VALUES(2,70,80),(1,7,8) ON CONFLICT(id) DO UPDATE SET "
		for _, tc := range []struct{ name, set, origin string }{
			{"too_few", "(a,b)=ROW(9)", "ROW(9)"},
			{"too_many", "(a,b)=(11,22,33)", "(11,22,33)"},
			{"duplicate_in_tuple", "(a,a)=(1,2)", ""},
			{"duplicate_with_scalar", "(a,b)=(t.b,excluded.a), a=excluded.b", ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				q := prefix + tc.set
				d := fixture.Diagnostic{Code: "42601", Message: `multiple assignments to same column "a"`}
				if tc.origin != "" {
					d.Message = "number of columns does not match number of values"
					d.Position = updateRowPosition(q, tc.origin)
				}
				direct := fixture.ImplicitError(q, d)
				direct.ErrorStage = "execute"
				prepared := fixture.Prepared(direct)
				prepared.ErrorStage = "prepare"
				t.Run("direct", func(t *testing.T) {
					runInsertConflictRowSteps(t, p, b, setup, "", direct, unchanged)
				})
				t.Run("prepare", func(t *testing.T) {
					runInsertConflictRowSteps(t, p, b, setup, "", prepared, unchanged)
				})
			})
		}

		runtimeSetup := []fixture.Step{setup[0], fixture.Exec("INSERT INTO t VALUES(1,10,20),(3,30,40)", 2)}
		q := "INSERT INTO t VALUES(2,2,2),(1,5,9),(3,$1,9) ON CONFLICT(id) DO UPDATE SET (a,b)=(t.b,10/excluded.a)"
		failure := fixture.ImplicitError(q, fixture.Diagnostic{Code: "22012", Message: "division by zero"}, int64(0))
		failure.ErrorStage = "execute"
		rolledBack := updateRowSnapshot([][]any{{int64(1), int64(10), int64(20)}, {int64(3), int64(30), int64(40)}})
		t.Run("runtime_direct", func(t *testing.T) {
			runInsertConflictRowSteps(t, p, b, runtimeSetup, "", failure, rolledBack)
		})
		t.Run("runtime_held", func(t *testing.T) {
			runInsertConflictRowSteps(t, p, b, runtimeSetup, q, failure, rolledBack, fixture.Exec(q, 3, int64(2)),
				updateRowSnapshot([][]any{{int64(1), int64(20), int64(2)}, {int64(2), int64(2), int64(2)}, {int64(3), int64(40), int64(5)}}))
		})
	})
}

func TestReferenceInsertConflictUpdateRowCommandTag(t *testing.T) {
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
			read(insertConflictRowCreate)
			read(insertConflictRowSeed)
			result := read(insertConflictRowSQL)
			if tag := result.CommandTag.String(); tag != "INSERT 0 1" || len(result.FieldDescriptions) != 0 || len(result.Rows) != 0 {
				t.Fatalf("want INSERT 0 1 and no columns or rows, got tag %q, columns %+v, rows %q", tag, result.FieldDescriptions, result.Rows)
			}
			rows := read("SELECT id,a,b FROM t ORDER BY id").Rows
			if want := [][][]byte{{[]byte("1"), []byte("20"), []byte("7")}}; !reflect.DeepEqual(rows, want) {
				t.Fatalf("rows got %q want %q", rows, want)
			}
		})
	}
}
