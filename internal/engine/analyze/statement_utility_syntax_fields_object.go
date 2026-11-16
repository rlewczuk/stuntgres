package analyze

import "stuntgres/internal/parser"

// utilityObjectSyntaxFields projects the clauses of role, privilege, routine,
// operator, foreign object, text search, publication, trigger and transaction
// statements.
func (j *StatementJumble) utilityObjectSyntaxFields(node any, anchor *int) bool {
	switch n := node.(type) {
	case *parser.RoleSpec:
		if utilityNode(j, n, "RoleSpec") {
			j.utilityPosition(n.Pos, anchor)
			j.text(n.Name)
			j.text(n.Identity)
		}
	case *parser.RoleOptions:
		if utilityNode(j, n, "RoleOptions") {
			j.utilityRoleOptions(n, anchor)
		}
	case *parser.InitialRoleMembership:
		if utilityNode(j, n, "InitialRoleMembership") {
			j.utilityPosition(n.Pos, anchor)
			j.text(string(n.Kind))
			utilitySlice(j, n.Members, anchor)
		}
	case *parser.MembershipOption:
		if utilityNode(j, n, "MembershipOption") {
			j.utilityPosition(n.Pos, anchor)
			j.text(n.Name)
			j.flag(n.Value)
		}
	case *parser.GrantPrivilege:
		if utilityNode(j, n, "GrantPrivilege") {
			j.utilityPosition(n.Pos, anchor)
			j.text(n.Name)
			utilitySlice(j, n.Columns, anchor)
			j.flag(n.All)
			j.flag(n.RoleName)
		}
	case *parser.GrantGrantee:
		if utilityNode(j, n, "GrantGrantee") {
			j.utilitySyntax(&n.Role, anchor)
			j.flag(n.Public)
		}
	case *parser.GrantRoutineArgument:
		if utilityNode(j, n, "GrantRoutineArgument") {
			j.utilityPosition(n.Pos, anchor)
			j.text(string(n.Mode))
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Type, anchor)
		}
	case *parser.GrantRoutineTarget:
		if utilityNode(j, n, "GrantRoutineTarget") {
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Arguments, anchor)
			j.flag(n.SignatureSpecified)
		}
	case *parser.DefaultPrivilegesOption:
		if utilityNode(j, n, "DefaultPrivilegesOption") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Roles, anchor)
			utilitySlice(j, n.Schemas, anchor)
		}
	case *parser.RoutineParameter:
		if utilityNode(j, n, "RoutineParameter") {
			j.utilitySyntax(&n.GrantRoutineArgument, anchor)
			j.utilitySyntax(n.Default, anchor)
		}
	case *parser.RoutineAttribute:
		if n == nil {
			j.number(0)
			return true
		}
		j.utilityRoutineAttribute(n, anchor)
	case *parser.RoutineTransformClause:
		if utilityNode(j, n, "RoutineTransformClause") {
			utilitySlice(j, n.Types, anchor)
		}
	case *parser.ForeignOption:
		if utilityNode(j, n, "ForeignOption") {
			j.utilitySyntax(&n.Name, anchor)
			j.text(n.Value)
			j.text(string(n.Action))
		}
	case *parser.ForeignSupportOption:
		if utilityNode(j, n, "ForeignSupportOption") {
			j.utilityPosition(n.Pos, anchor)
			j.text(string(n.Kind))
			j.utilitySyntax(n.Function, anchor)
		}
	case *parser.ForeignTableAction:
		if utilityNode(j, n, "ForeignTableAction") {
			j.utilitySyntax(n.Ordinary, anchor)
			j.utilitySyntax(&n.Column, anchor)
			utilitySlice(j, n.Options, anchor)
			utilitySlice(j, n.ColumnOptions, anchor)
			j.utilitySyntax(n.Default, anchor)
		}
	case *parser.OperatorSignature:
		if utilityNode(j, n, "OperatorSignature") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Left, anchor)
			j.utilitySyntax(&n.Right, anchor)
		}
	case *parser.OperatorOption:
		if utilityNode(j, n, "OperatorOption") {
			j.utilityPosition(n.Pos, anchor)
			j.text(n.Name)
			j.flag(n.HasValue)
			j.number(uint64(n.Kind))
			j.utilitySyntax(&n.Type, anchor)
			j.utilitySyntax(&n.Reference, anchor)
			j.text(n.Value)
		}
	case *parser.OperatorFamilyItem:
		if utilityNode(j, n, "OperatorFamilyItem") {
			j.utilityPosition(n.Pos, anchor)
			j.flag(n.Function)
			j.utilitySyntax(n.Storage, anchor)
			j.text(n.Number)
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Arguments, anchor)
			utilitySlice(j, n.Association, anchor)
			j.flag(n.Signature)
			j.text(n.Purpose)
			j.utilitySyntax(&n.SortFamily, anchor)
		}
	case *parser.CollationOption:
		if utilityNode(j, n, "CollationOption") {
			j.utilitySyntax(&n.Name, anchor)
			j.text(n.Value)
			j.utilitySyntax(n.Source, anchor)
			j.flag(n.Numeric)
		}
	case *parser.DictionaryOption:
		if utilityNode(j, n, "DictionaryOption") {
			j.utilitySyntax(&n.CollationOption, anchor)
			j.flag(n.Supplied)
		}
	case *parser.ConfigurationOption:
		if utilityNode(j, n, "ConfigurationOption") {
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Value, anchor)
			j.flag(n.Supplied)
			j.flag(n.Numeric)
		}
	case *parser.EventTriggerFilter:
		if utilityNode(j, n, "EventTriggerFilter") {
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Values, anchor)
		}
	case *parser.PublicationMember:
		if utilityNode(j, n, "PublicationMember") {
			j.text(string(n.Kind))
			j.utilitySyntax(&n.Table, anchor)
			j.utilitySyntax(&n.Schema, anchor)
			j.flag(n.CurrentSchema)
			j.flag(n.Only)
			utilitySlice(j, n.Columns, anchor)
			j.utilitySyntax(n.Filter, anchor)
		}
	case *parser.TriggerEvent:
		if utilityNode(j, n, "TriggerEvent") {
			j.text(n.Name)
			utilitySlice(j, n.Columns, anchor)
		}
	case *parser.TriggerTransition:
		if utilityNode(j, n, "TriggerTransition") {
			j.utilityPosition(n.Pos, anchor)
			j.flag(n.New)
			j.flag(n.Row)
			j.utilitySyntax(&n.Alias, anchor)
		}
	case *parser.TransactionMode:
		if utilityNode(j, n, "TransactionMode") {
			j.number(uint64(n.Isolation))
			j.flag(n.AccessSet)
			j.flag(n.ReadOnly)
			j.flag(n.DeferrableSet)
			j.flag(n.Deferrable)
		}
	default:
		return false
	}
	return true
}
