package engine

import (
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/indexcmds"
	"stuntgres/internal/engine/partitioncmds"
	"stuntgres/internal/engine/rolecmds"
	"stuntgres/internal/engine/schemacmds"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/tablecmds"
	"stuntgres/internal/engine/typecmds"
	"stuntgres/internal/engine/viewcmds"
	"stuntgres/internal/parser"
)

// familyStatements is the composition's Statements: the family cases of both
// dispatch switches, with identical schema handlers grouped together.
type familyStatements struct{}

var _ core.Statements = familyStatements{}

func (familyStatements) Execute(e *core.Engine, scope *core.StatementScope, stmt parser.Statement, count int) (core.Result, bool, error) {
	op := scope.Op
	switch stmt.(type) {
	case *parser.CreateTrigger, *parser.AlterTrigger, *parser.DropTrigger:
		return dispatched(viewcmds.ExecuteTrigger(e, scope, stmt, count))
	case *parser.CreateFunction, *parser.CreateAggregate:
		return dispatched(schemacmds.ExecuteSQLRoutineDDL(e, scope, stmt, count))
	case *parser.Subscription,
		*parser.Publication,
		*parser.CreateTemplate,
		*parser.AlterTemplate,
		*parser.DropTemplate,
		*parser.CreateEventTrigger,
		*parser.AlterEventTrigger,
		*parser.DropEventTrigger,
		*parser.CreateDictionary,
		*parser.AlterDictionary,
		*parser.DropDictionary,
		*parser.CreateParser,
		*parser.AlterParser,
		*parser.DropParser,
		*parser.CreateConfiguration,
		*parser.AlterConfiguration,
		*parser.DropConfiguration,
		*parser.CreateStatistics,
		*parser.DropStatistics,
		*parser.AlterStatisticsTarget,
		*parser.AlterStatisticsRename,
		*parser.AlterStatisticsSchema,
		*parser.CreateSchema,
		*parser.CreateLanguage,
		*parser.AlterLanguage,
		*parser.DropLanguage,
		*parser.AlterSchema,
		*parser.DropSchema,
		*parser.CreateComposite,
		*parser.AlterType,
		*parser.DropType,
		*parser.CreateDomain,
		*parser.DropDomain,
		*parser.CreateCollation,
		*parser.AlterCollation,
		*parser.DropCollation,
		*parser.CreateConversion,
		*parser.AlterConversion,
		*parser.DropConversion,
		*parser.CreateAccessMethod,
		*parser.DropAccessMethod,
		*parser.CreateTransform,
		*parser.DropTransform,
		*parser.CreateCast,
		*parser.DropCast,
		*parser.CreateOperator,
		*parser.AlterOperator,
		*parser.DropOperator,
		*parser.DropRoutine,
		*parser.AlterRoutine,
		*parser.CreateOperatorFamily,
		*parser.AlterOperatorFamily,
		*parser.DropOperatorFamily,
		*parser.CreateOperatorClass,
		*parser.AlterOperatorClass,
		*parser.DropOperatorClass:
		result, err := schemacmds.ExecuteSchema(e, scope, op, stmt, count, scope.Input)
		return completed(scope, result, err)
	case *parser.ForeignDDL:
		result, err := schemacmds.ExecuteForeignDDL(e, scope, stmt.(*parser.ForeignDDL), count)
		return completed(scope, result, err)
	case *parser.CreateDatabaseStmt:
		return dispatched(rolecmds.ExecuteCreateDatabase(e, scope, stmt.(*parser.CreateDatabaseStmt), count))
	case *parser.DropDatabaseStmt:
		return dispatched(rolecmds.ExecuteDropDatabase(e, scope, stmt.(*parser.DropDatabaseStmt), count))
	case *parser.AlterDatabaseStmt:
		return dispatched(rolecmds.ExecuteAlterDatabase(e, scope, stmt.(*parser.AlterDatabaseStmt), count))
	case *parser.CreateTablespace:
		return dispatched(schemacmds.ExecuteCreateTablespace(e, op, stmt.(*parser.CreateTablespace), count))
	case *parser.AlterTablespaceRename:
		return dispatched(schemacmds.ExecuteRenameTablespace(e, scope, stmt.(*parser.AlterTablespaceRename), count))
	case *parser.DropTablespace:
		return dispatched(schemacmds.ExecuteDropTablespace(e, scope, stmt.(*parser.DropTablespace), count))
	case *parser.Load:
		return dispatched(schemacmds.ExecuteLoad(e, op, stmt.(*parser.Load), count))
	case *parser.SecurityLabel:
		return dispatched(schemacmds.ExecuteSecurityLabel(e, op, stmt.(*parser.SecurityLabel), count))
	case *parser.Checkpoint:
		return dispatched(schemacmds.ExecuteCheckpoint(e, op, stmt.(*parser.Checkpoint), count))
	case *parser.Vacuum:
		return dispatched(tablecmds.ExecuteVacuum(e, scope, stmt.(*parser.Vacuum), count))
	case *parser.Cluster:
		return dispatched(tablecmds.ExecuteCluster(e, scope, stmt.(*parser.Cluster), count))
	case *parser.Analyze:
		return dispatched(tablecmds.ExecuteAnalyze(e, scope, stmt.(*parser.Analyze), count))
	case *parser.CreateExtension:
		return dispatched(schemacmds.ExecuteExtension(e, scope, stmt.(*parser.CreateExtension), count))
	case *parser.DropExtension:
		return dispatched(schemacmds.ExecuteDropExtension(e, scope, stmt.(*parser.DropExtension), count))
	case *parser.AlterExtensionUpdate:
		return dispatched(schemacmds.ExecuteExtensionUpdate(e, scope, stmt.(*parser.AlterExtensionUpdate), count))
	case *parser.AlterExtension:
		return dispatched(schemacmds.ExecuteExtensionAlter(e, scope, stmt.(*parser.AlterExtension), count))
	case *parser.CreateRule, *parser.AlterRule, *parser.DropRule:
		return dispatched(viewcmds.ExecuteRule(e, scope, stmt, count))
	case *parser.CreatePolicy, *parser.AlterPolicy, *parser.DropPolicy:
		return dispatched(viewcmds.ExecutePolicy(e, scope, stmt, count))
	case *parser.CreateIndex:
		return dispatched(indexcmds.ExecuteCreateIndex(e, scope, stmt.(*parser.CreateIndex), count))
	case *parser.DropIndex, *parser.AlterIndex, *parser.Reindex:
		return dispatched(indexcmds.ExecuteIndexMaintenance(e, scope, stmt, count))
	case *parser.CreateView:
		return dispatched(viewcmds.ExecuteCreateView(e, scope, stmt.(*parser.CreateView), count))
	case *parser.AlterOwner:
		return dispatched(rolecmds.ExecuteOwnership(e, scope, stmt.(*parser.AlterOwner), count))
	case *parser.ReassignOwned, *parser.DropOwned:
		return dispatched(rolecmds.ExecuteOwned(e, scope, stmt, count))
	case *parser.AlterView:
		if owner := stmt.(*parser.AlterView); owner.Action == parser.AlterViewActionOwner {
			kind := "view"
			if owner.Materialized {
				kind = "materialized view"
			}
			return dispatched(core.ExecuteRelationOwnership(e, scope, owner.Name, owner.Target.Text, owner.OwnerIdentity, kind, owner.IfExists, count))
		}
		return dispatched(viewcmds.ExecuteAlterView(e, scope, stmt.(*parser.AlterView), count))
	case *parser.DropView:
		return dispatched(viewcmds.ExecuteDropView(e, scope, stmt.(*parser.DropView), count))
	case *parser.CreateSequence, *parser.AlterSequence, *parser.DropSequence:
		return dispatched(tablecmds.ExecuteSequenceDDL(e, scope, stmt, count))
	case *parser.CreateRange, *parser.CreateEnum, *parser.AlterEnum:
		return dispatched(typecmds.ExecuteEnumDDL(e, scope, stmt, count))
	case *parser.AlterDomain:
		domain := stmt.(*parser.AlterDomain)
		var result core.Result
		var err error
		if domain.Action == parser.DomainRename || domain.Action == parser.DomainSetSchema {
			result, err = schemacmds.ExecuteSchema(e, scope, op, stmt, count, scope.Input)
		} else {
			result, err = typecmds.ExecuteAlterDomain(e, scope, domain, count)
		}
		return completed(scope, result, err)
	case *parser.AlterComposite:
		return dispatched(typecmds.ExecuteAlterComposite(e, scope, op, stmt.(*parser.AlterComposite), count))
	case *parser.Comment:
		if c := stmt.(*parser.Comment); c.Kind == parser.CommentSequence {
			return dispatched(tablecmds.ExecuteSequenceComment(e, scope, c, count))
		}
		result, err := schemacmds.ExecuteComment(e, scope, stmt.(*parser.Comment), count)
		return completed(scope, result, err)
	case *parser.RenameRole:
		result, err := rolecmds.ExecuteRoleRename(e, scope, stmt.(*parser.RenameRole), count)
		return completed(scope, result, err)
	case *parser.AlterRoleSettings:
		result, err := rolecmds.ExecuteRoleSettings(e, scope, stmt.(*parser.AlterRoleSettings), count)
		return completed(scope, result, err)
	case *parser.AlterDatabaseSettings:
		result, err := rolecmds.ExecuteDatabaseSettings(e, scope, stmt.(*parser.AlterDatabaseSettings), count)
		return completed(scope, result, err)
	case *parser.CreateRole, *parser.AlterRole:
		result, err := rolecmds.ExecuteRoleAttributes(e, scope, stmt, count)
		return completed(scope, result, err)
	case *parser.ObjectGrant:
		grant := stmt.(*parser.ObjectGrant)
		if session.ForeignGrantKind(grant.Kind) {
			return dispatched(schemacmds.ExecuteForeignGrant(e, scope, grant, count))
		}
		if grant.Kind == parser.ObjectGrantKindDatabase {
			return dispatched(rolecmds.ExecuteDatabaseGrant(e, scope, grant, count))
		}
		return dispatched(rolecmds.ExecuteObjectGrant(e, scope, grant, count))
	case *parser.AlterDefaultPrivileges:
		return dispatched(rolecmds.ExecuteDefaultPrivileges(e, scope, stmt.(*parser.AlterDefaultPrivileges), count))
	case *parser.DropRole, *parser.SessionAuthorization, *parser.RoleSelection, *parser.RoleMembership:
		if drop, ok := stmt.(*parser.DropRole); ok && count == 0 {
			names, err := rolecmds.AcquireRoleRetirementLocks(scope, drop)
			if err != nil {
				return core.Result{}, true, err
			}
			execution := *drop
			execution.Names = names
			stmt = &execution
		}
		result, err := rolecmds.ExecuteRole(e, op, stmt, count, !scope.Owner.InBlock())
		return completed(scope, result, err)
	}
	return core.Result{}, false, nil
}

func (familyStatements) ExecuteLocked(
	e *core.Engine,
	scope *core.StatementScope,
	auth core.AuthorizationView,
	stmt parser.Statement,
	count int,
) (core.Result, bool, error) {
	op := scope.Op
	switch s := stmt.(type) {
	case *parser.AlterTable:
		return dispatched(schemacmds.AlterTableColumnOptionsAndUnlock(e, scope, auth, s, count))
	case *parser.AlterTableDefault:
		return dispatched(tablecmds.AlterDefaultAndUnlock(e, scope, op, auth, s, count))
	case *parser.AlterTableAllInTablespace:
		return dispatched(schemacmds.AlterAllTablespaceAndUnlock(e, scope, auth, s, count))
	case *parser.RefreshMaterializedView:
		return dispatched(viewcmds.RefreshMaterializedAndUnlock(e, scope, auth, s, count))
	case *parser.AlterTableOf:
		return dispatched(typecmds.AlterTableOfAndUnlock(e, scope, op, auth, s, count))
	case *parser.AlterTableAttachPartition:
		return dispatched(partitioncmds.AttachPartitionAndUnlock(e, scope, op, auth, s, count))
	case *parser.AlterTableDetachPartition:
		return dispatched(partitioncmds.DetachPartitionAndUnlock(e, scope, op, auth, s, count))
	case *parser.AlterTableRenameConstraint:
		return dispatched(tablecmds.RenameConstraintAndUnlock(e, scope, op, auth, s, count))
	case *parser.AlterTableSetSchema:
		return dispatched(tablecmds.AlterSchemaAndUnlock(e, scope, op, auth, s, count))
	case *parser.AlterTableRenameColumn:
		return dispatched(tablecmds.RenameRelationAndUnlock(e, scope, op, auth, tablecmds.RenameRelationAndUnlockInput{
			Name:             s.Name,
			Column:           s.Column.Text,
			Destination:      s.NewName.Text,
			IfExists:         s.IfExists,
			ColumnRename:     true,
			AllowIndexColumn: false,
			Only:             s.Only,
			Count:            count,
		}))
	case *parser.AlterTableRenameTable:
		return dispatched(tablecmds.RenameRelationAndUnlock(e, scope, op, auth, tablecmds.RenameRelationAndUnlockInput{
			Name:             s.Name,
			Column:           "",
			Destination:      s.NewName.Text,
			IfExists:         s.IfExists,
			ColumnRename:     false,
			AllowIndexColumn: false,
			Only:             false,
			Count:            count,
		}))
	case *parser.DropTable:
		return dispatched(tablecmds.DropTableAndUnlock(e, scope, op, auth, s, count))
	case *parser.CreateTable:
		return dispatched(tablecmds.CreateTableAndUnlock(e, scope, op, auth, s, count))
	}
	return core.Result{}, false, nil
}

// dispatched reports a statement as handled with its handler's outcome.
func dispatched(result core.Result, err error) (core.Result, bool, error) {
	return result, true, err
}

// completed marks a successful utility as complete and reports it handled.
func completed(scope *core.StatementScope, result core.Result, err error) (core.Result, bool, error) {
	if err == nil {
		scope.CompleteUtility()
	}
	return result, true, err
}
