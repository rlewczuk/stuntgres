package enginetests_test

import (
	"context"
	"testing"

	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

type trueField struct{ value sqltype.Value }

func (f *trueField) ResolveDeferred(context.Context, []sqltype.Value, int) (sqltype.Value, error) {
	return f.value, nil
}

// The first late conjunct resolves the field that the second reads. Deciding
// which conjuncts are late runs for each row and must not allocate.
func TestQualificationLateConjunctsAllocateNothing(t *testing.T) {
	_, _, boolean := plannerTypes(t)
	info := expr.Info{Usage: boolean.Usage(), Property: expr.Properties{RowDependent: true}}
	column := plan.ColumnExpr{Info: info, Scope: 1, Frame: 1}
	unknown := plan.NullTestExpr{Info: info, Child: column}
	q := exec.NewQualification(plan.LogicalExpr{Info: info, Op: parser.LogicalAnd, Left: column, Right: unknown})
	shared := &sqltype.DeferredRow{Resolver: &trueField{sqltype.Boolean(boolean, true)}}
	c := &exec.Context{}
	c.Context, c.Scope, c.Frame, c.Row = context.Background(), 1, 1, make([]sqltype.Value, 1)
	if allocations := testing.AllocsPerRun(100, func() {
		c.Row[0] = sqltype.Deferred(shared, 0)
		if matches, err := q.Matches(c); err != nil || matches {
			panic("the second conjunct was not tested")
		}
	}); allocations != 0 {
		t.Fatal("late conjuncts allocate", allocations)
	}
}
