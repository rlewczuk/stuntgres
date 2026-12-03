package core_test

import (
	"context"
	"database/sql/driver"
	"errors"
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func TestMergeReturningFrames(t *testing.T) {
	e := engine.New()
	s := enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, s, "CREATE TABLE t(id INT,v INT)")
	op, scope, b, target, inputs := updateFromBoundSources(t, e, s, context.Background(), "MERGE INTO t USING (VALUES(1,7)) src(id,delta) ON t.id=src.id WHEN MATCHED THEN UPDATE SET v=t.v+src.delta RETURNING merge_action(),old.v,new.v,t,old,new,src")
	defer op.Done()
	defer target.Close()
	defer inputs.Close()
	integer := func(n int64) sqltype.Value {
		v, err := sqltype.Integer(b.Relation.Columns[0].Usage.Type, n)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	row := []sqltype.Value{integer(1), integer(17), integer(1), integer(7)}
	old := []sqltype.Value{integer(1), integer(10)}
	owner := exec.Context{EvalStatement: exec.EvalStatement{Context: op.Context()}, EvalFrame: exec.EvalFrame{Scope: 1, Frame: 1, Row: row, OldRow: old, Merge: exec.MergeRow{Returning: true, SourcePresent: true}}}
	child := exec.Context{EvalStatement: exec.EvalStatement{Context: op.Context()}, EvalFrame: exec.EvalFrame{Scope: 1, Frame: 8, Outer: &owner, Merge: exec.MergeRow{Returning: true, Action: parser.MergeDeleteAction}}}
	for _, action := range []parser.MergeAction{parser.MergeInsertAction, parser.MergeUpdateAction, parser.MergeDeleteAction} {
		owner.Merge.Action = action
		owner.OldRow = old
		if action == parser.MergeInsertAction {
			owner.OldRow = nil
		}
		v, err := b.Returning.Expressions[0].Eval(&child)
		want := map[parser.MergeAction]string{parser.MergeInsertAction: "INSERT", parser.MergeUpdateAction: "UPDATE", parser.MergeDeleteAction: "DELETE"}[action]
		if err != nil || enginetest.Export(v) != want {
			t.Fatal("lexical action owner", v, err, want)
		}
		for index, absent := range map[int]bool{1: action == parser.MergeInsertAction, 2: action == parser.MergeDeleteAction, 4: action == parser.MergeInsertAction, 5: action == parser.MergeDeleteAction} {
			v, err = b.Returning.Expressions[index].Eval(&child)
			if err != nil || v.IsNull() != absent {
				t.Fatal("transition presence", action, index, v, err)
			}
		}
	}
	owner.Merge.Action = parser.MergeUpdateAction
	owner.OldRow = old
	whole := b.Returning.Expressions[4].(plan.ReturningWholeRowExpr)
	calls := 0
	member := whole.Members[0]
	whole.Members[0] = enginetest.QueryProbe(member.ResultUsage(), func(c *exec.Context) (sqltype.Value, error) { calls++; return member.Eval(c) })
	owner.Merge.Action = parser.MergeInsertAction
	owner.OldRow = nil
	v, err := whole.Eval(&child)
	if err != nil || !v.IsNull() || calls != 0 {
		t.Fatal("absent transition evaluated recipe", v, err, calls)
	}
	owner.Merge.Action = parser.MergeUpdateAction
	owner.OldRow = []sqltype.Value{sqltype.Null(row[0].Type()), sqltype.Null(row[1].Type())}
	v, err = whole.Eval(&child)
	if err != nil || v.IsNull() || calls != 1 {
		t.Fatal("present all-NULL row collapsed", v, err, calls)
	}
	owner.Merge.SourcePresent = false
	v, err = b.Returning.Expressions[6].Eval(&child)
	if err != nil || !v.IsNull() {
		t.Fatal("missing source whole row", v, err)
	}
	child.Outer = nil
	if _, err = b.Returning.Expressions[0].Eval(&child); err == nil {
		t.Fatal("missing lexical owner accepted")
	}
	if err = scope.Finish(errors.New("unit rollback")); err == nil {
		t.Fatal("rollback reason lost")
	}
}

func TestMergeReturningPublication(t *testing.T) {
	for _, phase := range []string{"success", "outputLate", "producerClose", "typeDrift", "finishVeto", "noReturning"} {
		t.Run(phase, func(t *testing.T) {
			e := engine.New()
			s := enginetest.StartSession(t, e, nil)
			peer := enginetest.StartSession(t, e, nil)
			enginetest.SessionSQL(t, s, "CREATE TABLE t(id INT,v INT)")
			enginetest.SessionSQL(t, s, "INSERT INTO t VALUES(1,10),(2,20)")
			q := "MERGE INTO t USING (VALUES(1),(2)) src(id) ON t.id=src.id WHEN MATCHED THEN UPDATE SET v=t.v+1"
			if phase != "noReturning" {
				q += " RETURNING old.v,new.v"
			}
			op, scope, b, target, inputs := updateFromBoundSources(t, e, s, context.Background(), q)
			defer op.Done()
			defer target.Close()
			defer inputs.Close()
			one, _ := sqltype.Integer(b.Relation.Columns[0].Usage.Type, 1)
			two, _ := sqltype.Integer(one.Type(), 2)
			injected := errors.New("private output/producer veto")
			cursor := &mergeInsertTestCursor{schema: b.Merge.Source.Schema(), rows: [][]sqltype.Value{{one}, {two}}}
			if phase == "producerClose" {
				cursor.closeError = injected
			}
			calls := 0
			if b.Returning != nil {
				b.Returning.Expressions[1] = enginetest.QueryProbe(b.Returning.Schema[1].Usage, func(c *exec.Context) (sqltype.Value, error) {
					calls++
					if cursor.closed != 1 || len(scope.Stage.Rows) != 0 || c.Merge.Action != parser.MergeUpdateAction {
						t.Fatal("projection crossed source/publication boundary", cursor.closed, calls)
					}
					if phase == "outputLate" && calls == 2 {
						return sqltype.Value{}, injected
					}
					if phase == "typeDrift" {
						return sqltype.Null(enginetest.Usage(e, sqltype.Text).Type), nil
					}
					return c.Row[1], nil
				})
			}
			state := &exec.State{Source: inputs, Input: scope.Input, Output: scope.Output}
			rows, err := dml.AssembleMergeRows(scope.WriteHost(), core.ScopeMergeInput(scope, op.Context(), b, target, nil, nil, "public"), cursor, state, false)
			if phase == "producerClose" || phase == "outputLate" || phase == "typeDrift" {
				if rows != nil || err == nil {
					t.Fatal("failed private output escaped", rows, err)
				}
				if phase != "typeDrift" && !errors.Is(err, injected) {
					t.Fatal(err)
				}
				if phase == "producerClose" && calls != 0 || phase == "outputLate" && calls != 2 {
					t.Fatal("evaluation timing", phase, calls)
				}
				scope.Finish(err)
				enginetest.TransactionRows(t, peer, "SELECT v FROM t ORDER BY id", 10, 20)
				enginetest.LockEmpty(t, e)
				return
			}
			if err != nil || len(rows.Actions) != 2 {
				t.Fatal(rows, err)
			}
			if phase == "noReturning" {
				if rows.Returning != nil || calls != 0 {
					t.Fatal("collector on no-output path")
				}
			} else {
				defer rows.Returning.Close()
				if rows.Returning.Count != 2 || calls != 2 {
					t.Fatal("accepted output count", calls, rows.Returning.Count)
				}
			}
			if err = dml.StageMergeRows(scope.ActivateRuntime(scope.Op.Context()), scope.WriteHost(), rows, b.Ref); err != nil {
				scope.Finish(err)
				t.Fatal(err)
			}
			enginetest.TransactionRows(t, peer, "SELECT v FROM t ORDER BY id", 10, 20)
			if phase == "finishVeto" {
				err = injected
			}
			if got := scope.Finish(err); !errors.Is(got, err) {
				t.Fatal("Finish outcome", got, err)
			}
			if phase == "finishVeto" {
				enginetest.TransactionRows(t, peer, "SELECT v FROM t ORDER BY id", 10, 20)
			} else {
				enginetest.TransactionRows(t, peer, "SELECT v FROM t ORDER BY id", 11, 21)
			}
			if phase == "success" && !reflect.DeepEqual(enginetest.Tuples(core.Result{Rows: rows.Returning}), [][]driver.Value{{int64(10), int64(11)}, {int64(20), int64(21)}}) {
				t.Fatal("completed output changed")
			}
			if scope.View != nil || scope.LockTicket != nil || !scope.Finished {
				t.Fatal("Finish retained owners")
			}
			enginetest.LockEmpty(t, e)
		})
	}
}
