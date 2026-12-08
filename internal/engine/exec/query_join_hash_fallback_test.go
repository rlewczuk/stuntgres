package exec

import (
	"context"
	"errors"
	"slices"
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// A structural datum normally retains the first successful presentation.
// Inject one rendering failure; the same real datum then compares normally
// when the ordinary scan reaches it. NULL pairs never render it.
type joinHashTestTree struct {
	text    string
	first   error
	renders int
}

func (tree *joinHashTestTree) StructuralOutput(ctx context.Context) (string, error) {
	tree.renders++
	if tree.renders == 1 && tree.first != nil {
		return "", tree.first
	}
	return tree.text, ctx.Err()
}

func (tree *joinHashTestTree) PostgresNodeTree() *sqltype.NodeTreePayload {
	payload, err := sqltype.NewNodeTreeString(tree.text)
	if err != nil {
		panic(err)
	}
	return payload
}

func TestJoinLeftExpressionHashFallback(t *testing.T) {
	types := jsonObjectUnitTypes()
	integer, tree, boolean := types[sqltype.Int4], types[sqltype.PgNodeTree], types[sqltype.Bool]
	idUsage, keyUsage := integer.Usage(), tree.Usage()
	comparison, err := sqltype.BindComparisonPredicate(sqltype.CompareEqual, tree, tree, boolean, keyUsage.Collation, false)
	if err != nil {
		t.Fatal(err)
	}
	column := func(slot int) plan.ColumnExpr {
		return plan.ColumnExpr{Info: expr.Info{Usage: keyUsage, Property: expr.Properties{RowDependent: true}}, Scope: 1, Frame: 1, Slot: slot}
	}
	input := plan.QuerySchema{{Usage: idUsage}, {Usage: keyUsage}}
	project := &plan.ProjectNode{QuerySchema: input[1:], Frame: 2, Child: &plan.SingletonNode{}, Expressions: []expr.Expr{column(1)}}
	predicate := plan.ComparisonExpr{
		Info: expr.Info{Usage: boolean.Usage(), Property: expr.Properties{RowDependent: true, StageDependent: true}},
		Left: plan.SubqueryExpr{Info: expr.Info{Usage: keyUsage, Property: expr.Properties{RowDependent: true, StageDependent: true}},
			Kind: parser.SubqueryScalar, QueryPlan: &plan.Query{Root: project}},
		Right: column(3), Operator: "=", Predicate: comparison,
	}
	for _, tc := range []struct {
		name   string
		probe  bool
		cancel bool
	}{
		{"build", false, false}, {"probe", true, false},
		{"build_canceled", false, true}, {"probe_canceled", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fault := &joinHashTestTree{text: "a", first: errors.New("injected key rendering error")}
			if tc.cancel {
				// A provider's context failure must propagate even while
				// the enclosing stage's own context is still live.
				fault.first = context.Canceled
			}
			datum := func(payload *joinHashTestTree) sqltype.Value {
				t.Helper()
				value, err := sqltype.Tree(tree, payload)
				if err != nil {
					t.Fatal(err)
				}
				return value
			}
			row := func(id int64, key sqltype.Value) []expr.Expr {
				t.Helper()
				value, err := sqltype.Integer(integer, id)
				if err != nil {
					t.Fatal(err)
				}
				return []expr.Expr{plan.LiteralExpr{Info: expr.Info{Usage: idUsage}, Value: value}, plan.LiteralExpr{Info: expr.Info{Usage: keyUsage}, Value: key}}
			}
			null, a, b := sqltype.ResultNull(keyUsage), datum(&joinHashTestTree{text: "a"}), datum(&joinHashTestTree{text: "b"})
			leftA, rightA := a, a
			if tc.probe {
				leftA = datum(fault)
			} else {
				rightA = datum(fault)
			}
			join := &plan.JoinNode{Kind: parser.JoinLeft, Frame: 1, LeftWidth: 2, RightWidth: 2, Predicate: predicate,
				QuerySchema: plan.QuerySchema{input[0], input[1], input[0], input[1]},
				Left:        &plan.ValuesNode{QuerySchema: input, Rows: [][]expr.Expr{row(1, null), row(2, leftA), row(3, b)}},
				Right:       &plan.ValuesNode{QuerySchema: input, Rows: [][]expr.Expr{row(10, null), row(20, rightA), row(21, a), row(30, b)}},
			}
			if !HashJoinEligible(join, 1, catalog.Read{}) || fault.renders != 0 {
				t.Fatal("metadata did not admit the deterministic key without evaluating it")
			}
			observedCtx, observed := Observe(context.Background(), false)
			observed.Register(join)
			state := &State{Source: &Source{Kind: SourceSingleton}}
			defer state.ReleaseMemberships()
			stage, err := OpenNode(observedCtx, state, join)
			if err != nil {
				t.Fatal(err)
			}
			defer stage.Close()
			var got [][2]int64
			for {
				i, present, failure := stage.NextOccurrence(observedCtx)
				if failure != nil {
					var prefix [][2]int64
					if tc.probe {
						prefix = [][2]int64{{1, 0}}
					}
					if !tc.cancel || !errors.Is(failure, context.Canceled) || fault.renders != 1 || !slices.Equal(got, prefix) {
						t.Fatalf("cancellation did not stop the strategy: rows %v, renders %d, error %v", got, fault.renders, failure)
					}
					return
				}
				if !present {
					break
				}
				row := stage.Source.Row(stage.Index(i))
				left, err := row[0].Integer()
				if err != nil {
					t.Fatal(err)
				}
				var right int64 // sentinel for the unmatched row's typed NULL
				if !row[2].IsNull() {
					right, err = row[2].Integer()
					if err != nil {
						t.Fatal(err)
					}
				}
				got = append(got, [2]int64{left, right})
			}
			want := [][2]int64{{1, 0}, {2, 20}, {2, 21}, {3, 30}}
			if loops := observed.Actual(project).Loops; tc.cancel || fault.renders != 2 || !slices.Equal(got, want) || loops != 3 {
				t.Fatalf("fallback rows %v, subplan loops %d, renders %d; want %v, 3, 2", got, loops, fault.renders, want)
			}
		})
	}
}
