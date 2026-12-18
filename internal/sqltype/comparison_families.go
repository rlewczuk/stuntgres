package sqltype

import (
	"context"
	"fmt"
	"strings"

	"stuntgres/internal/sqlstate"
)

func (p Comparison) compareFamily(ctx context.Context, a, b Value, input InputEnvironment) (int, error) {
	switch p.comparisonDispatchFamily() {
	case comparisonFamilyBool:
		return p.compareBool(a, b), nil
	case comparisonFamilyNumeric:
		return p.compareNumericFamily(a, b), nil
	case comparisonFamilyFloat:
		return p.compareFloatFamily(ctx, a, b)
	case comparisonFamilyMoney, comparisonFamilyTime:
		return compareInt64Values(a, b), nil
	case comparisonFamilyCharacter:
		return p.compareCharacterFamily(ctx, a, b)
	case comparisonFamilyName:
		return p.compareNameFamily(ctx, a, b)
	case comparisonFamilyBytea, comparisonFamilyCharCatalog, comparisonFamilyBitString:
		return strings.Compare(a.text, b.text), nil
	case comparisonFamilyDatetime:
		return p.compareDateTimeFamily(a, b, input), nil
	case comparisonFamilyTimetz:
		return p.compareTimetzValues(a, b)
	case comparisonFamilyInterval:
		return compareIntervals(a, b), nil
	case comparisonFamilyNetwork:
		return compareNetwork(a.network, b.network), nil
	case comparisonFamilyUUID:
		return p.compareUUIDValues(a, b)
	case comparisonFamilyOid:
		return compareOIDValues(a, b), nil
	case comparisonFamilyReg:
		return p.compareRegFamily(a, b)
	case comparisonFamilyJSONB:
		return p.compareJSONBFamily(ctx, a, b)
	case comparisonFamilyTid:
		return p.compareTidValues(a, b)
	case comparisonFamilyMac:
		return p.compareMacFamily(a, b)
	case comparisonFamilyTransaction:
		return p.compareTransactionFamily(a, b), nil
	case comparisonFamilyPgLSN:
		return compareUint64Values(a, b), nil
	case comparisonFamilyPgNodeTree:
		return p.comparePgNodeTreeValues(ctx, a, b)
	case comparisonFamilyISN:
		return p.compareISNValues(a, b)
	case comparisonFamilyLtree:
		return p.compareLtreeValues(ctx, a, b)
	case comparisonFamilyHstore:
		return p.compareHstoreValues(ctx, a, b)
	case comparisonFamilyCube:
		return p.compareCubeValues(a, b)
	case comparisonFamilyRange:
		return p.compareRangeFamily(ctx, a, b, input)
	case comparisonFamilyMultirange:
		return p.compareMultirangeFamily(ctx, a, b, input)
	case comparisonFamilyEnum:
		return p.compareEnumFamily(a, b)
	default:
		return 0, sqlstate.New("0A000", "scalar comparison provider is unsupported in embedded mode")
	}
}

func (p Comparison) comparisonDispatchFamily() comparisonFamily {
	left := comparisonFamilyOf(p.left)
	if left == comparisonFamilyFloat {
		return left
	}
	if comparisonFamilyOf(p.right) == comparisonFamilyFloat {
		return comparisonFamilyFloat
	}
	return left
}

func compareInt64Values(a, b Value) int {
	if a.integer < b.integer {
		return -1
	}
	if a.integer > b.integer {
		return 1
	}
	return 0
}

func compareUint64Values(a, b Value) int {
	if uint64(a.integer) < uint64(b.integer) {
		return -1
	}
	if uint64(a.integer) > uint64(b.integer) {
		return 1
	}
	return 0
}

func compareOIDValues(a, b Value) int {
	if a.oid < b.oid {
		return -1
	}
	if a.oid > b.oid {
		return 1
	}
	return 0
}

func (p Comparison) compareBool(a, b Value) int {
	if !a.boolean && b.boolean {
		return -1
	}
	if a.boolean && !b.boolean {
		return 1
	}
	return 0
}

func (p Comparison) compareNumericFamily(a, b Value) int {
	if p.left.id == Numeric || p.right.id == Numeric {
		return compareNumeric(a, b)
	}
	return compareInt64Values(a, b)
}

func (p Comparison) compareFloatFamily(ctx context.Context, a, b Value) (int, error) {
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

func (p Comparison) compareCharacterFamily(ctx context.Context, a, b Value) (int, error) {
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

func (p Comparison) compareNameFamily(ctx context.Context, a, b Value) (int, error) {
	return p.inputCollation.CompareText(ctx, a.text, b.text)
}

func (p Comparison) compareDateTimeFamily(a, b Value, input InputEnvironment) int {
	if p.left.id != p.right.id {
		return compareDatetime(a, b, input)
	}
	return compareInt64Values(a, b)
}

func (p Comparison) compareTimetzValues(a, b Value) (int, error) {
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

func (p Comparison) compareUUIDValues(a, b Value) (int, error) {
	for i, x := range a.uuid {
		if x < b.uuid[i] {
			return -1, nil
		}
		if x > b.uuid[i] {
			return 1, nil
		}
	}
	return 0, nil
}

func (p Comparison) compareRegFamily(a, b Value) (int, error) {
	if a.integer != 1 || b.integer != 1 {
		return 0, fmt.Errorf("invalid regclass comparison value")
	}
	return compareOIDValues(a, b), nil
}

func (p Comparison) compareJSONBFamily(ctx context.Context, a, b Value) (int, error) {
	if a.jsonbPayload() == nil || b.jsonbPayload() == nil {
		return 0, fmt.Errorf("missing JSONB payload")
	}
	return compareJSONB(ctx, &a.jsonbPayload().root, &b.jsonbPayload().root, false)
}

func (p Comparison) compareTidValues(a, b Value) (int, error) {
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
	return 0, nil
}

func (p Comparison) compareMacFamily(a, b Value) (int, error) {
	if p.left.id == Macaddr8 {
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
		return 0, nil
	}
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
	return 0, nil
}

func (p Comparison) compareTransactionFamily(a, b Value) int {
	if p.left.id == Xid8 {
		return compareUint64Values(a, b)
	}
	right := b.oid
	if p.right.id == Int4 {
		right = uint32(b.integer)
	}
	if a.oid < right {
		return -1
	}
	if a.oid > right {
		return 1
	}
	return 0
}

func (p Comparison) comparePgNodeTreeValues(ctx context.Context, a, b Value) (int, error) {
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

func (p Comparison) compareISNValues(a, b Value) (int, error) {
	if !validIsnPayload(p.left, a.integer) || !validIsnPayload(p.right, b.integer) {
		return 0, fmt.Errorf("invalid ISN comparison payload")
	}
	return compareInt64Values(a, b), nil
}

func (p Comparison) compareLtreeValues(ctx context.Context, a, b Value) (int, error) {
	if !a.validLtree() || !b.validLtree() {
		return 0, fmt.Errorf("invalid ltree comparison payload")
	}
	return compareLtree(ctx, a.ltreePayload(), b.ltreePayload())
}

func (p Comparison) compareHstoreValues(ctx context.Context, a, b Value) (int, error) {
	if !a.validHstore() || !b.validHstore() {
		return 0, fmt.Errorf("invalid hstore comparison payload")
	}
	return compareHstore(ctx, a.hstorePayload(), b.hstorePayload())
}

func (p Comparison) compareCubeValues(a, b Value) (int, error) {
	if !a.validCube() || !b.validCube() {
		return 0, fmt.Errorf("invalid cube comparison payload")
	}
	return compareCube(a.cubePayload(), b.cubePayload()), nil
}

func (p Comparison) compareRangeFamily(ctx context.Context, a, b Value, input InputEnvironment) (int, error) {
	return p.left.compareRangeValues(ctx, a.rangeDatum, b.rangeDatum, input)
}

func (p Comparison) compareMultirangeFamily(ctx context.Context, a, b Value, input InputEnvironment) (int, error) {
	if a.multirangePayload() == nil || b.multirangePayload() == nil {
		return 0, fmt.Errorf("missing multirange comparison payload")
	}
	return p.left.multirangeRange.compareMultirangeValues(ctx, a.multirangePayload().members, b.multirangePayload().members, input)
}

func (p Comparison) compareEnumFamily(a, b Value) (int, error) {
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
