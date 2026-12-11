package analyze

import "stuntgres/internal/parser"

// utilityTableSyntaxFields projects table definitions: columns, constraints,
// partitioning, index keys, sequence and view options and ALTER TABLE
// actions.
func (j *StatementJumble) utilityTableSyntaxFields(node any, anchor *int) bool {
	switch n := node.(type) {
	case *parser.Column:
		if utilityNode(j, n, "Column") {
			j.utilityPosition(n.Pos, anchor)
			j.text(n.Name)
			j.utilitySyntax(&n.TypeName, anchor)
			utilitySlice(j, n.Constraints, anchor)
			j.utilitySyntax(n.Collation, anchor)
		}
	case *parser.IdentityDefinition:
		if utilityNode(j, n, "IdentityDefinition") {
			j.utilityPosition(n.Pos, anchor)
			j.number(uint64(n.Mode))
			utilitySlice(j, n.Options, anchor)
		}
	case *parser.GenerationDefinition:
		if utilityNode(j, n, "GenerationDefinition") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(n.Expression, anchor)
			j.number(uint64(n.Mode))
			j.text(string(n.Kind))
		}
	case *parser.ColumnConstraint:
		if utilityNode(j, n, "ColumnConstraint") {
			j.utilityPosition(n.Pos, anchor)
			j.flag(n.NotNull)
			j.utilitySyntax(n.Default, anchor)
			j.utilitySyntax(n.Check, anchor)
			j.utilitySyntax(n.Unique, anchor)
			j.utilitySyntax(n.ForeignKey, anchor)
			j.utilitySyntax(n.Identity, anchor)
			j.utilitySyntax(n.Generation, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.flag(n.NotEnforced)
			j.flag(n.Deferrable)
			j.flag(n.InitiallyDeferred)
		}
	case *parser.NotNullConstraint:
		if utilityNode(j, n, "NotNullConstraint") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Column, anchor)
			j.utilitySyntax(&n.Name, anchor)
		}
	case *parser.CheckConstraint:
		if utilityNode(j, n, "CheckConstraint") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(n.Expression, anchor)
			j.flag(n.NoInherit)
			j.flag(n.NotValid)
			j.flag(n.NotEnforced)
		}
	case *parser.UniqueConstraint:
		if utilityNode(j, n, "UniqueConstraint") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Columns, anchor)
			j.flag(n.Primary)
			j.flag(n.WithoutOverlaps)
			j.flag(n.NullsNotDistinct)
			j.flag(n.Deferrable)
			j.flag(n.InitiallyDeferred)
		}
	case *parser.ForeignKeyConstraint:
		if utilityNode(j, n, "ForeignKeyConstraint") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Columns, anchor)
			j.flag(n.Period)
			j.utilitySyntax(&n.Target, anchor)
			utilitySlice(j, n.Referenced, anchor)
			j.flag(n.ReferencedPeriod)
			j.flag(n.Full)
			j.flag(n.NotValid)
			j.flag(n.NotEnforced)
			j.flag(n.Deferrable)
			j.flag(n.InitiallyDeferred)
			j.number(uint64(n.UpdateAction))
			j.number(uint64(n.DeleteAction))
			utilitySlice(j, n.DeleteColumns, anchor)
		}
	case *parser.PartitionKey:
		if utilityNode(j, n, "PartitionKey") {
			j.utilityPosition(n.Pos, anchor)
			j.number(uint64(n.Strategy))
			utilitySlice(j, n.Keys, anchor)
		}
	case *parser.PartitionDatum:
		if utilityNode(j, n, "PartitionDatum") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(n.Expression, anchor)
			j.number(uint64(n.Kind))
		}
	case *parser.PartitionBound:
		if utilityNode(j, n, "PartitionBound") {
			j.utilityPosition(n.Pos, anchor)
			j.number(uint64(n.Strategy))
			j.number(uint64(n.Modulus))
			j.number(uint64(n.Remainder))
			j.flag(n.Default)
			utilitySlice(j, n.Lower, anchor)
			utilitySlice(j, n.Upper, anchor)
			utilitySlice(j, n.Values, anchor)
		}
	case *parser.PartitionParent:
		if utilityNode(j, n, "PartitionParent") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Bound, anchor)
		}
	case *parser.IndexKey:
		if utilityNode(j, n, "IndexKey") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Column, anchor)
			j.utilitySyntax(n.Expression, anchor)
			j.utilitySyntax(n.Collation, anchor)
			j.utilitySyntax(n.Opclass, anchor)
			utilitySlice(j, n.Options, anchor)
			j.flag(n.Desc)
			j.flag(n.DirectionExplicit)
			j.number(uint64(n.Nulls))
		}
	case *parser.IndexOption:
		if utilityNode(j, n, "IndexOption") {
			j.utilitySyntax(&n.Name, anchor)
			j.text(n.Namespace)
			j.utilitySyntax(&n.Value, anchor)
			j.flag(n.HasValue)
		}
	case *parser.ViewOption:
		if utilityNode(j, n, "ViewOption") {
			j.utilitySyntax(&n.Name, anchor)
			j.text(n.Value)
			j.flag(n.HasValue)
		}
	case *parser.SequenceOption:
		if utilityNode(j, n, "SequenceOption") {
			j.utilityPosition(n.Pos, anchor)
			j.text(n.Name)
			j.number(uint64(n.Value))
			j.utilitySyntax(&n.Type, anchor)
			j.utilitySyntax(&n.Owned, anchor)
		}
	case *parser.TableElement:
		if utilityNode(j, n, "TableElement") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(n.Column, anchor)
			j.utilitySyntax(n.Like, anchor)
			j.utilitySyntax(n.NotNull, anchor)
			j.utilitySyntax(n.Check, anchor)
			j.utilitySyntax(n.Unique, anchor)
			j.utilitySyntax(n.ForeignKey, anchor)
			j.utilitySyntax(n.Exclusion, anchor)
		}
	case *parser.TableLike:
		if utilityNode(j, n, "TableLike") {
			j.utilitySyntax(&n.Name, anchor)
			j.utilityLikeOptions(n.Options)
		}
	case *parser.LikeOption:
		if utilityNode(j, n, "LikeOption") {
			j.utilityPosition(n.Pos, anchor)
			j.text(n.Name)
			j.flag(n.Including)
		}
	case *parser.AlterTableAction:
		if utilityNode(j, n, "AlterTableAction") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Column, anchor)
			j.utilitySyntax(&n.Constraint, anchor)
			j.utilitySyntax(&n.Rule, anchor)
			j.utilitySyntax(&n.Trigger, anchor)
			j.number(uint64(n.TriggerSelector))
			j.utilitySyntax(&n.Tablespace, anchor)
			j.utilitySyntax(&n.Property, anchor)
			j.utilitySyntax(&n.Method, anchor)
			j.utilitySyntax(&n.ClusterIndex, anchor)
			j.flag(n.MethodDefault)
			j.utilitySyntax(&n.Parent, anchor)
			j.number(uint64(n.Action))
			j.number(uint64(n.ReplicaIdentity))
			j.utilitySyntax(&n.ReplicaIndex, anchor)
			j.number(uint64(n.StatisticsTarget))
			j.flag(n.IfExists)
			j.flag(n.IfNotExists)
			j.utilitySyntax(n.Definition, anchor)
			j.number(uint64(n.Mode))
			j.utilitySyntax(n.Identity, anchor)
			j.utilitySyntax(&n.TypeName, anchor)
			j.utilitySyntax(n.Collation, anchor)
			j.utilitySyntax(n.Using, anchor)
			j.utilitySyntax(n.Expression, anchor)
			j.utilitySyntax(n.Exclusion, anchor)
			j.utilitySyntax(n.UsingIndex, anchor)
			j.utilitySyntax(n.Generation, anchor)
			j.utilitySyntax(n.Check, anchor)
			j.utilitySyntax(n.Unique, anchor)
			j.utilitySyntax(n.ForeignKey, anchor)
			utilitySlice(j, n.Options, anchor)
			j.flag(n.NotValid)
			j.flag(n.NotEnforced)
			j.flag(n.NoInherit)
			j.flag(n.Deferrable)
			j.flag(n.InitiallyDeferred)
			j.flag(n.InheritabilitySet)
			j.flag(n.DeferrabilitySet)
			j.flag(n.InitiallySet)
			j.flag(n.EnforcementSet)
		}
	case *parser.UsingIndexConstraint:
		if utilityNode(j, n, "UsingIndexConstraint") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Index, anchor)
			j.flag(n.Primary)
			j.flag(n.Deferrable)
			j.flag(n.InitiallyDeferred)
		}
	case *parser.ExclusionConstraint:
		if utilityNode(j, n, "ExclusionConstraint") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Index, anchor)
			utilitySlice(j, n.Operators, anchor)
			j.flag(n.Deferrable)
			j.flag(n.InitiallyDeferred)
		}
	default:
		return false
	}
	return true
}
