package analyze

import "stuntgres/internal/parser"

// utilityRoleStatementFields projects databases, tablespaces, roles,
// privileges and ownership.
func (j *StatementJumble) utilityRoleStatementFields(node any, anchor *int) bool {
	switch n := node.(type) {
	case *parser.CreateDatabaseStmt:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreateDatabaseStmt")
		j.utilityPosition(n.Pos, anchor)
		j.text(n.Name)
		utilitySlice(j, n.Options, anchor)
	case *parser.DropDatabaseStmt:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DropdbStmt")
		j.utilityPosition(n.Pos, anchor)
		j.text(n.Name)
		j.flag(n.IfExists)
		utilitySlice(j, n.Options, anchor)
	case *parser.AlterDatabaseStmt:
		if n == nil {
			j.number(0)
			return true
		}
		j.utilityPosition(n.Pos, anchor)
		switch n.Action {
		case parser.AlterDatabaseStmtActionRename:
			j.text("AlterDatabaseRename")
			j.text(n.Name)
			j.text(n.NewName)
		case parser.AlterDatabaseStmtActionRefresh:
			j.text("AlterDatabaseRefreshCollStmt")
			j.text(n.Name)
		case parser.AlterDatabaseStmtActionEmpty, parser.AlterDatabaseStmtActionOptions:
			j.text("AlterDatabaseStmt")
			j.text(n.Name)
			utilitySlice(j, n.Options, anchor)
		case parser.AlterDatabaseStmtActionTablespace:
			// REL_18_6 gram.y builds the same one-DefElem list as the
			// general option spelling. Project it without a temporary list.
			j.text("AlterDatabaseStmt")
			j.text(n.Name)
			j.number(1)
			j.utilityDatabaseOption("tablespace", n.Tablespace, false, false)
		default:
			panic("stuntgres: unclassified ALTER DATABASE action")
		}
	case *parser.CreateTablespace:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreateTablespace")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(n.Owner, anchor)
		j.text(n.Location)
		utilitySlice(j, n.Options, anchor)
	case *parser.AlterTablespaceRename:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterTablespaceRename")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.NewName, anchor)
	case *parser.DropTablespace:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DropTablespace")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.flag(n.IfExists)
	case *parser.CreateRole:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreateRole")
		j.utilitySyntax(&n.Name, anchor)
		j.text(string(n.Kind))
		j.utilitySyntax(&n.Options, anchor)
	case *parser.RoleMembership:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("RoleMembership")
		utilitySlice(j, n.Targets, anchor)
		utilitySlice(j, n.Members, anchor)
		utilitySlice(j, n.Options, anchor)
		j.utilitySyntax(n.Grantor, anchor)
		j.flag(n.Revoke)
		j.text(n.RevokeOption)
		j.flag(n.Cascade)
	case *parser.ObjectGrant:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("ObjectGrant")
		utilitySlice(j, n.Privileges, anchor)
		utilitySlice(j, n.Relations, anchor)
		utilitySlice(j, n.Routines, anchor)
		utilitySlice(j, n.Schemas, anchor)
		j.text(string(n.Kind))
		utilitySlice(j, n.Grantees, anchor)
		j.utilitySyntax(n.Grantor, anchor)
		j.flag(n.GrantOption)
		j.flag(n.Revoke)
		j.flag(n.OptionOnly)
		j.flag(n.Cascade)
	case *parser.AlterRole:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterRole")
		j.utilitySyntax(&n.Name, anchor)
		j.text(n.Identity)
		j.utilitySyntax(&n.Options, anchor)
	case *parser.DropRole:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DropRole")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Names, anchor)
	case *parser.AlterDefaultPrivileges:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterDefaultPrivileges")
		utilitySlice(j, n.Options, anchor)
		j.text(n.Class)
		utilitySlice(j, n.Privileges, anchor)
		utilitySlice(j, n.Grantees, anchor)
		j.flag(n.GrantOption)
		j.flag(n.Revoke)
		j.flag(n.OptionOnly)
		j.flag(n.Cascade)
	case *parser.AlterOwner:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterOwner")
		j.utilityPosition(n.Pos, anchor)
		j.text(string(n.Kind))
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Number, anchor)
		j.utilitySyntax(&n.Target, anchor)
		j.flag(n.IfExists)
	case *parser.ReassignOwned:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("ReassignOwned")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Sources, anchor)
		j.utilitySyntax(&n.Target, anchor)
	case *parser.DropOwned:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DropOwned")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Sources, anchor)
		j.number(uint64(n.Mode))
	case *parser.RenameRole:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("RenameRole")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Role, anchor)
		j.utilitySyntax(&n.Name, anchor)
	case *parser.AlterRoleSettings:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterRoleSettings")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Role, anchor)
		j.flag(n.All)
		j.utilitySyntax(n.Database, anchor)
		j.utilitySyntax(n.Set, anchor)
		j.utilitySyntax(n.Reset, anchor)
		j.flag(n.FromCurrent)
	case *parser.AlterDatabaseSettings:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterDatabaseSettings")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Database, anchor)
		j.utilitySyntax(n.Set, anchor)
		j.utilitySyntax(n.Reset, anchor)
		j.flag(n.FromCurrent)
	default:
		return false
	}
	return true
}
