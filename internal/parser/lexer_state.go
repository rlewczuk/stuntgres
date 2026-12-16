package parser

import "stuntgres/internal/sqlstate"

// plLexerState is the PL/pgSQL body scanning mode.
type plLexerState struct {
	closingLoop              bool // Immediately after END LOOP, not an opening LOOP.
	entry                    bool
	mode                     bool
	result                   *PLBlock
	expression               bool
	declaring                bool // DECLARE through BEGIN, excluding SQL/default expressions.
	nextName                 plNameContext
	then                     bool
	returnPolicy             PLReturnPolicy
	returnPending            bool
	boundary                 plExpressionBoundary
	boundaryDepth            int
	boundaryTokens           int
	boundaryHit              int
	lastTokenEnd             Position
	priorTokenEnd            Position
	foreachSource            Position // Failure-only delimiter provenance; never executable syntax.
	afterForeach             bool
	assignmentHead           lexeme
	invalidAssignKeyword     string
	capture                  *PLIntoStatement
	sql                      *PLSQLStatement
	returnQueryDepth         int
	returnQueryEnd           bool // Raw SQL delimiter, EOF or scanner failure reached.
	targetsEntry             bool
	targetsResult            []Expr
	statementBoundaryPending bool
	unknownHead              lexeme // Failure-only SQL-statement terminator provenance.
	integerHeader            bool
	integerReversePending    bool
	forSourceHint            plForSourceHint
	diagnosticsHead          bool
}

// constructNesting is the SQL/JSON and XML call nesting mode.
type constructNesting struct {
	jsonParenDepth      int
	jsonAggregateDepths []int
	xmlDepths           []xmlLexical
	jsonQueryDepths     []int
	jsonFunctionDepths  []int
	jsonTableDepths     []int
	jsonObjectFirst     bool // Empty/member/legacy disambiguation starts with an ordinary operand.
}

// typeModifierState is the type modifier list being read.
type typeModifierState struct {
	floatPrecision     bool
	characterPrecision bool
	characterGeneric   bool
	bit                bool // Bit modifiers retain nonsimple arithmetic for provider diagnostics.
	// Temporal keyword forms retain their unsigned-Iconst grammar; generic
	// descriptor modifiers retain numeric spellings for subsequent int4 input.
	temporalLead bool
	temporal     bool
	generic      bool
	dateLiteral  bool // Distinguishes raw DATE precision from cast operands.
	multiple     bool
}

// generationScanState is the generated-column restriction mode.
type generationScanState struct {
	pending              bool
	depth                int
	modePos              Position
	previous             lexeme
	restriction          *GenerationRestriction
	completedRestriction *GenerationRestriction
	windowPending        bool
	windowDepth          int
}

// routineScanState is the routine body and formal declaration mode.
type routineScanState struct {
	bodyDepth int // SQL-standard body input syntax; never changes outer prewalk policy.
	// Only declaration-level formal types reinterpret SETOF; defaults remain SQL.
	formalDepth    int
	formalBrackets int
	formalDefault  bool
	// Actual returns_word arms only the next token; ordinary RETURNS names do not.
	resultType bool
}

// typeInputState is the standalone type input mode.
type typeInputState struct {
	entry  bool
	mode   bool
	result TypeName
	notice func(sqlstate.Error)
}
