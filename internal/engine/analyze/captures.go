package analyze

import (
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

// Both installed and SQL routines use the existing occurrence identity map.
// Syntax markers demand a capture, but never grant catalog authority themselves.
func (c *ViewCapture) CaptureRoutineReference(path ViewLiteralPath, ref ids.ObjectRef) error {
	if c.RoutineRefs == nil {
		c.RoutineRefs = make(map[ViewLiteralPath]ids.ObjectRef)
	}
	if old, exists := c.RoutineRefs[path]; exists && old != ref {
		return fmt.Errorf("stuntgres: conflicting frozen routine occurrence")
	}
	c.RoutineRefs[path] = ref
	return nil
}

// Default origin is statement-private authority, not a fabricated pg_attrdef for
// a domain recipe. Views retain this origin while mapping to physical slots.
type DefaultOrigin struct {
	Definition catalog.ColumnDefault
	Consumer   *catalog.Relation
	Fold       exec.FoldOrigin
	Requested  bool                  // UPDATE explicitly selected DEFAULT, including fresh NULL.
	Accepted   *exec.AcceptedDefault // Exact accepted recipe, never current authority.
	Occurrence exec.DefaultOccurrence
}

type RegtypeConstant struct {
	Offset     int
	Operator   sqltype.ID
	TypeID     sqltype.ID
	ID         uint32
	Value      sqltype.Value
	Qualified  []ids.ObjectAddress
	Operands   []catalog.ExpressionDependency
	References []RegObjectReference
}

type RegObjectReference struct {
	Address       ids.ObjectAddress
	Name          string
	Namespace     ids.ObjectAddress
	NamespaceName string
}

type TemporalConstant struct {
	Offset       int
	Scalar       int64
	Typmod       int32
	TypeID       sqltype.ID
	West         int32
	Months, Days int32
	Typed        bool
	TypedTypmod  int32
	Value        sqltype.Value // immutable analyzed compound or enum literal
}

type ViewColumn struct {
	Frame                                uint32
	Slot                                 int
	RuleRef                              ids.ObjectRef
	RuleSide                             uint32
	SystemAttribute                      int32
	SystemOld, SystemAbsent, SystemMerge bool
	SystemSide                           plan.MergeReturningSide
	Owner                                ids.ObjectRef
	Scope                                uint32
	Occurrence                           int
}

// Namespace labels and frame slots are immutable analysis metadata, not an
// execution node. Leaf/attribute identities survive current positional changes;
// computed USING slots have no leaf identity.
type ViewNamespaceColumn struct {
	Name       string
	Slot, Leaf int
	Attribute  int32
}

type ViewNamespaceQualifier struct {
	Name    string
	Columns []ViewNamespaceColumn
}

type ViewNamespace struct {
	Frame      uint32
	Node       uint8
	Ordinal    int
	Columns    []ViewNamespaceColumn
	Qualifiers []ViewNamespaceQualifier
	Keys       []string
}

type TypeOccurrenceKind uint8

const (
	CompositeSelection TypeOccurrenceKind = iota + 1
	CompositeExpansion
	CompositeDotBuiltin
	CompositeWholeRow
	CompositeSourceExpansion
	CompositeRecordArgument
	DomainCast
	TypeNameCast
	IdentityCast      // Non-domain user type; shares occurrence lifetime, not domain stamps.
	recordConstructor // Exact immutable anonymous shape; current fields still bind first.
)

type TypeOccurrence struct {
	Kind            TypeOccurrenceKind
	Base            sqltype.Usage
	Attributes      []int32
	Names           []string // Original exposed labels for a selected source star.
	Function        functions.NullCountKind
	Source          plan.WholeRowSource
	WholeOccurrence int    // Checked named FROM row's one-based source occurrence.
	WholeRowValue   bool   // The live row is consumed as one value, not expanded into frozen fields.
	RuleSide        uint32 // Actual OLD/NEW whole-row owner, separate from ordinary FROM namespaces.
}

type PreparedTypeKey struct {
	Offset     int
	Kind       TypeOccurrenceKind
	Projection int // Star offset; one source can occur in several target stars.
}

func (p *PreparedCaptures) CaptureComposite(key PreparedTypeKey, base sqltype.Usage, attributes []int32) {
	if p.Types == nil {
		p.Types = make(map[PreparedTypeKey]TypeOccurrence)
	}
	p.Types[key] = TypeOccurrence{Kind: key.Kind, Base: base, Attributes: attributes}
}

func (c *ViewCapture) CaptureViewComposite(path ViewLiteralPath, kind TypeOccurrenceKind, base expr.Expr, attributes []int32) {
	if c.Composites == nil {
		c.Composites = make(map[ViewLiteralPath]TypeOccurrence)
	}
	source := plan.WholeRowSource{}
	var ruleSide uint32
	var occurrence int
	var wholeValue bool
	switch row := base.(type) {
	case plan.RowExpr:
		source = row.WholeSource
		occurrence = row.WholeOccurrence
		wholeValue = row.WholeRowValue
		if kind == CompositeWholeRow {
			ruleSide = row.RuleSide
		}
	case plan.ReturningWholeRowExpr:
		source = row.WholeSource
	}
	c.Composites[path] = TypeOccurrence{
		Kind: kind, Base: base.ResultUsage(), Attributes: attributes, Source: source, RuleSide: ruleSide,
		WholeOccurrence: occurrence, WholeRowValue: wholeValue,
	}
}

type ViewLiteralClause uint8

const (
	ViewTargetLiteral ViewLiteralClause = iota
	ViewWhereLiteral
	ViewGroupLiteral
	ViewHavingLiteral
	ViewJoinLiteral
	ViewOrderLiteral
	ViewOffsetLiteral
	ViewLimitLiteral
	ViewValuesCellLiteral
	ViewValuesOrderLiteral
	ViewValuesOffsetLiteral
	ViewValuesLimitLiteral
	ViewWindowLiteral
	ViewDistinctOnLiteral
	ViewFunctionLiteral
	ViewSampleLiteral
	ViewSampleSeed
	ViewSampleHandler
)

// Each lowered syntax occurrence has its own structural key. BETWEEN can bind
// the same source position independently to different types in its two branches.
type ViewLiteralPath struct {
	Query       uint32
	Clause      ViewLiteralClause
	Target      int
	Node        int
	Source, Row int
	// Zero names the raw occurrence; positive values name retained implicit
	// coercions of a selected parent's arguments without consuming raw ordinals.
	Argument int
}

// Project returns the captures whose path has its root in roots: the path
// with Node and Argument zero, so a kept capture retains its original Node and
// Argument identity. It marks every kept path in kept. A map whose paths all
// belong is shared, not copied; Namespaces stay as they are.
func (c ViewCapture) Project(roots, kept map[ViewLiteralPath]bool) ViewCapture {
	c.Literals = projectCaptures(c.Literals, roots, kept)
	c.CastUsages = projectCaptures(c.CastUsages, roots, kept)
	c.RoutineRefs = projectCaptures(c.RoutineRefs, roots, kept)
	c.OperatorRefs = projectCaptures(c.OperatorRefs, roots, kept)
	c.Composites = projectCaptures(c.Composites, roots, kept)
	c.SimilarSubstrings = projectCaptures(c.SimilarSubstrings, roots, kept)
	c.PosixSubstrings = projectCaptures(c.PosixSubstrings, roots, kept)
	c.Collations = projectCaptures(c.Collations, roots, kept)
	c.Columns = projectCaptures(c.Columns, roots, kept)
	c.Stars = projectCaptures(c.Stars, roots, kept)
	return c
}

// CoveredBy reports whether every captured path is in paths.
func (c ViewCapture) CoveredBy(paths map[ViewLiteralPath]bool) bool {
	return capturesCovered(c.Literals, paths) &&
		capturesCovered(c.CastUsages, paths) &&
		capturesCovered(c.RoutineRefs, paths) &&
		capturesCovered(c.OperatorRefs, paths) &&
		capturesCovered(c.Composites, paths) &&
		capturesCovered(c.SimilarSubstrings, paths) &&
		capturesCovered(c.PosixSubstrings, paths) &&
		capturesCovered(c.Collations, paths) &&
		capturesCovered(c.Columns, paths) &&
		capturesCovered(c.Stars, paths)
}

func projectCaptures[T any](values map[ViewLiteralPath]T, roots, kept map[ViewLiteralPath]bool) map[ViewLiteralPath]T {
	belongs := func(path ViewLiteralPath) bool {
		path.Node, path.Argument = 0, 0
		return roots[path]
	}
	count := 0
	for path := range values {
		if belongs(path) {
			kept[path] = true
			count++
		}
	}
	if count == len(values) {
		return values
	}
	if count == 0 {
		return nil
	}
	projected := make(map[ViewLiteralPath]T, count)
	for path, value := range values {
		if belongs(path) {
			projected[path] = value
		}
	}
	return projected
}

func capturesCovered[T any](values map[ViewLiteralPath]T, paths map[ViewLiteralPath]bool) bool {
	for path := range values {
		if !paths[path] {
			return false
		}
	}
	return true
}
