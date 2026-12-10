package parser

// StatementSpan is a byte interval in the original SQL message. It excludes
// top-level separators and retains trivia between a separator and the statement.
type StatementSpan struct {
	Start, End int
}

// ParseWithSpans returns one source span per accepted top-level statement.
// Statements retain their positions in the complete input.
func ParseWithSpans(source string, options Options) ([]Statement, []StatementSpan, error) {
	var spans []StatementSpan
	options.statementSpans = &spans
	statements, err := ParseWithOptions(source, options)
	return statements, spans, err
}

func (l *lexer) acceptStatement(statement Statement) {
	l.insertStatement = false
	if statement == nil {
		return
	}
	l.statements = append(l.statements, statement)
	if l.options.statementSpans != nil {
		l.statementSpans = append(l.statementSpans, StatementSpan{End: len(l.input)})
	}
}

func (l *lexer) recordLeadingSeparators(last lexeme) {
	if len(l.statementSpans) != 0 && l.statementSpans[0].Start == 0 && last.pos.Character != 0 {
		l.statementSpans[0].Start = last.pos.Offset + 1
	}
}

func (l *lexer) recordStatementSeparators(first, last lexeme, acceptedNext bool) {
	previous := len(l.statementSpans) - 1
	if acceptedNext && previous >= 0 {
		start := first.pos.Offset
		if last.pos.Character != 0 {
			start = last.pos.Offset
		}
		l.statementSpans[previous].Start = start + 1
		previous--
	}
	if previous >= 0 && l.statementSpans[previous].End == len(l.input) {
		l.statementSpans[previous].End = first.pos.Offset
	}
}
