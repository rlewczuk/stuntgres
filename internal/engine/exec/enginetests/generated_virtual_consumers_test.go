package enginetests_test

import (
	"context"
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

func TestGeneratedVirtualMissingIdentity(t *testing.T) {
	_, _, d := generatedUnitDescriptor(t)
	typ := d.Columns[0].Usage.Type
	one, _ := sqltype.Integer(typ, 1)
	calls := 0
	column := plan.ColumnExpr{Info: expr.Info{Usage: typ.Usage()}, Scope: 1, Frame: 1, Slot: 0, RowWidth: 1, QueryOccurrence: 1, Virtual: generatedOccurrenceProbe{Info: expr.Info{Usage: typ.Usage()}, calls: &calls, value: one}}
	for _, state := range []*exec.State{nil, {}, {Source: &exec.Source{Identity: exec.SourceIdentity{
		Occurrence: 4,
	}}}, {Source: &exec.Source{Sources: []*exec.Source{nil}}}} {
		c := exec.Context{EvalStatement: exec.EvalStatement{Context: context.Background()}, EvalFrame: exec.EvalFrame{Scope: 1, Frame: 1, Row: []sqltype.Value{sqltype.Null(typ)}, Query: state}}
		if _, err := column.Eval(&c); err == nil || calls != 0 {
			t.Fatal("missing authority succeeded or demanded recipe", err, calls)
		}
	}
	c := exec.Context{EvalStatement: exec.EvalStatement{Context: context.Background()}, EvalFrame: exec.EvalFrame{Scope: 1, Frame: 1, Row: []sqltype.Value{sqltype.Null(typ)}, Query: &exec.State{Source: &exec.Source{Identity: exec.SourceIdentity{Occurrence: 4}}}, QueryRow: exec.QueryRowIdentity{Occurrences: []int{4}, Provenance: []int{0}}}}
	column.QueryOccurrence = 2
	if _, err := column.Eval(&c); err == nil || calls != 0 {
		t.Fatal("invalid local occurrence did not fail", err, calls)
	}
	column.QueryOccurrence = 1
	c.QueryRow.Provenance = nil
	if _, err := column.Eval(&c); err == nil || calls != 0 {
		t.Fatal("inconsistent identity width did not fail", err, calls)
	}
}

func TestGeneratedVirtualExecutableNestedDemand(t *testing.T) {
	_, _, d := generatedUnitDescriptor(t)
	typ := d.Columns[0].Usage.Type
	column := plan.ColumnExpr{Info: expr.Info{Usage: typ.Usage()}, Virtual: plan.LiteralExpr{Info: expr.Info{Usage: typ.Usage()}, Value: sqltype.Null(typ)}, QueryOccurrence: 1}
	query := &plan.Query{Root: &plan.ProjectNode{Expressions: []expr.Expr{column}}}
	edge := plan.SubqueryExpr{Info: expr.Info{Usage: typ.Usage()}, QueryPlan: query}
	if !exec.BoundHasIdentityReads(plan.CaseExpr{Info: expr.Info{Usage: typ.Usage()}, Otherwise: edge}) {
		t.Fatal("executable scalar query demand was not found")
	}
	edge.CTEEdge = true
	if exec.BoundHasIdentityReads(edge) || exec.QueryHasIdentityReads(&plan.ProjectNode{AnalysisExpressions: []expr.Expr{edge}}) {
		t.Fatal("unused WITH definition acquired runtime demand")
	}
	column.QueryOccurrence = 0
	if exec.BoundHasIdentityReads(column) {
		t.Fatal("owner recipe acquired query demand")
	}
}

func TestGeneratedVirtualWindowInputIdentityAdapter(t *testing.T) {
	_, _, d := generatedUnitDescriptor(t)
	typ := d.Columns[0].Usage.Type
	one, _ := sqltype.Integer(typ, 1)
	two, _ := sqltype.Integer(typ, 2)
	leaf := &exec.Source{Kind: exec.SourceAnonymous, Anonymous: [][]sqltype.Value{{one}, {two}}, Identity: exec.SourceIdentity{Occurrence: 7}}
	lineage := &exec.QueryLockLineage{Stage: leaf, Selection: []int{0, 1}}
	input := &exec.Source{Kind: exec.SourceAnonymous, Anonymous: [][]sqltype.Value{{one}, {two}}, Lineage: lineage}
	window := &exec.Source{Input: input, Kind: exec.SourceWindow, Window: exec.WindowRows{Count: 2, Indices: []int{1, 0}}, Scratch: make([]sqltype.Value, 1)}
	if value, _ := window.Row(0)[0].Integer(); value != 2 {
		t.Fatal("row adapter did not translate", value)
	}
	if got := exec.AppendQueryProvenance(nil, window, 0); !reflect.DeepEqual(got, []int{1}) {
		t.Fatal("provenance used a different input row", got)
	}
	versions := exec.AppendQueryVersions(nil, window, 0, nil)
	if len(versions) != 1 || !reflect.DeepEqual(versions[0].Values, leaf.Row(1)) {
		t.Fatal("versions used a different input row", versions)
	}
	exec.SetQueryLineage(window, 0)
	if lineage.CurrentIndex != 1 {
		t.Fatal("lineage used a different input row", lineage.CurrentIndex)
	}
	exec.SetQueryLineage(window, exec.AbsentQueryIndex)
	if lineage.CurrentIndex != exec.AbsentQueryIndex || !reflect.DeepEqual(exec.AppendQueryProvenance(nil, window, exec.AbsentQueryIndex), []int{exec.AbsentQueryIndex}) {
		t.Fatal("adapter lost absence")
	}
}

func TestGeneratedVirtualScheduledProjectionIdentity(t *testing.T) {
	_, _, d := generatedUnitDescriptor(t)
	typ := d.Columns[0].Usage.Type
	one, _ := sqltype.Integer(typ, 1)
	for _, present := range []bool{false, true} {
		calls := 0
		probe := generatedOccurrenceProbe{Info: expr.Info{Usage: typ.Usage()}, calls: &calls, value: one}
		column := plan.ColumnExpr{Info: expr.Info{Usage: typ.Usage()}, Scope: 1, Frame: 1, Slot: 1, Virtual: probe, RowWidth: 2, QueryOccurrence: 1}
		index := exec.AbsentQueryIndex
		wantCalls := 0
		if present {
			index = 0
			wantCalls = 1
		}
		joined := &exec.Source{Kind: exec.SourceMaterialized, Flat: exec.FlatRows{Width: 2, Count: 1}, Anonymous: [][]sqltype.Value{{sqltype.Null(typ), sqltype.Null(typ)}}, Identity: exec.SourceIdentity{Occurrence: 4, Occurrences: []int{4}, Provenance: []int{index}}}
		state := &exec.State{Source: joined, IdentityReads: true}
		node := &plan.EvaluationNode{QuerySchema: d.Columns, Child: &plan.SourceNode{QuerySchema: d.Columns, Occurrence: 0}, Expressions: []expr.Expr{plan.CaseExpr{Info: expr.Info{Usage: typ.Usage()}, Otherwise: column}}}
		stage, err := exec.OpenEvaluationNode(context.Background(), state, node)
		if err != nil {
			t.Fatal(err)
		}
		i, ok, err := stage.NextOccurrence(context.Background())
		if err != nil || !ok || stage.OrderRow(i)[0].IsNull() == present || calls != wantCalls {
			t.Fatal("scheduled cache lost identity", present, ok, err, calls)
		}
		if !joined.Anonymous[0][1].IsNull() || column.QueryOccurrence != 1 {
			t.Fatal("scheduled evaluation mutated physical input")
		}
		if err := stage.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGeneratedVirtualRetainedViewProjectionIdentity(t *testing.T) {
	_, _, d := generatedUnitDescriptor(t)
	typ := d.Columns[0].Usage.Type
	one, _ := sqltype.Integer(typ, 1)
	for _, present := range []bool{false, true} {
		calls, index, wantCalls := 0, exec.AbsentQueryIndex, 0
		if present {
			index, wantCalls = 0, 1
		}
		input := &exec.Source{Kind: exec.SourceMaterialized, Flat: exec.FlatRows{Width: 2, Count: 1}, Anonymous: [][]sqltype.Value{{sqltype.Null(typ), sqltype.Null(typ)}}, Identity: exec.SourceIdentity{Occurrence: 4, Occurrences: []int{4}, Provenance: []int{index}}}
		probe := generatedOccurrenceProbe{Info: expr.Info{Usage: typ.Usage()}, calls: &calls, value: one}
		column := plan.ColumnExpr{Info: expr.Info{Usage: typ.Usage()}, Scope: 1, Frame: 1, Slot: 1, RowWidth: 2, QueryOccurrence: 1, Virtual: probe}
		schema := plan.QuerySchema{d.Columns[1]}
		project := &plan.ProjectNode{QuerySchema: schema, Frame: 1, Child: &plan.SourceNode{QuerySchema: d.Columns, Occurrence: 0}, Expressions: []expr.Expr{column}}
		view := &exec.Source{Kind: exec.SourceMaterialized, Flat: exec.FlatRows{Width: 1}, Nested: exec.NestedQuery{Root: project, Inputs: input}}
		state := &exec.State{Source: view}
		stage, err := exec.OpenSourceStage(context.Background(), state, view, schema)
		if err != nil {
			t.Fatal(err)
		}
		_, ok, err := stage.NextOccurrence(context.Background())
		if err != nil || !ok || view.Flat.Values[0].IsNull() == present || calls != wantCalls {
			t.Fatal("retained view projection lost inner identity", present, ok, err, calls)
		}
		if view.Flat.Values[0].Type() != typ || !input.Anonymous[0][1].IsNull() {
			t.Fatal("view materialization lost type or mutated physical input")
		}
		if err := stage.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGeneratedVirtualSelectedOrdinalIdentity(t *testing.T) {
	_, _, d := generatedUnitDescriptor(t)
	typ := d.Columns[0].Usage.Type
	one, _ := sqltype.Integer(typ, 1)
	calls := 0
	probe := generatedOccurrenceProbe{Info: expr.Info{Usage: typ.Usage()}, calls: &calls, value: one}
	column := plan.ColumnExpr{Info: expr.Info{Usage: typ.Usage()}, Scope: 1, Frame: 1, Slot: 1, Virtual: probe, RowWidth: 2, QueryOccurrence: 1}
	source := &exec.Source{
		Kind: exec.SourceMaterialized, Flat: exec.FlatRows{
			Width: 2,
			Count: 3,
		}, Identity: exec.SourceIdentity{
			Occurrence:  4,
			Occurrences: []int{4},
			Provenance:  []int{0, exec.AbsentQueryIndex, 1},
		},
		Anonymous: [][]sqltype.Value{
			{sqltype.Null(typ), sqltype.Null(typ)},
			{sqltype.Null(typ), sqltype.Null(typ)},
			{sqltype.Null(typ), sqltype.Null(typ)},
		},
	}
	state := &exec.State{Source: source, IdentityReads: true}
	stage := exec.Stage{
		Source: source, Columns: []catalog.Column{d.Columns[1]},
		Expressions: []expr.Expr{column}, Retain: true,
		Permutation: []int{2, 0, 1},
		Evaluation:  exec.Context{EvalFrame: exec.EvalFrame{Scope: 1, Frame: 1, Query: state}},
	}
	dst := make([]sqltype.Value, 1)
	for _, seek := range []struct {
		position, ordinal int
		present           bool
	}{
		{2, 0, true},  // frontier absent, selected occurrence present
		{0, 2, false}, // frontier present, selected occurrence absent
		{3, 1, true},  // frontier at EOF, selected occurrence present
		{3, 2, false}, // frontier at EOF, selected occurrence absent
	} {
		stage.Position = seek.position
		before := calls
		ok, err := stage.ProjectOrdinal(context.Background(), seek.ordinal, dst)
		wantCalls := before
		if seek.present {
			wantCalls++
		}
		if err != nil || !ok || dst[0].Type() != typ || dst[0].IsNull() == seek.present || calls != wantCalls {
			t.Fatal("selected ordinal lost virtual identity", seek, ok, err, dst, calls)
		}
		if stage.Position != seek.position {
			t.Fatal("random projection advanced sequential frontier", stage.Position, seek)
		}
	}
	stage.Position = 3
	before := calls
	if ok, err := stage.ProjectOrdinal(context.Background(), 3, dst); err != nil || ok || calls != before {
		t.Fatal("EOF projected a nonexistent occurrence", ok, err, calls)
	}
	for _, row := range source.Anonymous {
		if !row[0].IsNull() || !row[1].IsNull() {
			t.Fatal("generated projection mutated physical input", row)
		}
	}
	if err := stage.Close(); err != nil {
		t.Fatal(err)
	}
}

func generatedUnitDescriptor(t *testing.T) (*core.Engine, catalog.Read, *catalog.Relation) {
	t.Helper()
	e := engine.New()
	view := e.CatalogRead()
	integer, ok := view.LookupType(sqltype.Int4)
	if !ok {
		t.Fatal("missing int4")
	}
	var namespace ids.ObjectAddress
	for address, descriptor := range view.Descriptors() {
		if descriptor.Kind() == ids.NamespaceObject && descriptor.Name() == "public" {
			namespace = address
			break
		}
	}
	d := &catalog.Relation{ObjectAddress: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 25000}, ObjectNamespace: namespace, ObjectName: "g", ObjectRevision: 1, Columns: []catalog.Column{{Name: "a", Usage: integer.Usage(), Nullable: true}, {Name: "b", Usage: integer.Usage(), Nullable: true}}, Attributes: []int32{1, 2}, ColumnMeta: catalog.ColumnMetadata{HighWater: 2}, Index: map[string]int{"a": 0, "b": 1}}
	return e, view, d
}

type generatedOccurrenceProbe struct {
	expr.Info
	calls *int
	value sqltype.Value
	err   error
}

func (e generatedOccurrenceProbe) Eval(expr.Context) (sqltype.Value, error) {
	*e.calls++
	return e.value, e.err
}
