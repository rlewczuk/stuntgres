package analyze

import "stuntgres/internal/parser"

// utilitySchemaStatementFields projects schemas, extensions, foreign objects,
// publications, subscriptions, extended statistics and text search objects.
func (j *StatementJumble) utilitySchemaStatementFields(node any, anchor *int) bool {
	switch n := node.(type) {
	case *parser.CreateExtension:
		if utilityNode(j, n, "CreateExtension") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.flag(n.IfNotExists)
			utilitySlice(j, n.Options, anchor)
		}
	case *parser.DropExtension:
		if utilityNode(j, n, "DropExtension") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Names, anchor)
			j.flag(n.IfExists)
			j.number(uint64(n.Mode))
		}
	case *parser.AlterExtensionUpdate:
		if utilityNode(j, n, "AlterExtensionUpdate") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Options, anchor)
		}
	case *parser.AlterExtension:
		if utilityNode(j, n, "AlterExtension") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.text(string(n.Action))
			j.utilitySyntax(&n.Schema, anchor)
			j.utilitySyntax(&n.Member, anchor)
		}
	case *parser.CreateSchema:
		if utilityNode(j, n, "CreateSchema") {
			j.utilityPosition(n.Pos, anchor)
			j.text(n.Name)
			j.text(n.Authorization)
			j.flag(n.AuthorizationIdentity)
			j.flag(n.IfNotExists)
			utilitySlice(j, n.Tables, anchor)
		}
	case *parser.AlterSchema:
		if utilityNode(j, n, "AlterSchema") {
			j.utilityPosition(n.Pos, anchor)
			j.text(n.Name)
			j.text(n.NewName)
			j.text(n.Owner)
			j.flag(n.OwnerIdentity)
		}
	case *parser.DropSchema:
		if utilityNode(j, n, "DropSchema") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Names, anchor)
			j.flag(n.IfExists)
			j.flag(n.Cascade)
		}
	case *parser.CreateDictionary:
		if utilityNode(j, n, "CreateDictionary") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Options, anchor)
		}
	case *parser.AlterDictionary:
		if utilityNode(j, n, "AlterDictionary") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Options, anchor)
			j.text(string(n.Action))
			j.utilitySyntax(&n.Target, anchor)
			j.flag(n.OwnerIdentity)
		}
	case *parser.DropDictionary:
		if utilityNode(j, n, "DropDictionary") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Names, anchor)
			j.flag(n.IfExists)
			j.number(uint64(n.Mode))
		}
	case *parser.ForeignDDL:
		if utilityNode(j, n, "ForeignDDL") {
			j.utilityPosition(n.Pos, anchor)
			j.text(n.Action)
			j.text(n.Kind)
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Names, anchor)
			j.flag(n.IfExists)
			j.flag(n.IfNotExists)
			j.number(uint64(n.Mode))
			utilitySlice(j, n.Support, anchor)
			utilitySlice(j, n.Options, anchor)
			j.utilitySyntax(&n.Server, anchor)
			j.utilitySyntax(&n.Role, anchor)
			if n.ServerType == nil {
				j.number(0)
			} else {
				j.number(1)
				j.text(*n.ServerType)
			}
			if n.Version == nil {
				j.number(0)
			} else {
				j.number(1)
				j.text(*n.Version)
			}
			if n.Action == "alter" && n.Kind == "server" {
				j.flag(n.VersionSet)
			}
			j.utilitySyntax(&n.NewName, anchor)
			j.utilitySyntax(n.Owner, anchor)
			j.utilitySyntax(n.Table, anchor)
			j.utilityColumnOptions(n.Table, n.ColumnOptions, anchor)
			utilitySlice(j, n.TableActions, anchor)
			j.utilitySyntax(n.Inner, anchor)
			j.utilitySyntax(&n.RemoteSchema, anchor)
			j.utilitySyntax(&n.LocalSchema, anchor)
			utilitySlice(j, n.ImportFilter, anchor)
			j.flag(n.ImportExcept)
		}
	case *parser.Publication:
		if utilityNode(j, n, "Publication") {
			j.utilityPosition(n.Pos, anchor)
			j.text(string(n.Action))
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Target, anchor)
			utilitySlice(j, n.Names, anchor)
			j.flag(n.OwnerIdentity)
			j.flag(n.AllTables)
			utilitySlice(j, n.Members, anchor)
			utilitySlice(j, n.Options, anchor)
			j.flag(n.IfExists)
			j.number(uint64(n.Mode))
		}
	case *parser.CreateStatistics:
		if utilityNode(j, n, "CreateStatistics") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Relation, anchor)
			utilitySlice(j, n.Elements, anchor)
			utilitySlice(j, n.Kinds, anchor)
			j.flag(n.IfNotExists)
		}
	case *parser.DropStatistics:
		if utilityNode(j, n, "DropStatistics") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Names, anchor)
			j.flag(n.IfExists)
			j.number(uint64(n.Mode))
		}
	case *parser.AlterStatisticsTarget:
		if utilityNode(j, n, "AlterStatisticsTarget") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.number(uint64(n.Target))
			j.flag(n.IfExists)
		}
	case *parser.AlterStatisticsRename:
		if utilityNode(j, n, "AlterStatisticsRename") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.NewName, anchor)
		}
	case *parser.AlterStatisticsSchema:
		if utilityNode(j, n, "AlterStatisticsSchema") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Schema, anchor)
		}
	case *parser.Subscription:
		if utilityNode(j, n, "Subscription") {
			j.utilityPosition(n.Pos, anchor)
			j.text(n.Action)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Target, anchor)
			j.flag(n.OwnerIdentity)
			j.text(n.Connection)
			utilitySlice(j, n.Publications, anchor)
			utilitySlice(j, n.Options, anchor)
			j.flag(n.IfExists)
			j.number(uint64(n.Mode))
		}
	case *parser.CreateTemplate:
		if utilityNode(j, n, "CreateTemplate") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Options, anchor)
		}
	case *parser.AlterTemplate:
		if utilityNode(j, n, "AlterTemplate") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.text(string(n.Action))
			j.utilitySyntax(&n.Target, anchor)
		}
	case *parser.DropTemplate:
		if utilityNode(j, n, "DropTemplate") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Names, anchor)
			j.flag(n.IfExists)
			j.number(uint64(n.Mode))
		}
	case *parser.CreateConfiguration:
		if utilityNode(j, n, "CreateConfiguration") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Options, anchor)
		}
	case *parser.AlterConfiguration:
		if utilityNode(j, n, "AlterConfiguration") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.text(string(n.Action))
			j.number(uint64(n.MappingAction))
			utilitySlice(j, n.Tokens, anchor)
			utilitySlice(j, n.Dictionaries, anchor)
			j.utilitySyntax(&n.OldDictionary, anchor)
			j.flag(n.IfExists)
			j.utilitySyntax(&n.Target, anchor)
			j.flag(n.OwnerIdentity)
		}
	case *parser.DropConfiguration:
		if utilityNode(j, n, "DropConfiguration") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Names, anchor)
			j.flag(n.IfExists)
			j.number(uint64(n.Mode))
		}
	case *parser.CreateParser:
		if utilityNode(j, n, "CreateParser") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Options, anchor)
		}
	case *parser.AlterParser:
		if utilityNode(j, n, "AlterParser") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.text(string(n.Action))
			j.utilitySyntax(&n.Target, anchor)
		}
	case *parser.DropParser:
		if utilityNode(j, n, "DropParser") {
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
