package partitioncmds_test

import (
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func TestPartitionAttachLayout(t *testing.T) {
	e := engine.New()
	parent := inheritanceUnitRelation(e, "parent", 32000, "k", "payload")
	parent.Attributes = []int32{3, 8}
	parent.ColumnMeta.HighWater = 8
	child := inheritanceUnitRelation(e, "child", 32001, "payload", "k")
	child.Attributes = []int32{2, 9}
	child.ColumnMeta.HighWater = 9
	layout, err := catalog.InheritanceQueryLayout(parent, child)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(layout, []int{1, 0}) {
		t.Fatal(layout)
	}
	one, _ := sqltype.Integer(parent.Columns[0].Usage.Type, 1)
	two, _ := sqltype.Integer(parent.Columns[0].Usage.Type, 2)
	physical := []sqltype.Value{two, one}
	segment := exec.InheritanceQuerySegment{Layout: layout, Scratch: make([]sqltype.Value, 2)}
	logical := segment.MapValues(physical)
	if !sqltype.SameDatum(logical[0], one) || !sqltype.SameDatum(logical[1], two) || !sqltype.SameDatum(physical[0], two) {
		t.Fatal("physical tuple rewritten")
	}
	inverse, err := catalog.InheritanceQueryLayout(child, parent)
	if err != nil {
		t.Fatal(err)
	}
	back := exec.InheritanceQuerySegment{Layout: inverse, Scratch: make([]sqltype.Value, 2)}
	if !reflect.DeepEqual(back.MapValues(logical), physical) {
		t.Fatal("inverse mapping")
	}
	identity, err := catalog.InheritanceQueryLayout(parent, parent)
	if err != nil || identity != nil {
		t.Fatal(identity, err)
	}
	borrow := exec.InheritanceQuerySegment{}
	if got := borrow.MapValues(physical); &got[0] != &physical[0] {
		t.Fatal("identity copied")
	}
	state := partition.InsertState{Target: parent, Destination: child, Layouts: map[ids.ObjectAddress]*exec.InheritanceQuerySegment{child.Address(): &back}}
	state.PhysicalRow = state.RowFor(child, logical)
	owned := append([]sqltype.Value(nil), logical...)
	scope := core.StatementScope{}
	scope.StatementMutation = core.StatementMutation{Command: dml.Command{Partition: dml.Partition{PartitionInsert: &state}}}
	stored := scope.Command.PartitionStoredRow(owned)
	if &stored[0] != &owned[0] || !reflect.DeepEqual(stored, physical) {
		t.Fatal("non-returning storage ownership")
	}
}

func TestPartitionAttachSchema(t *testing.T) {
	e := engine.New()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	parent := inheritanceUnitRelation(e, "parent", 32010, "k", "payload")
	child := inheritanceUnitRelation(e, "child", 32011, "payload", "k")
	parent.Columns[0].Nullable = false
	parent.Constraints.NotNull = []catalog.NotNullConstraint{{OID: 32100, Name: "parent_nn", Attribute: 1}}
	child.Columns[1].Nullable = false
	child.Constraints.NotNull = []catalog.NotNullConstraint{{OID: 32101, Name: "child_nn", Attribute: 2}}
	view := inheritanceUnitView(e, parent, child)
	ctx := op.Context()
	next, err := partition.AttachSchema(ctx, view, parent, child)
	if err != nil {
		t.Fatal(err)
	}
	if next == child || next.Constraints.NotNull[0].Name != "child_nn" || next.Constraints.NotNull[0].OID != 32101 || next.Constraints.NotNull[0].PartitionOrigin == nil || next.Constraints.NotNull[0].PartitionOrigin.Local || next.Constraints.NotNull[0].PartitionOrigin.Count() != 1 || child.Constraints.NotNull[0].PartitionOrigin != nil {
		t.Fatal("NN identity or source changed")
	}
	next.Membership = &catalog.PartitionMembership{Parent: parent.Address()}
	view = inheritanceUnitView(e, parent, next)
	local, count := pgcatalog.NonuniqueConstraintProvenance(view, next, "child_nn", 2, false)
	if local || count != 1 {
		t.Fatal(local, count)
	}
	child.Columns[1].Nullable = true
	if _, err := partition.AttachSchema(ctx, view, parent, child); err == nil {
		t.Fatal("missing required NN accepted")
	}
	child.Columns[1].Nullable = false
	child.Columns[1].Usage = enginetest.Usage(e, sqltype.Int8)
	if _, err := partition.AttachSchema(ctx, view, parent, child); err == nil {
		t.Fatal("different storage type accepted")
	}
}

func TestPartitionAttachProof(t *testing.T) {
	e := engine.New()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	parent := inheritanceUnitRelation(e, "parent", 32020, "k")
	child := inheritanceUnitRelation(e, "child", 32021, "k")
	usage := parent.Columns[0].Usage
	class, supported := sqltype.DefaultIndexClass(usage.Type)
	if !supported {
		t.Fatal("missing default index class")
	}
	ordering, err := operatorFamilyTestOrdering(usage, class)
	if err != nil {
		t.Fatal(err)
	}
	parent.Partition = &catalog.PartitionDefinition{Keys: []catalog.PartitionKeyEntry{{Attribute: 1, Usage: usage, Class: class, Comparison: ordering, Label: "k"}}}
	view := inheritanceUnitView(e, parent, child)
	ref := e.Catalog.Domain.Ref(view.Epoch(), child.Address())
	ref.Address.SubID = 1
	key := plan.ColumnExpr{Info: expr.Info{Usage: usage, Property: expr.Properties{RowDependent: true}}, Origin: ref, Scope: 1, Frame: 1, Slot: 0}
	boolean := enginetest.Usage(e, sqltype.Bool)
	value := func(n int64) sqltype.Value {
		v, err := sqltype.Integer(usage.Type, n)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	cmp := func(operator string, n int64) expr.Expr {
		operators := map[string]sqltype.ComparisonOperator{"<": sqltype.CompareLess, ">=": sqltype.CompareGreaterEqual}
		predicate, err := sqltype.BindComparisonPredicate(operators[operator], usage.Type, usage.Type, boolean.Type, usage.Collation, false)
		if err != nil {
			t.Fatal(err)
		}
		return plan.ComparisonExpr{Info: expr.Info{Usage: boolean, Property: expr.Properties{RowDependent: true}}, Left: key, Right: plan.LiteralExpr{Info: expr.Info{Usage: usage}, Value: value(n)}, Predicate: predicate, Operator: operator}
	}
	and := func(a, b expr.Expr) expr.Expr {
		return plan.LogicalExpr{Info: expr.Info{Usage: boolean}, Left: a, Right: b, Op: parser.LogicalAnd}
	}
	or := func(a, b expr.Expr) expr.Expr {
		return plan.LogicalExpr{Info: expr.Info{Usage: boolean}, Left: a, Right: b, Op: parser.LogicalOr}
	}
	bounds := and(cmp(">=", 1), cmp("<", 3))
	bound := &catalog.PartitionMembership{Parent: parent.Address(), Lower: []catalog.PartitionDatum{{Value: value(1)}}, Upper: []catalog.PartitionDatum{{Value: value(3)}}}
	check := func(exclude, want bool) {
		t.Helper()
		got, err := partition.ConstraintProven(op.Context(), sqltype.InputEnvironment{}, view, parent, child, bound, exclude)
		if err != nil || got != want {
			t.Fatal(got, want, err)
		}
	}
	child.Constraints.Check = []catalog.CheckConstraint{{Name: "bounds", Expression: bounds}}
	check(false, false) // nullable CHECK permits UNKNOWN
	child.Constraints.NotNull = []catalog.NotNullConstraint{{Attribute: 1}}
	check(false, true)
	child.Constraints.NotNull[0].NotValid = true
	check(false, false)
	child.Constraints.NotNull = nil
	child.Constraints.Check[0].Expression = and(plan.NullTestExpr{Info: expr.Info{Usage: boolean}, Child: key, Not: true}, bounds)
	check(false, true)
	child.Constraints.Check[0].NotValid = true
	check(false, false)
	child.Constraints.Check[0].NotValid = false
	child.Constraints.Check[0].NoInherit = true
	check(false, true) // local validated NO INHERIT remains a scan proof
	child.Constraints.Check[0].Expression = or(cmp("<", 1), cmp(">=", 3))
	check(true, true) // NULL belongs to the range complement
	child.Constraints.Check[0].NotValid = true
	check(true, false)
	goal := partition.ProofTuple([]catalog.PartitionDatum{{Value: value(1)}, {Kind: -1}}, 0, true)
	if goal.Op != "or" || goal.Right.Op != "=" {
		t.Fatal("MINVALUE suffix did not simplify lexicographic goal", goal)
	}
}
