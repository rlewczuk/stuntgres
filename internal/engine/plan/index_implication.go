package plan

import (
	"cmp"
	"context"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// implicationListLimit is the longest list that is compared element by element,
// as in PostgreSQL.
const implicationListLimit = 100

// Implies reports whether every row that satisfies all conjuncts of a filter
// satisfies predicate. It does not know every implication: false means unknown.
// Each conjunct of predicate must follow from one of the filter:
//
//   - the same expression, or for a boolean x: x, NOT x, x = true, x = false;
//   - x IS NOT NULL from a comparison of x or a list of wanted values;
//   - a comparison of x with constants from one that admits no other values.
func (m *IndexMatcher) Implies(conjuncts []expr.Expr, predicate *catalog.IndexPredicate) bool {
	definition, _ := Conjuncts(nil, predicate.Definition)
	execution, _ := Conjuncts(nil, predicate.Execution)
	for i, wanted := range definition {
		if !slices.ContainsFunc(conjuncts, func(given expr.Expr) bool {
			return m.implies(given, wanted) || len(execution) == len(definition) && m.implies(given, execution[i])
		}) {
			return false
		}
	}
	return true
}

func (m *IndexMatcher) implies(given, wanted expr.Expr) bool {
	given, holds := truthForm(given)
	wanted, wantedHolds := truthForm(wanted)
	if m.same(given, wanted) {
		return holds == wantedHolds
	}
	if !wantedHolds {
		return false
	}
	if test, ok := wanted.(NullTestExpr); ok {
		return test.Not && m.notNull(given, holds, test.Child)
	}
	if !holds {
		return false
	}
	a, ok := m.constantSet(given)
	if !ok {
		return false
	}
	b, ok := m.constantSet(wanted)
	return ok && m.same(a.x, b.x) && a.within(&b)
}

// truthForm returns what e says to be true or, if holds is false, to be false.
func truthForm(e expr.Expr) (of expr.Expr, holds bool) {
	holds = true
	for {
		switch n := e.(type) {
		case LogicalExpr:
			if n.Op != parser.LogicalNot {
				return e, holds
			}
			e, holds = n.Left, !holds
		case ComparisonExpr:
			operand, ok := newBtreeOperand(n.Info, n.RoutineRef, n.Predicate, n.Left.ResultUsage().Type, n.Right.ResultUsage().Type)
			if !ok || n.Named || operand.strategy != btreeEqualStrategy || operand.left.ID() != sqltype.Bool || operand.right.ID() != sqltype.Bool {
				return e, holds
			}
			x := n.Left
			value, ok := implicationConstant(n.Right)
			if !ok {
				x = n.Right
				value, ok = implicationConstant(n.Left)
			}
			if !ok {
				return e, holds
			}
			truth, err := TruthOf(value)
			if err != nil || truth == Unknown {
				return e, holds
			}
			e, holds = x, holds == (truth == True)
		default:
			return e, holds
		}
	}
}

// notNull reports whether given can be true, or false if holds is false, only
// if x is not NULL. A row value counts as NULL by its fields: that is not known.
func (m *IndexMatcher) notNull(given expr.Expr, holds bool, x expr.Expr) bool {
	x = WithoutRelabels(x)
	if t := x.ResultUsage().Type.BaseType(); t.IsComposite() || t.ID() == sqltype.Record {
		return false
	}
	is := func(e expr.Expr) bool { return m.same(WithoutRelabels(e), x) }
	switch n := given.(type) {
	case ComparisonExpr:
		if builtinComparison(n.Info, n.RoutineRef) && (is(n.Left) || is(n.Right)) {
			return true
		}
	case ScalarArrayComparisonExpr:
		// With ALL, and to be false, an empty array suffices.
		if holds && !n.All && builtinComparison(n.Info, n.RoutineRef) && is(n.Left) {
			return true
		}
	}
	return is(given)
}

// builtinComparison admits only comparisons that are strict.
func builtinComparison(info expr.Info, named ids.ObjectRef) bool {
	return named == (ids.ObjectRef{}) && info.RoutineReference != nil && info.RoutineRecipeReference == nil
}

// constantSet is the set of the values that a comparison of x admits: those of
// a list, or all on one side of the only value, or all but that value.
type constantSet struct {
	x         expr.Expr
	strategy  int16 // Of the comparison with x on the left, or btreeUnequal.
	values    []sqltype.Value
	collation sqltype.CollationRef
	compare   func(a, b sqltype.Value) (int, error)
}

// constantSet analyzes a comparison with constants. Its operator must be that
// of the default B-tree family, by which the values are compared too, or <>.
func (m *IndexMatcher) constantSet(e expr.Expr) (constantSet, bool) {
	var set constantSet
	var operand btreeOperand
	var ok bool
	switch n := e.(type) {
	case ComparisonExpr:
		left, right := n.Left.ResultUsage().Type, n.Right.ResultUsage().Type
		if operand, ok = newBtreeOperand(n.Info, n.RoutineRef, n.Predicate, left, right); !ok {
			operand, ok = newComparisonOperand(sqltype.CompareNotEqual, n.Info, n.RoutineRef, n.Predicate, left, right)
		}
		if !ok || n.Named {
			return set, false
		}
		set.x, set.strategy = n.Left, operand.strategy
		value, ok := implicationConstant(n.Right)
		if !ok {
			set.x = n.Right
			if set.strategy != btreeUnequal {
				set.strategy = 6 - operand.strategy
			}
			if value, ok = implicationConstant(n.Left); !ok {
				return set, false
			}
		}
		if value.IsNull() {
			return set, false
		}
		set.values = []sqltype.Value{value}
	case ScalarArrayComparisonExpr:
		operand, ok = newBtreeOperand(n.Info, n.RoutineRef, n.Predicate, n.Left.ResultUsage().Type, n.ElementType())
		if !ok || n.All || operand.strategy != btreeEqualStrategy {
			return set, false
		}
		set.x, set.strategy = n.Left, btreeEqualStrategy
		if set.values, ok = implicationList(n); !ok {
			return set, false
		}
	default:
		return set, false
	}
	set.x, set.collation = WithoutRelabels(set.x), operand.collation
	key := set.x.ResultUsage().Type
	class, ok := m.Catalog.UniqueDefaultIndexClass(catalog.BtreeMethod.OID(), key)
	if !ok || !btreeLookupTypes(key, operand.left, operand.right) || !familyComparison(m.Catalog, class, operand) {
		return set, false
	}
	if set.compare, ok = constantComparison(key, operand); !ok {
		return set, false
	}
	return set, true
}

// constantComparison compares constants as an operator of the family does.
func constantComparison(key *sqltype.Descriptor, operand btreeOperand) (func(a, b sqltype.Value) (int, error), bool) {
	if BtreeLookupInteger(key) {
		return func(a, b sqltype.Value) (int, error) {
			x, err := a.Integer()
			if err != nil {
				return 0, err
			}
			y, err := b.Integer()
			return cmp.Compare(x, y), err
		}, true
	}
	comparison, err := sqltype.BindComparison(operand.left, operand.right, operand.collation, false)
	if err != nil || comparison.SessionDependent() {
		return nil, false
	}
	return func(a, b sqltype.Value) (int, error) {
		return comparison.Compare(context.Background(), a, b, sqltype.InputEnvironment{})
	}, true
}

// within reports whether other admits every value that s admits, both being
// sets of the same expression under the same collation.
func (s *constantSet) within(other *constantSet) bool {
	if s.collation.ID != other.collation.ID {
		return false
	}
	if s.strategy == btreeUnequal {
		if other.strategy != btreeUnequal {
			return false
		}
		order, err := s.compare(s.values[0], other.values[0])
		return err == nil && order == 0
	}
	if s.strategy != btreeEqualStrategy {
		if other.strategy == btreeUnequal {
			admitted, err := s.admits(other.values[0])
			return err == nil && !admitted
		}
		if other.strategy == btreeEqualStrategy || s.strategy < btreeEqualStrategy != (other.strategy < btreeEqualStrategy) {
			return false
		}
		order, err := s.compare(s.values[0], other.values[0])
		if order == 0 {
			// Only x <= c is not within x < c.
			return err == nil && (s.strategy == other.strategy || s.strategy == 1 || s.strategy == 5)
		}
		return err == nil && order < 0 == (s.strategy < btreeEqualStrategy)
	}
	return !slices.ContainsFunc(s.values, func(value sqltype.Value) bool {
		admitted, err := other.admits(value)
		return err != nil || !admitted
	})
}

// admits reports whether value is in the set.
func (s *constantSet) admits(value sqltype.Value) (bool, error) {
	for _, bound := range s.values {
		order, err := s.compare(value, bound)
		if err != nil {
			return false, err
		}
		admitted := order == 0
		switch s.strategy {
		case btreeUnequal:
			admitted = order != 0
		case 1:
			admitted = order < 0
		case 2:
			admitted = order <= 0
		case 4:
			admitted = order >= 0
		case 5:
			admitted = order > 0
		}
		if admitted {
			return true, nil
		}
	}
	return false, nil
}

// implicationList returns the elements of a short list of constants that are
// not NULL: a NULL equals nothing.
func implicationList(n ScalarArrayComparisonExpr) ([]sqltype.Value, bool) {
	items := n.Items
	var values []sqltype.Value
	if array, ok := n.Array.(ArrayExpr); ok && !array.Multidimensional {
		items = array.Elements
	} else if n.Array != nil {
		array, ok := implicationConstant(n.Array)
		if !ok || array.IsNull() || array.ArrayLen() > implicationListLimit {
			return nil, false
		}
		for i := range array.ArrayLen() {
			values = append(values, array.ArrayElement(i))
		}
	}
	if len(items) > implicationListLimit {
		return nil, false
	}
	for _, item := range items {
		value, ok := implicationConstant(item)
		if !ok {
			return nil, false
		}
		values = append(values, value)
	}
	return slices.DeleteFunc(values, sqltype.Value.IsNull), true
}

// implicationConstant returns the value of a literal, also behind builtin
// conversions, which EXPLAIN does not fold, that no setting influences.
func implicationConstant(e expr.Expr) (sqltype.Value, bool) {
	switch n := e.(type) {
	case LiteralExpr:
		return n.Value, n.Value.Type() == n.Usage.Type
	case CollationExpr:
		return implicationConstant(n.Child)
	case CoercionExpr:
		from, to := n.Child.ResultUsage().Type, n.Usage.Type
		if n.Plan.SessionDependent() || n.Plan.ChecksDomain() || n.Property.Volatility != expr.Immutable || !implicationType(from) || !implicationType(to) {
			return sqltype.Value{}, false
		}
		value, ok := implicationConstant(n.Child)
		if !ok {
			return sqltype.Value{}, false
		}
		value, err := n.Plan.Apply(context.Background(), value, sqltype.InputEnvironment{}, sqltype.OutputEnvironment{})
		return value, err == nil && value.Type() == to
	}
	return sqltype.Value{}, false
}

// implicationType admits the types whose conversions need no catalog.
func implicationType(t *sqltype.Descriptor) bool {
	if t.IsArray() {
		t = t.Element()
	}
	return t.IsBuiltin() && (t.ID() == sqltype.VarChar || btreeLookupTypes(t, t, t))
}
