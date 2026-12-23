package plan

import (
	"context"
	"math/bits"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// btreeStrategies are the operators of a B-tree family; the first has strategy 1.
var btreeStrategies = [...]sqltype.ComparisonOperator{
	sqltype.CompareLess, sqltype.CompareLessEqual, sqltype.CompareEqual, sqltype.CompareGreaterEqual, sqltype.CompareGreater,
}

const (
	btreeEqualStrategy = 3
	// BtreeSearchLimit is the most searches that several lists together, not
	// one alone, may ask for.
	BtreeSearchLimit = 1000

	// PostgreSQL's assumptions without statistics.
	defaultEqualFraction = 0.005 // Also of IS NULL and of a range with two ends.
	defaultRangeFraction = 1.0 / 3
	defaultListLength    = 10
)

// BtreeLookupTable is what planning knows about one table and its usable B-tree
// indexes. It holds no root: a plan never depends on the rows, so EXPLAIN and
// execution choose alike.
type BtreeLookupTable struct {
	Catalog    catalog.Read
	Relation   *catalog.Relation
	Indexes    []*catalog.Relation
	Statistics *storage.RelationStatistics
	Rows       float64
	Fraction   float64 // The cursor fraction; zero means all rows.
	Costs      settings.PlannerCosts
	Methods    settings.PlannerMethods
}

// BtreeLookup finds rows by conditions on the keys of one index. It may propose
// rows that the filter rejects, but never omits one that it accepts.
type BtreeLookup struct {
	Index *catalog.Relation
	// Conditions are all conjuncts that the keys answer, in key order. On one
	// key, single values come first, then lists, then ranges.
	Conditions []BtreeCondition
	Equal      int // The leading keys that have a list. A range on the next key is useful too.
}

// BtreeConditionKind says what a condition asks of its key.
type BtreeConditionKind uint8

const (
	// BtreeList is a list of wanted values; an equality has one.
	BtreeList BtreeConditionKind = iota
	// BtreeRange is an end of a range. More probes than one belong to a row
	// comparison and to the keys that follow.
	BtreeRange
	BtreeIsNull
	BtreeIsNotNull
)

// BtreeCondition is one conjunct. Its probes read no column.
type BtreeCondition struct {
	Kind             BtreeConditionKind
	Key              int             // Position in the index.
	Usages           []sqltype.Usage // Of the key and, for a row comparison, of the next ones.
	Probes           []expr.Expr
	Array            bool // The only probe is an array of the wanted values.
	Upper, Inclusive bool // Of a range.

	estimate expr.Expr // A range has the selectivity of this comparison.
}

// btreeTerm is a conjunct of the filter that some index may answer.
type btreeTerm struct {
	BtreeCondition
	operands []btreeOperand // One for each key.
}

type btreeOperand struct {
	column      ColumnExpr
	left, right *sqltype.Descriptor // In written order; nil in a NULL test.
	strategy    int16               // Of the operator as written.
	reversed    bool                // The key is on the right.
	collation   sqltype.CollationRef
	routine     expr.RoutineReference
}

// btreeTermBinder names the table whose columns may be keys.
type btreeTermBinder struct {
	ref          ids.ObjectRef
	scope, frame uint32
}

// Conjuncts appends the operands of an AND chain to out. The result queries
// reports a right operand that owns a query.
func Conjuncts(out []expr.Expr, e expr.Expr) (conjuncts []expr.Expr, queries bool) {
	logical, ok := e.(LogicalExpr)
	if !ok || logical.Op != parser.LogicalAnd || logical.Right == nil {
		return append(out, e), false
	}
	out, left := Conjuncts(out, logical.Left)
	out, right := Conjuncts(out, logical.Right)
	return out, left || right || logical.QueryRight
}

// RelabelsText reports a conversion from varchar to text that keeps the bytes
// and the collation. A domain, citext or char(n) source does not qualify.
func RelabelsText(c CoercionExpr) bool {
	to, from := c.ResultUsage(), c.Child.ResultUsage()
	return to.Type.IsBuiltin() && from.Type.IsBuiltin() && to.Type.ID() == sqltype.Text && from.Type.ID() == sqltype.VarChar &&
		to.Collation.ID == from.Collation.ID && !c.Plan.ChecksDomain()
}

// Choose returns the cheapest lookup for predicate, or false for a full scan.
func (t *BtreeLookupTable) Choose(predicate expr.Expr, ref ids.ObjectRef, scope, frame uint32) (BtreeLookup, bool) {
	if len(t.Indexes) == 0 || t.Methods.NoIndexScan {
		return BtreeLookup{}, false
	}
	conjuncts, _ := Conjuncts(nil, predicate) // An operand that owns a query stays in the filter.
	binder := btreeTermBinder{ref: ref, scope: scope, frame: frame}
	var terms []btreeTerm
	for _, conjunct := range conjuncts {
		if term, ok := binder.bind(conjunct); ok {
			terms = append(terms, term)
		}
	}
	var best BtreeLookup
	var bestScore float64
	for _, index := range t.Indexes {
		lookup, ok := t.match(index, terms)
		if !ok {
			continue
		}
		rows := int(min(t.Rows, 1<<40))
		searches, span := t.span(lookup)
		probes := int(min(searches*float64(2*bits.Len(uint(rows))), 1<<40))
		score, cheaper := BtreeRangeScanScore(t.Costs, t.Fraction, rows, probes, int(min(span, 1<<40)))
		if !cheaper && !t.Methods.NoSeqScan {
			continue
		}
		if best.Index == nil || score < bestScore || score == bestScore && lookup.preferred(best) {
			best, bestScore = lookup, score
		}
	}
	return best, best.Index != nil
}

// preferred orders lookups of equal cost, for a stable plan.
func (l BtreeLookup) preferred(other BtreeLookup) bool {
	if l.Equal != other.Equal {
		return l.Equal > other.Equal
	}
	if a, b := len(l.Index.SQLIndex.Keys), len(other.Index.SQLIndex.Keys); a != b {
		return a < b
	}
	return l.Index.Address().ObjectID < other.Index.Address().ObjectID
}

func (b btreeTermBinder) bind(e expr.Expr) (btreeTerm, bool) {
	switch n := e.(type) {
	case NullTestExpr:
		column, ok := b.column(n.Child)
		term := btreeTerm{BtreeCondition{Kind: BtreeIsNull}, []btreeOperand{{column: column}}}
		if n.Not {
			term.Kind = BtreeIsNotNull
		}
		return term, ok
	case ComparisonExpr:
		return b.comparison([]ComparisonExpr{n})
	case RowComparisonExpr:
		if len(n.Ordering) == 0 { // Not one of <, <=, > and >=.
			return btreeTerm{}, false
		}
		return b.comparison(n.Comparisons)
	case ScalarArrayComparisonExpr:
		column, ok := b.column(n.Left)
		if !ok || n.All {
			return btreeTerm{}, false
		}
		operand, ok := newBtreeOperand(n.Info, n.RoutineRef, n.Predicate, n.Left.ResultUsage().Type, n.ElementType())
		if !ok || operand.strategy != btreeEqualStrategy {
			return btreeTerm{}, false
		}
		operand.column = column
		term := btreeTerm{BtreeCondition{Kind: BtreeList, Probes: n.Items}, []btreeOperand{operand}}
		if n.Array != nil {
			term.Probes, term.Array = []expr.Expr{n.Array}, true
		}
		return term, !slices.ContainsFunc(term.Probes, func(probe expr.Expr) bool { return !btreeProbe(probe) })
	}
	return btreeTerm{}, false
}

// comparison binds a comparison or the pairs of a row comparison. From the
// first unsuitable pair on, a row comparison is left to the filter; what
// precedes it then includes equal keys.
func (b btreeTermBinder) comparison(pairs []ComparisonExpr) (btreeTerm, bool) {
	var term btreeTerm
	var strategy int16
	for _, pair := range pairs {
		operand, ok := newBtreeOperand(pair.Info, pair.RoutineRef, pair.Predicate, pair.Left.ResultUsage().Type, pair.Right.ResultUsage().Type)
		if !ok || pair.Named {
			break
		}
		probe, effective := pair.Right, operand.strategy
		if operand.column, ok = b.column(pair.Left); !ok {
			if operand.column, ok = b.column(pair.Right); !ok {
				break
			}
			probe, effective, operand.reversed = pair.Left, 6-operand.strategy, true
		}
		if !btreeProbe(probe) || len(term.operands) != 0 && effective != strategy {
			break
		}
		strategy = effective
		term.operands, term.Probes = append(term.operands, operand), append(term.Probes, probe)
	}
	if len(term.operands) == 0 {
		return btreeTerm{}, false
	}
	if strategy != btreeEqualStrategy {
		term.Kind, term.estimate = BtreeRange, pairs[0]
		term.Upper = strategy < btreeEqualStrategy
		term.Inclusive = strategy == 2 || strategy == 4 || len(term.operands) < len(pairs)
	}
	return term, true
}

// newBtreeOperand identifies a builtin comparison by what it computes; matchKey
// checks that its routine belongs to the family of the key.
func newBtreeOperand(info expr.Info, named ids.ObjectRef, predicate sqltype.ComparisonPredicate, left, right *sqltype.Descriptor) (btreeOperand, bool) {
	collation, indeterminate := predicate.InputCollation()
	if named != (ids.ObjectRef{}) || info.RoutineReference == nil || info.RoutineRecipeReference != nil || indeterminate {
		return btreeOperand{}, false
	}
	for i, operator := range btreeStrategies {
		if bound, err := sqltype.BindComparisonPredicate(operator, left, right, info.Usage.Type, collation, false); err == nil && predicate.Equal(bound) {
			return btreeOperand{left: left, right: right, strategy: int16(i + 1), collation: collation, routine: info.RoutineReference}, true
		}
	}
	return btreeOperand{}, false
}

// column returns the stored column of the table that e reads, if it is one.
func (b btreeTermBinder) column(e expr.Expr) (ColumnExpr, bool) {
	column, ok := btreeKeyColumn(e)
	origin := column.Origin
	origin.Address.SubID = 0
	return column, ok && column.Virtual == nil && !column.MergeSource && column.Scope == b.scope && column.Frame == b.frame && origin == b.ref
}

// btreeKeyColumn removes what changes only the declared type or collation. The
// collation that the comparison uses is checked against the key.
func btreeKeyColumn(e expr.Expr) (ColumnExpr, bool) {
	for {
		switch n := e.(type) {
		case ColumnExpr:
			return n, true
		case CollationExpr:
			e = n.Child
		case CoercionExpr:
			if !RelabelsText(n) {
				return ColumnExpr{}, false
			}
			e = n.Child
		default:
			return ColumnExpr{}, false
		}
	}
}

// btreeProbe admits an operand that has one value during the whole scan.
func btreeProbe(e expr.Expr) bool {
	ok := true
	WalkExpression(e, func(n expr.Expr) {
		p := n.Properties()
		if p.RowDependent || p.StageDependent || p.DomainDependent || p.RuntimeDomainConversion || p.Volatility == expr.Volatile {
			ok = false
		}
		switch n.(type) {
		case ColumnExpr, SubqueryExpr:
			ok = false
		}
	})
	return ok
}

// match collects the conditions on all keys of index. The first key needs one.
func (t *BtreeLookupTable) match(index *catalog.Relation, terms []btreeTerm) (BtreeLookup, bool) {
	lookup := BtreeLookup{Index: index}
	for i := range index.SQLIndex.Keys {
		first := len(lookup.Conditions)
		for _, term := range terms {
			if condition, ok := t.matchTerm(index.SQLIndex.Keys, i, term); ok {
				lookup.Conditions = append(lookup.Conditions, condition)
			}
		}
		conditions := lookup.Conditions[first:]
		if len(conditions) == 0 {
			if i == 0 {
				return BtreeLookup{}, false
			}
			continue
		}
		slices.SortStableFunc(conditions, func(a, b BtreeCondition) int { return a.rank() - b.rank() })
		if lookup.Equal == i && conditions[0].rank() < 2 {
			lookup.Equal++
		}
	}
	return lookup, true
}

func (c *BtreeCondition) rank() int {
	switch {
	case c.Kind == BtreeIsNull || c.Kind == BtreeList && !c.Array && len(c.Probes) == 1:
		return 0
	case c.Kind == BtreeList:
		return 1
	}
	return 2
}

// matchTerm fits term to the keys from at on. A row comparison may fit with its
// first members only, and then includes equal keys.
func (t *BtreeLookupTable) matchTerm(keys []catalog.IndexKey, at int, term btreeTerm) (BtreeCondition, bool) {
	condition := term.BtreeCondition
	condition.Key = at
	for i, operand := range term.operands {
		if at+i == len(keys) {
			break
		}
		usage, ok := t.matchKey(&keys[at+i], operand)
		if !ok {
			break
		}
		condition.Usages = append(condition.Usages, usage)
	}
	if n := len(condition.Usages); n < len(term.operands) {
		if n == 0 {
			return BtreeCondition{}, false
		}
		condition.Probes, condition.Inclusive = condition.Probes[:n], true
	}
	return condition, true
}

func (t *BtreeLookupTable) matchKey(key *catalog.IndexKey, operand btreeOperand) (sqltype.Usage, bool) {
	slot, attribute := operand.column.Slot, operand.column.Origin.Address.SubID
	if key.Derived != nil || attribute <= 0 || key.Attribute != attribute ||
		slot < 0 || slot >= len(t.Relation.Columns) || t.Relation.Attributes[slot] != attribute {
		return sqltype.Usage{}, false
	}
	usage := key.Usage(t.Relation.Columns[slot].Usage)
	native, ok := sqltype.LookupIndexClass(key.Class.Name)
	if !ok || !key.Class.SameIdentity(native) || operand.column.ResultUsage().Type != usage.Type {
		return sqltype.Usage{}, false // The support routine is not known to agree with the operators.
	}
	if operand.left == nil {
		return usage, btreeLookupTypes(usage.Type, usage.Type, usage.Type) || usage.Type.IsBuiltin() && usage.Type.ID() == sqltype.VarChar
	}
	if collation := operand.collation; !btreeLookupTypes(usage.Type, operand.left, operand.right) || collation.ID != usage.Collation.ID ||
		collation.ID != 0 && (!collation.Valid() || !usage.Collation.Valid()) {
		return sqltype.Usage{}, false
	}
	// The operator is what the key's family says it is, not what it is called.
	member, ok := t.Catalog.FamilyOperator(ids.OID(key.Class.FamilyOID()), ids.OID(operand.left.ID()), ids.OID(operand.right.ID()), operand.strategy, 's')
	if !ok {
		return sqltype.Usage{}, false
	}
	operator, ok := t.Catalog.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: member.Operator})
	if !ok {
		return sqltype.Usage{}, false
	}
	procedure, ok := t.Catalog.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: operator.Function})
	return usage, ok && procedure == operand.routine
}

// btreeLookupTypes admits operand types whose comparison surely agrees with the
// order of the key.
func btreeLookupTypes(key, left, right *sqltype.Descriptor) bool {
	if !key.IsBuiltin() || !left.IsBuiltin() || !right.IsBuiltin() {
		return false
	}
	if BtreeLookupInteger(key) {
		return BtreeLookupInteger(left) && BtreeLookupInteger(right)
	}
	switch key.ID() {
	case sqltype.VarChar:
		return left.ID() == sqltype.Text && right.ID() == sqltype.Text
	case sqltype.Bool, sqltype.Char, sqltype.Name, sqltype.Oid, sqltype.Float4, sqltype.Float8, sqltype.Numeric,
		sqltype.Text, sqltype.BPChar, sqltype.Bytea, sqltype.UUID, sqltype.Date, sqltype.Time, sqltype.Timetz,
		sqltype.Timestamp, sqltype.Timestamptz, sqltype.Interval:
		return left == key && right == key
	}
	return false
}

// BtreeLookupInteger reports a type that compares with the other integer types.
func BtreeLookupInteger(t *sqltype.Descriptor) bool {
	return t.ID() == sqltype.Int2 || t.ID() == sqltype.Int4 || t.ID() == sqltype.Int8
}

// span estimates the searches of a lookup and the entries that they read.
func (t *BtreeLookupTable) span(l BtreeLookup) (searches, rows float64) {
	index := l.Index.SQLIndex
	searches, rows = 1, t.Rows
	unique := index.Unique && l.Equal == len(index.Keys)
	next := 0 // The first key without a list.
	for _, condition := range l.Conditions {
		if condition.Key != next || condition.rank() == 2 {
			continue // Only the first list of a key is searched.
		}
		if condition.Kind == BtreeIsNull {
			unique = false
			rows *= t.nullFraction(index.Keys[next], defaultEqualFraction)
		} else {
			length := condition.length()
			if searches > 1 && length > 1 && searches*length > BtreeSearchLimit {
				return searches, max(1, rows)
			}
			searches *= length
			rows *= min(1, length*t.equalFraction(index.Keys[next]))
		}
		next++
	}
	if unique {
		return searches, max(1, min(rows, searches))
	}
	if next < len(index.Keys) {
		rows *= t.rangeFraction(index.Keys[next], next, l.Conditions)
	}
	return searches, max(1, rows)
}

// length estimates the distinct values of a list.
func (c *BtreeCondition) length() float64 {
	if !c.Array {
		return float64(len(c.Probes))
	}
	e := c.Probes[0]
	for {
		switch n := e.(type) {
		case CoercionExpr:
			e = n.Child
			continue
		case LiteralExpr:
			return float64(n.Value.ArrayLen())
		case ArrayExpr:
			if !n.Multidimensional {
				return float64(len(n.Elements))
			}
		}
		return defaultListLength
	}
}

func (t *BtreeLookupTable) fact(key catalog.IndexKey) *storage.ColumnStatistics {
	if t.Statistics == nil {
		return nil
	}
	return t.Statistics.Columns[storage.StatisticsKey{Attribute: key.Attribute}]
}

func (t *BtreeLookupTable) nullFraction(key catalog.IndexKey, unknown float64) float64 {
	if fact := t.fact(key); fact != nil {
		return fact.NullFraction()
	}
	return unknown
}

func (t *BtreeLookupTable) equalFraction(key catalog.IndexKey) float64 {
	fact := t.fact(key)
	distinct, known := fact.EncodedDistinct()
	if !known {
		return defaultEqualFraction
	}
	if distinct < 0 {
		distinct *= -t.Rows
	}
	return (1 - fact.NullFraction()) / max(1, distinct)
}

// rangeFraction estimates the ranges on one key as PostgreSQL does: what each
// of two ends cuts off is subtracted, not multiplied.
func (t *BtreeLookupTable) rangeFraction(key catalog.IndexKey, at int, conditions []BtreeCondition) float64 {
	fact := t.fact(key)
	ends, bounded, known, present := [2]float64{1, 1}, [2]bool{}, true, false
	for _, condition := range conditions {
		if condition.Key != at {
			continue
		}
		present = true
		if condition.Kind != BtreeRange {
			continue
		}
		end := 0
		if condition.Upper {
			end = 1
		}
		bounded[end] = true
		fraction, ok := t.comparisonFraction(condition.estimate, fact)
		known = known && ok
		ends[end] = min(ends[end], fraction)
	}
	switch {
	case !present:
		return 1
	case !bounded[0] && !bounded[1]:
		return 1 - t.nullFraction(key, defaultEqualFraction)
	case bounded[0] && bounded[1]:
		if !known {
			return defaultEqualFraction
		}
		return max(0, ends[0]+ends[1]-1+fact.NullFraction())
	case !known:
		return defaultRangeFraction
	}
	return min(ends[0], ends[1])
}

// comparisonFraction uses the histogram as EXPLAIN does. It compares the
// column with a literal only, so that EXPLAIN and execution agree.
func (t *BtreeLookupTable) comparisonFraction(e expr.Expr, fact *storage.ColumnStatistics) (float64, bool) {
	comparison, ok := e.(ComparisonExpr)
	if !ok || fact == nil {
		return 0, false
	}
	column, ok := comparison.Left.(ColumnExpr)
	if !ok {
		if column, ok = comparison.Right.(ColumnExpr); !ok {
			return 0, false
		}
	}
	inputs := []ColumnStatisticInput{{Column: column, Statistics: fact, SourceRows: t.Rows}}
	fraction, known, err := EstimateSelectivity(context.Background(), comparison, inputs)
	return fraction, known && err == nil
}
