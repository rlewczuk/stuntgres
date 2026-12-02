package plan

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"stuntgres/internal/engine/expr"
)

// lexicalLeaf is a distinct child: a parameter whose number identifies the slot.
func lexicalLeaf(number int) expr.Expr { return ParameterExpr{Number: number} }

// lexicalNumbers records the slots a callback or the walker sees; -1 is a nil slot.
func lexicalNumber(node expr.Expr) int {
	if node == nil {
		return -1
	}
	return node.(ParameterExpr).Number
}

func walkedNumbers(node expr.Expr) []int {
	var seen []int
	ExpressionChildren(node, func(child expr.Expr) { seen = append(seen, lexicalNumber(child)) })
	return seen
}

// lexicalSamples holds one instance of every core node MapLexicalChildren maps, with
// distinct leaf children and a nil slot where the type has an optional one.
func lexicalSamples() map[string]expr.Expr {
	l := lexicalLeaf
	return map[string]expr.Expr{
		"SelectedOperator":           SelectedOperatorExpr{Provider: l(1)},
		"ViewQualification":          ViewQualificationExpr{Predicates: []expr.Expr{l(1), l(2)}, User: l(3)},
		"ViewQualificationNilUser":   ViewQualificationExpr{Predicates: []expr.Expr{l(1)}},
		"Row":                        RowExpr{Fields: []expr.Expr{l(1), l(2), l(3)}},
		"Field":                      FieldExpr{Base: l(1)},
		"Array":                      ArrayExpr{Elements: []expr.Expr{l(1), l(2)}},
		"Subscript":                  SubscriptExpr{Base: l(1), Subscripts: []BoundArraySubscript{{Upper: l(2)}, {Lower: l(3), Upper: l(4)}}},
		"Coercion":                   CoercionExpr{Child: l(1)},
		"Collation":                  CollationExpr{Child: l(1)},
		"Arithmetic":                 ArithmeticExpr{Left: l(1), Right: l(2)},
		"ArithmeticUnary":            ArithmeticExpr{Right: l(1)},
		"Bitwise":                    BitwiseExpr{Left: l(1), Right: l(2)},
		"RowComparison":              RowComparisonExpr{Comparisons: []ComparisonExpr{{Left: l(1), Right: l(2)}, {Left: l(3), Right: l(4)}}},
		"ScalarArrayComparison":      ScalarArrayComparisonExpr{Left: l(1), Items: []expr.Expr{l(2), l(3)}},
		"ScalarArrayComparisonArray": ScalarArrayComparisonExpr{Left: l(1), Array: l(2)},
		"Comparison":                 ComparisonExpr{Left: l(1), Right: l(2)},
		"Like":                       LikeExpr{Left: l(1), Right: l(2)},
		"Logical":                    LogicalExpr{Left: l(1), Right: l(2)},
		"LogicalNot":                 LogicalExpr{Left: l(1)},
		"Distinct":                   DistinctExpr{Left: l(1), Right: l(2)},
		"NullTest":                   NullTestExpr{Child: l(1)},
		"TruthTest":                  TruthTestExpr{Child: l(1)},
		"Conditional":                ConditionalExpr{Args: []expr.Expr{l(1), l(2), l(3)}},
		"ExtensionPaths":             ExtensionPathsExpr{Arg: l(1)},
	}
}

func identityChild(child expr.Expr) (expr.Expr, bool, error) { return child, false, nil }

func TestMapLexicalChildrenFollowsExpressionChildren(t *testing.T) {
	for name, node := range lexicalSamples() {
		t.Run(name, func(t *testing.T) {
			walked := walkedNumbers(node)
			if len(walked) == 0 {
				t.Fatalf("sample has no lexical children")
			}
			var seen []int
			got, changed, err := MapLexicalChildren(node, nil, func(child expr.Expr) (expr.Expr, bool, error) {
				seen = append(seen, lexicalNumber(child))
				return child, false, nil
			})
			if err != nil || changed || !slices.Equal(seen, walked) || !reflect.DeepEqual(got, node) {
				t.Fatalf("identity: seen %v walked %v changed %v err %v", seen, walked, changed, err)
			}
			if allocs := testing.AllocsPerRun(20, func() { _, _, _ = MapLexicalChildren(node, nil, identityChild) }); allocs != 0 {
				t.Fatalf("identity allocates %v times", allocs)
			}

			replaced, changed, err := MapLexicalChildren(node, nil, func(child expr.Expr) (expr.Expr, bool, error) {
				if child == nil {
					return nil, false, nil
				}
				return lexicalLeaf(lexicalNumber(child) + 100), true, nil
			})
			want := make([]int, len(walked))
			for i, number := range walked {
				want[i] = number
				if number >= 0 {
					want[i] = number + 100
				}
			}
			if err != nil || !changed || !slices.Equal(walkedNumbers(replaced), want) || !slices.Equal(walkedNumbers(node), walked) {
				t.Fatalf("replace: got %v want %v, original now %v", walkedNumbers(replaced), want, walkedNumbers(node))
			}

			failure := errors.New("stop")
			for k := range walked {
				calls := 0
				got, changed, err := MapLexicalChildren(node, nil, func(child expr.Expr) (expr.Expr, bool, error) {
					calls++
					if calls == k+1 {
						return nil, false, failure
					}
					return lexicalLeaf(99), true, nil
				})
				if err != failure || changed || calls != k+1 || !reflect.DeepEqual(got, node) {
					t.Fatalf("error at %d: calls %d changed %v err %v", k, calls, changed, err)
				}
			}

			edited, changed, err := MapLexicalChildren(node, func(info expr.Info) expr.Info {
				info.Property.StageDependent = true
				return info
			}, identityChild)
			info := reflect.ValueOf(edited).FieldByName("Info").Interface().(expr.Info)
			if err != nil || !changed || !info.Property.StageDependent || !slices.Equal(walkedNumbers(edited), walked) ||
				reflect.ValueOf(node).FieldByName("Info").Interface().(expr.Info).Property.StageDependent {
				t.Fatalf("info edit: changed %v err %v info %+v", changed, err, info.Property)
			}
		})
	}
}

func TestMapLexicalChildrenLeavesOtherCoreNodes(t *testing.T) {
	l := lexicalLeaf
	for name, node := range map[string]expr.Expr{
		"Case":              CaseExpr{Test: l(1), Otherwise: l(2)},
		"Subquery":          SubqueryExpr{Comparisons: []ComparisonExpr{{Left: l(1)}}},
		"AssignmentValue":   AssignmentValueExpr{Base: l(1), Value: l(2)},
		"DomainValue":       DomainValueExpr{},
		"EarthCheck":        EarthCheckExpr{},
		"Grouping":          GroupingExpr{Args: []expr.Expr{l(1)}},
		"MergeAction":       MergeActionExpr{},
		"UpdateOutput":      UpdateOutputExpr{},
		"ReturningColumn":   ReturningColumnExpr{Value: l(1)},
		"ReturningWholeRow": ReturningWholeRowExpr{Members: []expr.Expr{l(1)}},
		"InstalledText":     InstalledTextExpr{},
		"Leaf":              l(1),
	} {
		t.Run(name, func(t *testing.T) {
			got, changed, err := MapLexicalChildren(node, func(info expr.Info) expr.Info { return info }, func(expr.Expr) (expr.Expr, bool, error) {
				t.Fatalf("child called")
				return nil, false, nil
			})
			if err != nil || changed || !reflect.DeepEqual(got, node) {
				t.Fatalf("changed %v err %v", changed, err)
			}
		})
	}
}
