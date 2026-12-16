package parser

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"stuntgres/internal/sqlstate"
	"unicode/utf8"
)

// DO is an anonymous, no-parameter language invocation, not a transaction block.
type Do struct {
	Body         string
	BodyPos, Pos Position
	Language     Identifier
}

func (*Do) statement() {}

type PLType struct {
	Type TypeName
	Copy ObjectName
	Row  bool
}
type PLDeclaration struct {
	Name              Identifier
	Type              PLType
	Collation         *ObjectName
	Constant, NotNull bool
	NotNullPos        Position
	Default           Expr
	DefaultStart      Position
	DefaultEnd        Position
	DefaultDelimiter  Position
	Alias             Expr
	Cursor            *PLCursorDeclaration
}
type PLStatement struct {
	Block               *PLBlock
	Loop                *PLBlock
	While               *PLWhile
	Transfer            *PLTransfer
	Target              Expr
	Expression          Expr
	Return              bool
	ReturnNext          *PLReturnNext
	Rethrow             bool
	ExpressionStart     Position
	ExpressionEnd       Position
	ExpressionDelimiter Position
	If                  *PLConditional
	Case                *PLConditional
	Pos                 Position
	Cursor              *PLCursorStatement
	QueryLoop           *PLQueryLoop
	Foreach             *PLForeach
	IntegerFor          *PLIntegerFor
	Raise               *PLRaise
	Assert              *PLAssert
	Into                *PLIntoStatement
	SQL                 *PLSQLStatement
	Dynamic             *PLDynamicStatement
	Transaction         *PLTransaction
	Diagnostics         *PLDiagnostics

	invalidAssignmentHead string
}

// PLTransaction is the bounded procedural transaction instruction.
type PLTransaction struct {
	Kind          TransactionControlKind
	Chain         bool
	Pos           Position
	admittedKind  TransactionControlKind
	admittedChain bool
	admittedPos   Position
}

func plTransaction(kind TransactionControlKind, chain bool, pos Position) *PLTransaction {
	return &PLTransaction{Kind: kind, Chain: chain, Pos: pos, admittedKind: kind, admittedChain: chain, admittedPos: pos}
}

func ValidPLTransaction(t *PLTransaction, pos Position) bool {
	return t != nil &&
		(t.Kind == KindCommit || t.Kind == KindRollback) &&
		t.Kind == t.admittedKind &&
		t.Chain == t.admittedChain &&
		t.Pos == pos &&
		t.Pos == t.admittedPos
}

// PLWhile owns a reevaluated scalar condition and the ordinary loop body.
type PLWhile struct {
	Condition PLExpression
	Body      *PLBlock
}

// PLQueryLoop retains the ordinary SQL syntax and its original source boundary.
// Unlike a cursor FOR, its targets belong to the enclosing lexical namespace.
type PLQueryLoop struct {
	Targets               []Expr
	TargetCommas          []Position
	TrailingComma         Position // Recovery only: a missing target before IN.
	In                    Position
	Query                 Statement
	Start, End, Delimiter Position
	Body                  *PLBlock

	cursorAlternative *PLCursorStatement
	namedOperator     Identifier
	rejectedCursor    plForSourceHint
}

type plForTargets struct {
	Targets      []Expr
	TargetCommas []Position
}

func (l *lexer) plQueryLoopHeader(loop *PLQueryLoop, targets plForTargets, in lexeme) *PLQueryLoop {
	loop.Targets, loop.TargetCommas, loop.In = targets.Targets, targets.TargetCommas, in.pos
	if loop.Start.Character == 0 {
		loop.Start = l.plSourceStart(loop.End, loop.Delimiter, in)
	}
	return loop
}

// HasCursorAlternative distinguishes original ambiguous syntax from unrelated
// query and cursor statements.
func (q *PLQueryLoop) HasCursorAlternative(cursor *PLCursorStatement) bool {
	return q.cursorAlternative == cursor && cursor != nil && q.Body == cursor.Loop
}

// NamedActualInQuery diagnoses the named-argument operator only when lexical
// binding selects SQL instead of the cursor alternative.
func (q *PLQueryLoop) NamedActualInQuery() error {
	if q.namedOperator.Pos.Character == 0 {
		return nil
	}
	return PLPositionError("42601", syntaxErrorMessage(q.namedOperator.Text), q.namedOperator.Pos)
}

// RejectedCursorSource returns a query-shaped source's conflicting cursor
// spelling, the first non-cursor token, and any actual-list opener.
func (q *PLQueryLoop) RejectedCursorSource() (Identifier, Identifier, Position) {
	return q.rejectedCursor.keyword, q.rejectedCursor.rejected, q.rejectedCursor.open
}

// RejectedCursorSyntax reports the original token that cannot follow the
// cursor actuals after the cursor and its arguments have been checked.
func (q *PLQueryLoop) RejectedCursorSyntax() error {
	rejected := q.rejectedCursor.rejected
	if rejected.Pos.Character == 0 {
		return nil
	}
	return PLPositionError("42601", syntaxErrorMessage(rejected.Text), rejected.Pos)
}

// RejectedCursorArity locates an arity error before a later SQL-only suffix.
// The ordinary query grammar has already validated the positional operands.
// This only replays punctuation on the failing, cursor-bound path.
func (q *PLQueryLoop) RejectedCursorArity(source string, expected int) (at Position, excess bool) {
	open, end := q.rejectedCursor.open, q.rejectedCursor.rejected.Pos
	if open.Character == 0 || open.Offset >= end.Offset || end.Offset > len(source) {
		return Position{}, false
	}
	start := open.Offset + 1
	probe := lexer{input: source[:end.Offset], offset: start, positionOffset: start, positionCharacters: open.Character, pl: plLexerState{mode: true}}
	depth, count := 0, 1
	for {
		token := probe.nextRaw()
		switch token.code {
		case 0:
			return Position{}, false
		case '(', '[':
			depth++
		case ')', ']':
			if depth == 0 {
				if count < expected {
					return token.lexeme.pos, false
				}
				return Position{}, false
			}
			depth--
		case ',':
			if depth == 0 {
				count++
				if count > expected {
					return token.lexeme.pos, true
				}
			}
		}
	}
}

func (l *lexer) plForSQLSource(query Statement) *PLQueryLoop {
	l.pl.expression = false
	raw := &PLQueryLoop{Query: query, End: l.pl.priorTokenEnd, Delimiter: l.current.pos}
	if hint := l.pl.forSourceHint; hint.loop == raw.Delimiter && hint.rejected.Pos.Character != 0 {
		raw.rejectedCursor = hint
		l.pl.forSourceHint = plForSourceHint{}
	}
	return raw
}

func (l *lexer) plAmbiguousForSource(head lexeme, cursor *PLCursorStatement) *PLQueryLoop {
	hint := l.pl.forSourceHint
	if !hint.namedSuffix() {
		l.pl.forSourceHint = plForSourceHint{}
	}
	name := Identifier{Text: head.text, Pos: head.pos}
	cursor.Action = PLForCursor
	cursor.Variable = ColumnExpr{Name: ObjectName{Parts: []Identifier{name}}, Pos: head.pos}
	end := Position{Offset: hint.keyword.Pos.Offset + len(head.raw), Character: hint.keyword.Pos.Character + len(head.raw)}
	if cursor.HasArguments {
		end = Position{Offset: cursor.ArgumentsEnd.Offset + 1, Character: cursor.ArgumentsEnd.Character + 1}
	}
	loop := &PLQueryLoop{
		Start: head.pos, End: end, Delimiter: hint.loop,
		cursorAlternative: cursor,
	}
	if hint.namedOperator.Pos.Character == 0 {
		loop.Query = plForActualQuery(head, cursor, end.Offset)
	} else {
		loop.namedOperator = hint.namedOperator
		if hint.namedSuffix() {
			loop.rejectedCursor = hint
		}
	}
	return loop
}

func plForActualQuery(head lexeme, cursor *PLCursorStatement, rowEnd int) *Select {
	args := cursor.Arguments
	if len(args) == 0 {
		return &Select{Pos: head.pos}
	}
	if head.text == "select" && len(args) == 1 {
		return &Select{Targets: []Expr{args[0].Expression}, Labels: []Identifier{{}}, Pos: head.pos}
	}
	fields := make([]Expr, len(args))
	for i := range args {
		fields[i] = args[i].Expression
	}
	if head.text == "values" {
		return &Select{Values: &ValuesQuery{Rows: [][]Expr{fields}, Pos: head.pos, rowEnd: rowEnd}, Pos: head.pos}
	}
	row := RowExpr{Fields: fields, Pos: cursor.ArgumentsStart}
	return &Select{Targets: []Expr{row}, Labels: []Identifier{{}}, Pos: head.pos}
}

func (l *lexer) plForQueryStatement(raw *PLQueryLoop, label Identifier, body []PLStatement, end Identifier, head, loop lexeme) *PLStatement {
	raw.Body = l.plLoop(label, body, end, loop.pos)
	statement := &PLStatement{QueryLoop: raw, Cursor: raw.cursorAlternative, Pos: head.pos}
	if statement.Cursor != nil {
		statement.Cursor.Loop = raw.Body
		if len(raw.Targets) == 1 && raw.TrailingComma == (Position{}) {
			if name, ok := raw.Targets[0].(ColumnExpr); ok && len(name.Name.Parts) == 1 {
				statement.Cursor.LoopName = name.Name.Parts[0]
			}
		}
	}
	return statement
}

var errPLQueryLoopTargetSource = errors.New("stuntgres: invalid query FOR target source")

// VisitPLQueryLoopTargets replays the procedural datums in a static FOR header
// at the caller's anchored FOR position. The admitted SQL AST supplies the
// target count and positions, but the original tokens supply the PL names.
// The visitor borrows parts and receives the single bare word as written (empty
// for quoted, compound and positional targets) and the punctuation after the
// datum (zero for IN). On dot or bracket suffixes it can report a scope-dependent
// error before the scan stops. The visitor must not retain parts or reenter with
// the same scratch.
func VisitPLQueryLoopTargets(source string, start Position, loop *PLQueryLoop, parts *[3]Identifier, visit func(int, []Identifier, string, byte, Position) error) error {
	if len(loop.Targets) == 0 || len(loop.TargetCommas) != len(loop.Targets)-1 ||
		start.Character <= 0 || start.Offset < 0 || start.Offset >= loop.In.Offset ||
		loop.In.Offset >= loop.Start.Offset || loop.Start.Offset >= loop.End.Offset || loop.End.Offset > len(source) {
		return errPLQueryLoopTargetSource
	}
	s := plCompoundScanner{lexer: lexer{
		input: source[:loop.End.Offset], offset: start.Offset,
		positionOffset: start.Offset, positionCharacters: start.Character - 1,
		options: Options{StandardConformingStrings: true}, pl: plLexerState{mode: true},
	}}
	if token := s.next(); token.code != FOR || token.lexeme.pos != start {
		return errPLQueryLoopTargetSource
	}
	for i, target := range loop.Targets {
		root := s.next()
		part, ok := plCompoundIdentifier(root, true)
		if !ok {
			return errPLQueryLoopTargetSource
		}
		parts[0] = part
		count := 1
		next := s.next()
		for count < len(parts) && next.code == '.' {
			part, ok := plCompoundIdentifier(s.next(), false)
			if !ok {
				break // The procedural datum stops before this dot.
			}
			parts[count] = part
			count++
			next = s.next()
		}
		if s.lexer.err != nil {
			return s.lexer.err
		}
		bareWord := ""
		if count == 1 && root.code != PARAM && !quotedIdentifierLexeme(root.lexeme) {
			bareWord = root.lexeme.raw
		}
		var separator byte
		switch next.code {
		case '.', '[':
			if err := visit(i, parts[:count], bareWord, byte(next.code), next.lexeme.pos); err != nil {
				return err
			}
			return errPLQueryLoopTargetSource
		case ',':
			comma := loop.TrailingComma
			if i < len(loop.TargetCommas) {
				comma = loop.TargetCommas[i]
			}
			if next.lexeme.pos != comma {
				return errPLQueryLoopTargetSource
			}
			separator = ','
		case IN:
			if i != len(loop.Targets)-1 || loop.TrailingComma != (Position{}) || next.lexeme.pos != loop.In {
				return errPLQueryLoopTargetSource
			}
		default:
			return errPLQueryLoopTargetSource
		}
		if !s.matchPLQueryLoopTarget(target, root, parts[:count]) {
			return errPLQueryLoopTargetSource
		}
		if err := visit(i, parts[:count], bareWord, separator, next.lexeme.pos); err != nil {
			return err
		}
	}
	if loop.TrailingComma != (Position{}) {
		in := s.next()
		if in.code != IN || in.lexeme.pos != loop.In {
			return errPLQueryLoopTargetSource
		}
		return PLPositionError("42601", fmt.Sprintf(`syntax error at or near "%s"`, in.lexeme.raw), in.lexeme.pos)
	}
	if query := s.next(); s.lexer.err != nil || query.code == 0 || query.lexeme.pos != loop.Start {
		return errPLQueryLoopTargetSource
	}
	return nil
}

func (s *plCompoundScanner) matchPLQueryLoopTarget(target Expr, root rawToken, parts []Identifier) bool {
	for i := len(parts) - 1; i > 0; i-- {
		field, ok := target.(FieldExpr)
		if !ok || field.Expansion || field.Pos != parts[0].Pos || field.Field != parts[i] {
			return false
		}
		target = field.Base
	}
	if root.code == PARAM {
		param, ok := target.(ParameterExpr)
		return ok && param.Pos == parts[0].Pos && param.Number == s.lexer.parameter(root.lexeme.text)
	}
	column, ok := target.(ColumnExpr)
	return ok && column.Pos == parts[0].Pos && len(column.Name.Parts) == 1 && column.Name.Parts[0] == parts[0]
}

// PLForeach retains the ordered enclosing targets and one scalar array source.
// SliceSpecified distinguishes omitted SLICE from an explicit zero.
type PLForeach struct {
	Targets        []Expr
	TargetCommas   []Position
	Slice          int
	SliceSpecified bool
	SlicePos       Position
	Source         PLExpression
	Body           *PLBlock
}

// PLIntegerFor retains target/comma syntax for declaration-sensitive admission.
// A single target supplies a private name, not a destination assignment.
type PLIntegerFor struct {
	Targets            []Expr
	TargetCommas       []Position
	Reverse            bool
	ReversePos         Position
	Lower, Upper, Step PLExpression
	Body               *PLBlock
}

// ValidPLForeachSlice is the nonnegative signed-32-bit ICONST invariant shared
// by syntax admission and checked-program validation.
func ValidPLForeachSlice(level int64) bool { return level >= 0 && level <= 2147483647 }

func (l *lexer) plForeachSlice(keyword, token lexeme) *PLForeach {
	if token.numeric {
		l.syntax(token)
		return nil
	}
	// Match the existing bounded integer-literal convention: decimal leading
	// zeroes stay decimal; only explicit radix prefixes select base zero.
	text := strings.ReplaceAll(token.text, "_", "")
	base := 10
	if len(text) > 2 && text[0] == '0' && strings.ContainsRune("xXoObB", rune(text[1])) {
		base = 0
	}
	level, err := strconv.ParseInt(text, base, 32)
	if err != nil || !ValidPLForeachSlice(level) {
		l.syntax(token)
		return nil
	}
	return &PLForeach{Slice: int(level), SliceSpecified: true, SlicePos: keyword.pos}
}

// PLIntoStatement separates procedural capture from SQL table creation.
type PLIntoStatement struct {
	Query                               Statement
	Separators                          []Position
	Targets                             []Expr
	Strict                              bool
	Start, End, Delimiter               Position
	IntoStart, TargetsStart, TargetsEnd Position
	Text                                string
}

type PLSQLKind uint8

const (
	PLCommandSQL PLSQLKind = iota
	PLPerformSQL
	PLCallSQL
	PLReturnQuerySQL
)

// PLSQLStatement retains ordinary SQL syntax, never an executable plan.
type PLSQLStatement struct {
	Kind                  PLSQLKind
	Query                 Statement
	Start, End, Delimiter Position
	Text                  string
	admitted              plSQLAdmission
}

// plSQLAdmission records the association established by the procedural grammar,
// not a second list of executable statement types. It contains immutable syntax
// references and source values only, with no separate allocation or parser state.
type plSQLAdmission struct {
	kind                            PLSQLKind
	query                           Statement
	position, start, end, delimiter Position
	source                          string
}

// ValidPLSQLStatement reports whether the payload retains the statement category,
// AST and source boundary admitted by the procedural static-statement grammar.
// Checked-program consumers use this even when raw and checked AST pointers agree.
func ValidPLSQLStatement(q *PLSQLStatement, position Position, source string) bool {
	if q == nil || q.Query == nil {
		return false
	}
	a := q.admitted
	return q.Query == a.query && q.Kind == a.kind && position == a.position &&
		q.Start == a.start && q.End == a.end && q.Delimiter == a.delimiter &&
		q.Delimiter.Offset <= len(source) &&
		source[position.Offset:q.Delimiter.Offset] == a.source &&
		q.Text == a.source[q.Start.Offset-position.Offset:q.End.Offset-position.Offset]
}

func (q *PLSQLStatement) finishSQL(source string, position Position, delimiter lexeme) {
	q.End, q.Delimiter = delimiter.pos, delimiter.pos
	if q.Kind == PLReturnQuerySQL {
		q.End = delimiter.plOperandEnd
	}
	q.Text = source[q.Start.Offset:q.End.Offset]
	q.admitted = plSQLAdmission{
		kind: q.Kind, query: q.Query, position: position,
		start: q.Start, end: q.End, delimiter: q.Delimiter,
		source: source[position.Offset:q.Delimiter.Offset],
	}
}

type PLBlock struct {
	Label        Identifier
	EndLabel     Identifier
	IsLoop       bool
	Declarations []PLDeclaration
	Statements   []PLStatement
	Handlers     []PLHandler
	Pos          Position
}

type PLTransfer struct {
	Continue bool
	Label    Identifier
	Alias    Identifier // Optional scalar projection alias in WHEN.
}

type PLCondition struct {
	Name Identifier
	Code string
	Pos  Position
}
type PLHandler struct {
	Conditions []PLCondition
	Statements []PLStatement
	Pos        Position
}

type plElse struct {
	HasElse bool
	Else    []PLStatement
}

type plExpressionBoundary uint8

const (
	plNoBoundary plExpressionBoundary = iota
	plThenBoundary
	plWhenBoundary
	plWhenItemBoundary
	plSemicolonBoundary
	plLoopBoundary
	plMessageBoundary
	plOptionBoundary
	plRangeLowerBoundary
	plRangeUpperBoundary
	plDynamicCommandBoundary
	plDynamicUsingBoundary
)

func (l *lexer) plBeginExpression(boundary plExpressionBoundary) {
	l.pl.boundary = boundary
	l.pl.boundaryDepth, l.pl.boundaryTokens, l.pl.boundaryHit = 0, 0, 0
	l.pl.expression = true
	l.pl.then = boundary == plThenBoundary || boundary == plWhenItemBoundary
}

// Only parentheses/brackets protect procedural delimiters. SQL CASE nesting
// does not: the ordinary scalar grammar must reject an incomplete expression
// when the first depth-zero procedural terminal reaches it.
func (l *lexer) plExpressionToken(token rawToken) rawToken {
	if l.pl.boundary == plNoBoundary {
		return token
	}
	if l.pl.boundaryDepth == 0 {
		code := 0
		switch {
		case (l.pl.boundary == plDynamicCommandBoundary || l.pl.boundary == plDynamicUsingBoundary) && token.code == INTO:
			code = PL_DYNAMIC_INTO
		case l.pl.boundary == plDynamicCommandBoundary && token.code == USING:
			code = PL_DYNAMIC_USING
		case l.pl.boundary == plDynamicUsingBoundary && token.code == ',':
			code = PL_DYNAMIC_COMMA
		case (l.pl.boundary == plDynamicCommandBoundary || l.pl.boundary == plDynamicUsingBoundary) && token.code == ';':
			code = ';'
		case l.pl.boundary == plRangeLowerBoundary && token.code == DOT_DOT:
			code = DOT_DOT
		case l.pl.boundary == plRangeUpperBoundary && l.previousToken != '.' && token.lexeme.keyword != nil && token.lexeme.text == "by":
			code = PL_BY
		case token.code == THEN && (l.pl.boundary == plThenBoundary || l.pl.boundary == plWhenItemBoundary):
			code = PL_THEN
		case token.code == WHEN && l.pl.boundary == plWhenBoundary:
			code = PL_WHEN
		case token.code == ',' && l.pl.boundary == plWhenItemBoundary:
			code = PL_WHEN_COMMA
		case token.code == ',' && (l.pl.boundary == plMessageBoundary || l.pl.boundary == plOptionBoundary):
			code = PL_MESSAGE_COMMA
		case token.code == USING && l.pl.boundary == plMessageBoundary:
			code = PL_RAISE_USING
		case token.code == ';' && (l.pl.boundary == plMessageBoundary || l.pl.boundary == plOptionBoundary):
			code = ';'
		case token.code == ';' && l.pl.boundary == plSemicolonBoundary:
			code = ';'
		case (l.pl.boundary == plLoopBoundary || l.pl.boundary == plRangeUpperBoundary) &&
			l.previousToken != '.' &&
			(token.lexeme.keyword != nil || token.code == IDENT) &&
			!quotedIdentifierLexeme(token.lexeme) &&
			token.lexeme.text == "loop":
			code = PL_LOOP
		}
		if code != 0 {
			token.code = code
			token.lexeme.plOperandEnd = l.pl.lastTokenEnd
			if code == PL_LOOP {
				l.pl.foreachSource = Position{}
			}
			l.pl.boundaryHit, l.pl.boundary = code, plNoBoundary
			l.pl.expression = false
			return token
		}
	}
	l.pl.boundaryTokens++
	switch token.code {
	case '(', '[':
		l.pl.boundaryDepth++
	case ')', ']':
		if l.pl.boundaryDepth > 0 {
			l.pl.boundaryDepth--
		}
	}
	return token
}

// PLReturnPolicy applies legality before reading RETURN operands. A zero
// policy is syntax-only; checked compilation still validates the result mode.
type PLReturnPolicy struct {
	Code, Message           string
	ForbidStaticReturnQuery bool
}

func PLBodyError(err error, origin Position) error {
	var diagnostic *sqlstate.Error
	if !errors.As(err, &diagnostic) {
		return err
	}
	position, failure := strconv.Atoi(diagnostic.Position)
	if failure != nil {
		return err
	}
	next := *diagnostic
	next.Position = strconv.Itoa(origin.Character + position)
	return &next
}

// PLExpression separates the last accepted token's exclusive end from its
// procedural delimiter, retaining grouping and excluding trailing trivia.
type PLExpression struct {
	Expression Expr
	Alias      Identifier
	Start      Position
	End        Position
	Delimiter  Position
}

// PLReturnNext retains the statement terminator for diagnostics when there is no operand.
type PLReturnNext struct {
	PLExpression
	BareTerminator Position
}

type PLArm struct {
	Conditions []PLExpression
	Statements []PLStatement
}
type PLConditional struct {
	Search  PLExpression
	Arms    []PLArm
	HasElse bool
	Else    []PLStatement
}

func (l *lexer) plParsedExpression(raw Expr) PLExpression {
	return PLExpression{Expression: raw, End: l.pl.priorTokenEnd, Delimiter: l.current.pos}
}

// The predecessor is supplied by grammar, so transparent grouping in the SQL
// AST cannot discard the actual expression origin. This bounded scanner probe
// records provenance only; it neither reparses nor executes the expression.
func (l *lexer) plBoundExpression(raw PLExpression, predecessor lexeme) PLExpression {
	if raw.Expression == nil {
		return raw
	}
	raw.Start = l.plSourceStart(raw.End, raw.Delimiter, predecessor)
	return raw
}

func (l *lexer) plReturnNextExpression(raw PLExpression, token lexeme) *PLReturnNext {
	token.pos = token.plOperandEnd
	return &PLReturnNext{PLExpression: l.plBoundExpression(raw, token)}
}

func (l *lexer) plDelimitedExpression(raw PLExpression, predecessor, delimiter lexeme) PLExpression {
	raw.End, raw.Delimiter = delimiter.plOperandEnd, delimiter.pos
	return l.plBoundExpression(raw, predecessor)
}

// Expressions and cursor queries share the same grammar-supplied boundary.
func (l *lexer) plSourceStart(end, delimiter Position, predecessor lexeme) Position {
	probe := lexer{
		input: l.input[:delimiter.Offset], offset: predecessor.pos.Offset,
		positionOffset: predecessor.pos.Offset, positionCharacters: predecessor.pos.Character - 1,
		options: Options{StandardConformingStrings: true},
		pl:      plLexerState{mode: true},
	}
	probe.nextRaw()
	first := probe.nextRaw()
	if first.code == 0 || probe.err != nil {
		l.err = probe.err
		if l.err == nil {
			l.failAt("42601", "missing expression", end.Offset)
		}
		return Position{}
	}
	return first.lexeme.pos
}

// ParsePLpgSQL uses the ordinary scanner and expression grammar. The private
// entry token scopes procedural keywords to this parse; SQL prewalk is unchanged.
func ParsePLpgSQL(source string, returns PLReturnPolicy) (*PLBlock, error) {
	if !utf8.ValidString(source) {
		for offset := 0; offset < len(source); {
			r, n := utf8.DecodeRuneInString(source[offset:])
			if r == utf8.RuneError && n == 1 {
				return nil, PLPositionError("42601", "invalid UTF-8 in SQL", Position{Offset: offset, Character: utf8.RuneCountInString(source[:offset]) + 1})
			}
			offset += n
		}
	}
	if offset := strings.IndexByte(source, 0); offset >= 0 {
		return nil, PLPositionError("42601", "NUL in SQL", Position{Offset: offset, Character: utf8.RuneCountInString(source[:offset]) + 1})
	}
	l := &lexer{input: source, options: Options{StandardConformingStrings: true}, pl: plLexerState{entry: true, mode: true, returnPolicy: returns}}
	if parseLexer(l) != 0 || l.err != nil {
		if l.inPLReturnQuery() {
			return nil, l.plReturnQueryError()
		}
		if diagnostic, ok := l.err.(*sqlstate.Error); ok && diagnostic.Code == "42601" {
			copy := *diagnostic
			if l.pl.boundaryHit != 0 && l.previousToken == l.pl.boundaryHit {
				if l.pl.boundaryTokens == 0 {
					copy.Message = fmt.Sprintf("missing expression at or near %q", strings.ToUpper(l.current.text))
				} else {
					copy.Message = "syntax error at end of input"
					copy.Position = strconv.Itoa(l.pl.priorTokenEnd.Character)
				}
				return nil, &copy
			}
			if l.pl.then && (l.current.text == ";" || l.current.text == "") {
				copy.Message = "missing \"THEN\" at end of SQL expression"
				return nil, &copy
			}
			if l.pl.boundary == plLoopBoundary && (l.current.text == ";" || l.current.text == "") {
				copy.Message = "missing \"LOOP\" at end of SQL expression"
				return nil, &copy
			}
			if l.pl.expression && l.current.text == ";" {
				copy.Message = "syntax error at end of input"
				copy.Position = strconv.Itoa(l.pl.priorTokenEnd.Character)
				return nil, &copy
			}
		}
		return nil, l.err
	}
	return l.pl.result, nil
}

func (l *lexer) plBlock(label Identifier, declarations []PLDeclaration, statements []PLStatement, end Identifier, pos Position) *PLBlock {
	l.plCheckEndLabel(label, end)
	return &PLBlock{Label: label, EndLabel: end, Declarations: declarations, Statements: statements, Pos: pos}
}

func (l *lexer) plCheckEndLabel(label, end Identifier) {
	if end.Text != "" && end.Text != label.Text {
		message := fmt.Sprintf(`end label "%s" differs from block's label "%s"`, end.Text, label.Text)
		if label.Text == "" {
			message = fmt.Sprintf(`end label "%s" specified for unlabeled block`, end.Text)
		}
		l.failAt("42601", message, end.Pos.Offset)
	}
}

func (l *lexer) plLoop(label Identifier, statements []PLStatement, end Identifier, pos Position) *PLBlock {
	block := l.plBlock(label, nil, statements, end, pos)
	block.IsLoop = true
	return block
}

// A bare target is not a statement. Preserve a statement-owned missing
// terminator before diagnosing the original head of a terminated bare target.
func (l *lexer) plBareTarget(target Expr) {
	if l.err == nil && l.plUnknownStatementDiagnostic() {
		return
	}
	position := target.SourcePosition()
	probe := lexer{input: l.input, offset: position.Offset, positionOffset: position.Offset, positionCharacters: position.Character - 1}
	l.syntax(probe.nextRaw().lexeme)
}

func (l *lexer) plAssignment(target Expr, operator lexeme, value PLExpression) *PLStatement {
	value = l.plBoundExpression(value, operator)
	head := l.pl.invalidAssignKeyword
	l.pl.invalidAssignKeyword = ""
	return &PLStatement{
		Target: target, Expression: value.Expression, Pos: target.SourcePosition(),
		ExpressionStart: value.Start, ExpressionEnd: value.End, ExpressionDelimiter: value.Delimiter,
		invalidAssignmentHead: head,
	}
}

// InvalidAssignmentHead returns the bare keyword rejected by the SQL assignment
// grammar. PL binding and target writability checks take precedence over it.
func (s *PLStatement) InvalidAssignmentHead() string { return s.invalidAssignmentHead }

// PLExpressionSource is diagnostic provenance only, never reparsed or rewritten.
func PLExpressionSource(source string, start, end Position) string {
	if start.Character == 0 || start.Offset < 0 || end.Offset < start.Offset || end.Offset > len(source) {
		return ""
	}
	return source[start.Offset:end.Offset]
}

func PLPositionError(code, message string, pos Position) error {
	return &sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: code, Message: message, Position: strconv.Itoa(pos.Character)}
}

func validPLSQLState(code string) bool {
	if len(code) != 5 {
		return false
	}
	for i := range code {
		if !(code[i] >= '0' && code[i] <= '9' || code[i] >= 'A' && code[i] <= 'Z') {
			return false
		}
	}
	return true
}
