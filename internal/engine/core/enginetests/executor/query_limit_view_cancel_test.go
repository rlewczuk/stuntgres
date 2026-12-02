package executor_test

import (
	"context"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

func TestQueryLimitViewCancellation(t *testing.T) {
	e := engine.New()
	query, input := enginetest.QueryFixture(t, e, "SELECT id FROM t WHERE f")
	inner := query.Root.(*plan.ProjectNode)
	filter := inner.Child.(*plan.FilterNode)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bt, _ := e.CatalogRead().LookupType(sqltype.Bool)
	calls := 0
	filter.Predicate = enginetest.QueryProbe(bt.Usage(), func(*exec.Context) (sqltype.Value, error) { calls++; cancel(); return sqltype.Boolean(bt, false), nil })
	bridge := &exec.Source{Ref: input.Ref, Nested: exec.NestedQuery{Root: inner, Inputs: input}, Kind: exec.SourceMaterialized, Flat: exec.FlatRows{Width: 1}}
	leaf := &plan.SourceNode{QuerySchema: inner.Schema(), Ref: input.Ref}
	limit := &plan.LimitNode{QuerySchema: inner.Schema(), Child: leaf, Count: queryLimitBound(t, e, 1)}
	outer := &plan.ProjectNode{QuerySchema: inner.Schema(), Child: limit, Expressions: inner.Expressions}
	rows, n, err := exec.Finalize(ctx, outer, bridge, nil)
	if rows != nil || n != 0 || err != context.Canceled || calls != 1 || input.View != nil || bridge.Nested.Stage != nil {
		t.Fatal(rows, n, err, calls, input.View, bridge.Nested.Stage)
	}
}
