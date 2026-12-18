package dml

import (
	"context"
	"database/sql/driver"
	"slices"
	"testing"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/sqltype"
)

func TestPostgresFDWWritePlan(t *testing.T) {
	ref := ids.ObjectRef{Address: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 1234}}
	d := &catalog.Relation{Attributes: []int32{1, 3, 5, 6, 8, 9, 11, 12}}
	d.Columns = make([]catalog.Column, len(d.Attributes))
	column := func(slot int, frame uint32) plan.ColumnExpr {
		origin := ref
		origin.Address.SubID = d.Attributes[slot]
		return plan.ColumnExpr{Origin: origin, Scope: 1, Frame: frame, Slot: slot}
	}
	d.ColumnMeta.Generations = map[int32]catalog.ColumnGeneration{
		3: {Kind: catalog.GenerationStored, Dependencies: []ids.ObjectRef{column(0, 1).Origin, column(2, 1).Origin}},
		8: {Kind: catalog.GenerationStored, Dependencies: []ids.ObjectRef{column(3, 1).Origin}},
	}
	selfJoin := column(3, 1)
	selfJoin.Slot += len(d.Columns)
	b := analyze.Binding{
		Relation: d, Ref: ref, Targets: []int{0},
		Update: &analyze.UpdateBinding{Assignments: []expr.Expr{selfJoin}},
		Returning: &analyze.Returning{Expressions: []expr.Expr{
			column(1, 1), // Endpoint generated value, not the locally generated proposal.
			column(5, 1), // NEW only.
			plan.ReturningColumnExpr{ColumnExpr: column(6, 1), Old: true},
			plan.SubqueryExpr{QueryPlan: &plan.Query{Root: &plan.ProjectNode{Expressions: []expr.Expr{
				column(3, 2), // Same relation in the subquery's own frame.
				column(7, 1), // Correlated NEW in the actual mutation frame.
			}}}},
		}},
	}
	write := PlanPostgresForeignWrite(&b, catalog.ForeignUpdate)
	if want := []catalog.PostgresFDWModifyColumn{{Attribute: 1, Slot: 0}, {Attribute: 3, Slot: 1, Default: true}}; !slices.Equal(write.Spec.WriteColumns, want) {
		t.Fatalf("write columns: got %v, want %v", write.Spec.WriteColumns, want)
	}
	if want := []catalog.PostgresFDWModifyColumn{{Attribute: 3, Slot: 1}, {Attribute: 9, Slot: 5}, {Attribute: 11, Slot: 6}, {Attribute: 12, Slot: 7}}; !slices.Equal(write.Spec.ReturnColumns, want) {
		t.Fatalf("returned columns: got %v, want %v", write.Spec.ReturnColumns, want)
	}
	if !slices.Equal(write.ScanSlots, []int{2, 6}) || !slices.Equal(write.generationSlots, []int{1}) || !write.Spec.HasReturning || !write.Spec.RowByRow {
		t.Fatalf("unexpected update plan: %+v", write)
	}

	b.Update = nil
	b.Returning = &analyze.Returning{Expressions: []expr.Expr{
		column(6, 1), // DELETE's actual OLD, not the identity-scan row.
		plan.ReturningColumnExpr{ColumnExpr: column(5, 1), Absent: true},
	}}
	write = PlanPostgresForeignWrite(&b, catalog.ForeignDelete)
	if write.ScanSlots == nil || len(write.ScanSlots) != 0 || len(write.Spec.WriteColumns) != 0 || write.Spec.ReturnCTID || !slices.Equal(write.Spec.ReturnColumns, []catalog.PostgresFDWModifyColumn{{Attribute: 11, Slot: 6}}) {
		t.Fatalf("unexpected delete plan: %+v", write)
	}

	// System attribute ctid demand: INSERT/UPDATE NEW and DELETE OLD demand remote RETURNING ctid;
	// UPDATE OLD uses the target scan identity and does not demand RETURNING ctid alone.
	ctidExpr := func(old, absent bool) plan.SystemAttributeExpr {
		return plan.SystemAttributeExpr{SubID: -1, Owner: ref, Scope: 1, Frame: 1, Old: old, Absent: absent}
	}
	b.Returning = &analyze.Returning{Expressions: []expr.Expr{ctidExpr(false, false)}}
	if w := PlanPostgresForeignWrite(&b, catalog.ForeignInsert); !w.Spec.ReturnCTID {
		t.Fatal("INSERT RETURNING ctid did not request ReturnCTID")
	}
	b.Returning = &analyze.Returning{Expressions: []expr.Expr{ctidExpr(true, true)}}
	if w := PlanPostgresForeignWrite(&b, catalog.ForeignInsert); w.Spec.ReturnCTID {
		t.Fatal("INSERT RETURNING old.ctid should not request ReturnCTID")
	}
	b.Update = &analyze.UpdateBinding{Assignments: []expr.Expr{selfJoin}}
	b.Returning = &analyze.Returning{Expressions: []expr.Expr{ctidExpr(true, false)}}
	if w := PlanPostgresForeignWrite(&b, catalog.ForeignUpdate); w.Spec.ReturnCTID {
		t.Fatal("UPDATE RETURNING old.ctid should use scan identity without ReturnCTID")
	}
	b.Returning = &analyze.Returning{Expressions: []expr.Expr{ctidExpr(true, false), ctidExpr(false, false)}}
	if w := PlanPostgresForeignWrite(&b, catalog.ForeignUpdate); !w.Spec.ReturnCTID {
		t.Fatal("UPDATE RETURNING old.ctid, new.ctid did not request ReturnCTID")
	}
	b.Update = nil
	b.Returning = &analyze.Returning{Expressions: []expr.Expr{ctidExpr(true, false)}}
	if w := PlanPostgresForeignWrite(&b, catalog.ForeignDelete); !w.Spec.ReturnCTID {
		t.Fatal("DELETE RETURNING old.ctid did not request ReturnCTID")
	}
}

func TestPostgresFDWDirectUpdatePlan(t *testing.T) {
	ctx := context.Background()
	types := make(map[sqltype.ID]*sqltype.Descriptor)
	for _, d := range sqltype.Builtins() {
		types[d.ID()] = d
	}
	ref := ids.ObjectRef{Address: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 1234}}
	integer, text := types[sqltype.Int4].Usage(), types[sqltype.Text].Usage()
	one, err := sqltype.Integer(integer.Type, 1)
	if err != nil {
		t.Fatal(err)
	}
	value := sqltype.String(text.Type, "changed")
	input := exec.ForeignPlanningInput{
		Parameters: []sqltype.Value{value, one},
		ExportValue: func(_ context.Context, value sqltype.Value, _ sqltype.OutputEnvironment) (driver.Value, error) {
			if value.Type() == text.Type {
				return "changed", nil
			}
			return int64(1), nil
		},
	}
	id := plan.ColumnExpr{Scope: 1, Frame: 1, Origin: ref, Info: expr.Info{Usage: integer}}
	id.Origin.Address.SubID = 1
	identity, ok := catalog.BuiltinRoutineIdentityByOID(65)
	if !ok {
		t.Fatal("int4eq declaration unavailable")
	}
	procedure := &catalog.Procedure{
		ObjectAddress: ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: identity.ID},
		Builtin:       &catalog.BuiltinRoutineDeclaration{Identity: identity},
	}
	predicate := plan.ComparisonExpr{
		Info: expr.Info{Usage: types[sqltype.Bool].Usage(), RoutineReference: procedure},
		Left: id, Operator: "=",
		Right: plan.ParameterExpr{Info: expr.Info{Usage: integer}, Number: 2},
	}
	update := func() analyze.Binding {
		return analyze.Binding{
			Ref: ref, Targets: []int{1, 0}, // SET order differs from physical order.
			Relation: &catalog.Relation{
				ObjectAddress: ref.Address, RelationKind: catalog.ForeignRelation,
				Attributes: []int32{1, 3}, Columns: []catalog.Column{{Usage: integer}, {Usage: text}},
			},
			Update: &analyze.UpdateBinding{
				Predicate: predicate,
				Assignments: []expr.Expr{
					plan.ParameterExpr{Info: expr.Info{Usage: text}, Number: 1},
					id,
				},
			},
		}
	}
	planDirect := func(b *analyze.Binding, cmd *Command, input exec.ForeignPlanningInput) *catalog.PostgresFDWDirectModify {
		write := PlanPostgresForeignWrite(b, catalog.ForeignUpdate)
		return planPostgresDirectModify(ctx, b, cmd, &write.Spec, input)
	}
	b := update()
	got := planDirect(&b, &Command{}, input)
	if got == nil || len(got.Assignments) != 2 ||
		got.Assignments[0].Kind != "slot" || got.Assignments[0].Slot != 0 ||
		got.Assignments[1].Kind != "parameter" || got.Assignments[1].Parameter != 1 ||
		got.Predicate == nil || got.Predicate.Kind != "comparison" || got.Predicate.Arguments[1].Parameter != 2 {
		t.Fatalf("prepared direct update lost physical order or parameter references: %+v", got)
	}
	b.Update.Assignments[0] = plan.LiteralExpr{Info: expr.Info{Usage: text}, Value: value}
	b.Update.Predicate = nil
	got = planDirect(&b, &Command{}, input)
	if got == nil || got.Predicate != nil || got.Assignments[1].Kind != "literal" || got.Assignments[1].Literal != "changed" {
		t.Fatalf("unqualified direct literal update: %+v", got)
	}

	for _, tc := range []struct {
		name    string
		barrier func(*analyze.Binding, *Command, *exec.ForeignPlanningInput)
	}{
		{"from", func(b *analyze.Binding, _ *Command, _ *exec.ForeignPlanningInput) {
			b.Update.From = &plan.ProjectNode{}
		}},
		{"returning", func(b *analyze.Binding, _ *Command, _ *exec.ForeignPlanningInput) { b.Returning = &analyze.Returning{} }},
		{"view check", func(b *analyze.Binding, _ *Command, _ *exec.ForeignPlanningInput) {
			w := &view.Write{}
			w.AddCheckGroup(view.CheckGroup{})
			b.ViewWrite = w
		}},
		{"row security", func(_ *analyze.Binding, cmd *Command, _ *exec.ForeignPlanningInput) { cmd.RLS.Old = &exec.RLSProgram{} }},
		{"row trigger", func(b *analyze.Binding, _ *Command, _ *exec.ForeignPlanningInput) {
			proc := ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 9}
			trigger, err := stored.NewTrigger(stored.TriggerParts{
				OID: 8, Name: "local", Relation: ref,
				Procedure: ids.ObjectRef{Address: proc}, References: []ids.ObjectAddress{proc},
				Events: stored.TriggerUpdate, Timing: stored.TriggerBefore, Level: stored.TriggerRow,
			})
			if err != nil {
				t.Fatal(err)
			}
			b.Relation.Triggers = stored.TriggersPayload([]stored.Trigger{trigger})
		}},
		{"generated column", func(b *analyze.Binding, _ *Command, _ *exec.ForeignPlanningInput) {
			b.Relation.ColumnMeta.Generations = map[int32]catalog.ColumnGeneration{3: {Kind: catalog.GenerationVirtual}}
		}},
		{"partial assignment", func(b *analyze.Binding, _ *Command, _ *exec.ForeignPlanningInput) {
			b.Update.ArrayTargets = []*plan.ArrayAssignmentTarget{{}, nil}
		}},
		{"default", func(b *analyze.Binding, _ *Command, _ *exec.ForeignPlanningInput) {
			b.Update.DefaultOrigins = []analyze.DefaultOrigin{{Requested: true}, {}}
		}},
		{"local expression", func(b *analyze.Binding, _ *Command, _ *exec.ForeignPlanningInput) {
			b.Update.Assignments[0] = postgresFDWLocalUpdateExpression{expr.Info{Usage: text}}
		}},
		{"different column origin", func(b *analyze.Binding, _ *Command, _ *exec.ForeignPlanningInput) {
			other := id
			other.Origin.Address.ObjectID++
			b.Update.Assignments[1] = other
		}},
		{"different frame", func(b *analyze.Binding, _ *Command, _ *exec.ForeignPlanningInput) {
			inner := id
			inner.Frame++
			b.Update.Assignments[1] = inner
		}},
		{"mismatched comparison", func(b *analyze.Binding, _ *Command, _ *exec.ForeignPlanningInput) {
			other := predicate
			other.Operator = "<"
			b.Update.Predicate = other
		}},
		{"wrong parameter type", func(_ *analyze.Binding, _ *Command, in *exec.ForeignPlanningInput) {
			in.Parameters = []sqltype.Value{one, one}
		}},
		{"typmod", func(b *analyze.Binding, _ *Command, _ *exec.ForeignPlanningInput) {
			b.Relation.Columns[1].Usage.Typmod = 12
		}},
		{"constant false predicate", func(b *analyze.Binding, _ *Command, _ *exec.ForeignPlanningInput) {
			b.Update.Predicate = plan.LiteralExpr{Info: expr.Info{Usage: types[sqltype.Bool].Usage()}, Value: sqltype.Boolean(types[sqltype.Bool], false)}
		}},
		{"constant null predicate", func(b *analyze.Binding, _ *Command, _ *exec.ForeignPlanningInput) {
			b.Update.Predicate = plan.LiteralExpr{Info: expr.Info{Usage: types[sqltype.Bool].Usage()}, Value: sqltype.Null(types[sqltype.Bool])}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, cmd, in := update(), Command{}, input
			tc.barrier(&b, &cmd, &in)
			if got := planDirect(&b, &cmd, in); got != nil {
				t.Fatalf("nonshippable update got direct plan: %+v", got)
			}
		})
	}

	// Direct DELETE planning with shippable predicate and pruning of constant false/NULL.
	del := analyze.Binding{
		Ref: ref, Relation: update().Relation, Predicate: predicate,
	}
	delWrite := PlanPostgresForeignWrite(&del, catalog.ForeignDelete)
	gotDel := planPostgresDirectModify(ctx, &del, &Command{}, &delWrite.Spec, input)
	if gotDel == nil || len(gotDel.Assignments) != 0 || gotDel.Predicate == nil || gotDel.Predicate.Kind != "comparison" {
		t.Fatalf("direct delete plan failed: %+v", gotDel)
	}
	del.Predicate = plan.LiteralExpr{Info: expr.Info{Usage: types[sqltype.Bool].Usage()}, Value: sqltype.Boolean(types[sqltype.Bool], false)}
	if !ForeignMutationPruned(&del, catalog.ForeignDelete) {
		t.Fatal("constant false DELETE was not pruned")
	}
	if got := planPostgresDirectModify(ctx, &del, &Command{}, &delWrite.Spec, input); got != nil {
		t.Fatalf("pruned DELETE got direct plan: %+v", got)
	}

	// A repeated reference occupies another wire slot, even if it reuses the
	// same local parameter. Measure the boundary without a huge expression.
	input.Frame = 1
	remaining := 1
	for i := range 2 {
		_, ok := exec.TranslateForeignUpdateExpression(ctx, input, ref, b.Relation, predicate, &remaining)
		if want := i == 0; ok != want || remaining != 0 {
			t.Fatalf("translated parameter occurrence %d: eligible %t, budget %d", i, ok, remaining)
		}
	}
}

type postgresFDWLocalUpdateExpression struct{ expr.Info }

func (postgresFDWLocalUpdateExpression) Eval(expr.Context) (sqltype.Value, error) {
	panic("planning must not evaluate a local assignment")
}
