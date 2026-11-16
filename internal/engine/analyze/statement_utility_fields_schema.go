package analyze

import "stuntgres/internal/parser"

// utilitySchemaStatementFields projects schemas, extensions, foreign objects,
// publications, subscriptions, extended statistics and text search objects.
func (j *StatementJumble) utilitySchemaStatementFields(node any, anchor *int) bool {
	switch n := node.(type) {
	case *parser.CreateExtension:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreateExtension")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.flag(n.IfNotExists)
		utilitySlice(j, n.Options, anchor)
	case *parser.DropExtension:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DropExtension")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Names, anchor)
		j.flag(n.IfExists)
		j.number(uint64(n.Mode))
	case *parser.AlterExtensionUpdate:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterExtensionUpdate")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		utilitySlice(j, n.Options, anchor)
	case *parser.AlterExtension:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterExtension")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.text(string(n.Action))
		j.utilitySyntax(&n.Schema, anchor)
		j.utilitySyntax(&n.Member, anchor)
	case *parser.CreateSchema:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreateSchema")
		j.utilityPosition(n.Pos, anchor)
		j.text(n.Name)
		j.text(n.Authorization)
		j.flag(n.AuthorizationIdentity)
		j.flag(n.IfNotExists)
		utilitySlice(j, n.Tables, anchor)
	case *parser.AlterSchema:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterSchema")
		j.utilityPosition(n.Pos, anchor)
		j.text(n.Name)
		j.text(n.NewName)
		j.text(n.Owner)
		j.flag(n.OwnerIdentity)
	case *parser.DropSchema:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DropSchema")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Names, anchor)
		j.flag(n.IfExists)
		j.flag(n.Cascade)
	case *parser.CreateDictionary:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreateDictionary")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		utilitySlice(j, n.Options, anchor)
	case *parser.AlterDictionary:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterDictionary")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		utilitySlice(j, n.Options, anchor)
		j.text(string(n.Action))
		j.utilitySyntax(&n.Target, anchor)
		j.flag(n.OwnerIdentity)
	case *parser.DropDictionary:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DropDictionary")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Names, anchor)
		j.flag(n.IfExists)
		j.number(uint64(n.Mode))
	case *parser.ForeignDDL:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("ForeignDDL")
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
	case *parser.Publication:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Publication")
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
	case *parser.CreateStatistics:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreateStatistics")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Relation, anchor)
		utilitySlice(j, n.Elements, anchor)
		utilitySlice(j, n.Kinds, anchor)
		j.flag(n.IfNotExists)
	case *parser.DropStatistics:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DropStatistics")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Names, anchor)
		j.flag(n.IfExists)
		j.number(uint64(n.Mode))
	case *parser.AlterStatisticsTarget:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterStatisticsTarget")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.number(uint64(n.Target))
		j.flag(n.IfExists)
	case *parser.AlterStatisticsRename:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterStatisticsRename")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.NewName, anchor)
	case *parser.AlterStatisticsSchema:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterStatisticsSchema")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Schema, anchor)
	case *parser.Subscription:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Subscription")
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
	case *parser.CreateTemplate:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreateTemplate")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		utilitySlice(j, n.Options, anchor)
	case *parser.AlterTemplate:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterTemplate")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.text(string(n.Action))
		j.utilitySyntax(&n.Target, anchor)
	case *parser.DropTemplate:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DropTemplate")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Names, anchor)
		j.flag(n.IfExists)
		j.number(uint64(n.Mode))
	case *parser.CreateConfiguration:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreateConfiguration")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		utilitySlice(j, n.Options, anchor)
	case *parser.AlterConfiguration:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterConfiguration")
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
	case *parser.DropConfiguration:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DropConfiguration")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Names, anchor)
		j.flag(n.IfExists)
		j.number(uint64(n.Mode))
	case *parser.CreateParser:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreateParser")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		utilitySlice(j, n.Options, anchor)
	case *parser.AlterParser:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterParser")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.text(string(n.Action))
		j.utilitySyntax(&n.Target, anchor)
	case *parser.DropParser:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DropParser")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Names, anchor)
		j.flag(n.IfExists)
		j.number(uint64(n.Mode))
	default:
		return false
	}
	return true
}
