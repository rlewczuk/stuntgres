package analyze

import "stuntgres/internal/parser"

// utilityRoutineStatementFields projects routines, aggregates, languages,
// transforms, operators, operator classes and families, and access methods.
func (j *StatementJumble) utilityRoutineStatementFields(node any, anchor *int) bool {
	switch n := node.(type) {
	case *parser.CreateAccessMethod:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreateAccessMethod")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.text(n.MethodKind)
		j.utilitySyntax(&n.Handler, anchor)
	case *parser.DropAccessMethod:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DropAccessMethod")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.flag(n.IfExists)
		j.number(uint64(n.Mode))
	case *parser.CreateOperator:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreateOperator")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		utilitySlice(j, n.Options, anchor)
	case *parser.AlterOperator:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterOperator")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Signature, anchor)
		j.text(string(n.Action))
		j.utilitySyntax(&n.Target, anchor)
		j.flag(n.OwnerIdentity)
		utilitySlice(j, n.Options, anchor)
	case *parser.DropOperator:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DropOperator")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Signatures, anchor)
		j.flag(n.IfExists)
		j.number(uint64(n.Mode))
	case *parser.CreateOperatorClass:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreateOperatorClass")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.flag(n.Default)
		j.utilitySyntax(&n.InputType, anchor)
		j.utilitySyntax(&n.Method, anchor)
		j.utilitySyntax(&n.Family, anchor)
		utilitySlice(j, n.Items, anchor)
	case *parser.AlterOperatorClass:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterOperatorClass")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Method, anchor)
		j.text(string(n.Action))
		j.utilitySyntax(&n.Target, anchor)
		j.flag(n.OwnerIdentity)
	case *parser.DropOperatorClass:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DropOperatorClass")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Method, anchor)
		j.flag(n.IfExists)
		j.number(uint64(n.Mode))
	case *parser.CreateOperatorFamily:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreateOperatorFamily")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Method, anchor)
	case *parser.AlterOperatorFamily:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterOperatorFamily")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Method, anchor)
		j.text(string(n.Action))
		utilitySlice(j, n.Items, anchor)
		j.utilitySyntax(&n.Target, anchor)
		j.flag(n.OwnerIdentity)
	case *parser.DropOperatorFamily:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DropOperatorFamily")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Method, anchor)
		j.flag(n.IfExists)
		j.number(uint64(n.Mode))
	case *parser.CreateFunction:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreateFunction")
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
	case *parser.CreateLanguage:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreateLanguage")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Handler, anchor)
		j.utilitySyntax(&n.Inline, anchor)
		j.utilitySyntax(&n.Validator, anchor)
		j.flag(n.Replace)
		j.flag(n.Trusted)
		j.flag(n.Procedural)
	case *parser.AlterLanguage:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterLanguage")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.text(string(n.Action))
		j.utilitySyntax(&n.Target, anchor)
		j.flag(n.OwnerIdentity)
	case *parser.DropLanguage:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DropLanguage")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Names, anchor)
		j.flag(n.IfExists)
		j.number(uint64(n.Mode))
	case *parser.CreateTransform:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreateTransform")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Type, anchor)
		j.utilitySyntax(&n.Language, anchor)
		j.utilitySyntax(n.From, anchor)
		j.utilitySyntax(n.To, anchor)
		j.flag(n.Replace)
	case *parser.DropTransform:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DropTransform")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Type, anchor)
		j.utilitySyntax(&n.Language, anchor)
		j.flag(n.IfExists)
		j.number(uint64(n.Mode))
	case *parser.CreateAggregate:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreateAggregate")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		utilitySlice(j, n.Arguments, anchor)
		j.flag(n.Ordered)
		j.number(uint64(n.DirectArgs))
		utilitySlice(j, n.Options, anchor)
	case *parser.DropRoutine:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DropRoutine")
		j.utilityPosition(n.Pos, anchor)
		j.text(string(n.Kind))
		utilitySlice(j, n.Targets, anchor)
		j.flag(n.IfExists)
		j.number(uint64(n.Mode))
	case *parser.AlterRoutine:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterRoutine")
		j.utilityPosition(n.Pos, anchor)
		j.text(string(n.Kind))
		j.utilitySyntax(&n.Routine, anchor)
		j.text(string(n.Action))
		j.utilitySyntax(&n.Target, anchor)
		j.flag(n.OwnerIdentity)
		utilitySlice(j, n.Attributes, anchor)
	default:
		return false
	}
	return true
}
