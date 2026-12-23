package plan

import (
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// SameIndexExpression reports whether query, an expression of a filter whose
// columns have scope 1 and frame, computes what the definition of an index does.
type SameIndexExpression func(query, definition expr.Expr, frame uint32) bool

// IndexMatcher recognizes the definitions of indexes on one table in a filter
// on that table. It knows no index method: operators and operator classes are
// for the caller to check.
type IndexMatcher struct {
	Catalog      catalog.Read
	Relation     *catalog.Relation
	Ref          ids.ObjectRef
	Scope, Frame uint32              // Of the table's columns in the filter.
	Same         SameIndexExpression // If nil, only plain columns are recognized.
}

// Key reports whether e computes the column or the expression of key. It
// ignores conversions around the whole of e that keep the value.
func (m *IndexMatcher) Key(e expr.Expr, key *catalog.IndexKey) bool {
	e = WithoutRelabels(e)
	if key.Derived != nil {
		return m.same(e, WithoutRelabels(key.Derived.Definition)) || m.same(e, WithoutRelabels(key.Derived.Execution))
	}
	column, ok := e.(ColumnExpr)
	attribute, slot := column.Origin.Address.SubID, column.Slot
	column.Origin.Address.SubID = 0
	return ok && column.Virtual == nil && !column.MergeSource && column.Scope == m.Scope && column.Frame == m.Frame && column.Origin == m.Ref &&
		attribute > 0 && key.Attribute == attribute &&
		slot >= 0 && slot < len(m.Relation.Columns) && m.Relation.Attributes[slot] == attribute &&
		m.Relation.Columns[slot].Usage.Type == column.ResultUsage().Type
}

// KeyUsage returns the type and collation of the values of key.
func (m *IndexMatcher) KeyUsage(key *catalog.IndexKey) sqltype.Usage {
	if key.Derived != nil {
		return key.Usage(key.Derived.Execution.ResultUsage())
	}
	return key.Usage(m.Relation.Columns[slices.Index(m.Relation.Attributes, key.Attribute)].Usage)
}

// same compares with one form of a definition, whose columns have scope 1. The
// filter can hold either form: only that of a query to be executed is folded.
func (m *IndexMatcher) same(e, definition expr.Expr) bool {
	return m.Same != nil && m.Scope == 1 && m.Same(e, definition, m.Frame)
}

// RelabelsText reports a conversion from varchar to text that keeps the bytes
// and the collation. A domain, citext or char(n) source does not qualify.
func RelabelsText(c CoercionExpr) bool {
	to, from := c.ResultUsage(), c.Child.ResultUsage()
	return to.Type.IsBuiltin() && from.Type.IsBuiltin() && to.Type.ID() == sqltype.Text && from.Type.ID() == sqltype.VarChar &&
		to.Collation.ID == from.Collation.ID && !c.Plan.ChecksDomain()
}

// WithoutRelabels removes what changes only the declared type or collation of
// e. The collation that an operator uses is for the caller to check.
func WithoutRelabels(e expr.Expr) expr.Expr {
	for {
		switch n := e.(type) {
		case CollationExpr:
			e = n.Child
		case CoercionExpr:
			if !RelabelsText(n) {
				return e
			}
			e = n.Child
		default:
			return e
		}
	}
}
