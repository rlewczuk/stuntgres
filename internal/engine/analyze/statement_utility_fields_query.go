package analyze

import "stuntgres/internal/parser"

// utilityQueryStatementFields projects the queries and the statements that
// run one: DML, cursors, prepared statements, CALL, DO, COPY and EXPLAIN.
func (j *StatementJumble) utilityQueryStatementFields(node any, anchor *int) bool {
	switch n := node.(type) {
	case *parser.Explain:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Explain")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(n.Statement, anchor)
		utilitySlice(j, n.Options, anchor)
	case *parser.Copy:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Copy")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(n.Query, anchor)
		utilitySlice(j, n.Columns, anchor)
		j.flag(n.From)
		j.number(uint64(n.Endpoint))
		j.text(n.Filename)
		utilitySlice(j, n.Options, anchor)
		j.utilitySyntax(n.Where, anchor)
	case *parser.PrepareSQL:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("PrepareSQL")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		utilitySlice(j, n.Types, anchor)
		j.utilitySyntax(n.Body, anchor)
	case *parser.ExecuteSQL:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("ExecuteSQL")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		utilitySlice(j, n.Arguments, anchor)
	case *parser.Insert:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Insert")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.With, anchor)
		j.flag(n.WithRecursive)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Alias, anchor)
		utilitySlice(j, n.Targets, anchor)
		utilitySlice(j, n.Rows, anchor)
		j.utilitySyntax(n.Source, anchor)
		j.flag(n.DefaultValues)
		j.number(uint64(n.Override))
		j.utilitySyntax(n.Conflict, anchor)
		j.utilitySyntax(n.Returning, anchor)
	case *parser.Merge:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Merge")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.With, anchor)
		j.flag(n.WithRecursive)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Alias, anchor)
		j.utilitySyntax(n.Source, anchor)
		j.utilitySyntax(n.On, anchor)
		utilitySlice(j, n.Arms, anchor)
		j.utilitySyntax(n.Returning, anchor)
	case *parser.Delete:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Delete")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.With, anchor)
		j.flag(n.WithRecursive)
		j.utilitySyntax(&n.Name, anchor)
		j.flag(n.Only)
		j.utilitySyntax(&n.Alias, anchor)
		j.utilitySyntax(n.Using, anchor)
		j.utilitySyntax(n.Where, anchor)
		j.utilitySyntax(n.CurrentOf, anchor)
		j.utilitySyntax(n.Returning, anchor)
	case *parser.Update:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Update")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.With, anchor)
		j.flag(n.WithRecursive)
		j.utilitySyntax(&n.Name, anchor)
		j.flag(n.Only)
		j.utilitySyntax(&n.Alias, anchor)
		j.utilitySyntax(n.From, anchor)
		utilitySlice(j, n.Assignments, anchor)
		j.utilitySyntax(n.Where, anchor)
		j.utilitySyntax(n.CurrentOf, anchor)
		j.utilitySyntax(n.Returning, anchor)
	case *parser.Select:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Select")
		j.utilityPosition(n.Pos, anchor)
		j.flag(n.RoutineReturn)
		utilitySlice(j, n.With, anchor)
		j.flag(n.WithRecursive)
		j.utilitySyntax(n.From, anchor)
		j.utilitySyntax(n.Values, anchor)
		utilitySlice(j, n.Targets, anchor)
		utilitySlice(j, n.Labels, anchor)
		j.utilitySyntax(n.Where, anchor)
		j.utilitySyntax(n.GroupBy, anchor)
		j.utilitySyntax(n.Having, anchor)
		utilitySlice(j, n.Windows, anchor)
		j.utilitySyntax(n.Order, anchor)
		j.utilitySyntax(n.Into, anchor)
		utilitySlice(j, n.Locking, anchor)
		j.utilitySyntax(n.Bounds, anchor)
		j.utilitySyntax(n.Distinct, anchor)
		j.utilitySyntax(n.Set, anchor)
	case *parser.DeclareCursor:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DeclareCursor")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(n.Query, anchor)
		j.flag(n.Hold)
		j.number(uint64(n.Scroll))
	case *parser.FetchCursor:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("FetchCursor")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.number(uint64(n.Count))
		j.flag(n.All)
		j.number(uint64(n.Direction))
		j.flag(n.Move)
	case *parser.CloseCursor:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CloseCursor")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.flag(n.All)
	case *parser.Do:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Do")
		j.utilityPosition(n.Pos, anchor)
		j.text(n.Body)
		j.utilitySyntax(&n.Language, anchor)
	case *parser.Call:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Call")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Function, anchor)
	default:
		return false
	}
	return true
}
