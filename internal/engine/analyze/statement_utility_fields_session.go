package analyze

import "stuntgres/internal/parser"

// utilitySessionStatementFields projects session commands and maintenance:
// VACUUM, ANALYZE, CLUSTER, TRUNCATE, LOCK, LISTEN and NOTIFY, SHOW, DISCARD,
// COMMENT and SECURITY LABEL.
func (j *StatementJumble) utilitySessionStatementFields(node any, anchor *int) bool {
	switch n := node.(type) {
	case *parser.Vacuum:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Vacuum")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Options, anchor)
		utilitySlice(j, n.Targets, anchor)
	case *parser.Analyze:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Analyze")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Options, anchor)
		utilitySlice(j, n.Targets, anchor)
	case *parser.Load:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Load")
		j.utilityPosition(n.Pos, anchor)
		j.text(n.Filename)
	case *parser.Checkpoint:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Checkpoint")
		j.utilityPosition(n.Pos, anchor)
	case *parser.AlterSystem:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterSystem")
		j.utilityPosition(n.Pos, anchor)
		j.text(string(n.Action))
		j.utilitySyntax(&n.Name, anchor)
		j.flag(n.Default)
	case *parser.Notify:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Notify")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Channel, anchor)
		j.text(n.Payload)
	case *parser.Listen:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Listen")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Channel, anchor)
	case *parser.Unlisten:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Unlisten")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Channel, anchor)
		j.flag(n.All)
	case *parser.Discard:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Discard")
		j.utilityPosition(n.Pos, anchor)
		j.number(uint64(n.Category))
	case *parser.LockTable:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("LockTable")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Targets, anchor)
		j.number(uint64(n.Mode))
		j.flag(n.Nowait)
	case *parser.Truncate:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Truncate")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Targets, anchor)
		j.number(uint64(n.Mode))
		j.flag(n.RestartIdentity)
	case *parser.Comment:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Comment")
		j.utilityPosition(n.Pos, anchor)
		j.number(uint64(n.Kind))
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Type, anchor)
		j.utilitySyntax(&n.Routine, anchor)
		j.utilitySyntax(&n.Table, anchor)
		j.text(n.Text)
		j.flag(n.Null)
	case *parser.Show:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Show")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.flag(n.All)
	case *parser.Cluster:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Cluster")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Table, anchor)
		j.utilitySyntax(&n.Index, anchor)
	case *parser.SetConstraints:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("SetConstraints")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Names, anchor)
		j.flag(n.All)
		j.flag(n.Deferred)
	case *parser.SecurityLabel:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("SecurityLabel")
		j.utilityPosition(n.Pos, anchor)
		j.text(string(n.Kind))
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Type, anchor)
		j.utilitySyntax(&n.Routine, anchor)
		j.utilitySyntax(&n.Number, anchor)
		j.utilitySyntax(&n.Provider, anchor)
		j.flag(n.ProviderSpecified)
		j.text(n.Text)
		j.flag(n.Null)
	default:
		return false
	}
	return true
}
