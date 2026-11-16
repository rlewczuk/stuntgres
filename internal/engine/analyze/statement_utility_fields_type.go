package analyze

import "stuntgres/internal/parser"

// utilityTypeStatementFields projects types, domains, casts, collations and
// conversions.
func (j *StatementJumble) utilityTypeStatementFields(node any, anchor *int) bool {
	switch n := node.(type) {
	case *parser.CreateEnum:
		if utilityNode(j, n, "CreateEnum") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Labels, anchor)
		}
	case *parser.CreateRange:
		if utilityNode(j, n, "CreateRange") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Options, anchor)
		}
	case *parser.AlterEnum:
		if utilityNode(j, n, "AlterEnum") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Label, anchor)
			j.utilitySyntax(&n.Old, anchor)
			j.utilitySyntax(&n.Neighbor, anchor)
			j.flag(n.Rename)
			j.flag(n.IfNotExists)
			j.flag(n.Before)
		}
	case *parser.AlterType:
		if utilityNode(j, n, "AlterType") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Target, anchor)
			j.flag(n.SetSchema)
		}
	case *parser.CreateComposite:
		if utilityNode(j, n, "CreateComposite") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Members, anchor)
		}
	case *parser.AlterComposite:
		if utilityNode(j, n, "AlterComposite") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Actions, anchor)
			j.utilitySyntax(n.Rename, anchor)
			j.utilitySyntax(&n.Column, anchor)
			j.number(uint64(n.Mode))
		}
	case *parser.DropType:
		if utilityNode(j, n, "DropType") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Names, anchor)
			j.flag(n.IfExists)
			j.number(uint64(n.Mode))
		}
	case *parser.CreateDomain:
		if utilityNode(j, n, "CreateDomain") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Base, anchor)
			j.utilitySyntax(n.Collation, anchor)
			utilitySlice(j, n.Constraints, anchor)
		}
	case *parser.DropDomain:
		if utilityNode(j, n, "DropDomain") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Names, anchor)
			j.flag(n.IfExists)
			j.number(uint64(n.Mode))
		}
	case *parser.AlterDomain:
		if utilityNode(j, n, "AlterDomain") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.number(uint64(n.Action))
			j.utilitySyntax(n.Check, anchor)
			j.utilitySyntax(n.Default, anchor)
			j.utilitySyntax(&n.Constraint, anchor)
			j.utilitySyntax(&n.Target, anchor)
			j.flag(n.IfExists)
			j.number(uint64(n.Mode))
		}
	case *parser.CreateCast:
		if utilityNode(j, n, "CreateCast") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Source, anchor)
			j.utilitySyntax(&n.Target, anchor)
			j.utilitySyntax(&n.Function, anchor)
			j.text(n.Method)
			j.text(n.Context)
		}
	case *parser.DropCast:
		if utilityNode(j, n, "DropCast") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Source, anchor)
			j.utilitySyntax(&n.Target, anchor)
			j.flag(n.IfExists)
			j.number(uint64(n.Mode))
		}
	case *parser.CreateCollation:
		if utilityNode(j, n, "CreateCollation") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(n.From, anchor)
			utilitySlice(j, n.Options, anchor)
			j.flag(n.IfNotExists)
		}
	case *parser.AlterCollation:
		if utilityNode(j, n, "AlterCollation") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.text(string(n.Action))
			j.utilitySyntax(&n.Target, anchor)
			j.flag(n.OwnerIdentity)
		}
	case *parser.DropCollation:
		if utilityNode(j, n, "DropCollation") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Names, anchor)
			j.flag(n.IfExists)
			j.number(uint64(n.Mode))
		}
	case *parser.CreateConversion:
		if utilityNode(j, n, "CreateConversion") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.text(n.Source)
			j.text(n.Destination)
			j.utilitySyntax(&n.Function, anchor)
			j.flag(n.Default)
		}
	case *parser.AlterConversion:
		if utilityNode(j, n, "AlterConversion") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.text(string(n.Action))
			j.utilitySyntax(&n.Target, anchor)
			j.flag(n.OwnerIdentity)
		}
	case *parser.DropConversion:
		if utilityNode(j, n, "DropConversion") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Names, anchor)
			j.flag(n.IfExists)
			j.number(uint64(n.Mode))
		}
	default:
		return false
	}
	return true
}
