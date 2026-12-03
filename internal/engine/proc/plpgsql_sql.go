package proc

import (
	"reflect"
	"strings"
	"stuntgres/internal/parser"
	"unicode/utf8"
)

func validPLSQLSource(source string, position parser.Position, q *parser.PLSQLStatement) bool {
	if q == nil || position.Offset < 0 || q.Start.Offset < position.Offset ||
		q.Start.Offset >= q.End.Offset || q.End.Offset > q.Delimiter.Offset ||
		q.Delimiter.Offset >= len(source) || source[q.Delimiter.Offset] != ';' ||
		!parser.ValidPLSQLStatement(q, position, source) {
		return false
	}
	syntax := reflect.ValueOf(q.Query)
	if syntax.Kind() == reflect.Pointer && syntax.IsNil() {
		return false
	}
	if at, ok := plQueryLoopPosition(q.Query); ok &&
		(at.Offset < q.Start.Offset || at.Offset >= q.End.Offset || at.Character != utf8.RuneCountInString(source[:at.Offset])+1) {
		return false
	}
	if call, ok := q.Query.(*parser.Call); ok && call.Pos != q.Start {
		return false
	}
	for _, at := range [...]parser.Position{position, q.Start, q.End, q.Delimiter} {
		if at.Character != utf8.RuneCountInString(source[:at.Offset])+1 {
			return false
		}
	}
	perform := len(q.Text) >= 7 && strings.EqualFold(q.Text[:7], "perform")
	_, call := q.Query.(*parser.Call)
	switch q.Kind {
	case parser.PLReturnQuerySQL:
		return position.Offset < q.Start.Offset
	case parser.PLCallSQL:
		return call && len(q.Text) >= 4 && strings.EqualFold(q.Text[:4], "call")
	case parser.PLPerformSQL:
		_, selectQuery := q.Query.(*parser.Select)
		return selectQuery && perform
	case parser.PLCommandSQL:
		return !call && !perform
	}
	return false
}
