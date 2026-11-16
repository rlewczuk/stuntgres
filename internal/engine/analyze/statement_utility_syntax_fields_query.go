package analyze

import "stuntgres/internal/parser"

// utilityQuerySyntaxFields projects query clauses and FROM items.
func (j *StatementJumble) utilityQuerySyntaxFields(node any, anchor *int) bool {
	switch n := node.(type) {
	case *parser.InsertConflict:
		if utilityNode(j, n, "InsertConflict") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Keys, anchor)
			j.utilitySyntax(n.Predicate, anchor)
			j.utilitySyntax(&n.Constraint, anchor)
			j.flag(n.Update)
			utilitySlice(j, n.Assignments, anchor)
			j.utilitySyntax(n.Where, anchor)
		}
	case *parser.InsertTarget:
		if utilityNode(j, n, "InsertTarget") {
			j.utilityPosition(n.Pos, anchor)
			j.text(n.Name)
			utilitySlice(j, n.Steps, anchor)
		}
	case *parser.TargetStep:
		if utilityNode(j, n, "TargetStep") {
			j.utilitySyntax(n.Field, anchor)
			j.utilitySyntax(n.Subscript, anchor)
		}
	case *parser.MergeArm:
		if utilityNode(j, n, "MergeArm") {
			j.utilityPosition(n.Pos, anchor)
			j.number(uint64(n.Match))
			j.number(uint64(n.Action))
			utilitySlice(j, n.Assignments, anchor)
			j.utilitySyntax(n.Condition, anchor)
			utilitySlice(j, n.Targets, anchor)
			utilitySlice(j, n.Values, anchor)
			j.flag(n.DefaultValues)
			j.number(uint64(n.Override))
		}
	case *parser.InsertSource:
		if utilityNode(j, n, "InsertSource") {
			j.utilitySyntax(n.Select, anchor)
			j.utilitySyntax(n.Values, anchor)
		}
	case *parser.Returning:
		if utilityNode(j, n, "Returning") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Targets, anchor)
			utilitySlice(j, n.Labels, anchor)
			utilitySlice(j, n.Aliases, anchor)
		}
	case *parser.ReturningAlias:
		if utilityNode(j, n, "ReturningAlias") {
			j.utilityPosition(n.Pos, anchor)
			j.flag(n.New)
			j.utilitySyntax(&n.Alias, anchor)
		}
	case *parser.UpdateAssignment:
		if utilityNode(j, n, "UpdateAssignment") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Target, anchor)
			utilitySlice(j, n.Steps, anchor)
			utilitySlice(j, n.Targets, anchor)
			j.utilitySyntax(n.Value, anchor)
		}
	case *parser.CommonTableExpression:
		if utilityNode(j, n, "CommonTableExpression") {
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Columns, anchor)
			j.utilitySyntax(n.Query, anchor)
			j.number(uint64(n.Materialization))
			j.utilitySyntax(n.Search, anchor)
			j.utilitySyntax(n.Cycle, anchor)
		}
	case *parser.SearchClause:
		if utilityNode(j, n, "SearchClause") {
			j.utilityPosition(n.Pos, anchor)
			j.flag(n.Breadth)
			utilitySlice(j, n.Keys, anchor)
			j.utilitySyntax(&n.Sequence, anchor)
		}
	case *parser.CycleClause:
		if utilityNode(j, n, "CycleClause") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Keys, anchor)
			j.utilitySyntax(&n.Mark, anchor)
			j.utilitySyntax(&n.Path, anchor)
			j.utilitySyntax(n.Value, anchor)
			j.utilitySyntax(n.Default, anchor)
		}
	case *parser.GroupClause:
		if utilityNode(j, n, "GroupClause") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Items, anchor)
			j.flag(n.Distinct)
		}
	case *parser.GroupItem:
		if utilityNode(j, n, "GroupItem") {
			j.utilityPosition(n.Pos, anchor)
			j.number(uint64(n.Kind))
			j.utilitySyntax(n.Expr, anchor)
			utilitySlice(j, n.Items, anchor)
		}
	case *parser.RowLockClause:
		if utilityNode(j, n, "RowLockClause") {
			j.utilityPosition(n.Pos, anchor)
			j.text(string(n.Mode))
			utilitySlice(j, n.Targets, anchor)
			j.number(uint64(n.Wait))
		}
	case *parser.DistinctClause:
		if utilityNode(j, n, "DistinctClause") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.On, anchor)
		}
	case *parser.SetQuery:
		if utilityNode(j, n, "SetQuery") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(n.Left, anchor)
			j.utilitySyntax(n.Right, anchor)
			j.text(n.Operator)
			j.flag(n.All)
		}
	case *parser.QueryBounds:
		if utilityNode(j, n, "QueryBounds") {
			j.utilitySyntax(n.Offset, anchor)
			j.utilitySyntax(n.Count, anchor)
			j.flag(n.WithTies)
		}
	case *parser.WindowSpec:
		if utilityNode(j, n, "WindowSpec") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(n.Name, anchor)
			utilitySlice(j, n.Partition, anchor)
			utilitySlice(j, n.Order, anchor)
			j.utilitySyntax(n.Frame, anchor)
		}
	case *parser.WindowDefinition:
		if utilityNode(j, n, "WindowDefinition") {
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Spec, anchor)
		}
	case *parser.WindowFrame:
		if utilityNode(j, n, "WindowFrame") {
			j.utilityPosition(n.Pos, anchor)
			j.number(uint64(n.Unit))
			j.number(uint64(n.Exclusion))
			j.utilitySyntax(&n.Start, anchor)
			j.utilitySyntax(&n.End, anchor)
		}
	case *parser.FrameBound:
		if utilityNode(j, n, "FrameBound") {
			j.utilityPosition(n.Pos, anchor)
			j.number(uint64(n.Kind))
			j.utilitySyntax(n.Offset, anchor)
		}
	case *parser.LockTarget:
		if utilityNode(j, n, "LockTarget") {
			j.utilitySyntax(&n.Name, anchor)
			j.flag(n.Only)
		}
	case *parser.Order:
		if utilityNode(j, n, "Order") {
			utilitySlice(j, n.Keys, anchor)
		}
	case *parser.OrderKey:
		if utilityNode(j, n, "OrderKey") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(n.Expr, anchor)
			j.flag(n.Desc)
			j.number(uint64(n.Nulls))
		}
	case *parser.TableReference:
		if utilityNode(j, n, "TableReference") {
			j.utilitySyntax(&n.Name, anchor)
			j.flag(n.Only)
			j.flag(n.Sample != nil)
			if n.Sample != nil {
				j.utilitySyntax(&n.Sample.Method, anchor)
				utilitySlice(j, n.Sample.Arguments, anchor)
				j.utilitySyntax(n.Sample.Repeatable, anchor)
			}
		}
	case *parser.FunctionFrom:
		if utilityNode(j, n, "FunctionFrom") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Calls, anchor)
			j.flag(n.Ordinality)
			j.flag(n.Lateral)
			j.flag(n.RowsFrom)
		}
	case *parser.FunctionTable:
		// REL_18_6 RangeFunction selects functions (including each member's
		// coldefs), lateral, ordinality and is_rowsfrom. Keep the written raw
		// calls: FROM-only UNNEST rewriting belongs to analyzed query binding.
		if utilityNode(j, n, "FunctionTable") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Calls, anchor)
			j.flag(n.Ordinality)
			j.flag(n.Lateral)
			j.flag(n.RowsFrom)
		}
	case *parser.ValuesQuery:
		if utilityNode(j, n, "ValuesQuery") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Rows, anchor)
			j.utilitySyntax(n.Order, anchor)
			j.utilitySyntax(n.Bounds, anchor)
			j.flag(n.Lateral)
		}
	case *parser.JoinReference:
		if utilityNode(j, n, "JoinReference") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(n.Left, anchor)
			j.utilitySyntax(n.Right, anchor)
			j.number(uint64(n.Kind))
			j.utilitySyntax(n.On, anchor)
			utilitySlice(j, n.Using, anchor)
			j.flag(n.Natural)
			j.utilitySyntax(n.UsingAlias, anchor)
			j.flag(n.Comma)
		}
	case *parser.FunctionColumnDefinition:
		if utilityNode(j, n, "FunctionColumnDefinition") {
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Type, anchor)
			j.utilitySyntax(n.Collation, anchor)
		}
	case *parser.AliasReference:
		if utilityNode(j, n, "AliasReference") {
			j.utilitySyntax(n.Input, anchor)
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Columns, anchor)
			utilitySlice(j, n.ColumnDefinitions, anchor)
		}
	case *parser.DerivedQuery:
		if utilityNode(j, n, "DerivedQuery") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(n.Query, anchor)
			j.flag(n.Lateral)
		}
	default:
		return false
	}
	return true
}
