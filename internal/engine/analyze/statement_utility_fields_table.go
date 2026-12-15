package analyze

import "stuntgres/internal/parser"

// utilityTableStatementFields projects tables, partitions, sequences and
// indexes.
func (j *StatementJumble) utilityTableStatementFields(node any, anchor *int) bool {
	switch n := node.(type) {
	case *parser.AlterTableOf:
		if utilityNode(j, n, "AlterTableOf") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(n.Type, anchor)
			j.flag(n.Only)
		}
	case *parser.CreateTable:
		if utilityNode(j, n, "CreateTable") {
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
			utilitySlice(j, n.Options, anchor)
		}
	case *parser.AlterTableAttachPartition:
		if utilityNode(j, n, "AlterTableAttachPartition") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Partition, anchor)
			j.utilitySyntax(&n.Bound, anchor)
			j.flag(n.IfExists)
			j.flag(n.Only)
		}
	case *parser.AlterTableDetachPartition:
		if utilityNode(j, n, "AlterTableDetachPartition") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Partition, anchor)
			j.flag(n.IfExists)
			j.flag(n.Only)
			j.number(uint64(n.Mode))
		}
	case *parser.CreateQueryTable:
		if utilityNode(j, n, "CreateQueryTable") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Columns, anchor)
			j.utilitySyntax(n.Query, anchor)
			j.number(uint64(n.Form))
			j.flag(n.IfNotExists)
			j.flag(n.NoData)
		}
	case *parser.CreateIndex:
		if utilityNode(j, n, "CreateIndex") {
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
		}
	case *parser.CreateSequence:
		if utilityNode(j, n, "CreateSequence") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Options, anchor)
			j.text(string(n.Persistence))
			j.flag(n.IfNotExists)
		}
	case *parser.AlterSequence:
		if utilityNode(j, n, "AlterSequence") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Options, anchor)
			j.text(string(n.Action))
			j.utilitySyntax(&n.Target, anchor)
			j.flag(n.OwnerIdentity)
			j.flag(n.IfExists)
		}
	case *parser.DropSequence:
		if utilityNode(j, n, "DropSequence") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Names, anchor)
			j.flag(n.IfExists)
			j.number(uint64(n.Mode))
		}
	case *parser.DropTable:
		if utilityNode(j, n, "DropTable") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Names, anchor)
			j.flag(n.IfExists)
			j.number(uint64(n.Mode))
		}
	case *parser.AlterTableRenameColumn:
		if utilityNode(j, n, "AlterTableRenameColumn") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Column, anchor)
			j.utilitySyntax(&n.NewName, anchor)
			j.flag(n.IfExists)
			j.flag(n.Only)
		}
	case *parser.AlterTableRenameTable:
		if utilityNode(j, n, "AlterTableRenameTable") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.NewName, anchor)
			j.flag(n.IfExists)
		}
	case *parser.AlterTableSetSchema:
		if utilityNode(j, n, "AlterTableSetSchema") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Schema, anchor)
			j.flag(n.IfExists)
			j.flag(n.Only)
		}
	case *parser.AlterTable:
		if utilityNode(j, n, "AlterTable") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Actions, anchor)
			j.flag(n.Only)
			j.flag(n.IfExists)
			j.flag(n.Materialized)
		}
	case *parser.AlterTableAllInTablespace:
		if utilityNode(j, n, "AlterTableAllInTablespace") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Source, anchor)
			j.utilitySyntax(&n.Destination, anchor)
			utilitySlice(j, n.Owners, anchor)
			j.flag(n.Nowait)
			j.flag(n.Materialized)
		}
	case *parser.AlterTableDefault:
		if utilityNode(j, n, "AlterTableDefault") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Column, anchor)
			j.flag(n.Only)
			j.flag(n.IfExists)
			j.number(uint64(n.Action))
			j.utilitySyntax(n.Expression, anchor)
		}
	case *parser.AlterTableRenameConstraint:
		if utilityNode(j, n, "AlterTableRenameConstraint") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Constraint, anchor)
			j.utilitySyntax(&n.NewName, anchor)
			j.flag(n.Only)
			j.flag(n.IfExists)
		}
	case *parser.DropIndex:
		if utilityNode(j, n, "DropIndex") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Names, anchor)
			j.flag(n.IfExists)
			j.number(uint64(n.Mode))
			j.flag(n.Concurrent.Character > 0)
		}
	case *parser.AlterIndex:
		if utilityNode(j, n, "AlterIndex") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.flag(n.IfExists)
			j.text(string(n.Action))
			j.utilitySyntax(&n.Target, anchor)
			j.utilitySyntax(&n.Partition, anchor)
			utilitySlice(j, n.Options, anchor)
		}
	case *parser.Reindex:
		if utilityNode(j, n, "Reindex") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Kind, anchor)
			utilitySlice(j, n.Options, anchor)
			j.flag(n.Concurrent.Character > 0)
		}
	default:
		return false
	}
	return true
}
