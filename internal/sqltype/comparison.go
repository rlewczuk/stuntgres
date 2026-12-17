// Package sqltype owns concrete type identity, immutable values and the bounded
// input, assignment and comparison providers used by the SQL engine.
package sqltype

import (
	"context"
	"fmt"
	"strings"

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
	if u.Type.BaseType().id == Box ||
		u.Type.BaseType().id == Point ||
		u.Type.BaseType().id == Line ||
		u.Type.BaseType().id == Lseg ||
		u.Type.BaseType().id == Path ||
		u.Type.BaseType().id == JSON ||
		u.Type.BaseType().id == JSONPath ||
		u.Type.BaseType().id == Xid ||
		u.Type.BaseType().id == Cid {
		return Comparison{}, &sqlstate.Error{
			Severity:            "ERROR",
			SeverityUnlocalized: "ERROR",
			Code:                "42883",
			Message:             "could not identify an ordering operator for type " + u.Type.DiagnosticName(),
			Hint:                "Use an explicit ordering operator or modify the query.",
		}
	}
	if !u.Type.BaseType().IsEnum() {
		switch u.Type.BaseType().id {
		case Bool,
			BPChar,
			Bytea,
			Char,
			Date,
			Float4,
			Float8,
			Int2,
			Int4,
			Int8,
			Money,
			Interval,
			Name,
			Numeric,
			Oid,
			Regclass,
			Regtype,
			Regproc,
			Regprocedure,
			Regrole,
			Regoper,
			Regoperator,
			Regcollation,
			Regnamespace,
			Regconfig,
			Regdictionary,
			Text,
			VarChar,
			Time,
			Timestamp,
			Timestamptz,
			Timetz,
			UUID,
			JSONB,
			Inet,
			Cidr,
			Xid8,
			PgLSN,
			Tid,
			Macaddr,
			PgNodeTree:
		default:
			message := "could not identify an ordering operator for type " + u.Type.DiagnosticName()
			return Comparison{}, &sqlstate.Error{
				Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42883",
				Message: message,
				Hint:    "Use an explicit ordering operator or modify the query.",
			}
		}
	}
	class, ok := DefaultIndexClass(u.Type)
	if !ok || class.OID() == 0 {
		return Comparison{}, fmt.Errorf("invalid ordering class identity")
	}
	if u.Type.BaseType().id == PgNodeTree && u.Collation.ID == 0 {
		u.Collation = CollationRef{ID: 100}
	}
	return Comparison{left: u.Type, right: u.Type, defaultBtreeOpclass: class.OID(), orderingBound: true, inputCollation: u.Collation}, nil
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
		equality, ordering := ComparisonCapabilities(left)
		if equality || ordering {
			p.missingOrdering = !ordering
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
	if p.left.IsISN() {
		if !validIsnPayload(p.left, a.integer) || !validIsnPayload(p.right, b.integer) {
			return 0, fmt.Errorf("invalid ISN comparison payload")
		}
		if a.integer < b.integer {
			return -1, nil
		}
		if a.integer > b.integer {
			return 1, nil
		}
		return 0, nil
	}
	if p.left.IsLtree() {
		if !a.validLtree() || !b.validLtree() {
			return 0, fmt.Errorf("invalid ltree comparison payload")
		}
		return compareLtree(ctx, a.ltreePayload(), b.ltreePayload())
	}
	if p.left.IsHstore() {
		if !a.validHstore() || !b.validHstore() {
			return 0, fmt.Errorf("invalid hstore comparison payload")
		}
		return compareHstore(ctx, a.hstorePayload(), b.hstorePayload())
	}
	if p.left.IsCube() {
		if !a.validCube() || !b.validCube() {
			return 0, fmt.Errorf("invalid cube comparison payload")
		}
		return compareCube(a.cubePayload(), b.cubePayload()), nil
	}
	if p.left.IsRange() {
		return p.left.compareRangeValues(ctx, a.rangeDatum, b.rangeDatum, input)
	}
	if p.left.IsMultirange() {
		if a.multirangePayload() == nil || b.multirangePayload() == nil {
			return 0, fmt.Errorf("missing multirange comparison payload")
		}
		return p.left.multirangeRange.compareMultirangeValues(ctx, a.multirangePayload().members, b.multirangePayload().members, input)
	}
	if p.left.IsEnum() {
		if _, err := p.left.enumOutput(a); err != nil {
			return 0, err
		}
		if _, err := p.right.enumOutput(b); err != nil {
			return 0, err
		}
		if p.left.enum.ranks[a.integer] < p.right.enum.ranks[b.integer] {
			return -1, nil
		}
		if p.left.enum.ranks[a.integer] > p.right.enum.ranks[b.integer] {
			return 1, nil
		}
		return 0, nil
	}
	if p.left.id == JSONB {
		if a.jsonbPayload() == nil || b.jsonbPayload() == nil {
			return 0, fmt.Errorf("missing JSONB payload")
		}
		return compareJSONB(ctx, &a.jsonbPayload().root, &b.jsonbPayload().root, false)
	}
	if p.left.id == PgNodeTree {
		// Reuse the represented binary TEXT conversion, including prepared
		// grouping keys. No input parser, descriptor lookup or retagging is
		// needed, and structural-output failures are not overload retries.
		left, err := p.left.Output(ctx, a)
		if err != nil {
			return 0, err
		}
		right, err := p.right.Output(ctx, b)
		if err != nil {
			return 0, err
		}
		return p.inputCollation.CompareText(ctx, left, right)
	}
	if p.left.id != p.right.id && dateTimestampType(p.left.id) && dateTimestampType(p.right.id) {
		return compareDatetime(a, b, input), nil
	}
	if IsCharacter(p.left.id) && IsCharacter(p.right.id) {
		left, right := a.text, b.text
		if p.left.id == BPChar {
			left = strings.TrimRight(left, " ")
		}
		if p.right.id == BPChar {
			right = strings.TrimRight(right, " ")
		}
		if p.left.id == BPChar && p.right.id == VarChar || p.right.id == BPChar && p.left.id == VarChar {
			left, right = strings.TrimRight(left, " "), strings.TrimRight(right, " ")
		}
		return p.inputCollation.CompareText(ctx, left, right)
	}
	if p.left.id == Name && p.right.id == Text || p.left.id == Text && p.right.id == Name {
		return p.inputCollation.CompareText(ctx, a.text, b.text)
	}
	if isFloat(p.left.id) || isFloat(p.right.id) {
		left, err := checkedFloatOperand(ctx, a)
		if err != nil {
			return 0, err
		}
		right, err := checkedFloatOperand(ctx, b)
		if err != nil {
			return 0, err
		}
		return compareFloats(left, right), nil
	}
	if p.left.id == Numeric || p.right.id == Numeric {
		return compareNumeric(a, b), nil
	}
	if p.left.id == Timetz {
		ak, bk := a.integer+int64(a.west)*1000000, b.integer+int64(b.west)*1000000
		if ak < bk {
			return -1, nil
		}
		if ak > bk {
			return 1, nil
		}
		if a.west < b.west {
			return -1, nil
		}
		if a.west > b.west {
			return 1, nil
		}
		return 0, nil
	}
	switch p.left.id {
	case Macaddr8:
		left, err := a.MACADDR8()
		if err != nil {
			return 0, err
		}
		right, err := b.MACADDR8()
		if err != nil {
			return 0, err
		}
		if left < right {
			return -1, nil
		}
		if left > right {
			return 1, nil
		}
	case Macaddr:
		left, err := a.MACADDR()
		if err != nil {
			return 0, err
		}
		right, err := b.MACADDR()
		if err != nil {
			return 0, err
		}
		if left < right {
			return -1, nil
		}
		if left > right {
			return 1, nil
		}
	case Tid:
		ab, ao, err := a.TID()
		if err != nil {
			return 0, err
		}
		bb, bo, err := b.TID()
		if err != nil {
			return 0, err
		}
		if ab < bb || ab == bb && ao < bo {
			return -1, nil
		}
		if ab > bb || ab == bb && ao > bo {
			return 1, nil
		}
	case Xid, Cid:
		right := b.oid
		if p.right.id == Int4 {
			right = uint32(b.integer)
		}
		if a.oid < right {
			return -1, nil
		}
		if a.oid > right {
			return 1, nil
		}
	case Xid8, PgLSN:
		if uint64(a.integer) < uint64(b.integer) {
			return -1, nil
		}
		if uint64(a.integer) > uint64(b.integer) {
			return 1, nil
		}
	case Inet, Cidr:
		return compareNetwork(a.network, b.network), nil
	case Regclass, Regtype, Regproc, Regprocedure, Regrole, Regoper, Regoperator, Regcollation, Regnamespace, Regconfig, Regdictionary:
		if a.integer != 1 || b.integer != 1 {
			return 0, fmt.Errorf("invalid regclass comparison value")
		}
		if a.oid < b.oid {
			return -1, nil
		}
		if a.oid > b.oid {
			return 1, nil
		}
	case Interval:
		return compareIntervals(a, b), nil
	case Oid:
		if a.oid < b.oid {
			return -1, nil
		}
		if a.oid > b.oid {
			return 1, nil
		}
	case UUID:
		for i, x := range a.uuid {
			if x < b.uuid[i] {
				return -1, nil
			}
			if x > b.uuid[i] {
				return 1, nil
			}
		}
	case Int2, Int4, Int8, Money, Timestamp, Timestamptz, Time, Date:
		if a.integer < b.integer {
			return -1, nil
		}
		if a.integer > b.integer {
			return 1, nil
		}
	case Name:
		return p.inputCollation.CompareText(ctx, a.text, b.text)
	case Bytea, Char, Bit, VarBit:
		return strings.Compare(a.text, b.text), nil
	case Bool:
		if !a.boolean && b.boolean {
			return -1, nil
		}
		if a.boolean && !b.boolean {
			return 1, nil
		}
	default:
		return 0, sqlstate.New("0A000", "scalar comparison provider is unsupported in embedded mode")
	}
	return 0, nil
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
