package analyze

import "stuntgres/internal/parser"

// utilityNameSyntaxFields projects names, type modifiers and the option lists
// of maintenance commands.
func (j *StatementJumble) utilityNameSyntaxFields(node any, anchor *int) bool {
	switch n := node.(type) {
	case *parser.Identifier:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Identifier")
		j.utilityPosition(n.Pos, anchor)
		j.text(n.Text)
	case *parser.ObjectName:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("ObjectName")
		utilitySlice(j, n.Parts, anchor)
	case *parser.ExplainOption:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("ExplainOption")
		j.utilityPosition(n.Pos, anchor)
		j.text(n.Name)
		j.utilitySyntax(n.Value, anchor)
	case *parser.DatabaseOption:
		if n == nil {
			j.number(0)
			return true
		}
		j.utilityDatabaseOption(n.Name, n.Value, n.Default, n.Numeric)
	case *parser.VacuumOption:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("VacuumOption")
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Value, anchor)
		j.flag(n.HasValue)
	case *parser.VacuumTarget:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("VacuumTarget")
		j.utilitySyntax(&n.Name, anchor)
		j.flag(n.Only)
		utilitySlice(j, n.Columns, anchor)
	case *parser.CopyOption:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CopyOption")
		j.utilityPosition(n.Pos, anchor)
		j.text(n.Name)
		j.number(uint64(n.Argument))
		j.text(n.Value)
		j.flag(n.HasValue)
		j.flag(n.Numeric)
		utilitySlice(j, n.Columns, anchor)
	case *parser.ExtensionOption:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("ExtensionOption")
		j.utilityPosition(n.Pos, anchor)
		j.text(n.Name)
		j.utilitySyntax(&n.Value, anchor)
	case *parser.ExtensionMemberTarget:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("ExtensionMemberTarget")
		j.text(string(n.Kind))
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Routine, anchor)
		j.utilitySyntax(&n.Type, anchor)
		j.utilitySyntax(&n.TargetType, anchor)
		j.utilitySyntax(&n.Operator, anchor)
		j.utilitySyntax(&n.Method, anchor)
	case *parser.EnumLabel:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("EnumLabel")
		j.utilityPosition(n.Pos, anchor)
		j.text(n.Text)
	case *parser.RangeOption:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("RangeOption")
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Value, anchor)
	case *parser.TypeModifier:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("TypeModifier")
		j.utilityPosition(n.Pos, anchor)
		if n.Integer == nil {
			j.number(0)
		} else {
			j.number(1)
			j.number(uint64(*n.Integer))
		}
		j.text(n.Raw)
		j.flag(n.UnaryPlus)
		j.flag(n.NonSimple)
	default:
		return false
	}
	return true
}
