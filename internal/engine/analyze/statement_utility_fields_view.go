package analyze

import "stuntgres/internal/parser"

// utilityViewStatementFields projects views, rules, triggers, event triggers
// and row security policies.
func (j *StatementJumble) utilityViewStatementFields(node any, anchor *int) bool {
	switch n := node.(type) {
	case *parser.AlterTrigger:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterTrigger")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Table, anchor)
		j.text(string(n.Action))
		j.utilitySyntax(&n.Target, anchor)
	case *parser.DropTrigger:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DropTrigger")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Table, anchor)
		j.flag(n.IfExists)
		j.number(uint64(n.Mode))
	case *parser.CreateRule:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreateRule")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Table, anchor)
		j.text(n.Event)
		j.utilitySyntax(n.Condition, anchor)
		utilitySlice(j, n.Actions, anchor)
		j.flag(n.Replace)
		j.flag(n.Instead)
	case *parser.AlterRule:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterRule")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Table, anchor)
		j.utilitySyntax(&n.Rename, anchor)
	case *parser.DropRule:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DropRule")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Table, anchor)
		j.flag(n.IfExists)
		j.number(uint64(n.Mode))
	case *parser.CreatePolicy:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreatePolicy")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Table, anchor)
		j.flag(n.Permissive)
		j.text(string(n.Command))
		utilitySlice(j, n.Roles, anchor)
		j.utilitySyntax(n.Using, anchor)
		j.utilitySyntax(n.Check, anchor)
	case *parser.AlterPolicy:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterPolicy")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Table, anchor)
		utilitySlice(j, n.Roles, anchor)
		j.utilitySyntax(n.Using, anchor)
		j.utilitySyntax(n.Check, anchor)
		j.utilitySyntax(n.Rename, anchor)
		j.flag(n.IfExists)
	case *parser.DropPolicy:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DropPolicy")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Table, anchor)
		j.flag(n.IfExists)
		j.number(uint64(n.Mode))
	case *parser.RefreshMaterializedView:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("RefreshMaterializedView")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.flag(n.NoData)
		j.flag(n.Concurrent.Character > 0)
	case *parser.CreateView:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreateView")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		utilitySlice(j, n.Columns, anchor)
		utilitySlice(j, n.Options, anchor)
		j.utilitySyntax(n.Query, anchor)
		j.flag(n.Replace)
		j.text(string(n.Persistence))
	case *parser.AlterView:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterView")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.text(string(n.Action))
		j.utilitySyntax(&n.Column, anchor)
		j.utilitySyntax(&n.Target, anchor)
		utilitySlice(j, n.Options, anchor)
		j.flag(n.OwnerIdentity)
		j.flag(n.IfExists)
		j.flag(n.Materialized)
	case *parser.DropView:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DropView")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Names, anchor)
		j.flag(n.IfExists)
		j.number(uint64(n.Mode))
		j.flag(n.Materialized)
	case *parser.CreateEventTrigger:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreateEventTrigger")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Event, anchor)
		utilitySlice(j, n.Filters, anchor)
		j.utilitySyntax(&n.Function, anchor)
	case *parser.AlterEventTrigger:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterEventTrigger")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.text(string(n.Action))
		j.number(uint64(n.FiringMode))
		j.utilitySyntax(&n.Target, anchor)
		j.flag(n.OwnerIdentity)
	case *parser.DropEventTrigger:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DropEventTrigger")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.flag(n.IfExists)
		j.number(uint64(n.Mode))
	case *parser.CreateTrigger:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreateTrigger")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Table, anchor)
		j.flag(n.Replace)
		j.flag(n.Constraint)
		j.utilitySyntax(&n.From, anchor)
		j.flag(n.Deferrable)
		j.flag(n.InitiallyDeferred)
		j.text(n.Timing)
		j.flag(n.Row)
		utilitySlice(j, n.Events, anchor)
		utilitySlice(j, n.Transitions, anchor)
		j.utilitySyntax(n.When, anchor)
		j.utilitySyntax(&n.Function, anchor)
		utilitySlice(j, n.Arguments, anchor)
	default:
		return false
	}
	return true
}
