package parser

// xmlKeywordToken turns the SQL/XML keywords and IS [NOT] DOCUMENT into their tokens.
func (l *lexer) xmlKeywordToken(token *rawToken) {
	if token.lexeme.keyword != nil && l.previousToken != int('.') {
		switch token.lexeme.text {
		case "xmlconcat", "xmlelement", "xmlforest", "xmlpi", "xmlroot":
			next := l.peekRaw()
			if next.code == int('(') {
				switch token.lexeme.text {
				case "xmlconcat":
					token.code = XML_CONCAT
				case "xmlelement":
					token.code = XML_ELEMENT
				case "xmlforest":
					token.code = XML_FOREST
				case "xmlpi":
					token.code = XML_PI
				case "xmlroot":
					token.code = XML_ROOT
				}
			}
		}
		if len(l.nesting.xmlDepths) > 0 {
			state := &l.nesting.xmlDepths[len(l.nesting.xmlDepths)-1]
			if state.Construct != "" {
				if l.nesting.jsonParenDepth == state.Depth {
					switch token.lexeme.text {
					case "name":
						if l.previousToken == int('(') && (state.Construct == "xmlelement" || state.Construct == "xmlpi") {
							token.code = XML_NAME
						}
					case "version":
						if l.previousToken == int(',') && state.Construct == "xmlroot" {
							token.code = XML_VERSION
						}
					case "standalone":
						if l.previousToken == int(',') && state.Construct == "xmlroot" {
							token.code = XML_STANDALONE
						}
					case "yes":
						if l.previousToken == XML_STANDALONE {
							token.code = XML_YES
						}
					case "xmlattributes":
						if l.previousToken == int(',') && state.Construct == "xmlelement" {
							token.code = XML_ATTRIBUTES
						}
					}
				}
			}
		}
		if token.lexeme.text == "xmlparse" || token.lexeme.text == "xmlserialize" || token.lexeme.text == "xmlexists" {
			next := l.peekRaw()
			if next.code == int('(') {
				if token.lexeme.text == "xmlparse" {
					token.code = XML_PARSE
				} else if token.lexeme.text == "xmlexists" {
					token.code = XML_EXISTS
				} else {
					token.code = XML_SERIALIZE
				}
			}
		}
		if len(l.nesting.xmlDepths) > 0 && l.nesting.jsonParenDepth == l.nesting.xmlDepths[len(l.nesting.xmlDepths)-1].Depth {
			state := &l.nesting.xmlDepths[len(l.nesting.xmlDepths)-1]
			if state.Exists || state.Table {
				if token.lexeme.text == "passing" && !state.Passed {
					switch l.previousToken {
					case '(', ',', '+', '-', '*', '/', '=', '<', '>', AND, OR, NOT, XML_PASSING, BY, XML_PASS_KIND:
					default:
						token.code, state.Passed = XML_PASSING, true
					}
				}
				if l.previousToken == BY && (token.lexeme.text == "ref" || token.lexeme.text == "value") {
					token.code = XML_PASS_KIND
				}
			}
			if state.Table {
				switch token.lexeme.text {
				case "xmlnamespaces":
					if !state.Passed && l.previousToken == int('(') {
						next := l.peekRaw()
						if next.code == int('(') {
							token.code = XML_NAMESPACES
						}
					}
				case "columns":
					if state.Passed && !state.Columns && state.DocumentStarted {
						token.code = XML_COLUMNS
						state.Columns = true
					}
				case "path":
					if state.Columns && state.ColumnStage >= 3 {
						switch l.previousToken {
						case XML_COLUMNS, ',', XML_PATH, DEFAULT, '(', '+', '-', '*', '/', '=', '<', '>', SYMBOLIC_OPERATOR:
						default:
							token.code = XML_PATH
						}
					}
				case "setof":
					if state.Columns {
						token.code = SETOF_TYPE
					}
				}
			}
			if token.code == AS && state.Serialize {
				state.Target = true
			}
			if l.previousToken != AS {
				switch token.lexeme.text {
				case "document", "content":
					if (state.Parse || state.Serialize) && l.previousToken == int('(') {
						token.code = XML_MODE
					}
				case "preserve", "strip":
					if state.Parse {
						next := l.peekRaw()
						if next.lexeme.keyword != nil && next.lexeme.text == "whitespace" {
							token.code = XML_SPACE
						}
					}
				case "whitespace":
					if state.Parse && l.previousToken == XML_SPACE {
						token.code = XML_WHITESPACE
					}
				case "indent":
					if state.Serialize && state.Target {
						token.code = XML_INDENT
					}
				}
			}
		}
	}
	if token.lexeme.keyword != nil && token.lexeme.text == "document" && (l.previousToken == IS || l.previousToken == NOT && l.beforePreviousToken == IS) {
		token.code = XML_DOCUMENT
	}
}
