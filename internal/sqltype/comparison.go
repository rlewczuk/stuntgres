// Package sqltype owns concrete type identity, immutable values and the bounded
// input, assignment and comparison providers used by the SQL engine.
package sqltype

import (
	"context"
	"fmt"

	"stuntgres/internal/sqlstate"
)

type Comparison struct {
	left, right            *Descriptor
	defaultBtreeOpclass    uint32
	orderingBound          bool
	orderingSupport        IndexSupport // Flat installed kernel provenance; original declarations belong to the owning sort capture.
	inputCollation         CollationRef
	collationIndeterminate bool
	element                *Comparison
	composite              *compositeComparison
	missingEquality        bool
	missingOrdering        bool
}

// DefaultBtreeOpclass identifies the provider admitted by BindOrdering.
// Comparisons bound for scalar equality do not imply an ordering provider.
func (p Comparison) DefaultBtreeOpclass() uint32 { return p.defaultBtreeOpclass }

// OrderingBound distinguishes an admitted sort provider from plain comparison.
// Occurrence records and bounded vector sorting have no physical index opclass.
func (p Comparison) OrderingBound() bool { return p.orderingBound }

// VisitIndexSupports visits only callbacks retained by this comparison graph.
// It is metadata-only; initialization never invokes an unused support member.
func (p Comparison) VisitIndexSupports(visit func(IndexSupport, uint16) error) error {
	if p.orderingSupport.Member != 0 {
		if err := visit(p.orderingSupport, 1); err != nil {
			return err
		}
	}
	if p.element != nil {
		if err := p.element.VisitIndexSupports(visit); err != nil {
			return err
		}
	}
	if p.composite != nil {
		for _, field := range p.composite.fields {
			if field.err == nil && !field.typeMismatch {
				if err := field.operands.VisitIndexSupports(visit); err != nil {
					return err
				}
			}
		}
	}
	if p.left != nil {
		if r := p.left.BaseType().RangeType(); r != nil && r.customRange != nil {
			if support := r.customRange.Ordering.Support(); support.Member != 0 {
				if err := visit(support, 1); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// CaptureIndexSupports maps only executable ordering leaves. Containers keep
// their native wrapper and borrow each selected child at the actual comparison.
func (p Comparison) CaptureIndexSupports(selectSupport func(Usage) (IndexSupport, error)) (Comparison, error) {
	if p.element != nil {
		element, err := p.element.CaptureIndexSupports(selectSupport)
		if err != nil {
			return Comparison{}, err
		}
		p.element = &element
	} else if p.composite != nil {
		copy := *p.composite
		copy.fields = append([]compositeFieldComparison(nil), copy.fields...)
		for i, field := range copy.fields {
			if field.err != nil || field.typeMismatch {
				continue
			}
			child, err := field.operands.CaptureIndexSupports(selectSupport)
			if err != nil {
				return Comparison{}, err
			}
			copy.fields[i].operands = child
		}
		p.composite = &copy
	} else if p.left == p.right && !p.missingOrdering && p.left != nil {
		base := p.left.BaseType()
		if base.IsCube() || base.IsHstore() || base.IsLtree() || base.IsISN() {
			usage := p.left.Usage()
			usage.Collation = p.inputCollation
			support, err := selectSupport(usage)
			if err != nil {
				return Comparison{}, err
			}
			p.orderingSupport = support
		}
	}
	return p, nil
}

// OrderingFor checks exact operand-generation and collation ownership before
// transporting a captured ordering; a type capability alone is insufficient.
func (p Comparison) OrderingFor(u Usage) bool {
	return u.Type != nil && u.Type.Concrete() && u.validCollation() &&
		p.left == u.Type && p.right == u.Type && p.inputCollation == u.Collation &&
		p.orderingBound && !p.missingOrdering && !p.collationIndeterminate
}

// InputCollation is the retained comparison authority, independent of BOOL
// result metadata. The flag defers implicit conflicts until a comparison occurs.
func (p Comparison) InputCollation() (CollationRef, bool) {
	return p.inputCollation, p.collationIndeterminate
}

// BindOrdering validates the actual builtin provider and bounded C collation
// before any rows are read, including empty and all-NULL inputs.
func BindOrdering(u Usage) (Comparison, error) {
	if !u.Type.Concrete() {
		return Comparison{}, fmt.Errorf("invalid ordering usage")
	}
	if !u.validCollation() {
		return Comparison{}, fmt.Errorf("invalid ordering collation")
	}
	if u.Type.BaseType().IsCatalogVector() ||
		u.Type.id == Record && u.Type.IsComposite() ||
		u.Type.id == RecordArray && u.Type.IsArray() && u.Type.Element().id == Record && u.Type.Element().IsComposite() {
		p, err := BindComparison(u.Type, u.Type, u.Collation, false)
		if err != nil {
			return Comparison{}, err
		}
		p.orderingBound = true
		return p, nil
	}
	if u.Type.BaseType().IsArray() {
		// Every array orders through the element type's default btree
		// comparison, so the released default array_ops class carries the
		// authority. A missing element comparator stays a demand-time 42883.
		class, ok := DefaultIndexClass(u.Type)
		if !ok || class.OID() == 0 {
			return Comparison{}, fmt.Errorf("invalid ordering class identity")
		}
		p, err := BindComparison(u.Type, u.Type, u.Collation, false)
		if err != nil {
			return Comparison{}, err
		}
		p.orderingBound, p.defaultBtreeOpclass = true, class.OID()
		return p, nil
	}
	if !comparisonCapabilityOf(u.Type).ordering {
		return Comparison{}, orderingOperatorNotFound(u.Type)
	}
	class, ok := DefaultIndexClass(u.Type)
	if !ok {
		return Comparison{}, orderingOperatorNotFound(u.Type)
	}
	if class.OID() == 0 {
		return Comparison{}, fmt.Errorf("invalid ordering class identity")
	}
	if u.Type.BaseType().id == PgNodeTree && u.Collation.ID == 0 {
		u.Collation = CollationRef{ID: 100}
	}
	return Comparison{left: u.Type, right: u.Type, defaultBtreeOpclass: class.OID(), orderingBound: true, inputCollation: u.Collation}, nil
}

func orderingOperatorNotFound(t *Descriptor) error {
	return &sqlstate.Error{
		Severity:            "ERROR",
		SeverityUnlocalized: "ERROR",
		Code:                "42883",
		Message:             "could not identify an ordering operator for type " + t.DiagnosticName(),
		Hint:                "Use an explicit ordering operator or modify the query.",
	}
}

func (p Comparison) SessionDependent() bool {
	return p.left != nil &&
		p.right != nil &&
		p.left.BaseType().id != p.right.BaseType().id &&
		(p.left.BaseType().id == Timestamptz || p.right.BaseType().id == Timestamptz)
}

// checkComparisonTypes validates SQL operand compatibility during analysis,
// before contextual input conversion. Array signatures are independent of
// demand-driven element capabilities; BindComparison retains their authority.
func checkComparisonTypes(left, right *Descriptor) error {
	_, err := bindComparisonTypes(left, right)
	return err
}

// checkComparisonOperator separates SQL operator admission from datum providers.
func checkComparisonOperator(operator ComparisonOperator, left, right *Descriptor) error {
	_, err := ResolveComparison(operator, left, right)
	return err
}

func BindComparison(left, right *Descriptor, collation CollationRef, indeterminate bool) (Comparison, error) {
	p, err := bindComparisonTypes(left, right)
	if err != nil {
		return p, err
	}
	collatable := left.Usage().Collation.ID != 0 || right.Usage().Collation.ID != 0
	if collatable && !collation.Valid() || !collatable && (collation != (CollationRef{}) || indeterminate) {
		return Comparison{}, fmt.Errorf("invalid comparison collation")
	}
	p.inputCollation, p.collationIndeterminate = collation, indeterminate
	if left.BaseType().IsArray() {
		p.element, err = bindArrayComparisonElement(left.BaseType(), collation, indeterminate)
		if err != nil {
			return Comparison{}, err
		}
	}
	if left.BaseType().IsComposite() && right.BaseType().IsComposite() {
		p.composite = bindCompositeComparison(left, right, collation, indeterminate)
	}
	return p, nil
}

func bindComparisonTypes(left, right *Descriptor) (Comparison, error) {
	p := Comparison{left: left, right: right}
	if !left.Concrete() || !right.Concrete() {
		return p, fmt.Errorf("invalid comparison usage")
	}
	if left.BaseType().IsComposite() || right.BaseType().IsComposite() || left.IsDeferredRecord() || right.IsDeferredRecord() {
		if !(left.BaseType().IsComposite() || left.IsDeferredRecord()) || !(right.BaseType().IsComposite() || right.IsDeferredRecord()) {
			return p, sqlstate.New("42883", "incompatible comparison operands")
		}
		return p, nil
	}
	if left.BaseType().IsArray() || right.BaseType().IsArray() {
		if !left.BaseType().IsArray() || left.BaseType() != right.BaseType() {
			return p, sqlstate.New("42883", "incompatible comparison operands")
		}
		return p, nil
	}
	// Enum operators are polymorphic over actual enum types. Domains are not
	// enum inputs, even when both operands name the same domain over an enum.
	if left.BaseType().IsEnum() || right.BaseType().IsEnum() {
		if !left.IsEnum() || !right.IsEnum() || left != right {
			return p, sqlstate.New("42883", "incompatible comparison operands")
		}
		return p, nil
	}
	if left.IsDomain() || right.IsDomain() {
		_, err := bindComparisonTypes(left.BaseType(), right.BaseType())
		return p, err
	}
	if left.id == JSON || right.id == JSON || left.id == JSONPath || right.id == JSONPath {
		return p, sqlstate.New("42883", "incompatible comparison operands")
	}
	if left.IsRange() || right.IsRange() || left.IsMultirange() || right.IsMultirange() {
		if left != right {
			return p, sqlstate.New("42883", "incompatible comparison operands")
		}
		return p, nil
	}
	if left.IsISN() || right.IsISN() {
		if isnPair(isnRole(left), isnRole(right)) {
			return p, nil
		}
		return p, sqlstate.New("42883", "incompatible comparison operands")
	}
	if IsTransactionIdentifier(left.id) || IsTransactionIdentifier(right.id) {
		if left == right || left.id == Xid && right.id == Int4 {
			return p, nil
		}
		return p, sqlstate.New("42883", "incompatible comparison operands")
	}
	if IsNetwork(left.id) && IsNetwork(right.id) {
		return p, nil
	}
	if dateTimestampType(left.id) && dateTimestampType(right.id) {
		return p, nil
	}
	if IsCharacter(left.id) && IsCharacter(right.id) {
		return p, nil
	}
	if left.id == Name && right.id == Text || left.id == Text && right.id == Name {
		return p, nil
	}
	if exactNumber(left.id) && exactNumber(right.id) {
		return p, nil
	}
	if (isFloat(left.id) && numericFloatOperand(right.id)) || (isFloat(right.id) && numericFloatOperand(left.id)) {
		return p, nil
	}
	if left.id == Box && right.id == Box || left.id == Lseg && right.id == Lseg {
		return p, nil
	}
	if left == right {
		capability := comparisonCapabilityOf(left)
		if capability.equality || capability.ordering {
			p.missingOrdering = !capability.ordering
			return p, nil
		}
	}
	return p, sqlstate.New("42883", "incompatible comparison operands")
}
func (p Comparison) Compare(ctx context.Context, a, b Value, input InputEnvironment) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if a.typ != p.left || b.typ != p.right || a.null || b.null || !p.left.Concrete() {
		return 0, fmt.Errorf("invalid comparison values")
	}
	if err := p.demandOrdering(input); err != nil {
		return 0, err
	}
	if p.orderingSupport.Member != 0 {
		body, err := enterIndexSupport(input, p.orderingSupport, 1)
		if err != nil {
			return 0, err
		}
		defer body.Leave()
	}
	if p.element != nil {
		return p.compareArrays(ctx, a, b, input)
	}
	if p.composite != nil {
		return p.compareComposites(ctx, a, b, input, true)
	}
	if p.collationIndeterminate {
		return 0, &sqlstate.Error{
			Severity:            "ERROR",
			SeverityUnlocalized: "ERROR",
			Code:                "42P22",
			Message:             "could not determine which collation to use for string comparison",
			Hint:                "Use the COLLATE clause to set the collation explicitly.",
		}
	}
	a.typ, b.typ = p.left.BaseType(), p.right.BaseType()
	p.left, p.right = a.typ, b.typ
	return p.compareFamily(ctx, a, b, input)
}

// ComparisonPredicate applies strict whole-value SQL NULL policy over a bound
// equality or ordering provider.
type ComparisonOperator uint8

const (
	CompareEqual ComparisonOperator = iota
	CompareNotEqual
	CompareLess
	CompareLessEqual
	CompareGreater
	CompareGreaterEqual
)

type ComparisonPredicate struct {
	operands Comparison
	result   *Descriptor
	operator ComparisonOperator
	// Circle's scalar area predicates have no default comparator or hash law.
	circle CirclePlan
	point  PointPlan
}

func (p ComparisonPredicate) SessionDependent() bool { return p.operands.SessionDependent() }

// EqualityFor proves the owned strict same-type predicate used by hash probes.
func (p ComparisonPredicate) EqualityFor(u Usage) bool {
	t := u.Type
	return p.circle.input == nil &&
		t.Concrete() &&
		t.BaseType().id != Lseg &&
		t.BaseType().id != Path &&
		u.validCollation() &&
		!p.operands.collationIndeterminate &&
		p.operands.inputCollation == u.Collation &&
		p.operator == CompareEqual &&
		p.operands.left == t &&
		p.operands.right == t &&
		p.result.Concrete() &&
		p.result.id == Bool
}

func (p ComparisonPredicate) InputCollation() (CollationRef, bool) {
	return p.operands.InputCollation()
}

// DemandCollation initializes an equality key strategy independently of tuple
// population. Scalar strict NULL policy remains in Evaluate.
func (p ComparisonPredicate) DemandCollation(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.operands.collationIndeterminate {
		return &sqlstate.Error{
			Severity:            "ERROR",
			SeverityUnlocalized: "ERROR",
			Code:                "42P22",
			Message:             "could not determine which collation to use for string comparison",
			Hint:                "Use the COLLATE clause to set the collation explicitly.",
		}
	}
	return nil
}

func BindComparisonPredicate(
	operator ComparisonOperator,
	left, right, result *Descriptor,
	collation CollationRef,
	indeterminate bool,
) (ComparisonPredicate, error) {
	if operator > CompareGreaterEqual || !left.Concrete() || !right.Concrete() || result == nil || result.id != Bool || !result.Concrete() {
		return ComparisonPredicate{}, fmt.Errorf("invalid comparison predicate")
	}
	if left.BaseType().ID() == ACLItem || right.BaseType().ID() == ACLItem || left.BaseType().ID() == Line || right.BaseType().ID() == Line {
		if left.BaseType() != right.BaseType() || collation != (CollationRef{}) || indeterminate || operator != CompareEqual {
			return ComparisonPredicate{}, sqlstate.New("42883", "incompatible comparison operands")
		}
		return ComparisonPredicate{operands: Comparison{left: left, right: right}, result: result, operator: operator}, nil
	}
	if left.BaseType().id == Path || right.BaseType().id == Path {
		if left.BaseType() != right.BaseType() || operator == CompareNotEqual || collation != (CollationRef{}) || indeterminate {
			return ComparisonPredicate{}, sqlstate.New("42883", "incompatible comparison operands")
		}
		return ComparisonPredicate{operands: Comparison{left: left, right: right}, result: result, operator: operator}, nil
	}
	if err := checkComparisonOperator(operator, left, right); err != nil {
		return ComparisonPredicate{}, err
	}
	if left.id == Point && right.id == Point {
		if collation != (CollationRef{}) || indeterminate {
			return ComparisonPredicate{}, fmt.Errorf("invalid point comparison collation")
		}
		provider, err := BindPoint(pointNotEqual, result.Usage(), left.Usage(), right.Usage())
		if err != nil {
			return ComparisonPredicate{}, err
		}
		return ComparisonPredicate{operands: Comparison{left: left, right: right}, result: result, operator: operator, point: provider}, nil
	}
	if left.id == Circle && right.id == Circle {
		if collation != (CollationRef{}) || indeterminate {
			return ComparisonPredicate{}, fmt.Errorf("invalid circle comparison collation")
		}
		operations := [...]CircleOperator{CircleEqual, circleNotEqual, circleLess, circleLessEqual, circleGreater, circleGreaterEqual}
		provider, err := BindCircle(operations[operator], result.Usage(), left.Usage(), right.Usage())
		if err != nil {
			return ComparisonPredicate{}, err
		}
		return ComparisonPredicate{operands: Comparison{left: left, right: right}, result: result, operator: operator, circle: provider}, nil
	}
	operands, err := BindComparison(left, right, collation, indeterminate)
	if err != nil {
		return ComparisonPredicate{}, err
	}
	return ComparisonPredicate{operands: operands, result: result, operator: operator}, nil
}

func (p ComparisonPredicate) Evaluate(ctx context.Context, a, b Value, input InputEnvironment) (Value, error) {
	if p.operator > CompareGreaterEqual ||
		a.typ != p.operands.left ||
		b.typ != p.operands.right ||
		!p.operands.left.Concrete() ||
		!p.operands.right.Concrete() ||
		!p.result.Concrete() ||
		p.result.id != Bool {
		return Value{}, fmt.Errorf("invalid comparison predicate values")
	}
	if err := ctx.Err(); err != nil {
		return Value{}, err
	}
	if a.null || b.null {
		return Null(p.result), nil
	}
	if a.typ.BaseType().id == Path && b.typ.BaseType().id == Path {
		truth, err := pathPredicate(p.operator, a, b)
		if err != nil {
			return Value{}, err
		}
		return Boolean(p.result, truth), nil
	}
	if a.typ.BaseType().id == Line && b.typ.BaseType().id == Line {
		truth, err := lineEqual(a, b)
		if err != nil {
			return Value{}, err
		}
		return Boolean(p.result, truth), nil
	}
	if a.typ.BaseType().id == Box && b.typ.BaseType().id == Box {
		truth, err := boxPredicate(p.operator, a, b)
		if err != nil {
			return Value{}, err
		}
		return Boolean(p.result, truth), nil
	}
	if a.typ.BaseType().id == Lseg && b.typ.BaseType().id == Lseg {
		truth, err := lsegPredicate(p.operator, a, b)
		if err != nil {
			return Value{}, err
		}
		return Boolean(p.result, truth), nil
	}
	if p.circle.input != nil {
		return p.circle.Evaluate(ctx, [2]Value{a, b})
	}
	if p.point.input != nil {
		return p.point.Evaluate(ctx, [2]Value{a, b})
	}
	if p.operator == CompareEqual || p.operator == CompareNotEqual {
		equal, err := p.operands.EqualValues(ctx, a, b, input)
		if err != nil {
			return Value{}, err
		}
		if p.operator == CompareNotEqual {
			equal = !equal
		}
		return Boolean(p.result, equal), nil
	}
	sign, err := p.operands.Compare(ctx, a, b, input)
	if err != nil {
		return Value{}, err
	}
	var truth bool
	switch p.operator {
	case CompareLess:
		truth = sign < 0
	case CompareLessEqual:
		truth = sign <= 0
	case CompareGreater:
		truth = sign > 0
	case CompareGreaterEqual:
		truth = sign >= 0
	}
	return Boolean(p.result, truth), nil
}
