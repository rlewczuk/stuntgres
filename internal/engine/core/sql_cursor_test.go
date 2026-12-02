package core_test

import (
	"context"
	"database/sql/driver"
	"errors"
	"reflect"
	"testing"
	"time"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func cursorUnitExecute(t *testing.T, s *session.Session, ctx context.Context, q string) (core.Result, error) {
	t.Helper()
	op, err := s.Acquire(ctx)
	if err != nil {
		return core.Result{}, err
	}
	defer op.Done()
	return core.EngineOf(s).Execute(op, enginetest.Statement(t, q), 0, nil)
}
func cursorUnitError(t *testing.T, s *session.Session, q, code, message string) {
	t.Helper()
	result, err := cursorUnitExecute(t, s, context.Background(), q)
	var diagnostic *sqlstate.Error
	if !errors.As(err, &diagnostic) || diagnostic.Code != code || diagnostic.Message != message || result.Rows != nil || result.Count != 0 {
		t.Fatalf("%s: result=%+v diagnostic=%+v error=%v", q, result, diagnostic, err)
	}
}
func cursorUnitBatch(t *testing.T, s *session.Session, q string, want [][]driver.Value) core.Result {
	t.Helper()
	result := enginetest.SessionSQL(t, s, q)
	if result.Count != int64(len(want)) || !reflect.DeepEqual(enginetest.Tuples(result), want) {
		t.Fatalf("%s: count=%d rows=%v want=%v", q, result.Count, enginetest.Tuples(result), want)
	}
	rows := result.Rows.(*exec.FinalRows)
	if rows.Source != nil || rows.Anonymous != nil {
		t.Fatal("FETCH batch borrows source rows")
	}
	return result
}
func cursorUnitSetup(t *testing.T) *session.Session {
	t.Helper()
	s := enginetest.StartSession(t, engine.New(), nil)
	enginetest.SessionSQL(t, s, "CREATE TABLE unit_rows(i INT NOT NULL)")
	enginetest.SessionSQL(t, s, "INSERT INTO unit_rows VALUES(1),(2),(3)")
	enginetest.SessionSQL(t, s, "BEGIN")
	return s
}
func TestSQLCursorDetachedBatchesAndLifetime(t *testing.T) {
	s := cursorUnitSetup(t)
	declaration := enginetest.SessionSQL(t, s, "DECLARE c NO SCROLL CURSOR WITHOUT HOLD FOR SELECT i FROM unit_rows ORDER BY i")
	if declaration.Rows != nil || declaration.Count != 0 {
		t.Fatal(declaration)
	}
	cursor := core.PayloadOf(s).Cursors.Entries["c"]
	pin, cell := cursor.Source.View, core.CursorAuthority(cursor)
	if core.CursorQueryStage(cursor) != nil || cell.Host != nil || cell.Expression != nil || pin.Load() == nil {
		t.Fatal("DECLARE opens demand or loses capture")
	}
	first := cursorUnitBatch(t, s, "FETCH 1 FROM c", [][]driver.Value{{int64(1)}})
	cursorUnitBatch(t, s, "FETCH 1 IN c", [][]driver.Value{{int64(2)}})
	if cell.Host != nil || cell.Expression == nil {
		t.Fatal("FETCH retains admission or misses first demand")
	}
	cursorUnitBatch(t, s, "FETCH ALL FROM c", [][]driver.Value{{int64(3)}})
	empty := cursorUnitBatch(t, s, "FETCH ALL FROM c", [][]driver.Value{})
	if !reflect.DeepEqual(first.Rows.Schema(), empty.Rows.Schema()) {
		t.Fatal("EOF loses metadata")
	}
	cursorUnitBatch(t, s, "FETCH ALL FROM c", [][]driver.Value{})
	enginetest.SessionSQL(t, s, "CLOSE c")
	if pin.Load() != nil || cell.Host != nil || cell.Expression != nil {
		t.Fatal("SQL close leaks retained execution")
	}
	enginetest.SessionSQL(t, s, "COMMIT")
	// A detached batch is independent even of the physical session lifetime.
	s.RequestEnd(session.CleanClose)
	if err := s.WaitEnd(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(enginetest.Tuples(first), [][]driver.Value{{int64(1)}}) {
		t.Fatal("end mutates detached batch")
	}
	if err := core.PayloadOf(s).Cursors.EndSession(s.Token(), session.CleanClose); err != nil {
		t.Fatal(err)
	}
}

func TestSQLCursorAbortedDescriptorLifetime(t *testing.T) {
	for _, terminal := range []string{"rollback", "protocolClose", "sessionEnd"} {
		t.Run(terminal, func(t *testing.T) {
			s := cursorUnitSetup(t)
			enginetest.SessionSQL(t, s, "DECLARE active SCROLL CURSOR FOR SELECT i FROM unit_rows ORDER BY i")
			enginetest.SessionSQL(t, s, "DECLARE dormant NO SCROLL CURSOR FOR SELECT i FROM unit_rows ORDER BY i")
			cursorUnitBatch(t, s, "FETCH 1 FROM active", [][]driver.Value{{int64(1)}})
			registry := core.PayloadOf(s).Cursors
			active, dormant := registry.Entries["active"], registry.Entries["dormant"]
			if core.CursorQueryStage(active) == nil || core.CursorQueryStage(dormant) != nil || active.Place != exec.CursorOn || active.OrdinalPosition != 1 || active.AtEnd {
				t.Fatal("test needs a partially consumed live stage and an undemanded producer")
			}

			var checks []func(bool)
			for _, name := range []string{"active", "dormant"} {
				cursor := registry.Entries[name]
				if cursor.Source == nil || cursor.Source.View == nil || core.CursorAuthority(cursor) == nil {
					t.Fatalf("%s has no captured producer ownership", name)
				}
				pin, authority := cursor.Source.View, core.CursorAuthority(cursor)
				schema := core.CursorSchema(cursor)
				if len(schema) == 0 || pin.Load() == nil {
					t.Fatalf("%s has no live source or immutable descriptor", name)
				}
				backing := &schema[0]
				savedSchema := append(schema[:0:0], schema...)
				shape := core.CursorRecordShape(cursor)
				checks = append(checks, func(terminal bool) {
					t.Helper()
					gotSchema := core.CursorSchema(cursor)
					if terminal {
						if registry.Entries[name] != nil || gotSchema != nil || core.CursorRecordShape(cursor) != nil {
							t.Fatalf("%s terminal cleanup retained identity or descriptor", name)
						}
					} else {
						if registry.Entries[name] != cursor {
							t.Fatalf("%s aborted transaction lost exact registry identity", name)
						}
						if len(gotSchema) == 0 || &gotSchema[0] != backing || !reflect.DeepEqual(gotSchema, savedSchema) || core.CursorRecordShape(cursor) != shape {
							t.Fatalf("%s aborted transaction changed descriptor backing or content", name)
						}
					}
					state := core.CursorState(cursor)
					if cursor.Place != exec.CursorFailed || core.CursorPinned(cursor) || cursor.Source != nil || core.CursorQueryStage(cursor) != nil || core.CursorRoot(cursor) != nil || cursor.CurrentSource != nil || cursor.CurrentIndex != 0 ||
						state.Source != nil || len(state.Parameters) != 0 || core.CursorForeignHolder(cursor) != nil || len(core.CursorLeaves(cursor)) != 0 || core.CursorLocks(cursor) != nil ||
						len(core.CursorValues(cursor)) != 0 || core.CursorCount(cursor) != 0 || core.CursorStoreOffset(cursor) != 0 || len(core.CursorRLSPrograms(cursor)) != 0 {
						t.Fatalf("%s retained failed producer runtime ownership", name)
					}
					if pin.Load() != nil || authority.Host != nil || authority.Expression != nil || core.CursorAuthority(cursor) != authority {
						t.Fatalf("%s retained source pin or authority after failure", name)
					}
				})
			}
			check := func(terminal bool) {
				t.Helper()
				for _, check := range checks {
					check(terminal)
				}
			}

			cursorUnitError(t, s, "SELECT missing_column", "42703", `column "missing_column" does not exist`)
			check(false)
			cursorUnitError(t, s, "SELECT 1", "25P02", "current transaction is aborted, commands ignored until end of transaction block")
			check(false)

			switch terminal {
			case "rollback":
				enginetest.SessionSQL(t, s, "ROLLBACK")
			case "protocolClose":
				cycle := s.NewProtocolCycle()
				for _, name := range []string{"active", "dormant"} {
					op, _, err := s.AcquireCommand(context.Background())
					if err != nil {
						t.Fatal(err)
					}
					scope, err := core.EngineOf(s).StartProtocolCommand(op, cycle)
					if err != nil {
						op.Done()
						t.Fatal(err)
					}
					err = scope.Finish(scope.CloseProtocolPortal(name))
					op.Done()
					if err != nil {
						t.Fatal(err)
					}
				}
				op, _, err := s.AcquireCommand(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				err = core.EngineOf(s).SyncProtocolCycle(op, cycle)
				op.Done()
				if err != nil {
					t.Fatal(err)
				}
			case "sessionEnd":
				s.RequestEnd(session.CleanClose)
				if err := s.WaitEnd(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			check(true)
			if len(registry.Entries) != 0 {
				t.Fatal("terminal cleanup retained cursor entries")
			}
			if terminal == "protocolClose" {
				enginetest.SessionSQL(t, s, "ROLLBACK")
				check(true)
			}
		})
	}
}

func TestSQLCursorZeroWidthAndForwardStates(t *testing.T) {
	s := cursorUnitSetup(t)
	enginetest.SessionSQL(t, s, "DECLARE c NO SCROLL CURSOR FOR SELECT FROM unit_rows")
	cursor := core.PayloadOf(s).Cursors.Entries["c"]
	cursorUnitBatch(t, s, "FETCH FORWARD 0 FROM c", [][]driver.Value{})
	if core.CursorQueryStage(cursor) != nil || cursor.Place != exec.CursorBefore {
		t.Fatal("zero starts demand")
	}
	cursorUnitBatch(t, s, "FETCH 1 FROM c", [][]driver.Value{{}})
	if cursor.Place != exec.CursorOn {
		t.Fatal("exact limit performs lookahead")
	}
	enginetest.SessionSQL(t, s, "SAVEPOINT recover")
	result, err := cursorUnitExecute(t, s, context.Background(), "FETCH FORWARD 0 FROM c")
	var diagnostic *sqlstate.Error
	if !errors.As(err, &diagnostic) || diagnostic.Code != "55000" || diagnostic.Message != "cursor can only scan forward" || diagnostic.Hint != "Declare it with SCROLL option to enable backward scan." || result.Rows != nil {
		t.Fatal(result, err)
	}
	enginetest.SessionSQL(t, s, "ROLLBACK TO recover")
	cursorUnitError(t, s, "FETCH ALL FROM c", "55000", "portal \"c\" cannot be run")
	enginetest.SessionSQL(t, s, "ROLLBACK TO recover")
	enginetest.SessionSQL(t, s, "CLOSE c")
	enginetest.SessionSQL(t, s, "DECLARE c NO SCROLL CURSOR FOR SELECT FROM unit_rows")
	cursorUnitBatch(t, s, "FETCH FORWARD 2147483647 FROM c", [][]driver.Value{{}, {}, {}})
	cursorUnitBatch(t, s, "FETCH FORWARD 0 FROM c", [][]driver.Value{})
	enginetest.SessionSQL(t, s, "CLOSE ALL")
	enginetest.SessionSQL(t, s, "CLOSE ALL")
	cursorUnitError(t, s, "FETCH BACKWARD 1 FROM missing", "34000", "cursor \"missing\" does not exist")
}
func TestSQLCursorSavepointOrdinalAndStaleIncarnation(t *testing.T) {
	s := cursorUnitSetup(t)
	enginetest.SessionSQL(t, s, "DECLARE parent NO SCROLL CURSOR FOR SELECT i FROM unit_rows ORDER BY i")
	enginetest.SessionSQL(t, s, "SAVEPOINT mark")
	cursorUnitBatch(t, s, "FETCH 1 FROM parent", [][]driver.Value{{int64(1)}})
	enginetest.SessionSQL(t, s, "DECLARE child NO SCROLL CURSOR FOR SELECT 9")
	enginetest.SessionSQL(t, s, "ROLLBACK TO mark")
	cursorUnitBatch(t, s, "FETCH 1 FROM parent", [][]driver.Value{{int64(2)}})
	cursorUnitError(t, s, "FETCH ALL FROM child", "34000", "cursor \"child\" does not exist")
	enginetest.SessionSQL(t, s, "ROLLBACK TO mark")
	enginetest.SessionSQL(t, s, "CLOSE parent")
	enginetest.SessionSQL(t, s, "ROLLBACK TO mark")
	if core.PayloadOf(s).Cursors.Entries["parent"] != nil {
		t.Fatal("rollback resurrects CLOSE")
	}
	old := s.Transactions.Ref
	enginetest.SessionSQL(t, s, "COMMIT")
	enginetest.SessionSQL(t, s, "BEGIN")
	enginetest.SessionSQL(t, s, "DECLARE parent NO SCROLL CURSOR FOR SELECT 4")
	op, err := s.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	_, err = core.EngineOf(s).Rollback(op, old)
	op.Done()
	if err == nil || core.PayloadOf(s).Cursors.Entries["parent"] == nil {
		t.Fatal("stale Tx closes new cursor", err)
	}
	cursorUnitBatch(t, s, "FETCH ALL FROM parent", [][]driver.Value{{int64(4)}})
}
func TestSQLCursorNoLookaheadAndFailedBatch(t *testing.T) {
	s := cursorUnitSetup(t)
	enginetest.SessionSQL(t, s, "DECLARE c NO SCROLL CURSOR FOR SELECT i FROM unit_rows ORDER BY i")
	cursor := core.PayloadOf(s).Cursors.Entries["c"]
	original := core.CursorRoot(cursor).Expressions[0]
	draws := 0
	sentinel := errors.New("cursor projected failure")
	core.CursorRoot(cursor).Expressions = []expr.Expr{enginetest.QueryProbe(original.ResultUsage(), func(c *exec.Context) (sqltype.Value, error) {
		draws++
		if draws == 3 {
			return sqltype.Value{}, sentinel
		}
		return original.Eval(c)
	})}
	first := cursorUnitBatch(t, s, "FETCH 1 FROM c", [][]driver.Value{{int64(1)}})
	if draws != 1 {
		t.Fatal("output lookahead", draws)
	}
	enginetest.SessionSQL(t, s, "SAVEPOINT recover")
	result, err := cursorUnitExecute(t, s, context.Background(), "FETCH ALL FROM c")
	if !errors.Is(err, sentinel) || result.Rows != nil || result.Count != 0 || draws != 3 || cursor.Place != exec.CursorFailed || cursor.Source != nil || core.CursorAuthority(cursor).Host != nil {
		t.Fatal(result, err, draws, cursor)
	}
	enginetest.SessionSQL(t, s, "ROLLBACK TO recover")
	cursorUnitError(t, s, "FETCH ALL FROM c", "55000", "portal \"c\" cannot be run")
	if !reflect.DeepEqual(enginetest.Tuples(first), [][]driver.Value{{int64(1)}}) {
		t.Fatal("error mutates earlier batch")
	}
}

type cursorUnitContextKey struct{}

func TestSQLCursorNestedLiveAuthority(t *testing.T) {
	for _, route := range []string{"view", "union"} {
		t.Run(route, func(t *testing.T) {
			s := enginetest.StartSession(t, engine.New(), nil)
			enginetest.SessionSQL(t, s, "CREATE TABLE unit_rows(i INT)")
			enginetest.SessionSQL(t, s, "INSERT INTO unit_rows VALUES(1),(2)")
			enginetest.SessionSQL(t, s, "CREATE SEQUENCE unit_sequence START 10")
			enginetest.SessionSQL(t, s, "CREATE VIEW unit_view AS SELECT i,nextval('unit_sequence') AS n FROM unit_rows")
			enginetest.SessionSQL(t, s, "BEGIN")
			sequenceState := func(value int64, called bool) {
				t.Helper()
				result := enginetest.SessionSQL(t, s, "SELECT last_value,is_called FROM unit_sequence")
				defer result.Rows.Close()
				want := [][]driver.Value{{value, called}}
				if result.Count != 1 || !reflect.DeepEqual(enginetest.Tuples(result), want) {
					t.Fatal("unexpected sequence demand", result.Count, enginetest.Tuples(result), want)
				}
			}
			query := "SELECT i,n FROM unit_view"
			if route == "union" {
				query = "SELECT 1 AS i,nextval('unit_sequence') AS n UNION ALL SELECT 2 AS i,nextval('unit_sequence') AS n"
			}
			sequenceState(10, false)
			enginetest.SessionSQL(t, s, "DECLARE c NO SCROLL CURSOR FOR "+query)
			cursor := core.PayloadOf(s).Cursors.Entries["c"]
			// Observe the expressions actually demanded by each consumer. Set
			// arms use their common-type expressions, not the project targets.
			var expressions []expr.Expr
			if route == "union" {
				expressions = core.CursorRoot(cursor).Child.(*plan.SetNode).RightExpressions
			} else {
				expressions = cursor.Source.Nested.Root.(*plan.ProjectNode).Expressions
			}
			original := expressions[1]
			expected, calls := "first", 0
			expressions[1] = enginetest.QueryProbe(original.ResultUsage(), func(c *exec.Context) (sqltype.Value, error) {
				scope := core.ScopeOf(c.LiveHost())
				if scope == nil || scope.Finished || scope.Op.Released || c.Context.Value(cursorUnitContextKey{}) != expected {
					t.Fatalf("nested %s borrows old admission: scope=%p context=%v expected=%s", route, scope, c.Context.Value(cursorUnitContextKey{}), expected)
				}
				calls++
				return original.Eval(c)
			})
			sequenceState(10, false)
			for i, phase := range []string{"first", "second"} {
				expected = phase
				result, err := cursorUnitExecute(t, s, context.WithValue(context.Background(), cursorUnitContextKey{}, phase), "FETCH 1 FROM c")
				if err != nil || result.Count != 1 || !reflect.DeepEqual(enginetest.Tuples(result), [][]driver.Value{{int64(i + 1), int64(10 + i)}}) {
					t.Fatal(result, err)
				}
				if core.CursorAuthority(cursor).Host != nil {
					t.Fatal("nested cell retained scope")
				}
				result.Rows.Close()
				// This nonblocking query draws exactly the demanded occurrence.
				sequenceState(int64(10+i), true)
				wantCalls := i + 1
				if route == "union" {
					wantCalls = i
				}
				if calls != wantCalls {
					t.Fatal("unexpected nested consumer demand", phase, calls, wantCalls)
				}
			}
			cursorUnitBatch(t, s, "FETCH ALL FROM c", [][]driver.Value{})
			sequenceState(11, true)
			enginetest.SessionSQL(t, s, "CLOSE c")
			sequenceState(11, true)
		})
	}
}
func TestSQLCursorCancellationClearsAuthority(t *testing.T) {
	s := cursorUnitSetup(t)
	enginetest.SessionSQL(t, s, "DECLARE c NO SCROLL CURSOR FOR SELECT i FROM unit_rows ORDER BY i")
	cursor := core.PayloadOf(s).Cursors.Entries["c"]
	cursorUnitBatch(t, s, "FETCH 1 FROM c", [][]driver.Value{{int64(1)}})
	enginetest.SessionSQL(t, s, "SAVEPOINT recover")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	original := core.CursorQueryStage(cursor).Expressions[0]
	core.CursorQueryStage(cursor).Expressions = []expr.Expr{enginetest.QueryProbe(original.ResultUsage(), func(c *exec.Context) (sqltype.Value, error) { cancel(); return original.Eval(c) })}
	result, err := cursorUnitExecute(t, s, ctx, "FETCH 1 FROM c")
	if !errors.Is(err, context.Canceled) || result.Rows != nil || result.Count != 0 || core.CursorAuthority(cursor).Host != nil || cursor.Source != nil || cursor.Place != exec.CursorFailed {
		t.Fatal(result, err, cursor)
	}
	enginetest.SessionSQL(t, s, "ROLLBACK TO recover")
	cursorUnitError(t, s, "FETCH ALL FROM c", "55000", "portal \"c\" cannot be run")
}
func TestSQLCursorQuietPreparedDescriptionAndCounter(t *testing.T) {
	s := cursorUnitSetup(t)
	op, err := s.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	description, err := core.EngineOf(s).Describe(op, enginetest.Statement(t, "DECLARE c NO SCROLL CURSOR FOR SELECT $1::INT AS i"))
	op.Done()
	if err != nil || description.Parameters.Count != 1 || len(description.Results) != 0 || len(core.PayloadOf(s).Cursors.Entries) != 0 {
		t.Fatal(description, err)
	}
	core.SetCursorsOrdinal(core.PayloadOf(s).Cursors, ^uint64(0))
	enginetest.SessionSQL(t, s, "SAVEPOINT recover")
	result, err := cursorUnitExecute(t, s, context.Background(), "DECLARE c NO SCROLL CURSOR FOR SELECT 1")
	if err == nil || result.Rows != nil || core.PayloadOf(s).Cursors.Entries["c"] != nil {
		t.Fatal("wrapped cursor ordinal", result, err)
	}
	enginetest.SessionSQL(t, s, "ROLLBACK TO recover")
}

func TestSQLCursorOwnedParametersAndDeclarationSnapshot(t *testing.T) {
	s := cursorUnitSetup(t)
	marker := []byte("before")
	op, err := s.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	result, err := enginetest.ExecuteFrame(core.EngineOf(s), op, enginetest.Statement(t, "DECLARE c NO SCROLL CURSOR FOR SELECT i,$1::TEXT AS marker FROM unit_rows ORDER BY i"), []driver.NamedValue{{Ordinal: 1, Value: marker}})
	op.Done()
	if err != nil || result.Count != 0 || result.Rows != nil {
		t.Fatal(result, err)
	}
	copy(marker, "after!")
	enginetest.SessionSQL(t, s, "UPDATE unit_rows SET i=99 WHERE i=1")
	enginetest.SessionSQL(t, s, "INSERT INTO unit_rows VALUES(4)")
	cursorUnitBatch(t, s, "FETCH ALL FROM c", [][]driver.Value{{int64(1), "before"}, {int64(2), "before"}, {int64(3), "before"}})
	enginetest.SessionSQL(t, s, "CLOSE c")
	enginetest.SessionSQL(t, s, "DECLARE c NO SCROLL CURSOR FOR SELECT i FROM unit_rows ORDER BY i")
	cursorUnitBatch(t, s, "FETCH ALL FROM c", [][]driver.Value{{int64(2)}, {int64(3)}, {int64(4)}, {int64(99)}})
}

func TestSQLCursorFirstDemandExpressionData(t *testing.T) {
	s := cursorUnitSetup(t)
	enginetest.SessionSQL(t, s, "DECLARE c NO SCROLL CURSOR FOR SELECT statement_timestamp() AS stamp FROM unit_rows")
	cursor := core.PayloadOf(s).Cursors.Entries["c"]
	cursorUnitBatch(t, s, "FETCH 0 FROM c", [][]driver.Value{})
	if core.CursorAuthority(cursor).Expression != nil || core.CursorQueryStage(cursor) != nil {
		t.Fatal("FETCH0 captures expression environment")
	}
	first := enginetest.SessionSQL(t, s, "FETCH 1 FROM c")
	snapshot := core.CursorAuthority(cursor).Expression
	if snapshot == nil || snapshot.StatementStart.IsZero() || core.CursorAuthority(cursor).Host != nil {
		t.Fatal("missing data-only first demand")
	}
	enginetest.SessionSQL(t, s, "SELECT statement_timestamp()")
	second := enginetest.SessionSQL(t, s, "FETCH 1 FROM c")
	if core.CursorAuthority(cursor).Expression != snapshot || !reflect.DeepEqual(first.Rows.(*exec.FinalRows).Values, second.Rows.(*exec.FinalRows).Values) {
		t.Fatal("second FETCH recaptures stable expression data")
	}
	enginetest.SessionSQL(t, s, "CLOSE c")
}

func TestSQLCursorForeignRegistryAndEmptyAuthority(t *testing.T) {
	s := cursorUnitSetup(t)
	enginetest.SessionSQL(t, s, "DECLARE c NO SCROLL CURSOR FOR SELECT i FROM unit_rows")
	cursor := core.PayloadOf(s).Cursors.Entries["c"]
	foreign := core.EngineOf(s).Catalog.Domain.Session(s.SessionToken.ID() + 1)
	if err := core.PayloadOf(s).Cursors.EndSession(foreign, session.CleanClose); err == nil || core.PayloadOf(s).Cursors.Entries["c"] != cursor {
		t.Fatal("foreign cleanup consumed cursor", err)
	}
	if cursor.Source.Host != nil || core.CursorAuthority(cursor).Host != nil {
		t.Fatal("finished declaration remains authoritative")
	}
	enginetest.SessionSQL(t, s, "CLOSE c")
}

func TestSQLCursorCompletedPublicationBoundary(t *testing.T) {
	// Cancellation here is deliberately after Execute's successful publication
	// preflight, not inside demand (covered by CancellationClearsAuthority).
	completed := func(t *testing.T, s *session.Session, query string) core.Result {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		op, err := s.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer op.Done()
		scope, err := core.EngineOf(s).StartStatement(op)
		if err != nil {
			t.Fatal(err)
		}
		defer scope.Finish(context.Canceled)
		result, err := scope.Execute(enginetest.Statement(t, query), 0, nil)
		if result.Rows != nil {
			t.Cleanup(func() { result.Rows.Close() })
		}
		if err != nil || !scope.Completed {
			t.Fatalf("%s did not reach completed boundary: result=%+v completed=%v error=%v", query, result, scope.Completed, err)
		}
		cancel()
		if !errors.Is(op.Ctx.Err(), context.Canceled) {
			t.Fatal("boundary context was not canceled")
		}
		if err := scope.Finish(nil); err != nil {
			t.Fatalf("%s: Finish retracts completed success: %v", query, err)
		}
		if err := scope.Finish(nil); err != nil {
			t.Fatalf("%s: repeated Finish changes success: %v", query, err)
		}
		if s.Transactions.State != session.TxActive {
			t.Fatalf("%s aborts completed explicit transaction: %v", query, s.Transactions.State)
		}
		return result
	}
	t.Run("move", func(t *testing.T) {
		s := cursorUnitSetup(t)
		enginetest.SessionSQL(t, s, "DECLARE c SCROLL CURSOR FOR SELECT i FROM unit_rows ORDER BY i")
		result := completed(t, s, "MOVE FORWARD 2 FROM c")
		c := core.PayloadOf(s).Cursors.Entries["c"]
		if result.Count != 2 || result.Rows != nil || core.CursorAuthority(c).Host != nil || c.Place != exec.CursorOn || c.CurrentSource == nil {
			t.Fatal("completed MOVE loses count, physical authority or quiet output", result, c)
		}
		cursorUnitBatch(t, s, "FETCH PRIOR FROM c", [][]driver.Value{{int64(1)}})
	})
	t.Run("fetch-older-than-savepoint", func(t *testing.T) {
		s := cursorUnitSetup(t)
		enginetest.SessionSQL(t, s, "DECLARE c NO SCROLL CURSOR FOR SELECT i FROM unit_rows ORDER BY i")
		cursor := core.PayloadOf(s).Cursors.Entries["c"]
		enginetest.SessionSQL(t, s, "SAVEPOINT recover")
		first := completed(t, s, "FETCH 1 FROM c")
		want := [][]driver.Value{{int64(1)}}
		if first.Count != 1 || !reflect.DeepEqual(enginetest.Tuples(first), want) {
			t.Fatalf("completed FETCH loses delivered row: count=%d rows=%v", first.Count, enginetest.Tuples(first))
		}
		rows := first.Rows.(*exec.FinalRows)
		if rows.Source != nil || rows.Anonymous != nil || core.CursorAuthority(cursor).Host != nil || cursor.Place != exec.CursorOn {
			t.Fatal("completed FETCH is not detached or retains admission", rows, cursor)
		}
		// An older cursor's motion survives recovery. Row 1 was successfully
		// delivered, so the next batch must start at 2, never replay or skip it.
		enginetest.SessionSQL(t, s, "ROLLBACK TO recover")
		if core.PayloadOf(s).Cursors.Entries["c"] != cursor {
			t.Fatal("recovery discards older completed cursor")
		}
		cursorUnitBatch(t, s, "FETCH 1 FROM c", [][]driver.Value{{int64(2)}})
		cursorUnitBatch(t, s, "FETCH ALL FROM c", [][]driver.Value{{int64(3)}})
		enginetest.SessionSQL(t, s, "CLOSE c")
		enginetest.SessionSQL(t, s, "COMMIT")
		if !reflect.DeepEqual(enginetest.Tuples(first), want) {
			t.Fatal("recovery/close/commit mutates delivered detached row")
		}
	})
	t.Run("declare", func(t *testing.T) {
		s := cursorUnitSetup(t)
		enginetest.SessionSQL(t, s, "SAVEPOINT recover")
		result := completed(t, s, "DECLARE c NO SCROLL CURSOR FOR SELECT i FROM unit_rows ORDER BY i")
		cursor := core.PayloadOf(s).Cursors.Entries["c"]
		if result.Count != 0 || result.Rows != nil || cursor == nil || core.CursorQueryStage(cursor) != nil || core.CursorAuthority(cursor).Host != nil {
			t.Fatal("completed DECLARE loses quiet installation", result, cursor)
		}
		cursorUnitBatch(t, s, "FETCH 1 FROM c", [][]driver.Value{{int64(1)}})
		enginetest.SessionSQL(t, s, "ROLLBACK TO recover")
		if core.PayloadOf(s).Cursors.Entries["c"] != nil {
			t.Fatal("rollback retains declaration newer than savepoint")
		}
		enginetest.SessionSQL(t, s, "COMMIT")
	})
	for _, query := range []string{"CLOSE c", "CLOSE ALL"} {
		t.Run(query, func(t *testing.T) {
			s := cursorUnitSetup(t)
			enginetest.SessionSQL(t, s, "DECLARE c NO SCROLL CURSOR FOR SELECT i FROM unit_rows ORDER BY i")
			cursor := core.PayloadOf(s).Cursors.Entries["c"]
			pin := cursor.Source.View
			enginetest.SessionSQL(t, s, "SAVEPOINT recover")
			result := completed(t, s, query)
			if result.Count != 0 || result.Rows != nil || core.PayloadOf(s).Cursors.Entries["c"] != nil || pin.Load() != nil || core.CursorAuthority(cursor).Host != nil {
				t.Fatal("completed CLOSE loses removal or leaks capture", result, cursor)
			}
			enginetest.SessionSQL(t, s, "ROLLBACK TO recover")
			if core.PayloadOf(s).Cursors.Entries["c"] != nil {
				t.Fatal("rollback resurrects completed CLOSE")
			}
			enginetest.SessionSQL(t, s, "COMMIT")
		})
	}
}

func TestSQLCursorMetadataInstall(t *testing.T) {
	s := enginetest.StartSession(t, engine.New(), nil)
	enginetest.SessionSQL(t, s, "CREATE TABLE metadata_failure(i INTEGER)")
	enginetest.SessionSQL(t, s, "INSERT INTO metadata_failure VALUES(2)")
	executeAt := func(query string, instant time.Time) {
		t.Helper()
		op, err := s.Acquire(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		defer op.Done()
		op.CommandStart = instant
		result, err := core.EngineOf(s).Execute(op, enginetest.Statement(t, query), 0, nil)
		if err != nil {
			t.Fatal(err)
		}
		if result.Rows != nil {
			if err := result.Rows.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
	birth := time.Date(2024, 4, 5, 6, 7, 8, 123456000, time.UTC)
	executeAt("BEGIN", birth)
	source := " /* retained */ DECLARE clocked NO SCROLL CURSOR WITH HOLD FOR SELECT 1 AS i"
	op, err := s.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	_, err = core.EngineOf(s).Describe(op, enginetest.Statement(t, source))
	op.Done()
	if err != nil || len(core.PayloadOf(s).Cursors.Entries) != 0 {
		t.Fatal("Describe installs declaration metadata", err)
	}
	declarationTime := birth.Add(time.Hour)
	executeAt(source, declarationTime)
	cursor := core.PayloadOf(s).Cursors.Entries["clocked"]
	check := func() {
		t.Helper()
		instant, err := core.CursorCreated(cursor).TimestampTime()
		if err != nil || !instant.Equal(declarationTime) || core.CursorStatement(cursor) != source || !core.CursorHold(cursor) || core.CursorScroll(cursor) {
			t.Fatalf("declaration metadata changed: source=%q instant=%v error=%v", core.CursorStatement(cursor), instant, err)
		}
	}
	check()
	executeAt("FETCH 1 FROM clocked", birth.Add(2*time.Hour))
	check()
	executeAt("COMMIT", birth.Add(3*time.Hour))
	if !core.CursorPromoted(cursor) || cursor.Source != nil || core.CursorRoot(cursor) != nil {
		t.Fatal("HOLD not promoted")
	}
	check()
	executeAt("BEGIN", birth.Add(4*time.Hour))
	executeAt("ROLLBACK", birth.Add(5*time.Hour))
	if core.PayloadOf(s).Cursors.Entries["clocked"] != cursor {
		t.Fatal("later transaction removed held metadata")
	}
	check()
	enginetest.SessionSQL(t, s, "CLOSE clocked")
	if len(core.PayloadOf(s).Cursors.Entries) != 0 {
		t.Fatal("CLOSE retains metadata")
	}

	// Producer failure releases execution but not registry metadata. Recovery
	// keeps the older declaration's stamp, until an actual CLOSE removes it.
	enginetest.SessionSQL(t, s, "BEGIN")
	executeAt("DECLARE failed NO SCROLL CURSOR FOR SELECT 10/(i-2) AS i FROM metadata_failure", declarationTime)
	failed := core.PayloadOf(s).Cursors.Entries["failed"]
	stamp := core.CursorCreated(failed)
	enginetest.SessionSQL(t, s, "SAVEPOINT recover")
	cursorUnitError(t, s, "FETCH ALL FROM failed", "22012", "division by zero")
	enginetest.SessionSQL(t, s, "ROLLBACK TO recover")
	if core.PayloadOf(s).Cursors.Entries["failed"] != failed || failed.Source != nil || core.CursorCreated(failed) != stamp || core.CursorStatement(failed) == "" {
		t.Fatal("failed producer loses declaration metadata")
	}
	enginetest.SessionSQL(t, s, "CLOSE failed")
	enginetest.SessionSQL(t, s, "SAVEPOINT canceled")
	ctx, cancel := context.WithCancel(context.Background())
	op, err = s.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	result, err := core.EngineOf(s).Execute(op, enginetest.Statement(t, "DECLARE canceled NO SCROLL CURSOR FOR SELECT 1"), 0, nil)
	op.Done()
	if !errors.Is(err, context.Canceled) || result.Rows != nil || len(core.PayloadOf(s).Cursors.Entries) != 0 {
		t.Fatal("canceled declaration publishes metadata", result, err)
	}
}
