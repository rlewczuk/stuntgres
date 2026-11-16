package analyze

import "stuntgres/internal/parser"

// utilityQuerySyntaxFields projects query clauses and FROM items.
func (j *StatementJumble) utilityQuerySyntaxFields(node any, anchor *int) bool {
	switch n := node.(type) {
	case *parser.InsertConflict:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("InsertConflict")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Keys, anchor)
		j.utilitySyntax(n.Predicate, anchor)
		j.utilitySyntax(&n.Constraint, anchor)
		j.flag(n.Update)
		utilitySlice(j, n.Assignments, anchor)
		j.utilitySyntax(n.Where, anchor)
	case *parser.InsertTarget:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("InsertTarget")
		j.utilityPosition(n.Pos, anchor)
		j.text(n.Name)
		utilitySlice(j, n.Steps, anchor)
	case *parser.TargetStep:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("TargetStep")
		j.utilitySyntax(n.Field, anchor)
		j.utilitySyntax(n.Subscript, anchor)
	case *parser.MergeArm:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("MergeArm")
		j.utilityPosition(n.Pos, anchor)
		j.number(uint64(n.Match))
		j.number(uint64(n.Action))
		utilitySlice(j, n.Assignments, anchor)
		j.utilitySyntax(n.Condition, anchor)
		utilitySlice(j, n.Targets, anchor)
		utilitySlice(j, n.Values, anchor)
		j.flag(n.DefaultValues)
		j.number(uint64(n.Override))
	case *parser.InsertSource:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("InsertSource")
		j.utilitySyntax(n.Select, anchor)
		j.utilitySyntax(n.Values, anchor)
	case *parser.Returning:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Returning")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Targets, anchor)
		utilitySlice(j, n.Labels, anchor)
		utilitySlice(j, n.Aliases, anchor)
	case *parser.ReturningAlias:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("ReturningAlias")
		j.utilityPosition(n.Pos, anchor)
		j.flag(n.New)
		j.utilitySyntax(&n.Alias, anchor)
	case *parser.UpdateAssignment:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("UpdateAssignment")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Target, anchor)
		utilitySlice(j, n.Steps, anchor)
		utilitySlice(j, n.Targets, anchor)
		j.utilitySyntax(n.Value, anchor)
	case *parser.CommonTableExpression:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CommonTableExpression")
		j.utilitySyntax(&n.Name, anchor)
		utilitySlice(j, n.Columns, anchor)
		j.utilitySyntax(n.Query, anchor)
		j.number(uint64(n.Materialization))
		j.utilitySyntax(n.Search, anchor)
		j.utilitySyntax(n.Cycle, anchor)
	case *parser.SearchClause:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("SearchClause")
		j.utilityPosition(n.Pos, anchor)
		j.flag(n.Breadth)
		utilitySlice(j, n.Keys, anchor)
		j.utilitySyntax(&n.Sequence, anchor)
	case *parser.CycleClause:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CycleClause")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Keys, anchor)
		j.utilitySyntax(&n.Mark, anchor)
		j.utilitySyntax(&n.Path, anchor)
		j.utilitySyntax(n.Value, anchor)
		j.utilitySyntax(n.Default, anchor)
	case *parser.GroupClause:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("GroupClause")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Items, anchor)
		j.flag(n.Distinct)
	case *parser.GroupItem:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("GroupItem")
		j.utilityPosition(n.Pos, anchor)
		j.number(uint64(n.Kind))
		j.utilitySyntax(n.Expr, anchor)
		utilitySlice(j, n.Items, anchor)
	case *parser.RowLockClause:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("RowLockClause")
		j.utilityPosition(n.Pos, anchor)
		j.text(string(n.Mode))
		utilitySlice(j, n.Targets, anchor)
		j.number(uint64(n.Wait))
	case *parser.DistinctClause:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DistinctClause")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.On, anchor)
	case *parser.SetQuery:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("SetQuery")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(n.Left, anchor)
		j.utilitySyntax(n.Right, anchor)
		j.text(n.Operator)
		j.flag(n.All)
	case *parser.QueryBounds:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("QueryBounds")
		j.utilitySyntax(n.Offset, anchor)
		j.utilitySyntax(n.Count, anchor)
		j.flag(n.WithTies)
	case *parser.WindowSpec:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("WindowSpec")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(n.Name, anchor)
		utilitySlice(j, n.Partition, anchor)
		utilitySlice(j, n.Order, anchor)
		j.utilitySyntax(n.Frame, anchor)
	case *parser.WindowDefinition:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("WindowDefinition")
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Spec, anchor)
	case *parser.WindowFrame:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("WindowFrame")
		j.utilityPosition(n.Pos, anchor)
		j.number(uint64(n.Unit))
		j.number(uint64(n.Exclusion))
		j.utilitySyntax(&n.Start, anchor)
		j.utilitySyntax(&n.End, anchor)
	case *parser.FrameBound:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("FrameBound")
		j.utilityPosition(n.Pos, anchor)
		j.number(uint64(n.Kind))
		j.utilitySyntax(n.Offset, anchor)
	case *parser.LockTarget:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("LockTarget")
		j.utilitySyntax(&n.Name, anchor)
		j.flag(n.Only)
	case *parser.Order:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Order")
		utilitySlice(j, n.Keys, anchor)
	case *parser.OrderKey:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("OrderKey")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(n.Expr, anchor)
		j.flag(n.Desc)
		j.number(uint64(n.Nulls))
	case *parser.TableReference:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("TableReference")
		j.utilitySyntax(&n.Name, anchor)
		j.flag(n.Only)
		j.flag(n.Sample != nil)
		if n.Sample != nil {
			j.utilitySyntax(&n.Sample.Method, anchor)
			utilitySlice(j, n.Sample.Arguments, anchor)
			j.utilitySyntax(n.Sample.Repeatable, anchor)
		}
	case *parser.FunctionFrom:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("FunctionFrom")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Calls, anchor)
		j.flag(n.Ordinality)
		j.flag(n.Lateral)
		j.flag(n.RowsFrom)
	case *parser.FunctionTable:
		if n == nil {
			j.number(0)
			return true
		}
		// REL_18_6 RangeFunction selects functions (including each member's
		// coldefs), lateral, ordinality and is_rowsfrom. Keep the written raw
		// calls: FROM-only UNNEST rewriting belongs to analyzed query binding.
		j.text("FunctionTable")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Calls, anchor)
		j.flag(n.Ordinality)
		j.flag(n.Lateral)
		j.flag(n.RowsFrom)
	case *parser.ValuesQuery:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("ValuesQuery")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Rows, anchor)
		j.utilitySyntax(n.Order, anchor)
		j.utilitySyntax(n.Bounds, anchor)
		j.flag(n.Lateral)
	case *parser.JoinReference:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("JoinReference")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(n.Left, anchor)
		j.utilitySyntax(n.Right, anchor)
		j.number(uint64(n.Kind))
		j.utilitySyntax(n.On, anchor)
		utilitySlice(j, n.Using, anchor)
		j.flag(n.Natural)
		j.utilitySyntax(n.UsingAlias, anchor)
		j.flag(n.Comma)
	case *parser.FunctionColumnDefinition:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("FunctionColumnDefinition")
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Type, anchor)
		j.utilitySyntax(n.Collation, anchor)
	case *parser.AliasReference:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AliasReference")
		j.utilitySyntax(n.Input, anchor)
		j.utilitySyntax(&n.Name, anchor)
		utilitySlice(j, n.Columns, anchor)
		utilitySlice(j, n.ColumnDefinitions, anchor)
	case *parser.DerivedQuery:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DerivedQuery")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(n.Query, anchor)
		j.flag(n.Lateral)
	default:
		return false
	}
	return true
}
