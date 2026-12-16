package parser

import "strings"

// jsonKeywordToken turns the SQL/JSON constructors, IS JSON kinds, JSON_KEYS and JSON_ARRAYAGG/OBJECTAGG into their tokens.
func (l *lexer) jsonKeywordToken(token *rawToken) {
	if token.lexeme.keyword != nil && l.previousToken != int('.') {
		switch token.lexeme.text {
		case "json", "json_array", "json_object", "json_scalar", "json_serialize":
			if token.lexeme.text == "json" && (l.previousToken == IS || l.previousToken == NOT) {
				token.code = JSON_PREDICATE
			} else {
				next := l.peekRaw()
				if next.code == int('(') {
					switch token.lexeme.text {
					case "json":
						token.code = SQLJSON_PARSE
					case "json_array":
						token.code = SQLJSON_ARRAY
					case "json_object":
						token.code = SQLJSON_OBJECT
					case "json_scalar":
						token.code = SQLJSON_SCALAR
					case "json_serialize":
						token.code = SQLJSON_SERIALIZE
					}
				}
			}
		}
	}
	if token.lexeme.keyword == nil || l.previousToken == int('.') {
		switch strings.ToLower(token.lexeme.text) {
		case "json", "json_array", "json_scalar", "json_serialize":
			next := l.peekRaw()
			if next.code == int('(') {
				token.code = TX_TIME_FUNC
				token.lexeme.resolutionOnly = true
			}
		}
	}
	if token.lexeme.keyword != nil {
		if l.previousToken == JSON_PREDICATE {
			switch token.lexeme.text {
			case "array", "object", "scalar", "value":
				token.code = JSON_KIND
			}
		}
		if l.previousToken == UNIQUE && token.lexeme.text == "keys" {
			token.code = JSON_KEYS
		}
	}
	if token.lexeme.keyword != nil && (token.lexeme.text == "json_arrayagg" || token.lexeme.text == "json_objectagg") && l.previousToken != int('.') {
		next := l.peekRaw()
		if next.code == int('(') {
			token.code = JSON_ARRAYAGG
			if token.lexeme.text == "json_objectagg" {
				token.code = JSON_OBJECTAGG
			}
		}
	}
}

// jsonArgumentToken applies the rules for tokens inside JSON aggregate and JSON function argument lists.
func (l *lexer) jsonArgumentToken(token *rawToken) {
	firstObjectInput := l.nesting.jsonObjectFirst
	l.nesting.jsonObjectFirst = false
	if len(l.nesting.jsonAggregateDepths) > 0 && l.nesting.jsonParenDepth == l.nesting.jsonAggregateDepths[len(l.nesting.jsonAggregateDepths)-1] && token.lexeme.keyword != nil {
		if token.code == SELECT {
			if len(l.nesting.jsonQueryDepths) == 0 || l.nesting.jsonQueryDepths[len(l.nesting.jsonQueryDepths)-1] != l.nesting.jsonParenDepth {
				l.nesting.jsonQueryDepths = append(l.nesting.jsonQueryDepths, l.nesting.jsonParenDepth)
			}
		}
		if !firstObjectInput {
			switch token.lexeme.text {
			case "with", "without":
				next := l.peekRaw()
				if next.code == UNIQUE {
					token.code = JSON_WITH
					if token.lexeme.text == "without" {
						token.code = JSON_WITHOUT
					}
				}
			case "keys":
				if l.previousToken == UNIQUE {
					token.code = JSON_KEYS
				}
			case "format":
				next := l.peekRaw()
				if next.lexeme.keyword != nil && next.lexeme.text == "json" {
					token.code = JSON_FORMAT
				}
			case "json":
				if l.previousToken == JSON_FORMAT {
					token.code = JSON_FORMAT_TYPE
				}
			case "encoding":
				if l.previousToken == JSON_FORMAT_TYPE {
					token.code = JSON_ENCODING
				}
			case "absent", "null":
				next := l.peekRaw()
				if next.code == ON &&
					(len(l.nesting.jsonQueryDepths) == 0 || l.nesting.jsonQueryDepths[len(l.nesting.jsonQueryDepths)-1] != l.nesting.jsonParenDepth) &&
					(len(l.nesting.jsonFunctionDepths) == 0 || l.nesting.jsonFunctionDepths[len(l.nesting.jsonFunctionDepths)-1] != l.nesting.jsonParenDepth) {
					if token.lexeme.text == "absent" {
						token.code = JSON_ABSENT
					} else {
						token.code = JSON_NULL
					}
				}
			}
		}
	}
	if len(l.nesting.jsonFunctionDepths) > 0 &&
		l.nesting.jsonParenDepth == l.nesting.jsonFunctionDepths[len(l.nesting.jsonFunctionDepths)-1] &&
		token.lexeme.keyword != nil &&
		l.previousToken != int('.') &&
		l.previousToken != AS {
		switch token.lexeme.text {
		case "columns":
			if len(l.nesting.jsonTableDepths) > 0 && l.nesting.jsonTableDepths[len(l.nesting.jsonTableDepths)-1] == l.nesting.jsonParenDepth {
				next := l.peekRaw()
				if next.code == int('(') {
					token.code = JSON_COLUMNS
				}
			}
		case "nested":
			if len(l.nesting.jsonTableDepths) > 0 && l.nesting.jsonTableDepths[len(l.nesting.jsonTableDepths)-1] == l.nesting.jsonParenDepth {
				next := l.peekRaw()
				if next.code == STRING || next.lexeme.keyword != nil && next.lexeme.text == "path" {
					token.code = JSON_NESTED
				}
			}
		case "path":
			if len(l.nesting.jsonTableDepths) > 0 && l.nesting.jsonTableDepths[len(l.nesting.jsonTableDepths)-1] == l.nesting.jsonParenDepth {
				next := l.peekRaw()
				if next.code == STRING {
					token.code = JSON_PATH
				}
			}
		case "passing":
			if l.previousToken != int('(') && l.previousToken != int(',') && l.previousToken != DEFAULT && l.previousToken != JSON_PASSING {
				token.code = JSON_PASSING
			}
		case "with", "without":
			next := l.peekRaw()
			if next.lexeme.keyword != nil &&
				(next.lexeme.text == "wrapper" || next.lexeme.text == "conditional" || next.lexeme.text == "unconditional" || next.code == ARRAY) {
				token.code = JSON_WITH
				if token.lexeme.text == "without" {
					token.code = JSON_WITHOUT
				}
			}
		case "wrapper":
			if l.previousToken == JSON_WITH ||
				l.previousToken == JSON_WITHOUT ||
				l.previousToken == ARRAY ||
				l.previousToken == JSON_CONDITIONAL ||
				l.previousToken == JSON_UNCONDITIONAL {
				token.code = JSON_WRAPPER
			}
		case "conditional":
			if l.previousToken == JSON_WITH {
				token.code = JSON_CONDITIONAL
			}
		case "unconditional":
			if l.previousToken == JSON_WITH {
				token.code = JSON_UNCONDITIONAL
			}
		case "quotes":
			if l.previousToken == JSON_KEEP || l.previousToken == JSON_OMIT {
				token.code = JSON_QUOTES
			}
		case "keep", "omit", "empty", "error":
			next := l.peekRaw()
			switch token.lexeme.text {
			case "keep", "omit":
				if next.lexeme.keyword != nil && next.lexeme.text == "quotes" {
					token.code = JSON_KEEP
					if token.lexeme.text == "omit" {
						token.code = JSON_OMIT
					}
				}
			case "empty":
				if l.previousToken == ON || next.code == ON || next.code == ARRAY || next.lexeme.keyword != nil && next.lexeme.text == "object" {
					token.code = JSON_EMPTY
				}
			case "error":
				if l.previousToken == ON || next.code == ON {
					token.code = JSON_ERROR
				}
			}
		case "object":
			if l.previousToken == JSON_EMPTY {
				token.code = JSON_BEHAVIOR
			}
		case "scalar", "string":
			if l.previousToken == ON || l.previousToken == JSON_SCALAR_STRING {
				token.code = JSON_SCALAR_STRING
			}
		}
	}
}
