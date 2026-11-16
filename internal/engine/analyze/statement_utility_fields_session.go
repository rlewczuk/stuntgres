package analyze

import "stuntgres/internal/parser"

// utilitySessionStatementFields projects session commands and maintenance:
// VACUUM, ANALYZE, CLUSTER, TRUNCATE, LOCK, LISTEN and NOTIFY, SHOW, DISCARD,
// COMMENT and SECURITY LABEL.
func (j *StatementJumble) utilitySessionStatementFields(node any, anchor *int) bool {
	switch n := node.(type) {
	case *parser.Vacuum:
		if utilityNode(j, n, "Vacuum") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Options, anchor)
			utilitySlice(j, n.Targets, anchor)
		}
	case *parser.Analyze:
		if utilityNode(j, n, "Analyze") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Options, anchor)
			utilitySlice(j, n.Targets, anchor)
		}
	case *parser.Load:
		if utilityNode(j, n, "Load") {
			j.utilityPosition(n.Pos, anchor)
			j.text(n.Filename)
		}
	case *parser.Checkpoint:
		if utilityNode(j, n, "Checkpoint") {
			j.utilityPosition(n.Pos, anchor)
		}
	case *parser.AlterSystem:
		if utilityNode(j, n, "AlterSystem") {
			j.utilityPosition(n.Pos, anchor)
			j.text(string(n.Action))
			j.utilitySyntax(&n.Name, anchor)
			j.flag(n.Default)
		}
	case *parser.Notify:
		if utilityNode(j, n, "Notify") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Channel, anchor)
			j.text(n.Payload)
		}
	case *parser.Listen:
		if utilityNode(j, n, "Listen") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Channel, anchor)
		}
	case *parser.Unlisten:
		if utilityNode(j, n, "Unlisten") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Channel, anchor)
			j.flag(n.All)
		}
	case *parser.Discard:
		if utilityNode(j, n, "Discard") {
			j.utilityPosition(n.Pos, anchor)
			j.number(uint64(n.Category))
		}
	case *parser.LockTable:
		if utilityNode(j, n, "LockTable") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Targets, anchor)
			j.number(uint64(n.Mode))
			j.flag(n.Nowait)
		}
	case *parser.Truncate:
		if utilityNode(j, n, "Truncate") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Targets, anchor)
			j.number(uint64(n.Mode))
			j.flag(n.RestartIdentity)
		}
	case *parser.Comment:
		if utilityNode(j, n, "Comment") {
			j.utilityPosition(n.Pos, anchor)
			j.number(uint64(n.Kind))
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Type, anchor)
			j.utilitySyntax(&n.Routine, anchor)
			j.utilitySyntax(&n.Table, anchor)
			j.text(n.Text)
			j.flag(n.Null)
		}
	case *parser.Show:
		if utilityNode(j, n, "Show") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.flag(n.All)
		}
	case *parser.Cluster:
		if utilityNode(j, n, "Cluster") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Table, anchor)
			j.utilitySyntax(&n.Index, anchor)
		}
	case *parser.SetConstraints:
		if utilityNode(j, n, "SetConstraints") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Names, anchor)
			j.flag(n.All)
			j.flag(n.Deferred)
		}
	case *parser.SecurityLabel:
		if utilityNode(j, n, "SecurityLabel") {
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
		}
	default:
		return false
	}
	return true
}
