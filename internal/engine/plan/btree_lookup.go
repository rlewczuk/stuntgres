package plan

import (
	"math/bits"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

const (
	btreeEqualStrategy = 3
	// defaultEqualFraction is PostgreSQL's selectivity of an equality without statistics.
	defaultEqualFraction = 0.005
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

// BtreeLookup finds rows by equality on the leading keys of one index. It may
// propose rows that the filter rejects, but never omits one that it accepts.
type BtreeLookup struct {
	Index      *catalog.Relation
	Conditions []BtreeEquality // In key order.
}

// BtreeEquality is one conjunct "key = probe". The probe reads no column.
type BtreeEquality struct {
	Probe     expr.Expr
	Key       sqltype.Usage
	Procedure *catalog.Procedure // The selected equality.
}

type btreeEqualityTerm struct {
	comparison  ComparisonExpr
	column      ColumnExpr
	left, right *sqltype.Descriptor // In written order.
	probe       expr.Expr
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
	if len(t.Indexes) == 0 || t.Methods.NoIndexScan || predicate.Properties().Volatility == expr.Volatile {
		return BtreeLookup{}, false
	}
	conjuncts, _ := Conjuncts(nil, predicate) // An operand that owns a query stays in the filter.
	var terms []btreeEqualityTerm
	for _, conjunct := range conjuncts {
		if term, ok := btreeEquality(conjunct, ref, scope, frame); ok {
			terms = append(terms, term)
		}
	}
	var best BtreeLookup
	var bestScore float64
	for _, index := range t.Indexes {
		conditions := t.match(index.SQLIndex, terms)
		if len(conditions) == 0 {
			continue
		}
		rows := int(min(t.Rows, 1<<40))
		span := int(min(t.span(index.SQLIndex, len(conditions)), 1<<40))
		score, cheaper := BtreeRangeScanScore(t.Costs, t.Fraction, rows, 2*bits.Len(uint(rows)), span)
		if !cheaper && !t.Methods.NoSeqScan {
			continue
		}
		lookup := BtreeLookup{Index: index, Conditions: conditions}
		if best.Index == nil || score < bestScore || score == bestScore && lookup.preferred(best) {
			best, bestScore = lookup, score
		}
	}
	return best, best.Index != nil
}

// preferred orders lookups of equal cost, for a stable plan.
func (l BtreeLookup) preferred(other BtreeLookup) bool {
	if a, b := len(l.Conditions), len(other.Conditions); a != b {
		return a > b
	}
	if a, b := len(l.Index.SQLIndex.Keys), len(other.Index.SQLIndex.Keys); a != b {
		return a < b
	}
	return l.Index.Address().ObjectID < other.Index.Address().ObjectID
}

func btreeEquality(e expr.Expr, ref ids.ObjectRef, scope, frame uint32) (btreeEqualityTerm, bool) {
	n, ok := e.(ComparisonExpr)
	if !ok || n.Named || n.RoutineRef != (ids.ObjectRef{}) || n.RoutineReference == nil || n.RoutineRecipeReference != nil {
		return btreeEqualityTerm{}, false
	}
	column, ok := btreeKeyColumn(n.Left)
	probe := n.Right
	if !ok {
		if column, ok = btreeKeyColumn(n.Right); !ok {
			return btreeEqualityTerm{}, false
		}
		probe = n.Left
	}
	origin := column.Origin
	origin.Address.SubID = 0
	if column.Virtual != nil || column.MergeSource || column.Scope != scope || column.Frame != frame || origin != ref ||
		!btreeProbe(probe) {
		return btreeEqualityTerm{}, false
	}
	return btreeEqualityTerm{
		comparison: n, column: column, probe: probe,
		left: n.Left.ResultUsage().Type, right: n.Right.ResultUsage().Type,
	}, true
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

// match returns the equalities on the longest prefix of the keys.
func (t *BtreeLookupTable) match(index *catalog.IndexDefinition, terms []btreeEqualityTerm) []BtreeEquality {
	var conditions []BtreeEquality
	for i := range index.Keys {
		matched := false
		for _, term := range terms {
			if condition, ok := t.matchKey(&index.Keys[i], term); ok {
				conditions = append(conditions, condition)
				matched = true
				break
			}
		}
		if !matched {
			break
		}
	}
	return conditions
}

func (t *BtreeLookupTable) matchKey(key *catalog.IndexKey, term btreeEqualityTerm) (BtreeEquality, bool) {
	slot, attribute := term.column.Slot, term.column.Origin.Address.SubID
	if key.Derived != nil || attribute <= 0 || key.Attribute != attribute ||
		slot < 0 || slot >= len(t.Relation.Columns) || t.Relation.Attributes[slot] != attribute {
		return BtreeEquality{}, false
	}
	usage := key.Usage(t.Relation.Columns[slot].Usage)
	if term.column.ResultUsage().Type != usage.Type || !btreeLookupTypes(usage.Type, term.left, term.right) {
		return BtreeEquality{}, false
	}
	collation, indeterminate := term.comparison.Predicate.InputCollation()
	if indeterminate || collation.ID != usage.Collation.ID ||
		collation.ID != 0 && (!collation.Valid() || !usage.Collation.Valid()) {
		return BtreeEquality{}, false
	}
	native, ok := sqltype.LookupIndexClass(key.Class.Name)
	if !ok || !key.Class.SameIdentity(native) {
		return BtreeEquality{}, false // Its support routine is not known to agree with "=".
	}
	// The operator is what the key's family says equality is, not what it is called.
	member, ok := t.Catalog.FamilyOperator(ids.OID(key.Class.FamilyOID()), ids.OID(term.left.ID()), ids.OID(term.right.ID()), btreeEqualStrategy, 's')
	if !ok {
		return BtreeEquality{}, false
	}
	operator, ok := t.Catalog.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: member.Operator})
	if !ok {
		return BtreeEquality{}, false
	}
	procedure, ok := t.Catalog.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: operator.Function})
	if !ok || procedure != term.comparison.RoutineReference {
		return BtreeEquality{}, false
	}
	equal, err := sqltype.BindComparisonPredicate(sqltype.CompareEqual, term.left, term.right, term.comparison.ResultUsage().Type, collation, false)
	return BtreeEquality{Probe: term.probe, Key: usage, Procedure: procedure}, err == nil && term.comparison.Predicate.Equal(equal)
}

// btreeLookupTypes admits operand types whose equality surely agrees with the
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

// span estimates the entries with equal values in the first keys of index.
func (t *BtreeLookupTable) span(index *catalog.IndexDefinition, keys int) float64 {
	if index.Unique && keys == len(index.Keys) {
		return 1
	}
	rows := t.Rows
	for _, key := range index.Keys[:keys] {
		fraction := float64(defaultEqualFraction)
		if t.Statistics != nil {
			fact := t.Statistics.Columns[storage.StatisticsKey{Attribute: key.Attribute}]
			if distinct, known := fact.EncodedDistinct(); known {
				if distinct < 0 {
					distinct *= -t.Rows
				}
				fraction = (1 - fact.NullFraction()) / max(1, distinct)
			}
		}
		rows *= fraction
	}
	return max(1, rows)
}
