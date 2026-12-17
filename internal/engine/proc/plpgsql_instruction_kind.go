package proc

import "stuntgres/internal/parser"

// plInstructionKind is the active payload variant of one PLInstruction.
type plInstructionKind uint8

const (
	plInstructionInvalid plInstructionKind = iota
	plInstructionReturn
	plInstructionReturnNext
	plInstructionRethrow
	plInstructionTransaction
	plInstructionDynamic
	plInstructionDiagnostics
	plInstructionSQL
	plInstructionInto
	plInstructionIntegerFor
	plInstructionForeach
	plInstructionQueryLoop
	plInstructionCursor
	plInstructionLoop
	plInstructionWhile
	plInstructionTransfer
	plInstructionIf
	plInstructionCase
	plInstructionRaise
	plInstructionAssert
	plInstructionBlock
	plInstructionAssignment
)

// plInstructionVariant is one row of the checked instruction variant table.
// checkedPresent and clearChecked describe the checked payload; rawPresent
// mirrors the parser statement predicate used by shape validation, shapeCheck
// marks rows compared in checkInstructionShape, and emptyPayload marks rows
// scanned by emptyPLInstructionPayload.
type plInstructionVariant struct {
	kind           plInstructionKind
	checkedPresent func(PLInstruction) bool
	clearChecked   func(*PLInstruction)
	rawPresent     func(raw *parser.PLStatement, cursor, queryLoop bool) bool
	shapeCheck     bool
	emptyPayload   bool
}

// plInstructionVariants is indexed by kind - 1; every kind except Invalid has
// exactly one row.
var plInstructionVariants = [...]plInstructionVariant{
	{
		kind:           plInstructionReturn,
		checkedPresent: func(in PLInstruction) bool { return in.Syntax != nil && in.Syntax.Return },
		rawPresent:     func(raw *parser.PLStatement, _, _ bool) bool { return raw.Return },
	},
	{
		kind:           plInstructionReturnNext,
		checkedPresent: func(in PLInstruction) bool { return in.ReturnNext != nil },
		clearChecked:   func(in *PLInstruction) { in.ReturnNext = nil },
		rawPresent:     func(raw *parser.PLStatement, _, _ bool) bool { return raw.ReturnNext != nil },
		shapeCheck:     true,
		emptyPayload:   true,
	},
	{
		kind:           plInstructionRethrow,
		checkedPresent: func(in PLInstruction) bool { return in.Syntax != nil && in.Syntax.Rethrow },
		rawPresent:     func(raw *parser.PLStatement, _, _ bool) bool { return raw.Rethrow },
	},
	{
		kind:           plInstructionTransaction,
		checkedPresent: func(in PLInstruction) bool { return in.Transaction != nil },
		clearChecked:   func(in *PLInstruction) { in.Transaction = nil },
		rawPresent:     func(raw *parser.PLStatement, _, _ bool) bool { return raw.Transaction != nil },
		shapeCheck:     true,
		emptyPayload:   true,
	},
	{
		kind:           plInstructionDynamic,
		checkedPresent: func(in PLInstruction) bool { return in.Dynamic != nil },
		clearChecked:   func(in *PLInstruction) { in.Dynamic = nil },
		rawPresent:     func(raw *parser.PLStatement, _, _ bool) bool { return raw.Dynamic != nil },
		shapeCheck:     true,
		emptyPayload:   true,
	},
	{
		kind:           plInstructionDiagnostics,
		checkedPresent: func(in PLInstruction) bool { return in.Diagnostics != nil },
		clearChecked:   func(in *PLInstruction) { in.Diagnostics = nil },
		rawPresent:     func(raw *parser.PLStatement, _, _ bool) bool { return raw.Diagnostics != nil },
		shapeCheck:     true,
		emptyPayload:   true,
	},
	{
		kind:           plInstructionSQL,
		checkedPresent: func(in PLInstruction) bool { return in.SQL != nil },
		clearChecked:   func(in *PLInstruction) { in.SQL = nil },
		rawPresent:     func(raw *parser.PLStatement, _, _ bool) bool { return raw.SQL != nil },
		shapeCheck:     true,
		emptyPayload:   true,
	},
	{
		kind:           plInstructionInto,
		checkedPresent: func(in PLInstruction) bool { return in.Into != nil },
		clearChecked:   func(in *PLInstruction) { in.Into = nil },
		rawPresent:     func(raw *parser.PLStatement, _, _ bool) bool { return raw.Into != nil },
		shapeCheck:     true,
		emptyPayload:   true,
	},
	{
		kind:           plInstructionIntegerFor,
		checkedPresent: func(in PLInstruction) bool { return in.IntegerFor != nil },
		clearChecked:   func(in *PLInstruction) { in.IntegerFor = nil },
		rawPresent:     func(raw *parser.PLStatement, _, _ bool) bool { return raw.IntegerFor != nil },
		shapeCheck:     true,
		emptyPayload:   true,
	},
	{
		kind:           plInstructionForeach,
		checkedPresent: func(in PLInstruction) bool { return in.Foreach != nil },
		clearChecked:   func(in *PLInstruction) { in.Foreach = nil },
		rawPresent:     func(raw *parser.PLStatement, _, _ bool) bool { return raw.Foreach != nil },
		shapeCheck:     true,
		emptyPayload:   true,
	},
	{
		kind:           plInstructionQueryLoop,
		checkedPresent: func(in PLInstruction) bool { return in.QueryLoop != nil },
		clearChecked:   func(in *PLInstruction) { in.QueryLoop = nil },
		rawPresent:     func(_ *parser.PLStatement, _, queryLoop bool) bool { return queryLoop },
		shapeCheck:     true,
		emptyPayload:   true,
	},
	{
		kind:           plInstructionCursor,
		checkedPresent: func(in PLInstruction) bool { return in.Cursor != nil },
		clearChecked:   func(in *PLInstruction) { in.Cursor = nil },
		rawPresent:     func(_ *parser.PLStatement, cursor, _ bool) bool { return cursor },
		shapeCheck:     true,
		emptyPayload:   true,
	},
	{
		kind:           plInstructionLoop,
		checkedPresent: func(in PLInstruction) bool { return in.Loop != nil },
		clearChecked:   func(in *PLInstruction) { in.Loop = nil },
		rawPresent:     func(raw *parser.PLStatement, _, _ bool) bool { return raw.Loop != nil },
		shapeCheck:     true,
		emptyPayload:   true,
	},
	{
		kind:           plInstructionWhile,
		checkedPresent: func(in PLInstruction) bool { return in.While != nil },
		clearChecked:   func(in *PLInstruction) { in.While = nil },
		rawPresent:     func(raw *parser.PLStatement, _, _ bool) bool { return raw.While != nil },
		shapeCheck:     true,
		emptyPayload:   true,
	},
	{
		kind:           plInstructionTransfer,
		checkedPresent: func(in PLInstruction) bool { return in.Transfer != nil },
		clearChecked:   func(in *PLInstruction) { in.Transfer = nil },
		rawPresent:     func(raw *parser.PLStatement, _, _ bool) bool { return raw.Transfer != nil },
		shapeCheck:     true,
		emptyPayload:   true,
	},
	{
		kind:           plInstructionIf,
		checkedPresent: func(in PLInstruction) bool { return in.If != nil },
		clearChecked:   func(in *PLInstruction) { in.If = nil },
		rawPresent:     func(raw *parser.PLStatement, _, _ bool) bool { return raw.If != nil },
		emptyPayload:   true,
	},
	{
		kind:           plInstructionCase,
		checkedPresent: func(in PLInstruction) bool { return in.Case != nil },
		clearChecked:   func(in *PLInstruction) { in.Case = nil },
		rawPresent:     func(raw *parser.PLStatement, _, _ bool) bool { return raw.Case != nil },
		emptyPayload:   true,
	},
	{
		kind:           plInstructionRaise,
		checkedPresent: func(in PLInstruction) bool { return in.Raise != nil },
		clearChecked:   func(in *PLInstruction) { in.Raise = nil },
		rawPresent:     func(raw *parser.PLStatement, _, _ bool) bool { return raw.Raise != nil },
		shapeCheck:     true,
		emptyPayload:   true,
	},
	{
		kind:           plInstructionAssert,
		checkedPresent: func(in PLInstruction) bool { return in.Assert != nil },
		clearChecked:   func(in *PLInstruction) { in.Assert = nil },
		rawPresent:     func(raw *parser.PLStatement, _, _ bool) bool { return raw.Assert != nil },
		shapeCheck:     true,
		emptyPayload:   true,
	},
	{
		kind:           plInstructionBlock,
		checkedPresent: func(in PLInstruction) bool { return in.Block != nil },
		clearChecked:   func(in *PLInstruction) { in.Block = nil },
		rawPresent:     func(raw *parser.PLStatement, _, _ bool) bool { return raw.Block != nil },
	},
	{
		kind: plInstructionAssignment,
		checkedPresent: func(in PLInstruction) bool {
			return in.Syntax != nil && in.Syntax.Target != nil || in.Target.Slot != 0 || len(in.Target.Steps) != 0
		},
		rawPresent:   func(raw *parser.PLStatement, _, _ bool) bool { return raw.Target != nil },
		emptyPayload: true,
	},
}

func plInstructionVariantFor(kind plInstructionKind) *plInstructionVariant {
	if kind <= plInstructionInvalid || int(kind) > len(plInstructionVariants) {
		return nil
	}
	return &plInstructionVariants[int(kind)-1]
}

// kind returns the single present payload variant, or plInstructionInvalid
// when zero or multiple variants are present.
func (i PLInstruction) kind() plInstructionKind {
	kind := plInstructionInvalid
	for _, variant := range plInstructionVariants {
		if !variant.checkedPresent(i) {
			continue
		}
		if kind != plInstructionInvalid {
			return plInstructionInvalid
		}
		kind = variant.kind
	}
	return kind
}
