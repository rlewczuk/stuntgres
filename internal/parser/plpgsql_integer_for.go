package parser

import (
	"strconv"
	"unicode/utf8"
)

type plForSourceHint struct {
	keyword, namedOperator, rejected Identifier
	open, loop                       Position
	suffixAfterActuals               bool
}

func (h plForSourceHint) namedSuffix() bool {
	return h.suffixAfterActuals && h.namedOperator.Pos.Character != 0
}

// Classify only the current procedural FOR header. Ordinary scalar grammar
// still parses every operand. Raw lookahead emits no callbacks or notices and
// never scans beyond the header's statement.
func (l *lexer) plIntegerForAhead() (integer bool, reverse Position) {
	probe := *l
	probe.options.Notice = nil
	probe.options.LineComment = nil
	probe.typeInput.notice = nil
	depth := 0
	in, first := false, false
	previous := 0
	var hint plForSourceHint
	var head int
	var queryOnly rawToken
	for {
		token := probe.nextRaw()
		if probe.err != nil {
			l.err = probe.err
			return false, Position{}
		}
		if token.code == 0 || token.code == ';' {
			return false, reverse
		}
		if depth == 0 {
			if !in {
				if token.code == IN {
					in, first = true, true
				}
			} else {
				if first {
					if plWord(token, "reverse") {
						reverse = token.lexeme.pos
					}
					if plForQueryHead(token.code) {
						head = token.code
						hint.keyword = Identifier{Text: token.lexeme.text, Pos: token.lexeme.pos}
					}
				} else if hint.keyword.Text != "" && hint.rejected.Pos.Character == 0 {
					switch {
					case previous == head && token.code == '(':
						hint.open = token.lexeme.pos
					case plWord(token, "loop") && (previous == ')' || previous == head):
					default:
						hint.rejected = Identifier{Text: token.lexeme.raw, Pos: token.lexeme.pos}
						hint.suffixAfterActuals = hint.open.Character != 0 && previous == ')'
					}
				}
				first = false
				if token.code == DOT_DOT {
					return true, reverse
				}
				if previous != '.' && plWord(token, "loop") {
					if hint.keyword.Text != "" {
						hint.loop = token.lexeme.pos
						l.pl.forSourceHint = hint
					}
					return false, reverse
				}
			}
		}
		if depth == 1 && hint.keyword.Text != "" && hint.rejected.Pos.Character == 0 {
			// A direct subquery inside SELECT's parens, or a DEFAULT list
			// item, cannot be a cursor actual unless it names an argument.
			// VALUES can also be a scalar identifier without a row opener.
			if queryOnly.code != 0 && token.code != EQUALS_GREATER &&
				(queryOnly.code != VALUES || token.code == '(') {
				hint.rejected = Identifier{Text: queryOnly.lexeme.raw, Pos: queryOnly.lexeme.pos}
			}
			queryOnly = rawToken{}
			if (previous == '(' || previous == ',') && token.code == DEFAULT {
				queryOnly = token
			}
			if previous == '(' {
				switch token.code {
				case ')':
					hint.rejected = Identifier{Text: token.lexeme.raw, Pos: token.lexeme.pos}
				case SELECT, VALUES, WITH, TABLE:
					if head == SELECT {
						queryOnly = token
					}
				}
			}
			if head == SELECT && previous == ')' {
				switch token.code {
				case UNION, INTERSECT, EXCEPT, ORDER, LIMIT, OFFSET, FETCH, FOR:
					// A parenthesized query can continue with a set operator,
					// ordering, bounds, or a locking clause.
					hint.rejected = Identifier{Text: token.lexeme.raw, Pos: token.lexeme.pos}
				}
			}
			if token.code == EQUALS_GREATER && hint.namedOperator.Pos.Character == 0 {
				hint.namedOperator = Identifier{Text: token.lexeme.raw, Pos: token.lexeme.pos}
			}
		}
		switch token.code {
		case '(', '[':
			depth++
		case ')', ']':
			if depth > 0 {
				depth--
			}
		}
		previous = token.code
	}
}

// PLIntegerForTargetName checks target spelling against original bounded source.
// It scans identifiers/dots only, never returning executable expression syntax.
func PLIntegerForTargetName(source string, start, end Position) (ObjectName, bool) {
	if start.Offset < 0 || end.Offset <= start.Offset || end.Offset > len(source) || start.Character != utf8.RuneCountInString(source[:start.Offset])+1 {
		return ObjectName{}, false
	}
	probe := newProbeLexer(probeLexerSpec{
		Input:              source[:end.Offset],
		Offset:             start.Offset,
		PositionOffset:     start.Offset,
		PositionCharacters: start.Character - 1,
		Options:            Options{StandardConformingStrings: true},
	})
	token := probe.nextRaw()
	if token.unicode {
		token = probe.filterUnicodeToken(token)
	}
	var name ObjectName
	if token.code == PARAM {
		n, err := strconv.Atoi(token.lexeme.text)
		if err != nil {
			return ObjectName{}, false
		}
		name.Parts = append(name.Parts, Identifier{Text: "$" + strconv.Itoa(n), Pos: token.lexeme.pos})
	} else if token.code == IDENT || token.lexeme.keyword != nil {
		name.Parts = append(name.Parts, Identifier{Text: token.lexeme.text, Pos: token.lexeme.pos})
	} else {
		return ObjectName{}, false
	}
	for {
		token = probe.nextRaw()
		if probe.err != nil {
			return ObjectName{}, false
		}
		if token.code == IN {
			return name, true
		}
		if token.code != '.' {
			return ObjectName{}, false
		}
		token = probe.nextRaw()
		if token.unicode {
			token = probe.filterUnicodeToken(token)
		}
		if probe.err != nil || token.code != IDENT && token.lexeme.keyword == nil {
			return ObjectName{}, false
		}
		name.Parts = append(name.Parts, Identifier{Text: token.lexeme.text, Pos: token.lexeme.pos})
	}
}
