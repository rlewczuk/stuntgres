package parser

// Statement-head recognition must not steal lookahead from the empty grammar
// entries that open cursor and query-FOR SQL expressions.
func (l *lexer) plStatementStart() bool {
	if l.pl.declaring {
		return false
	}
	switch l.previousToken {
	case BEGIN, ';', THEN, PL_THEN, ELSE, PL_LOOP:
		return true
	}
	return false
}

func (l *lexer) plHeadAssignment(first rawToken) bool {
	switch l.plNameContinuation(first) {
	case '=', PL_ASSIGN, '.', '[':
		return true
	}
	return false
}

func (l *lexer) plNameContinuation(first rawToken) int {
	// Most heads are followed by an operand or another word. Don't decode
	// that token just to find that it cannot continue an assignment target.
	probe := lexer{input: l.input, offset: first.end}
	probe.skip(true)
	if probe.err != nil || probe.offset == len(probe.input) {
		return 0
	}
	switch probe.input[probe.offset] {
	case '=', ':', '.', '[':
	default:
		return 0
	}
	next := probe.nextRaw()
	if next.lexeme.text == ":=" {
		return PL_ASSIGN
	}
	return next.code
}

// plBeginCapture probes raw tokens only. SQL is still consumed by its ordinary
// grammar; only the structurally complete procedural destination is omitted.
func (l *lexer) plBeginCapture(first rawToken) {
	l.pl.expression = true
	probe := lexer{
		input:              l.input,
		offset:             first.lexeme.pos.Offset,
		positionOffset:     first.lexeme.pos.Offset,
		positionCharacters: first.lexeme.pos.Character - 1,
		options:            l.options,
	}
	depth, previous := 0, 0
	var into, delimiter Position
	for {
		t := probe.nextRaw()
		if t.code == 0 || t.code == ';' && depth == 0 {
			delimiter = t.lexeme.pos
			break
		}
		// INSERT/MERGE INTO introduce a relation, not a PL destination.
		if depth == 0 && t.code == INTO && previous != INSERT && previous != MERGE {
			if into.Character != 0 {
				l.scannerError("INTO specified more than once", t.lexeme.pos.Offset, t.end)
				return
			}
			into = t.lexeme.pos
			t = probe.nextRaw()
			l.pl.capture, t = l.plReadIntoTargets(&probe, t, first.lexeme.pos, into)
			if l.err != nil {
				return
			}
			if t.code == ';' || t.code == 0 {
				delimiter = t.lexeme.pos
				break
			}
			if t.code == INTO {
				l.scannerError("INTO specified more than once", t.lexeme.pos.Offset, t.end)
				return
			}
		}
		switch t.code {
		case '(', '[':
			depth++
		case ')', ']':
			depth--
		}
		previous = t.code
	}
	if probe.err != nil {
		l.err = probe.err
		return
	}
	if l.pl.capture == nil {
		l.pl.sql = &PLSQLStatement{Query: nil, Start: first.lexeme.pos, End: delimiter, Delimiter: delimiter, Text: l.input[first.lexeme.pos.Offset:delimiter.Offset]}
		return
	}
	raw := l.pl.capture
	// The delimiter also bounds trailing trivia and suffix INTO targets.
	raw.End = delimiter
	raw.Delimiter = delimiter
	text := []byte(l.input[raw.Start.Offset:delimiter.Offset])
	for i := raw.IntoStart.Offset - raw.Start.Offset; i < raw.TargetsEnd.Offset-raw.Start.Offset; i++ {
		text[i] = ' '
	}
	raw.Text = string(text)
}

// Utilities use their ordinary grammar without procedural INTO stripping.
func (l *lexer) plBeginCommand(first rawToken) {
	l.pl.expression = true
	kind := PLCommandSQL
	if first.code == CALL {
		kind = PLCallSQL
	}
	l.pl.sql = &PLSQLStatement{Kind: kind, Start: first.lexeme.pos}
}

func plSQLHead(code int) bool {
	switch code {
	case CREATE,
		ALTER,
		DROP,
		SET,
		RESET,
		SHOW,
		CALL,
		TRUNCATE,
		COMMENT,
		GRANT,
		REVOKE,
		LOCK,
		VACUUM,
		ANALYZE,
		REINDEX,
		REFRESH,
		COPY,
		DISCARD,
		DO,
		PREPARE,
		DEALLOCATE,
		NOTIFY,
		LISTEN,
		UNLISTEN,
		LOAD,
		REASSIGN,
		FDW_IMPORT:
		return true
	}
	return false
}

func (l *lexer) plSQLStatement(query Statement) PLStatement {
	if raw := l.pl.capture; raw != nil {
		raw.Query = query
		l.pl.capture = nil
		l.pl.expression = false
		return PLStatement{Into: raw, Pos: raw.Start}
	}
	raw := l.pl.sql
	if raw == nil {
		l.failAt("42601", "invalid embedded SQL statement", l.current.pos.Offset)
		return PLStatement{}
	}
	raw.Query = query
	l.pl.sql = nil
	l.pl.expression = false
	return PLStatement{SQL: raw, Pos: raw.Start}
}

// RETURN QUERY starts ordinary SQL without PL INTO capture or CALL copyback.
func (l *lexer) plBeginReturnQuery(first rawToken, at Position) bool {
	if l.pl.returnPolicy.ForbidStaticReturnQuery {
		// Looking for EXECUTE can encounter a malformed first SQL token.
		// Non-set admission takes priority over that SQL scanner error.
		l.err = nil
		l.failAt("42804", "cannot use RETURN QUERY in a non-SETOF function", at.Offset)
		return false
	}
	if l.err != nil {
		return false
	}
	if first.code == ';' {
		l.failAt("42601", `missing SQL statement at or near ";"`, first.lexeme.pos.Offset)
		return false
	}
	// RETURN QUERY is not the head of the embedded SQL statement.
	l.roleHead = 0
	l.pl.expression = true
	l.pl.sql = &PLSQLStatement{Kind: PLReturnQuerySQL, Start: first.lexeme.pos}
	l.pl.returnQueryDepth, l.pl.returnQueryEnd = 0, false
	l.trackPLReturnQueryRaw(first)
	return l.err == nil
}

func (l *lexer) inPLReturnQuery() bool {
	return l.pl.sql != nil && l.pl.sql.Kind == PLReturnQuerySQL
}

// Count each scanner token once, before SQL lookahead can reinterpret it.
// PostgreSQL uses one depth for both kinds of grouping punctuation.
func (l *lexer) trackPLReturnQueryRaw(token rawToken) {
	if l.err != nil {
		l.pl.returnQueryEnd = true
		return
	}
	switch token.code {
	case '(', '[':
		l.pl.returnQueryDepth++
	case ')', ']':
		l.pl.returnQueryDepth--
	case ';', 0:
		l.pl.returnQueryEnd = true
	}
	if l.pl.returnQueryDepth < 0 || l.pl.returnQueryEnd && l.pl.returnQueryDepth != 0 {
		l.pl.returnQueryEnd = true
		l.scannerError("mismatched parentheses", token.lexeme.pos.Offset, token.end)
	} else if token.code == 0 {
		l.failAt("42601", `missing ";" at end of SQL statement`, token.lexeme.pos.Offset)
	}
}

// A SQL syntax error can occur before the scanner reaches the PL boundary.
// Finish scanning only the unread operand so a capture error takes precedence.
func (l *lexer) plReturnQueryError() error {
	sqlErr := l.err
	if !l.pl.returnQueryEnd {
		l.err = nil
		for !l.pl.returnQueryEnd {
			l.nextRaw()
		}
		if l.err != nil {
			return l.err
		}
	}
	return sqlErr
}

// The same structural datum reader owns static and dynamic INTO admission.
// It stops at the first non-target token, without classifying the SQL suffix.
func (l *lexer) plReadIntoTargets(probe *lexer, t rawToken, head, into Position) (*PLIntoStatement, rawToken) {
	strict := t.lexeme.text == "strict" && !quotedIdentifierLexeme(t.lexeme)
	if strict {
		t = probe.nextRaw()
	}
	start := t.lexeme.pos
	var separators []Position
	for {
		if t.unicode && probe.err == nil {
			t = probe.filterUnicodeToken(t)
		}
		if probe.err != nil {
			l.err = probe.err
			return nil, t
		}
		if _, ok := plCompoundIdentifier(t, true); !ok {
			l.scannerError("syntax error", t.lexeme.pos.Offset, t.end)
			return nil, t
		}
		t = probe.nextRaw()
		for t.code == '.' {
			dot := t
			t = probe.nextRaw()
			if t.unicode && probe.err == nil {
				t = probe.filterUnicodeToken(t)
			}
			if probe.err != nil {
				l.err = probe.err
				return nil, t
			}
			if _, ok := plCompoundIdentifier(t, false); !ok {
				l.scannerError("syntax error", dot.lexeme.pos.Offset, dot.end)
				return nil, t
			}
			t = probe.nextRaw()
		}
		if probe.err != nil {
			l.err = probe.err
			return nil, t
		}
		if t.code == '[' {
			l.scannerError("syntax error", t.lexeme.pos.Offset, t.end)
			return nil, t
		}
		if t.code != ',' {
			break
		}
		separators = append(separators, t.lexeme.pos)
		t = probe.nextRaw()
	}
	end := t.lexeme.pos
	targets := lexer{
		input:              l.input[:end.Offset],
		offset:             start.Offset,
		positionOffset:     start.Offset,
		positionCharacters: start.Character - 1,
		options:            l.options,
		pl:                 plLexerState{targetsEntry: true},
	}
	if parseLexer(&targets) != 0 || targets.err != nil {
		l.err = targets.err
		return nil, t
	}
	return &PLIntoStatement{
		Targets:      targets.pl.targetsResult,
		Separators:   separators,
		Strict:       strict,
		Start:        head,
		IntoStart:    into,
		TargetsStart: start,
		TargetsEnd:   end,
	}, t
}
