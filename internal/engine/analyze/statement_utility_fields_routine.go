package analyze

import "stuntgres/internal/parser"

// utilityRoutineStatementFields projects routines, aggregates, languages,
// transforms, operators, operator classes and families, and access methods.
func (j *StatementJumble) utilityRoutineStatementFields(node any, anchor *int) bool {
	switch n := node.(type) {
	case *parser.CreateAccessMethod:
		if utilityNode(j, n, "CreateAccessMethod") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.text(n.MethodKind)
			j.utilitySyntax(&n.Handler, anchor)
		}
	case *parser.DropAccessMethod:
		if utilityNode(j, n, "DropAccessMethod") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.flag(n.IfExists)
			j.number(uint64(n.Mode))
		}
	case *parser.CreateOperator:
		if utilityNode(j, n, "CreateOperator") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Options, anchor)
		}
	case *parser.AlterOperator:
		if utilityNode(j, n, "AlterOperator") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Signature, anchor)
			j.text(string(n.Action))
			j.utilitySyntax(&n.Target, anchor)
			j.flag(n.OwnerIdentity)
			utilitySlice(j, n.Options, anchor)
		}
	case *parser.DropOperator:
		if utilityNode(j, n, "DropOperator") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Signatures, anchor)
			j.flag(n.IfExists)
			j.number(uint64(n.Mode))
		}
	case *parser.CreateOperatorClass:
		if utilityNode(j, n, "CreateOperatorClass") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.flag(n.Default)
			j.utilitySyntax(&n.InputType, anchor)
			j.utilitySyntax(&n.Method, anchor)
			j.utilitySyntax(&n.Family, anchor)
			utilitySlice(j, n.Items, anchor)
		}
	case *parser.AlterOperatorClass:
		if utilityNode(j, n, "AlterOperatorClass") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Method, anchor)
			j.text(string(n.Action))
			j.utilitySyntax(&n.Target, anchor)
			j.flag(n.OwnerIdentity)
		}
	case *parser.DropOperatorClass:
		if utilityNode(j, n, "DropOperatorClass") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Method, anchor)
			j.flag(n.IfExists)
			j.number(uint64(n.Mode))
		}
	case *parser.CreateOperatorFamily:
		if utilityNode(j, n, "CreateOperatorFamily") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Method, anchor)
		}
	case *parser.AlterOperatorFamily:
		if utilityNode(j, n, "AlterOperatorFamily") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Method, anchor)
			j.text(string(n.Action))
			utilitySlice(j, n.Items, anchor)
			j.utilitySyntax(&n.Target, anchor)
			j.flag(n.OwnerIdentity)
		}
	case *parser.DropOperatorFamily:
		if utilityNode(j, n, "DropOperatorFamily") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Method, anchor)
			j.flag(n.IfExists)
			j.number(uint64(n.Mode))
		}
	case *parser.CreateFunction:
		if utilityNode(j, n, "CreateFunction") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Arguments, anchor)
			j.utilitySyntax(&n.Result, anchor)
			j.flag(n.ResultSpecified)
			utilitySlice(j, n.TableResult, anchor)
			j.utilityFunctionOptions(n, anchor)
			j.flag(n.Procedure)
			j.flag(n.Replace)
			utilitySlice(j, n.Standard, anchor)
			j.flag(n.StandardReturn)
		}
	case *parser.CreateLanguage:
		if utilityNode(j, n, "CreateLanguage") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Handler, anchor)
			j.utilitySyntax(&n.Inline, anchor)
			j.utilitySyntax(&n.Validator, anchor)
			j.flag(n.Replace)
			j.flag(n.Trusted)
			j.flag(n.Procedural)
		}
	case *parser.AlterLanguage:
		if utilityNode(j, n, "AlterLanguage") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.text(string(n.Action))
			j.utilitySyntax(&n.Target, anchor)
			j.flag(n.OwnerIdentity)
		}
	case *parser.DropLanguage:
		if utilityNode(j, n, "DropLanguage") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Names, anchor)
			j.flag(n.IfExists)
			j.number(uint64(n.Mode))
		}
	case *parser.CreateTransform:
		if utilityNode(j, n, "CreateTransform") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Type, anchor)
			j.utilitySyntax(&n.Language, anchor)
			j.utilitySyntax(n.From, anchor)
			j.utilitySyntax(n.To, anchor)
			j.flag(n.Replace)
		}
	case *parser.DropTransform:
		if utilityNode(j, n, "DropTransform") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Type, anchor)
			j.utilitySyntax(&n.Language, anchor)
			j.flag(n.IfExists)
			j.number(uint64(n.Mode))
		}
	case *parser.CreateAggregate:
		if utilityNode(j, n, "CreateAggregate") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Arguments, anchor)
			j.flag(n.Ordered)
			j.number(uint64(n.DirectArgs))
			utilitySlice(j, n.Options, anchor)
		}
	case *parser.DropRoutine:
		if utilityNode(j, n, "DropRoutine") {
			j.utilityPosition(n.Pos, anchor)
			j.text(string(n.Kind))
			utilitySlice(j, n.Targets, anchor)
			j.flag(n.IfExists)
			j.number(uint64(n.Mode))
		}
	case *parser.AlterRoutine:
		if utilityNode(j, n, "AlterRoutine") {
			j.utilityPosition(n.Pos, anchor)
			j.text(string(n.Kind))
			j.utilitySyntax(&n.Routine, anchor)
			j.text(string(n.Action))
			j.utilitySyntax(&n.Target, anchor)
			j.flag(n.OwnerIdentity)
			utilitySlice(j, n.Attributes, anchor)
		}
	default:
		return false
	}
	return true
}
