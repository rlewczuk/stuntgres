package analyze

import "stuntgres/internal/parser"

// utilityTableStatementFields projects tables, partitions, sequences and
// indexes.
func (j *StatementJumble) utilityTableStatementFields(node any, anchor *int) bool {
	switch n := node.(type) {
	case *parser.AlterTableOf:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterTableOf")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(n.Type, anchor)
		j.flag(n.Only)
	case *parser.CreateTable:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreateTable")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		utilitySlice(j, n.Elements, anchor)
		j.utilitySyntax(n.OfType, anchor)
		utilitySlice(j, n.Parents, anchor)
		j.flag(n.IfNotExists)
		j.text(string(n.Persistence))
		j.number(uint64(n.OnCommit))
		j.utilitySyntax(n.PartitionBy, anchor)
		j.utilitySyntax(n.PartitionOf, anchor)
	case *parser.AlterTableAttachPartition:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterTableAttachPartition")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Partition, anchor)
		j.utilitySyntax(&n.Bound, anchor)
		j.flag(n.IfExists)
		j.flag(n.Only)
	case *parser.AlterTableDetachPartition:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterTableDetachPartition")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Partition, anchor)
		j.flag(n.IfExists)
		j.flag(n.Only)
		j.number(uint64(n.Mode))
	case *parser.CreateQueryTable:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreateQueryTable")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		utilitySlice(j, n.Columns, anchor)
		j.utilitySyntax(n.Query, anchor)
		j.number(uint64(n.Form))
		j.flag(n.IfNotExists)
		j.flag(n.NoData)
	case *parser.CreateIndex:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreateIndex")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Table, anchor)
		j.flag(n.Only)
		j.text(n.Method)
		utilitySlice(j, n.Keys, anchor)
		utilitySlice(j, n.Include, anchor)
		j.utilitySyntax(n.Predicate, anchor)
		j.flag(n.IfNotExists)
		j.flag(n.Unique)
		j.flag(n.NullsNotDistinct)
		utilitySlice(j, n.Options, anchor)
		j.flag(n.Concurrent.Character > 0)
	case *parser.CreateSequence:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("CreateSequence")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		utilitySlice(j, n.Options, anchor)
		j.text(string(n.Persistence))
		j.flag(n.IfNotExists)
	case *parser.AlterSequence:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterSequence")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		utilitySlice(j, n.Options, anchor)
		j.text(string(n.Action))
		j.utilitySyntax(&n.Target, anchor)
		j.flag(n.OwnerIdentity)
		j.flag(n.IfExists)
	case *parser.DropSequence:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DropSequence")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Names, anchor)
		j.flag(n.IfExists)
		j.number(uint64(n.Mode))
	case *parser.DropTable:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DropTable")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Names, anchor)
		j.flag(n.IfExists)
		j.number(uint64(n.Mode))
	case *parser.AlterTableRenameColumn:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterTableRenameColumn")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Column, anchor)
		j.utilitySyntax(&n.NewName, anchor)
		j.flag(n.IfExists)
		j.flag(n.Only)
	case *parser.AlterTableRenameTable:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterTableRenameTable")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.NewName, anchor)
		j.flag(n.IfExists)
	case *parser.AlterTableSetSchema:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterTableSetSchema")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Schema, anchor)
		j.flag(n.IfExists)
		j.flag(n.Only)
	case *parser.AlterTable:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterTable")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		utilitySlice(j, n.Actions, anchor)
		j.flag(n.Only)
		j.flag(n.IfExists)
		j.flag(n.Materialized)
	case *parser.AlterTableAllInTablespace:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterTableAllInTablespace")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Source, anchor)
		j.utilitySyntax(&n.Destination, anchor)
		utilitySlice(j, n.Owners, anchor)
		j.flag(n.Nowait)
		j.flag(n.Materialized)
	case *parser.AlterTableDefault:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterTableDefault")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Column, anchor)
		j.flag(n.Only)
		j.flag(n.IfExists)
		j.number(uint64(n.Action))
		j.utilitySyntax(n.Expression, anchor)
	case *parser.AlterTableRenameConstraint:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterTableRenameConstraint")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Constraint, anchor)
		j.utilitySyntax(&n.NewName, anchor)
		j.flag(n.Only)
		j.flag(n.IfExists)
	case *parser.DropIndex:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("DropIndex")
		j.utilityPosition(n.Pos, anchor)
		utilitySlice(j, n.Names, anchor)
		j.flag(n.IfExists)
		j.number(uint64(n.Mode))
		j.flag(n.Concurrent.Character > 0)
	case *parser.AlterIndex:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("AlterIndex")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.flag(n.IfExists)
		j.text(string(n.Action))
		j.utilitySyntax(&n.Target, anchor)
		j.utilitySyntax(&n.Partition, anchor)
		utilitySlice(j, n.Options, anchor)
	case *parser.Reindex:
		if n == nil {
			j.number(0)
			return true
		}
		j.text("Reindex")
		j.utilityPosition(n.Pos, anchor)
		j.utilitySyntax(&n.Name, anchor)
		j.utilitySyntax(&n.Kind, anchor)
		utilitySlice(j, n.Options, anchor)
		j.flag(n.Concurrent.Character > 0)
	default:
		return false
	}
	return true
}
