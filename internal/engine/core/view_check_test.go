package core_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestViewCheckOptions(t *testing.T) {
	for _, tc := range []struct {
		value string
		mode  stored.CheckMode
		valid bool
	}{{"local", stored.CheckLocal, true}, {"LoCaL", stored.CheckLocal, true}, {"CASCADED", stored.CheckCascaded, true}, {"loc", stored.CheckNone, false}, {" local ", stored.CheckNone, false}, {"true", stored.CheckNone, false}} {
		_, _, mode, err := stored.ViewOptions([]parser.ViewOption{{Name: parser.Identifier{Text: "check_option"}, Value: tc.value}})
		if tc.valid {
			if err != nil || mode != tc.mode {
				t.Fatal(tc, mode, err)
			}
		} else {
			var d *sqlstate.Error
			if !errors.As(err, &d) || d.Code != "22023" || d.Detail != `Valid values are "local" and "cascaded".` {
				t.Fatal(tc, err)
			}
		}
	}
	options := []parser.ViewOption{{Name: parser.Identifier{Text: "security_barrier"}, Value: "true"}, {Name: parser.Identifier{Text: "security_invoker"}, Value: "false"}, {Name: parser.Identifier{Text: "check_option"}, Value: "local"}}
	barrier, invoker, mode, err := stored.ViewOptions(options)
	if err != nil || !barrier || invoker || mode != stored.CheckLocal {
		t.Fatal(barrier, invoker, mode, err)
	}
	options = append(options, options[2])
	_, _, _, err = stored.ViewOptions(options)
	var d *sqlstate.Error
	if !errors.As(err, &d) || d.Message != `parameter "check_option" specified more than once` {
		t.Fatal(err)
	}
}

func TestViewCheckDeclaration(t *testing.T) {
	f := viewWriteMechanics(t)
	if err := stored.ValidateViewCheckDeclaration(stored.ViewOf(f.view)); err != nil {
		t.Fatal(err)
	}
	project := *stored.ViewOf(f.view).Query().Root.(*plan.ProjectNode)
	definition := stored.ViewOf(f.view).With(func(p *stored.ViewParts) { p.Query = &plan.Query{Root: &project} })
	for _, expressions := range [][]expr.Expr{nil, {plan.LiteralExpr{Info: expr.Info{Usage: f.integer.Usage()}, Value: sqltype.Null(f.integer)}}} {
		project.Expressions = expressions
		var d *sqlstate.Error
		if err := stored.ValidateViewCheckDeclaration(definition); !errors.As(err, &d) || d.Code != "0A000" || d.Hint != "Views that have no updatable columns are not automatically updatable." {
			t.Fatal(err)
		}
	}
	definition = definition.With(func(p *stored.ViewParts) { p.Syntax = &parser.Select{Distinct: &parser.DistinctClause{}} })
	var d *sqlstate.Error
	if err := stored.ValidateViewCheckDeclaration(definition); !errors.As(err, &d) || d.Hint != "Views containing DISTINCT are not automatically updatable." {
		t.Fatal(err)
	}
}

func viewCheckWrite(groups ...view.CheckGroup) *view.Write {
	w := &view.Write{}
	for _, group := range groups {
		w.AddCheckGroup(group)
	}
	return w
}

func viewCheckUnitBinding(t *testing.T, f viewWriteFixture, scope *core.StatementScope, op *session.Operation) analyze.Binding {
	t.Helper()
	b := analyze.Binding{Relation: f.view, Ref: f.viewRef, Targets: []int{0}, Update: &analyze.UpdateBinding{Assignments: []expr.Expr{plan.LiteralExpr{Info: expr.Info{Usage: f.integer.Usage()}, Value: sqltype.Null(f.integer)}}}}
	if err := view.BindViewWrite(&f.e.Catalog.Owner, f.authorization(t, op).Catalog, f.authorization(t, op).RuleReplica(), 0, &b, &parser.Update{}); err != nil {
		t.Fatal(err)
	}
	return view.PhysicalBinding(b)
}

func TestViewCheckStack(t *testing.T) {
	f := viewWriteMechanics(t)
	guard := plan.LiteralExpr{Info: expr.Info{Usage: f.boolean.Usage()}, Value: sqltype.Boolean(f.boolean, true)}
	project := stored.ViewOf(f.view).Query().Root.(*plan.ProjectNode)
	project.Child = &plan.FilterNode{QuerySchema: plan.QuerySchema(f.base.Columns), Child: project.Child, Predicate: guard}
	layers := []*catalog.Relation{f.view}
	refs := []ids.ObjectRef{f.viewRef}
	for depth := range 2 {
		source := layers[depth]
		ref := refs[depth]
		view := *f.view
		view.ObjectAddress.ObjectID = ids.OID(20002 + depth)
		view.ObjectName = fmt.Sprintf("layer%d", depth)
		syntax := &parser.Select{From: &parser.TableReference{}}
		sourceNode := &plan.SourceNode{QuerySchema: plan.QuerySchema(source.Columns), Ref: ref, Occurrence: 0}
		expressions := make([]expr.Expr, len(source.Columns))
		for i, column := range source.Columns {
			origin := ref
			origin.Address.SubID = source.Attributes[i]
			expressions[i] = plan.ColumnExpr{Info: expr.Info{Usage: column.Usage}, Origin: origin, Scope: 1, Frame: 1, Slot: i}
		}
		view.View = stored.NewView(stored.ViewParts{Syntax: syntax, Query: &plan.Query{Root: &plan.ProjectNode{QuerySchema: plan.QuerySchema(view.Columns), Syntax: syntax, Frame: 1, Expressions: expressions, Child: &plan.FilterNode{QuerySchema: plan.QuerySchema(source.Columns), Child: sourceNode, Predicate: guard}}}, Sources: []stored.ViewLeaf{{Ref: ref, Attributes: source.Attributes}}})
		f.e.Catalog.State.SetDescriptor(view.Address(), &view)
		layers = append(layers, &view)
		refs = append(refs, f.e.Catalog.Domain.Ref(f.e.Catalog.State.Epoch(), view.Address()))
	}
	scope, op := f.scope(t)
	sets := [27]int{0, 1, 1, 2, 3, 3, 3, 3, 3, 4, 5, 5, 6, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7}
	for top := range 3 {
		for middle := range 3 {
			for leaf := range 3 {
				for i, mode := range []int{leaf, middle, top} {
					layers[i].View = stored.ViewOf(layers[i]).With(func(p *stored.ViewParts) { p.CheckOption = stored.CheckMode(mode) })
				}
				b := analyze.Binding{Relation: layers[2], Ref: refs[2]}
				if err := view.BindViewWrite(&f.e.Catalog.Owner, f.authorization(t, op).Catalog, f.authorization(t, op).RuleReplica(), 0, &b, &parser.Insert{}); err != nil {
					t.Fatal(err)
				}
				var want, got []string
				for depth, bit := range []int{4, 2, 1} {
					if sets[top*9+middle*3+leaf]&bit != 0 {
						want = append(want, layers[2-depth].Name())
					}
				}
				for _, group := range view.ViewWriteOf(b.ViewWrite).Checks() {
					got = append(got, group.Relation.Name())
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatal(top, middle, leaf, got, want)
				}
			}
		}
	}
	if err := scope.Finish(nil); err != nil {
		t.Fatal(err)
	}
}

func TestViewCheckMapping(t *testing.T) {
	f := viewWriteMechanics(t)
	project := stored.ViewOf(f.view).Query().Root.(*plan.ProjectNode)
	column := project.Expressions[0]
	// Reorder live physical columns while preserving frozen attribute identities.
	f.base.Attributes = []int32{11, 7, 19}
	f.base.Columns = []catalog.Column{f.base.Columns[1], f.base.Columns[0], f.base.Columns[2]}
	f.view.View = stored.ViewOf(f.view).With(func(p *stored.ViewParts) { p.CheckOption = stored.CheckLocal })
	project.Child = &plan.FilterNode{QuerySchema: plan.QuerySchema(f.base.Columns), Child: project.Child, Predicate: column}
	scope, op := f.scope(t)
	b := viewCheckUnitBinding(t, f, scope, op)
	mapped, ok := stored.ViewDirectColumn(view.ViewWriteOf(b.ViewWrite).Checks()[0].Predicates[0])
	if !ok || mapped.Slot != 0 || !stored.SameViewRelation(mapped.Origin, f.baseRef) {
		t.Fatal(mapped, ok)
	}
	old := f.e.Storage.Relations[f.base.Address()].Versions[0].Values
	ctx := exec.Context{EvalStatement: exec.EvalStatement{Context: scope.Op.Context()}, EvalFrame: exec.EvalFrame{Scope: 1, Frame: 1, Row: []sqltype.Value{old[1], old[0], old[2]}}}
	got, err := mapped.Eval(&ctx)
	if err != nil || got != old[1] {
		t.Fatal(got, err)
	}
}

func TestViewCheckPredicate(t *testing.T) {
	f := viewWriteMechanics(t)
	scope, _ := f.scope(t)
	row := f.e.Storage.Relations[f.base.Address()].Versions[0].Values
	old := []sqltype.Value{sqltype.Null(f.integer)}
	calls := 0
	pass := enginetest.QueryProbe(f.boolean.Usage(), func(c *exec.Context) (sqltype.Value, error) {
		calls++
		if len(c.Row) != 3 || c.Row[1] != row[1] {
			t.Fatal("not coherent physical NEW", c.Row)
		}
		return sqltype.Boolean(f.boolean, true), nil
	})
	for _, value := range []sqltype.Value{sqltype.Boolean(f.boolean, false), sqltype.Null(f.boolean)} {
		b := analyze.Binding{Relation: f.base, Ref: f.baseRef, ViewWrite: view.ViewWriteSlotOf(viewCheckWrite(view.CheckGroup{Relation: &catalog.Relation{ObjectName: "outer"}, Predicates: []expr.Expr{pass}}, view.CheckGroup{Relation: f.view, Predicates: []expr.Expr{plan.LiteralExpr{Info: expr.Info{Usage: f.boolean.Usage()}, Value: value}}}))}
		eval := exec.Context{EvalStatement: exec.EvalStatement{Context: scope.Op.Context(), Output: scope.Output}, EvalFrame: exec.EvalFrame{Scope: 1, Frame: 1, Row: old}}
		err := dml.CheckViewRow(scope.WriteHost(), &b, row, &eval)
		var d *sqlstate.Error
		if !errors.As(err, &d) || d.Code != "44000" || d.Message != `new row violates check option for view "logical"` || d.Detail != "Failing row contains (1, 10, 42)." || calls != 0 || len(eval.Row) != 1 {
			t.Fatal(err, calls, eval.Row)
		}
	}
	b := analyze.Binding{Relation: f.base, Ref: f.baseRef, ViewWrite: view.ViewWriteSlotOf(viewCheckWrite(view.CheckGroup{Relation: f.view, Predicates: []expr.Expr{pass}}))}
	eval := exec.Context{EvalStatement: exec.EvalStatement{Context: scope.Op.Context(), Output: scope.Output}, EvalFrame: exec.EvalFrame{Scope: 1, Frame: 1, Row: old}}
	if err := dml.CheckViewRow(scope.WriteHost(), &b, row, &eval); err != nil || calls != 1 || len(eval.Row) != 1 {
		t.Fatal("produced NEW check skipped or OLD frame replaced", err, calls, eval.Row)
	}
}

func TestViewCheckAdmission(t *testing.T) {
	for _, closeFailure := range []bool{false, true} {
		f := viewWriteMechanics(t)
		scope, _ := f.scope(t)
		calls := 0
		failure := errors.New("required close veto")
		guard := enginetest.QueryProbe(f.boolean.Usage(), func(*exec.Context) (sqltype.Value, error) {
			calls++
			return sqltype.Boolean(f.boolean, closeFailure || calls == 1), nil
		})
		b := analyze.Binding{Relation: f.base, Ref: f.baseRef, Targets: []int{0, 1, 2}, ViewWrite: view.ViewWriteSlotOf(viewCheckWrite(view.CheckGroup{Relation: f.view, Predicates: []expr.Expr{guard}}))}
		originals := f.e.Storage.Relations[f.base.Address()].Versions
		cursor := &insertConflictInputCursor{schema: f.base.Columns, rows: [][]sqltype.Value{originals[0].Values, originals[1].Values}}
		if closeFailure {
			cursor.closeError = failure
		}
		rows, err := dml.AssembleInsertRows(scope.Op.Context(), dml.AssembleInsertRowsInput{
			Binding:    b,
			Cursor:     cursor,
			Count:      -1,
			Schema:     "public",
			Input:      scope.Input,
			Output:     scope.Output,
			Host:       scope.WriteHost(),
			Unique:     false,
			Parameters: nil,
			Query:      nil,
			Occurrence: exec.DefaultOccurrence{},
		})
		if closeFailure {
			if !errors.Is(err, failure) {
				t.Fatal(err)
			}
		} else {
			var d *sqlstate.Error
			if !errors.As(err, &d) || d.Code != "44000" {
				t.Fatal(err)
			}
		}
		if rows.Values != nil || cursor.closes != 1 || calls != 2 || len(scope.Stage.Rows) != 0 || f.e.Visibility.CommitSeq() != 1 {
			t.Fatal("prefix/close leak", rows, cursor.closes, calls)
		}
		if err := scope.Finish(err); err == nil {
			t.Fatal("failure suppressed")
		}
		enginetest.LockEmpty(t, f.e)
	}
}

func TestViewCheckCancellation(t *testing.T) {
	f := viewWriteMechanics(t)
	scope, _ := f.scope(t)
	originals := f.e.Storage.Relations[f.base.Address()].Versions
	row := append([]sqltype.Value(nil), originals[0].Values...)
	row[1], _ = sqltype.Integer(f.integer, 99)
	if _, err := dml.ReplaceRows(scope.ActivateRuntime(scope.Op.Context()), scope.WriteHost(), f.baseRef, []storage.RowVersion{originals[0]}, index.WriteBatch{Values: [][]sqltype.Value{row}}, dml.ReplaceMerge); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(scope.Op.Context())
	defer cancel()
	guard := enginetest.QueryProbe(f.boolean.Usage(), func(*exec.Context) (sqltype.Value, error) { cancel(); return sqltype.Boolean(f.boolean, true), nil })
	b := analyze.Binding{Relation: f.base, Ref: f.baseRef, ViewWrite: view.ViewWriteSlotOf(viewCheckWrite(view.CheckGroup{Relation: f.view, Predicates: []expr.Expr{guard}}))}
	eval := exec.Context{EvalStatement: exec.EvalStatement{Context: ctx, Output: scope.Output}}
	err := dml.CheckViewRow(scope.WriteHost(), &b, row, &eval)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := scope.Finish(err); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(originals, f.e.Storage.Relations[f.base.Address()].Versions) || len(scope.Stage.Rows) != 0 || scope.ViewWrite != nil || f.e.Visibility.CommitSeq() != 1 {
		t.Fatal("cancelled check installed stage")
	}
	enginetest.LockEmpty(t, f.e)
}

func TestViewCheckFinish(t *testing.T) {
	f := viewWriteMechanics(t)
	session := enginetest.StartSession(t, f.e, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	op, err := session.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer op.Done()
	scope, err := f.e.StartStatement(op)
	if err != nil {
		t.Fatal(err)
	}
	if err := scope.Gate(&parser.Update{}); err != nil {
		t.Fatal(err)
	}
	w := &view.Write{BaseRelation: f.base, Ref: f.baseRef, Layers: []view.WriteLayer{{Relation: f.view, Ref: f.viewRef, Source: f.base, SourceRef: f.baseRef}}}
	scope.LockedRef, scope.LockedDescriptor = f.viewRef, f.view
	if err := core.ScopeAcquireViewWriteTarget(scope, w); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if !scope.Finished {
			_ = scope.Finish(errors.New("test cleanup"))
		}
	})
	originals := f.e.Storage.Relations[f.base.Address()].Versions
	row := append([]sqltype.Value(nil), originals[0].Values...)
	row[1], _ = sqltype.Integer(f.integer, 99)
	w.AddCheckGroup(view.CheckGroup{Relation: f.view, Predicates: []expr.Expr{plan.LiteralExpr{Info: expr.Info{Usage: f.boolean.Usage()}, Value: sqltype.Boolean(f.boolean, true)}}})
	b := analyze.Binding{Relation: f.base, Ref: f.baseRef, ViewWrite: view.ViewWriteSlotOf(w)}
	eval := exec.Context{EvalStatement: exec.EvalStatement{Context: op.Context(), Output: scope.Output}}
	if err := dml.CheckViewRow(scope.WriteHost(), &b, row, &eval); err != nil {
		t.Fatal(err)
	}
	if _, err := dml.ReplaceRows(scope.ActivateRuntime(scope.Op.Context()), scope.WriteHost(), f.baseRef, []storage.RowVersion{originals[0]}, index.WriteBatch{Values: [][]sqltype.Value{row}}, dml.ReplaceMerge); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := scope.Finish(nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(originals, f.e.Storage.Relations[f.base.Address()].Versions) || len(scope.Stage.Rows) != 0 || scope.ViewWrite != nil || f.e.Visibility.CommitSeq() != 1 {
		t.Fatal("Finish veto installed checked row")
	}
	enginetest.LockEmpty(t, f.e)
}

func TestViewCheckControlRemap(t *testing.T) {
	f := viewWriteMechanics(t)
	for _, mode := range []stored.CheckMode{stored.CheckNone, stored.CheckLocal, stored.CheckCascaded} {
		f.view.View = stored.ViewOf(f.view).With(func(p *stored.ViewParts) { p.CheckOption = mode })
		ref := func(old ids.ObjectRef) ids.ObjectRef { old.Epoch++; return old }
		copy, err := stored.RemapView(f.e.CatalogRead(), stored.ViewOf(f.view), nil, ref, func(t *sqltype.Descriptor) *sqltype.Descriptor { return t }, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if copy == stored.ViewOf(f.view) || copy.CheckOption() != mode || copy.Sources()[0].Ref.Epoch != f.baseRef.Epoch+1 || stored.ViewOf(f.view).Sources()[0].Ref != f.baseRef {
			t.Fatal("mode/remint/mutation", mode, copy)
		}
	}
}
