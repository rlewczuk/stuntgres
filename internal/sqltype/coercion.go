package sqltype

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	"stuntgres/internal/sqlstate"
)

type CoercionContext uint8

const (
	Implicit CoercionContext = iota
	Assignment
	Explicit
)

type coercionMethod uint8

const (
	identity coercionMethod = iota
	moneyConversion
	integerConversion
	viaIO
	booleanText
	floatConversion
	numericConversion
	integerBoolean
	booleanInteger
	floatIntegerConversion
	stringConversion
	nameConversion
	dateTimestampConversion
	oidConversion
	datetimeConversion
	charTextConversion
	bitStringConversion
	arrayConversion
	networkConversion
	networkTextConversion
	xid8Conversion
	jsonFormattedInput
	jsonReturningOutput
	timeIntervalConversion
	integerByteaConversion
	integerBitConversion
	internalCharConversion
	macConversion
	jsonbScalarConversion
	intervalTimeConversion
	geometryCastConversion
	rangeMultirangeConversion
	isnConversion
)

type CoercionPlan struct {
	source, target               Usage
	method                       coercionMethod
	context                      CoercionContext
	logicalSource, logicalTarget *Descriptor
	element                      *CoercionPlan
	binary                       BinaryCoercionPlan
	geometry                     GeometryConversionPlan
	jsonEncoding                 string
	jsonUnique                   bool
	// jsonReturning owns a constructor output conversion, not an enclosing assignment.
	jsonReturning bool
	unknownInput  bool // Genuine output-to-TEXT-input transport for logical UNKNOWN.
}

// ChecksDomain reports runtime CHECK demand, not free VALUE-frame dependence.
// Identity/downcasts do not check; array element conversions share this rule.
func (p CoercionPlan) ChecksDomain() bool {
	return p.logicalTarget != nil && p.logicalTarget != p.logicalSource && p.logicalTarget.HasDomainConstraints() ||
		p.element != nil && p.element.ChecksDomain()
}

// PairInvariant reports that this selected conversion reads only its datum
// and immutable plan, without running a provider callback or issuing notices.
// It may still fail on the datum, e.g. when narrowing an out-of-range integer.
func (p CoercionPlan) PairInvariant() bool {
	if p.source.Type == nil || p.target.Type == nil || p.binary.method != binaryCoercionNone || p.ChecksDomain() {
		return false
	}
	if !coercionTraitsOf(p.method).PairInvariant {
		// In particular, I/O casts can issue notices or read live settings.
		return false
	}
	if p.method == identity {
		// Array sizing can run an element conversion even for an identity cast.
		return !p.target.Type.IsArray()
	}
	return true
}

// BuiltinIntegerCast identifies the released function edge for this exact
// integer conversion. A caller must still authenticate its catalog selection.
func (p CoercionPlan) BuiltinIntegerCast() (CastMetadata, bool) {
	if p.method != integerConversion || p.logicalSource != nil || !p.PairInvariant() {
		return CastMetadata{}, false
	}
	for _, spec := range baselineCasts {
		if spec.method == integerConversion && spec.source == p.source.Type.id && spec.target == p.target.Type.id {
			fact := spec.catalog
			return CastMetadata{OID: fact.oid, Source: spec.source, Target: spec.target, Function: fact.function, Context: fact.context, Method: fact.method}, true
		}
	}
	return CastMetadata{}, false
}

func (p CoercionPlan) Equal(other CoercionPlan) bool {
	child, next := p.element, other.element
	p.element, other.element = nil, nil
	if p != other {
		return false
	}
	if child == nil || next == nil {
		return child == next
	}
	return child.Equal(*next)
}

// RequiresCatalogOutput follows the selected operation, including recursive
// array/domain output, rather than the destination's spelling. Identity and
// numeric OID conversions never invoke symbolic output.
func (p CoercionPlan) RequiresCatalogOutput() bool {
	if p.element != nil {
		return p.element.RequiresCatalogOutput()
	}
	return p.method == viaIO && p.source.Type.ContainsCatalogIdentifier()
}

// FunctionCastShortcut reports the existing relabel/I/O paths admitted by
// PostgreSQL's type-name-call step, distinct from ordinary function casts.
func (p CoercionPlan) FunctionCastShortcut() bool {
	switch coercionTraitsOf(p.method).FunctionCastShortcut {
	case functionShortcutAlways:
		return true
	case functionShortcutViaIO:
		return !p.source.Type.IsComposite()
	case functionShortcutOID:
		return p.source.Type.id != Int2 && p.source.Type.id != Int8 && p.target.Type.id != Int8
	case functionShortcutNetwork:
		return p.source.Type.id == Cidr && p.target.Type.id == Inet
	case functionShortcutString:
		return p.source.Type.id != BPChar && p.source.Type.id != Name
	default:
		return false
	}
}

// FunctionExpression reports a cast/typmod function in the selected coercion.
// SQL/JSON DEFAULT validation visits an array coercion's element expression as
// well as its input, so an element function can establish an accepted shape.
func (p CoercionPlan) FunctionExpression() bool {
	switch coercionTraitsOf(p.method).FunctionExpression {
	case functionExpressionNever:
		return false
	case functionExpressionIdentityTypmod:
		return p.target.Typmod >= 0 && p.target.Typmod != p.source.Typmod
	case functionExpressionArrayElement:
		return p.element != nil && p.element.FunctionExpression()
	case functionExpressionIsnEan13:
		return p.source.Type.IsEan13()
	case functionExpressionBitTypmod:
		return p.target.Typmod >= 0
	case functionExpressionNetwork:
		return !(p.source.Type.id == Cidr && p.target.Type.id == Inet)
	case functionExpressionOID:
		// OID aliases share the four-byte representation. Only widening or
		// narrowing an actual integer needs a cast function.
		return p.source.Type.id == Int2 || p.source.Type.id == Int8 || p.target.Type.id == Int8
	case functionExpressionString:
		// TEXT/VARCHAR are binary relabels except for a requested typmod;
		// BPCHAR removal and NAME conversion use real functions.
		return p.source.Type.id == BPChar || p.source.Type.id == Name ||
			p.target.Typmod >= 0
	default:
		return true
	}
}

// EvaluationFunctionCount exposes only the existing coercion representation:
// a relabel, one cast function, or the output/input pair of an IO coercion.
// OVERLAPS uses it for the released duplicated-argument inline threshold.
func (p CoercionPlan) EvaluationFunctionCount() int {
	if p.element != nil {
		return p.element.EvaluationFunctionCount()
	}
	traits := coercionTraitsOf(p.method)
	if traits.FunctionExpression == functionExpressionNetwork &&
		p.source.Type.id == Cidr && p.target.Type.id == Inet {
		return 0 // Binary-compatible relabel, not a cast function.
	}
	if traits.FunctionCastShortcut == functionShortcutViaIO {
		return 2
	}
	if !p.FunctionExpression() {
		return 0
	}
	return 1
}

type castSpec struct {
	source, target ID
	minimum        CoercionContext
	method         coercionMethod
	catalog        castCatalogFact
}

// Fixed provider definitions are read-only; identity/ownership comes from the
// source and target catalog descriptors retained by each bound plan.
var baselineCasts = [...]castSpec{
	{Int2, Oid, Implicit, oidConversion, castCatalogFact{20030, 313, 'i', 'f'}},
	{Int4, Oid, Implicit, oidConversion, castCatalogFact{20031, 0, 'i', 'b'}},
	{Int8, Oid, Implicit, oidConversion, castCatalogFact{20032, 1287, 'i', 'f'}},
	{Regclass, Oid, Implicit, oidConversion, castCatalogFact{}},
	{Oid, Regclass, Implicit, oidConversion, castCatalogFact{}},
	{Int2, Regclass, Implicit, oidConversion, castCatalogFact{}},
	{Int4, Regclass, Implicit, oidConversion, castCatalogFact{}},
	{Int8, Regclass, Implicit, oidConversion, castCatalogFact{}},
	{Regclass, Int4, Assignment, oidConversion, castCatalogFact{}},
	{Regclass, Int8, Assignment, oidConversion, castCatalogFact{}},
	{Text, Regclass, Implicit, viaIO, castCatalogFact{}},
	{VarChar, Regclass, Implicit, viaIO, castCatalogFact{}},
	{Oid, Int4, Assignment, oidConversion, castCatalogFact{20033, 0, 'a', 'b'}},
	{Oid, Int8, Assignment, oidConversion, castCatalogFact{20034, 1288, 'a', 'f'}},
	{Xid8, Xid, Explicit, xid8Conversion, castCatalogFact{20069, 5071, 'e', 'f'}},
	{Regtype, Oid, Implicit, oidConversion, castCatalogFact{}},
	{Oid, Regtype, Implicit, oidConversion, castCatalogFact{}},
	{Int2, Regtype, Implicit, oidConversion, castCatalogFact{}},
	{Int4, Regtype, Implicit, oidConversion, castCatalogFact{}},
	{Int8, Regtype, Implicit, oidConversion, castCatalogFact{}},
	{Regtype, Int4, Assignment, oidConversion, castCatalogFact{}},
	{Regtype, Int8, Assignment, oidConversion, castCatalogFact{}},
	{Regrole, Oid, Implicit, oidConversion, castCatalogFact{}},
	{Oid, Regrole, Implicit, oidConversion, castCatalogFact{}},
	{Int2, Regrole, Implicit, oidConversion, castCatalogFact{}},
	{Int4, Regrole, Implicit, oidConversion, castCatalogFact{}},
	{Int8, Regrole, Implicit, oidConversion, castCatalogFact{}},
	{Regrole, Int4, Assignment, oidConversion, castCatalogFact{}},
	{Regrole, Int8, Assignment, oidConversion, castCatalogFact{}},
	{Regoper, Oid, Implicit, oidConversion, castCatalogFact{}},
	{Oid, Regoper, Implicit, oidConversion, castCatalogFact{}},
	{Int2, Regoper, Implicit, oidConversion, castCatalogFact{}},
	{Int4, Regoper, Implicit, oidConversion, castCatalogFact{}},
	{Int8, Regoper, Implicit, oidConversion, castCatalogFact{}},
	{Regoper, Int4, Assignment, oidConversion, castCatalogFact{}},
	{Regoper, Int8, Assignment, oidConversion, castCatalogFact{}},
	{Regoperator, Oid, Implicit, oidConversion, castCatalogFact{}},
	{Oid, Regoperator, Implicit, oidConversion, castCatalogFact{}},
	{Int2, Regoperator, Implicit, oidConversion, castCatalogFact{}},
	{Int4, Regoperator, Implicit, oidConversion, castCatalogFact{}},
	{Int8, Regoperator, Implicit, oidConversion, castCatalogFact{}},
	{Regoperator, Int4, Assignment, oidConversion, castCatalogFact{}},
	{Regoperator, Int8, Assignment, oidConversion, castCatalogFact{}},
	{Regoper, Regoperator, Implicit, oidConversion, castCatalogFact{}},
	{Regoperator, Regoper, Implicit, oidConversion, castCatalogFact{}},
	{Regcollation, Oid, Implicit, oidConversion, castCatalogFact{}},
	{Oid, Regcollation, Implicit, oidConversion, castCatalogFact{}},
	{Int2, Regcollation, Implicit, oidConversion, castCatalogFact{}},
	{Int4, Regcollation, Implicit, oidConversion, castCatalogFact{}},
	{Int8, Regcollation, Implicit, oidConversion, castCatalogFact{}},
	{Regcollation, Int4, Assignment, oidConversion, castCatalogFact{}},
	{Regcollation, Int8, Assignment, oidConversion, castCatalogFact{}},
	{Regnamespace, Oid, Implicit, oidConversion, castCatalogFact{}},
	{Oid, Regnamespace, Implicit, oidConversion, castCatalogFact{}},
	{Int2, Regnamespace, Implicit, oidConversion, castCatalogFact{}},
	{Int4, Regnamespace, Implicit, oidConversion, castCatalogFact{}},
	{Int8, Regnamespace, Implicit, oidConversion, castCatalogFact{}},
	{Regnamespace, Int4, Assignment, oidConversion, castCatalogFact{}},
	{Regnamespace, Int8, Assignment, oidConversion, castCatalogFact{}},
	{Regconfig, Oid, Implicit, oidConversion, castCatalogFact{}},
	{Oid, Regconfig, Implicit, oidConversion, castCatalogFact{}},
	{Int2, Regconfig, Implicit, oidConversion, castCatalogFact{}},
	{Int4, Regconfig, Implicit, oidConversion, castCatalogFact{}},
	{Int8, Regconfig, Implicit, oidConversion, castCatalogFact{}},
	{Regconfig, Int4, Assignment, oidConversion, castCatalogFact{}},
	{Regconfig, Int8, Assignment, oidConversion, castCatalogFact{}},
	{Regdictionary, Oid, Implicit, oidConversion, castCatalogFact{}},
	{Oid, Regdictionary, Implicit, oidConversion, castCatalogFact{}},
	{Int2, Regdictionary, Implicit, oidConversion, castCatalogFact{}},
	{Int4, Regdictionary, Implicit, oidConversion, castCatalogFact{}},
	{Int8, Regdictionary, Implicit, oidConversion, castCatalogFact{}},
	{Regdictionary, Int4, Assignment, oidConversion, castCatalogFact{}},
	{Regdictionary, Int8, Assignment, oidConversion, castCatalogFact{}},
	{Date, Timestamp, Implicit, dateTimestampConversion, castCatalogFact{20035, 2024, 'i', 'f'}},
	{Date, Timestamptz, Implicit, datetimeConversion, castCatalogFact{20036, 1174, 'i', 'f'}},
	{Time, Timetz, Implicit, datetimeConversion, castCatalogFact{20037, 2047, 'i', 'f'}},
	{Time, Interval, Implicit, timeIntervalConversion, castCatalogFact{20072, 1370, 'i', 'f'}},
	{Timestamp, Date, Assignment, datetimeConversion, castCatalogFact{20038, 2029, 'a', 'f'}},
	{Timestamp, Time, Assignment, datetimeConversion, castCatalogFact{20039, 1316, 'a', 'f'}},
	{Timestamp, Timestamptz, Implicit, datetimeConversion, castCatalogFact{20040, 2028, 'i', 'f'}},
	{Timestamptz, Date, Assignment, datetimeConversion, castCatalogFact{20041, 1178, 'a', 'f'}},
	{Timestamptz, Time, Assignment, datetimeConversion, castCatalogFact{20042, 2019, 'a', 'f'}},
	{Timestamptz, Timestamp, Assignment, datetimeConversion, castCatalogFact{20043, 2027, 'a', 'f'}},
	{Timestamptz, Timetz, Assignment, datetimeConversion, castCatalogFact{20044, 1388, 'a', 'f'}},
	{Timetz, Time, Assignment, datetimeConversion, castCatalogFact{20045, 2046, 'a', 'f'}},
	{Name, Text, Implicit, stringConversion, castCatalogFact{}},
	{Name, BPChar, Assignment, stringConversion, castCatalogFact{}},
	{Name, VarChar, Assignment, stringConversion, castCatalogFact{}},
	{Text, Name, Implicit, nameConversion, castCatalogFact{}},
	{BPChar, Name, Implicit, nameConversion, castCatalogFact{}},
	{VarChar, Name, Implicit, nameConversion, castCatalogFact{}},
	{Char, Text, Implicit, charTextConversion, castCatalogFact{20070, 946, 'i', 'f'}},
	{PgNodeTree, Text, Implicit, viaIO, castCatalogFact{20071, 0, 'i', 'b'}},
	{Int2, Int4, Implicit, integerConversion, castCatalogFact{20000, 313, 'i', 'f'}},
	{Int2, Int8, Implicit, integerConversion, castCatalogFact{20001, 754, 'i', 'f'}},
	{Int4, Int2, Assignment, integerConversion, castCatalogFact{20005, 314, 'a', 'f'}},
	{Int8, Int2, Assignment, integerConversion, castCatalogFact{20010, 714, 'a', 'f'}},
	{Int2, Float4, Implicit, floatConversion, castCatalogFact{20002, 236, 'i', 'f'}},
	{Int2, Float8, Implicit, floatConversion, castCatalogFact{20003, 235, 'i', 'f'}},
	{Int4, Int8, Implicit, integerConversion, castCatalogFact{20006, 481, 'i', 'f'}},
	{Int8, Int4, Assignment, integerConversion, castCatalogFact{20011, 480, 'a', 'f'}},
	{Int4, Float4, Implicit, floatConversion, castCatalogFact{20007, 318, 'i', 'f'}},
	{Int4, Float8, Implicit, floatConversion, castCatalogFact{20008, 316, 'i', 'f'}},
	{Int8, Float4, Implicit, floatConversion, castCatalogFact{20012, 652, 'i', 'f'}},
	{Int8, Float8, Implicit, floatConversion, castCatalogFact{20013, 482, 'i', 'f'}},
	{Float4, Float8, Implicit, floatConversion, castCatalogFact{20018, 311, 'i', 'f'}},
	{Float8, Float4, Assignment, floatConversion, castCatalogFact{20023, 312, 'a', 'f'}},
	{Float4, Int2, Assignment, floatIntegerConversion, castCatalogFact{20015, 238, 'a', 'f'}},
	{Float4, Int4, Assignment, floatIntegerConversion, castCatalogFact{20016, 319, 'a', 'f'}},
	{Float4, Int8, Assignment, floatIntegerConversion, castCatalogFact{20017, 653, 'a', 'f'}},
	{Float8, Int2, Assignment, floatIntegerConversion, castCatalogFact{20020, 237, 'a', 'f'}},
	{Float8, Int4, Assignment, floatIntegerConversion, castCatalogFact{20021, 317, 'a', 'f'}},
	{Float8, Int8, Assignment, floatIntegerConversion, castCatalogFact{20022, 483, 'a', 'f'}},
	{Float4, Text, Assignment, viaIO, castCatalogFact{}},
	{Float8, Text, Assignment, viaIO, castCatalogFact{}},
	{Int4, Numeric, Implicit, numericConversion, castCatalogFact{20009, 1740, 'i', 'f'}},
	{Int8, Numeric, Implicit, numericConversion, castCatalogFact{20014, 1781, 'i', 'f'}},
	{Int2, Numeric, Implicit, numericConversion, castCatalogFact{20004, 1782, 'i', 'f'}},
	{Numeric, Int2, Assignment, numericConversion, castCatalogFact{20025, 1783, 'a', 'f'}},
	{Numeric, Int4, Assignment, numericConversion, castCatalogFact{20026, 1744, 'a', 'f'}},
	{Numeric, Int8, Assignment, numericConversion, castCatalogFact{20027, 1779, 'a', 'f'}},
	{Numeric, Float4, Implicit, numericConversion, castCatalogFact{20028, 1745, 'i', 'f'}},
	{Numeric, Float8, Implicit, numericConversion, castCatalogFact{20029, 1746, 'i', 'f'}},
	{Float4, Numeric, Assignment, numericConversion, castCatalogFact{20019, 1742, 'a', 'f'}},
	{Float8, Numeric, Assignment, numericConversion, castCatalogFact{20024, 1743, 'a', 'f'}},
	{Money, Numeric, Assignment, moneyConversion, castCatalogFact{20065, 3823, 'a', 'f'}},
	{Numeric, Money, Assignment, moneyConversion, castCatalogFact{20066, 3824, 'a', 'f'}},
	{Int4, Money, Assignment, moneyConversion, castCatalogFact{20067, 3811, 'a', 'f'}},
	{Int8, Money, Assignment, moneyConversion, castCatalogFact{20068, 3812, 'a', 'f'}},
}

func BaselineCastType(id ID) bool {
	return id == Int4 || id == Int8 || id == Text || id == Bool
}

// StoredScalarCastType is the concrete annotation surface of stored expressions.
// Admission of a type does not add conversion edges to PlanCoercion.
func StoredScalarCastType(id ID) bool {
	switch id {
	case Refcursor, TSVector, TSQuery, Box, Point, Lseg, Circle, Line, Path, Polygon:
		return true
	case PgNDistinct, PgDependencies, PgMCVList:
		return true
	case PgSnapshot, TxidSnapshot, PgLSN:
		return true
	case Bool,
		Int2,
		Int2Vector,
		OidVector,
		Int4,
		Int8,
		Oid,
		Tid,
		Macaddr,
		Macaddr8,
		Xid,
		Cid,
		Xid8,
		Regclass,
		Text,
		Name,
		BPChar,
		VarChar,
		Bytea,
		UUID,
		Numeric,
		Money,
		Float4,
		Float8,
		Date,
		Time,
		Timetz,
		Timestamp,
		Timestamptz,
		Interval,
		XML,
		JSON,
		JSONB,
		JSONPath,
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
		Inet,
		Cidr,
		ACLItem:
		return true
	}
	return false
}

// PlanCoercion selects a direct released edge before generic array or string I/O
// rules. An ineligible direct edge is a barrier, never a transitive invitation.
func PlanCoercion(source, target Usage, context CoercionContext) (CoercionPlan, error) {
	if source.CatalogNullUsage() && target.Valid() && target.Type.ID() == Text && context == Explicit {
		return CoercionPlan{source: source, target: target, context: context, method: viaIO}, nil
	}
	if !source.Valid() || !target.Valid() {
		return CoercionPlan{}, fmt.Errorf("invalid coercion usage")
	}
	if source.Type.IsDomain() || target.Type.IsDomain() {
		p, err := PlanCoercion(source.BaseUsage(), target.BaseUsage(), context)
		p.logicalSource, p.logicalTarget = source.Type, target.Type
		return p, err
	}
	p := CoercionPlan{source: source, target: target, context: context}
	if source.Type != target.Type && source.Type.IsISN() && target.Type.IsISN() {
		a, b := isnRole(source.Type), isnRole(target.Type)
		if a == b || !isnPair(a, b) || context < Assignment || a == 0 && context != Explicit {
			return p, sqlstate.New("42804", "incompatible source and destination types")
		}
		p.method = isnConversion
		return p, nil
	}
	if source.Type == target.Type {
		return p, nil
	}
	if source.Type.IsCitext() || target.Type.IsCitext() {
		return p.planCitext()
	}
	if IsRoutineAlias(source.Type.id) || IsRoutineAlias(target.Type.id) {
		from, to := source.Type.id, target.Type.id
		if from == Oid || from == Int2 || from == Int4 || from == Int8 {
			p.method = oidConversion
			return p, nil
		}
		if to == Oid || context >= Assignment && (to == Int4 || to == Int8) {
			p.method = oidConversion
			return p, nil
		}
	}
	for _, specs := range [][]castSpec{baselineCasts[:], releasedCasts[:]} {
		for _, spec := range specs {
			if spec.source == source.Type.id && spec.target == target.Type.id {
				if context < spec.minimum {
					return p, sqlstate.New("42804", "incompatible source and destination types")
				}
				p.method = spec.method
				if p.method == geometryCastConversion {
					for op := BoxCircle; op <= PolygonPath; op++ {
						if op.Arity() == 1 && op.Formal(0) == source.Type.id && op.ResultID() == target.Type.id {
							bound, err := BindGeometryConversion(op, target.Type.Usage(), [2]Usage{source.Type.Usage()})
							p.geometry = bound
							return p, err
						}
					}
					return p, fmt.Errorf("missing geometry cast provider")
				}
				return p, nil
			}
		}
	}
	if source.Type.IsRange() && target.Type.IsMultirange() && source.Type.multirangeCompanion == target.Type && target.Type.validMultirangeAuthority() {
		if context == Explicit {
			p.method = rangeMultirangeConversion
			return p, nil
		}
		return p, sqlstate.New("42804", "incompatible source and destination types")
	}
	if source.Type.IsArray() && target.Type.IsArray() {
		if target.Type.IsCatalogVector() {
			return p, sqlstate.New("42846", "cannot cast type "+source.Type.DiagnosticName()+" to "+target.Type.DiagnosticName())
		}
		from, to := source.Type.Element().Usage(), target.Type.Element().Usage()
		from.Typmod, to.Typmod = source.Typmod, target.Typmod
		from.Collation, to.Collation = source.Collation, target.Collation
		child, err := PlanCoercion(from, to, context)
		if err != nil {
			return p, err
		}
		p.method, p.element = arrayConversion, &child
		return p, nil
	}
	if context >= Assignment && castStringCategory(target.Type) || context == Explicit && castStringCategory(source.Type) {
		p.method = viaIO
		return p, nil
	}
	return p, sqlstate.New("42804", "incompatible source and destination types")
}
func (p CoercionPlan) applyBase(ctx context.Context, v Value, input InputEnvironment, output OutputEnvironment) (Value, error) {
	if p.binary.method != binaryCoercionNone {
		return p.binary.Apply(ctx, v)
	}
	if input.ExactSnapshot {
		return p.applyExactSnapshot(ctx, v, input, output)
	}
	return p.applyBaseUnchecked(ctx, v, input, output)
}

func (p CoercionPlan) applyBaseUnchecked(ctx context.Context, v Value, input InputEnvironment, output OutputEnvironment) (Value, error) {
	if err := ctx.Err(); err != nil {
		return Value{}, err
	}
	if v.typ != p.source.Type || !p.target.Type.Concrete() {
		return Value{}, fmt.Errorf("foreign coercion value")
	}
	if v.null {
		return Null(p.target.Type), nil
	}
	if v.typ.BaseType().id == XML && !v.validXML() {
		return Value{}, fmt.Errorf("invalid XML payload")
	}
	switch p.method {
	case isnConversion:
		return p.applyISN(v)
	case integerByteaConversion, integerBitConversion, internalCharConversion,
		macConversion, jsonbScalarConversion, intervalTimeConversion,
		geometryCastConversion, rangeMultirangeConversion:
		return p.applyReleased(ctx, v, input, output)
	case xid8Conversion:
		return XIDValue(p.target.Type, uint32(v.integer))
	case jsonFormattedInput:
		text := v.text
		var err error
		if p.source.Type.id == Bytea {
			encoding := p.jsonEncoding
			if encoding == "" {
				encoding = "UTF8"
			}
			text, err = ConvertBinaryEncoding(ctx, text, encoding, "UTF8")
		} else {
			text, err = p.source.Type.OutputWithEnvironment(ctx, v, output)
		}
		if err != nil {
			return Value{}, err
		}
		if p.jsonUnique {
			scan := jsonScanResult{classify: true, unique: true}
			if _, err := p.target.Type.scanJSON(ctx, text, &scan); err != nil {
				return Value{}, err
			}
			if scan.duplicate {
				return Value{}, sqlstate.New("22030", "duplicate JSON object key value")
			}
			return Value{typ: p.target.Type, text: text}, nil
		}
		return p.target.Type.InputWithEnvironment(ctx, text, p.target.Typmod, input)
	case jsonReturningOutput:
		text, err := p.source.Type.OutputWithEnvironment(ctx, v, output)
		if err != nil {
			return Value{}, err
		}
		if p.target.Type.id == Bytea {
			return Binary(p.target.Type, text)
		}
		return p.target.Type.InputWithEnvironment(ctx, text, p.target.Typmod, input)
	case networkConversion:
		v.typ = p.target.Type
		if v.typ.id == Cidr {
			v.network = v.network.masked()
		}
		return v, nil
	case networkTextConversion:
		return sizeCharacter(String(p.target.Type, v.network.output(true)), p.target.Typmod, p.context == Explicit)
	case moneyConversion:
		return moneyCoercion(v, p.target, input.MonetaryLocale)
	case arrayConversion:
		// PostgreSQL's array_map normalizes special empty headers for an
		// evaluated element expression, unlike a binary relabel. An already
		// rank-zero empty payload remains immutable and can be shared.
		if v.arrayPayload() != nil && len(v.arrayPayload().dimensions) != 0 && len(v.arrayPayload().elements) == 0 && !p.element.arrayElementRelabel() {
			return ownedArray(p.target.Type, nil, nil)
		}
		return v.MapArray(p.target.Type, func(element Value, _ *Descriptor) (Value, error) {
			return p.element.Apply(ctx, element, input, output)
		})
	case bitStringConversion:
		v.typ = p.target.Type
		return sizeCastBits(v, p.target.Typmod, p.context == Explicit)
	case timeIntervalConversion:
		return IntervalValue(p.target.Type, 0, 0, v.integer)
	case charTextConversion:
		text, err := p.source.Type.ConcatOutput(ctx, v, output)
		if err != nil {
			return Value{}, err
		}
		return String(p.target.Type, text), nil
	case oidConversion:
		return oidCoercion(v, p.target.Type)
	case datetimeConversion:
		return temporalConversion(v, p.target, input)
	case dateTimestampConversion:
		if v.integer == dateNegativeInfinity || v.integer == datePositiveInfinity {
			return TimestampValue(p.target.Type, v.integer)
		}
		if v.integer < timestampMinimum/microsPerDay || v.integer >= timestampEnd/microsPerDay {
			return Value{}, sqlstate.New("22008", "date out of range for timestamp")
		}
		return TimestampValue(p.target.Type, v.integer*microsPerDay)
	case identity:
		if !p.target.Type.IsArray() && p.target.Type.SupportsTypeModifiers() {
			return vectorCheckTypmod(p.target.Type, v, p.target.Typmod)
		}
		if p.target.Type.IsArray() {
			return p.sizeArray(ctx, v, input, output)
		}
		if p.target.Type.id == Interval {
			return adjustInterval(v, p.target.Typmod)
		}
		if isBitString(p.target.Type.id) {
			return sizeCastBits(v, p.target.Typmod, p.context == Explicit)
		}
		if IsCharacter(p.target.Type.id) {
			return sizeCharacter(v, p.target.Typmod, p.context == Explicit)
		}
		if p.target.Type.id == Numeric {
			return sizeNumeric(v, p.target.Typmod)
		}
		if p.target.Type.id == Timestamp || p.target.Type.id == Time || p.target.Type.id == Timestamptz || p.target.Type.id == Timetz {
			v.integer = roundTimestamp(v.integer, p.target.Typmod)
		}
		return v, nil
	case nameConversion:
		text := clipName(v.text)
		if v.typ.id == BPChar {
			text = strings.TrimRight(text, " ")
		}
		return String(p.target.Type, text), nil
	case stringConversion:
		if v.typ.id == BPChar && p.target.Type.id != BPChar {
			v.representation = datumRepresentation{}
			v.text = strings.TrimRight(v.text, " ")
		}
		v.typ = p.target.Type
		return sizeCharacter(v, p.target.Typmod, p.context == Explicit)
	case numericConversion:
		return numericCoercion(ctx, v, p.target)
	case integerConversion:
		return Integer(p.target.Type, v.integer)
	case integerBoolean:
		return Boolean(p.target.Type, v.integer != 0), nil
	case booleanInteger:
		var n int64
		if v.boolean {
			n = 1
		}
		return Integer(p.target.Type, n)
	case floatIntegerConversion:
		n := math.RoundToEven(v.floating)
		limit, name := float64(2147483648), "integer"
		switch p.target.Type.id {
		case Int2:
			limit, name = 32768, "smallint"
		case Int8:
			limit, name = 9223372036854775808, "bigint"
		}
		// Check the rounded float before converting: +2^63 cannot be represented
		// by int64, while the exactly represented -2^63 is a valid minimum.
		if math.IsNaN(n) || n < -limit || n >= limit {
			return Value{}, sqlstate.New("22003", name+" out of range")
		}
		return Integer(p.target.Type, int64(n))
	case floatConversion:
		n := v.floating
		if v.typ.id == Int2 || v.typ.id == Int4 || v.typ.id == Int8 {
			n = float64(v.integer)
			if p.target.Type.id == Float4 {
				n = float64(float32(v.integer))
			}
		}
		return Float(p.target.Type, n)
	case viaIO:
		var text string
		var err error
		if p.source.Type.id == XML && (p.target.Type.id == Text || p.target.Type.id == VarChar || p.target.Type.id == BPChar) {
			text, err = XMLSerialize(ctx, v, XMLContent, false, InputEnvironment{})
		} else {
			text, err = p.source.Type.OutputWithEnvironment(ctx, v, output)
		}
		if err != nil {
			return Value{}, err
		}
		if p.target.Type.id == XML && p.source.Type.id == BPChar {
			text = strings.TrimRight(text, " ")
		}
		value, err := p.target.Type.InputWithEnvironment(ctx, text, -1, input)
		if err != nil {
			return Value{}, err
		}
		sizing := CoercionPlan{source: p.target, target: p.target, context: p.context}
		return sizing.applyBaseUnchecked(ctx, value, input, output)
	case booleanText:
		// Boolean string conversion uses true/false rather than boolout's t/f.
		return sizeCharacter(String(p.target.Type, strconv.FormatBool(v.boolean)), p.target.Typmod, p.context == Explicit)
	}
	return Value{}, fmt.Errorf("invalid coercion plan")
}
