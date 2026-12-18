package parser

import "fmt"

// VisitPLCompoundNames visits the non-overlapping two- and three-part names
// recognized by PostgreSQL's procedural scanner, before SQL classifies them as
// columns, callees, types, or other constructs. The span is original body source;
// strings and comments are not names. Scratch is required and belongs to this
// pass. The callback must not retain/mutate its borrowed parts or reenter with
// the same scratch.
func VisitPLCompoundNames(source string, start, end Position, parts *[3]Identifier, visit func(parts []Identifier) error) error {
	if start == (Position{}) && end == (Position{}) {
		return nil
	}
	if start.Character <= 0 || end.Character < start.Character || start.Offset < 0 || end.Offset <= start.Offset || end.Offset > len(source) {
		return fmt.Errorf("stuntgres: invalid PL compound-name source span")
	}
	inner := newProbeLexer(probeLexerSpec{
		Input: source[:end.Offset], Offset: start.Offset,
		PositionOffset: start.Offset, PositionCharacters: start.Character - 1,
		Options: Options{StandardConformingStrings: true},
	})
	inner.pl.mode = true
	s := plCompoundScanner{lexer: inner}
	for {
		first := s.next()
		if s.lexer.err != nil {
			return s.lexer.err
		}
		if first.code == 0 {
			return nil
		}
		name, ok := plCompoundIdentifier(first, true)
		if !ok {
			continue
		}
		parts[0] = name
		dot := s.next()
		if s.lexer.err != nil {
			return s.lexer.err
		}
		if dot.code != '.' {
			s.pending[0], s.count = dot, 1
			continue
		}
		second := s.next()
		if s.lexer.err != nil {
			return s.lexer.err
		}
		name, ok = plCompoundIdentifier(second, false)
		if !ok {
			s.pending, s.count = [2]rawToken{second, dot}, 2
			continue
		}
		parts[1] = name
		dot = s.next()
		if s.lexer.err != nil {
			return s.lexer.err
		}
		if dot.code != '.' {
			s.pending[0], s.count = dot, 1
			if err := visit(parts[:2]); err != nil {
				return err
			}
			continue
		}
		third := s.next()
		if s.lexer.err != nil {
			return s.lexer.err
		}
		name, ok = plCompoundIdentifier(third, false)
		if !ok {
			s.pending, s.count = [2]rawToken{third, dot}, 2
			if err := visit(parts[:2]); err != nil {
				return err
			}
			continue
		}
		parts[2] = name
		if err := visit(parts[:]); err != nil {
			return err
		}
	}
}

type plCompoundScanner struct {
	lexer   lexer
	pending [2]rawToken
	count   int
}

func (s *plCompoundScanner) next() rawToken {
	if s.count != 0 {
		s.count--
		return s.pending[s.count]
	}
	token := s.lexer.nextRaw()
	if token.unicode && s.lexer.err == nil {
		token = s.lexer.filterUnicodeToken(token)
	}
	return token
}

type plNameContext uint8

const (
	plNameRequired plNameContext = iota + 1
	plNameOrQuery
	plNameOrStatement
	plNameOrCursorValue
	plNameOrType
)

// Only PL name positions discard the SQL token code. Captured SQL, scalar
// operands and declaration types still use the ordinary SQL grammar.
func (l *lexer) plNameToken(token *rawToken) {
	context := l.pl.nextName
	l.pl.nextName = 0
	if context == 0 {
		context = l.plImplicitNameContext(*token)
		if context == 0 {
			return
		}
	}
	if _, ok := plCompoundIdentifier(*token, false); !ok {
		return
	}
	if token.unicode {
		*token = l.filterUnicodeToken(*token)
		token.unicode = false
		if l.err != nil {
			return
		}
	}
	switch context {
	case plNameOrQuery:
		if plForQueryHead(token.code) {
			hint := &l.pl.forSourceHint
			if token.lexeme.pos == hint.keyword.Pos && (hint.rejected.Pos.Character == 0 || hint.namedSuffix()) &&
				(token.code == SELECT || token.code == VALUES && hint.open.Character != 0) {
				token.code = PL_FOR_ACTUALS
				return
			}
			if !l.plForCursorAhead(*token) {
				return
			}
		}
	case plNameOrStatement:
		if !l.plHeadAssignment(*token) {
			return
		}
		// Defer the SQL ColId check until PL has checked target writability.
		if !token.lexeme.keyword.columnName() {
			l.pl.invalidAssignKeyword = token.lexeme.raw
		}
	case plNameOrCursorValue:
		switch l.plNameContinuation(*token) {
		case PL_ASSIGN, EQUALS_GREATER:
		default:
			return
		}
	case plNameOrType:
		if !l.plCopyTypeAhead(*token) {
			return
		}
	}
	token.code = PL_NAME
}

func (l *lexer) plImplicitNameContext(token rawToken) plNameContext {
	if l.pl.expression {
		return 0
	}
	if l.pl.declaring {
		if l.previousToken == DECLARE || l.previousToken == ';' {
			return plNameRequired
		}
		if l.previousToken == PL_NAME || l.previousToken == PL_CONSTANT {
			return plNameOrType
		}
		return 0
	}
	if !l.pl.closingLoop && l.plStatementStart() {
		return plNameOrStatement
	}
	switch l.previousToken {
	case PL_INTEGER_FOR, PL_FOREACH, PL_OPEN, CLOSE, PL_DIAGNOSTICS, PL_NEXT, PL_PRIOR, FIRST, PL_LAST, ALL:
		return plNameRequired
	case FETCH, MOVE:
		// These words introduce cursor motion when FROM/IN is omitted.
		if !quotedIdentifierLexeme(token.lexeme) {
			switch token.lexeme.text {
			case "next", "prior", "first", "last", "absolute", "relative", "forward", "backward":
				return 0
			}
		}
		return plNameRequired
	}
	return 0
}

func plForQueryHead(code int) bool {
	switch code {
	case SELECT, TABLE, VALUES, WITH, INSERT, UPDATE, DELETE, MERGE:
		return true
	}
	return false
}

func (l *lexer) plForCursorAhead(first rawToken) bool {
	if hint := &l.pl.forSourceHint; hint.keyword.Pos == first.lexeme.pos {
		return hint.rejected.Pos.Character == 0 || hint.open.Character == 0 && hint.rejected.Text == "." ||
			hint.open.Character != 0 && first.code != SELECT && first.code != VALUES
	}
	probe := newProbeLexer(probeLexerSpec{Input: l.input, Offset: first.end})
	next := probe.nextRaw()
	return plWord(next, "loop") || next.code == '.' ||
		next.code == '(' && first.code != SELECT && first.code != VALUES
}

// A percent-copy name is procedural; only a complete copy suffix takes this
// route, so the SQL type grammar still owns ordinary type names.
func (l *lexer) plCopyTypeAhead(first rawToken) bool {
	probe := newProbeLexer(probeLexerSpec{Input: l.input, Offset: first.end})
	probe.skip(true)
	if probe.err != nil || probe.offset == len(probe.input) {
		return false
	}
	if next := probe.input[probe.offset]; next != '.' && next != '%' {
		return false
	}
	next := probe.nextRaw()
	for parts := 1; parts < 3 && next.code == '.'; parts++ {
		name := probe.nextRaw()
		if _, ok := plCompoundIdentifier(name, false); !ok {
			return false
		}
		if name.unicode {
			probe.filterUnicodeToken(name)
		}
		next = probe.nextRaw()
	}
	if next.code != '%' {
		return false
	}
	suffix := probe.nextRaw()
	return plWord(suffix, "type") || plWord(suffix, "rowtype")
}

func quotedIdentifierLexeme(token lexeme) bool {
	raw := token.raw
	return len(raw) != 0 && raw[0] == '"' || len(raw) >= 3 && (raw[0] == 'u' || raw[0] == 'U') && raw[1] == '&' && raw[2] == '"'
}

func plCompoundIdentifier(token rawToken, first bool) (Identifier, bool) {
	if first && token.code == PARAM {
		// PL's internal scanner preserves yytext here, including leading zeros.
		return Identifier{Text: token.lexeme.raw, Pos: token.lexeme.pos}, true
	}
	quoted := quotedIdentifierLexeme(token.lexeme)
	if token.code != IDENT && token.lexeme.keyword == nil && !quoted {
		return Identifier{}, false
	}
	if !quoted {
		// REL_18_6 pl_reserved_kwlist.h, not SQL's keyword categories. All
		// other SQL keywords reach the procedural scanner as identifiers.
		switch token.lexeme.text {
		case "all",
			"begin",
			"by",
			"case",
			"declare",
			"else",
			"end",
			"execute",
			"for",
			"foreach",
			"from",
			"if",
			"in",
			"into",
			"loop",
			"not",
			"null",
			"or",
			"strict",
			"then",
			"to",
			"using",
			"when",
			"while":
			return Identifier{}, false
		}
	}
	return Identifier{Text: token.lexeme.text, Pos: token.lexeme.pos}, true
}

// IsPLUnreservedKeyword reports whether a folded bare word that did not bind
// to a datum is a procedural keyword (REL_18_6 pl_unreserved_kwlist.h).
func IsPLUnreservedKeyword(word string) bool {
	switch word {
	case "absolute", "alias", "and", "array", "assert", "backward", "call", "chain",
		"close", "collate", "column", "column_name", "commit", "constant", "constraint",
		"constraint_name", "continue", "current", "cursor", "datatype", "debug", "default",
		"detail", "diagnostics", "do", "dump", "elseif", "elsif", "errcode", "error",
		"exception", "exit", "fetch", "first", "forward", "get", "hint", "import", "info",
		"insert", "is", "last", "log", "merge", "message", "message_text", "move", "next",
		"no", "notice", "open", "option", "perform", "pg_context", "pg_datatype_name",
		"pg_exception_context", "pg_exception_detail", "pg_exception_hint", "pg_routine_oid",
		"print_strict_params", "prior", "query", "raise", "relative", "return",
		"returned_sqlstate", "reverse", "rollback", "row_count", "rowtype", "schema",
		"schema_name", "scroll", "slice", "sqlstate", "stacked", "table", "table_name",
		"type", "use_column", "use_variable", "variable_conflict", "warning":
		return true
	}
	return false
}
