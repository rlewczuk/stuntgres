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
	switch s := stmt.(type) {
	case *parser.CreateTrigger, *parser.AlterTrigger, *parser.DropTrigger:
		return dispatched(viewcmds.ExecuteTrigger(scope, stmt, count))
	case *parser.CreateFunction,
		*parser.CreateAggregate,
		*parser.Subscription,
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
		result, err := schemacmds.ExecuteSchema(scope, stmt, count, scope.Input)
		return completed(scope, result, err)
	case *parser.ForeignDDL:
		result, err := schemacmds.ExecuteForeignDDL(scope, s, count)
		return completed(scope, result, err)
	case *parser.CreateDatabaseStmt:
		return dispatched(rolecmds.ExecuteCreateDatabase(scope, s, count))
	case *parser.DropDatabaseStmt:
		return dispatched(rolecmds.ExecuteDropDatabase(scope, s, count))
	case *parser.AlterDatabaseStmt:
		return dispatched(rolecmds.ExecuteAlterDatabase(scope, s, count))
	case *parser.CreateTablespace:
		return dispatched(schemacmds.ExecuteCreateTablespace(e, op, s, count))
	case *parser.AlterTablespaceRename:
		return dispatched(schemacmds.ExecuteRenameTablespace(scope, s, count))
	case *parser.DropTablespace:
		return dispatched(schemacmds.ExecuteDropTablespace(scope, s, count))
	case *parser.Load:
		return dispatched(schemacmds.ExecuteLoad(e, op, s, count))
	case *parser.SecurityLabel:
		return dispatched(schemacmds.ExecuteSecurityLabel(e, op, s, count))
	case *parser.Checkpoint:
		return dispatched(schemacmds.ExecuteCheckpoint(e, op, s, count))
	case *parser.Vacuum:
		return dispatched(tablecmds.ExecuteVacuum(scope, s, count))
	case *parser.Cluster:
		return dispatched(tablecmds.ExecuteCluster(scope, s, count))
	case *parser.Analyze:
		return dispatched(tablecmds.ExecuteAnalyze(scope, s, count))
	case *parser.CreateExtension:
		return dispatched(schemacmds.ExecuteExtension(scope, s, count))
	case *parser.DropExtension:
		return dispatched(schemacmds.ExecuteDropExtension(scope, s, count))
	case *parser.AlterExtensionUpdate:
		return dispatched(schemacmds.ExecuteExtensionUpdate(scope, s, count))
	case *parser.AlterExtension:
		return dispatched(schemacmds.ExecuteExtensionAlter(scope, s, count))
	case *parser.CreateRule:
		return dispatched(viewcmds.ExecuteCreateRule(scope, s, count))
	case *parser.AlterRule, *parser.DropRule:
		return dispatched(viewcmds.ExecuteRule(scope, stmt, count))
	case *parser.CreatePolicy, *parser.AlterPolicy, *parser.DropPolicy:
		return dispatched(viewcmds.ExecutePolicy(scope, stmt, count))
	case *parser.CreateIndex:
		return dispatched(indexcmds.ExecuteCreateIndex(scope, s, count))
	case *parser.DropIndex, *parser.AlterIndex, *parser.Reindex:
		return dispatched(indexcmds.ExecuteIndexMaintenance(scope, stmt, count))
	case *parser.CreateView:
		return dispatched(viewcmds.ExecuteCreateView(scope, s, count))
	case *parser.AlterOwner:
		return dispatched(rolecmds.ExecuteOwnership(scope, s, count))
	case *parser.ReassignOwned, *parser.DropOwned:
		return dispatched(rolecmds.ExecuteOwned(scope, stmt, count))
	case *parser.AlterView:
		if s.Action == parser.AlterViewActionOwner {
			kind := "view"
			if s.Materialized {
				kind = "materialized view"
			}
			return dispatched(core.ExecuteRelationOwnership(e, scope, s.Name, s.Target.Text, s.OwnerIdentity, kind, s.IfExists, count))
		}
		return dispatched(viewcmds.ExecuteAlterView(scope, s, count))
	case *parser.DropView:
		return dispatched(viewcmds.ExecuteDropView(scope, s, count))
	case *parser.CreateSequence, *parser.AlterSequence, *parser.DropSequence:
		return dispatched(tablecmds.ExecuteSequenceDDL(scope, stmt, count))
	case *parser.CreateRange:
		return dispatched(typecmds.ExecuteCreateRange(scope, s, count))
	case *parser.CreateEnum:
		return dispatched(typecmds.ExecuteCreateEnum(scope, s, count))
	case *parser.AlterEnum:
		return dispatched(typecmds.ExecuteAlterEnum(scope, s, count))
	case *parser.AlterDomain:
		var result core.Result
		var err error
		if s.Action == parser.DomainRename || s.Action == parser.DomainSetSchema {
			result, err = schemacmds.ExecuteSchema(scope, stmt, count, scope.Input)
		} else {
			result, err = typecmds.ExecuteAlterDomain(scope, s, count)
		}
		return completed(scope, result, err)
	case *parser.AlterComposite:
		return dispatched(typecmds.ExecuteAlterComposite(scope, s, count))
	case *parser.Comment:
		if s.Kind == parser.CommentSequence {
			return dispatched(tablecmds.ExecuteSequenceComment(scope, s, count))
		}
		result, err := schemacmds.ExecuteComment(scope, s, count)
		return completed(scope, result, err)
	case *parser.RenameRole:
		result, err := rolecmds.ExecuteRoleRename(scope, s, count)
		return completed(scope, result, err)
	case *parser.AlterRoleSettings:
		result, err := rolecmds.ExecuteRoleSettings(scope, s, count)
		return completed(scope, result, err)
	case *parser.AlterDatabaseSettings:
		result, err := rolecmds.ExecuteDatabaseSettings(scope, s, count)
		return completed(scope, result, err)
	case *parser.CreateRole, *parser.AlterRole:
		result, err := rolecmds.ExecuteRoleAttributes(scope, stmt, count)
		return completed(scope, result, err)
	case *parser.ObjectGrant:
		if session.ForeignGrantKind(s.Kind) {
			return dispatched(schemacmds.ExecuteForeignGrant(scope, s, count))
		}
		if s.Kind == parser.ObjectGrantKindDatabase {
			return dispatched(rolecmds.ExecuteDatabaseGrant(scope, s, count))
		}
		return dispatched(rolecmds.ExecuteObjectGrant(scope, s, count))
	case *parser.AlterDefaultPrivileges:
		return dispatched(rolecmds.ExecuteDefaultPrivileges(scope, s, count))
	case *parser.DropRole:
		if count == 0 {
			names, err := rolecmds.AcquireRoleRetirementLocks(scope, s)
			if err != nil {
				return core.Result{}, true, err
			}
			execution := *s
			execution.Names = names
			s = &execution
		}
		result, err := rolecmds.ExecuteRole(e, op, s, count, !scope.Owner.InBlock())
		return completed(scope, result, err)
	case *parser.SessionAuthorization, *parser.RoleSelection, *parser.RoleMembership:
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
	switch s := stmt.(type) {
	case *parser.AlterTable:
		return dispatched(schemacmds.AlterTableColumnOptionsAndUnlock(scope, auth, s, count))
	case *parser.AlterTableDefault:
		return dispatched(tablecmds.AlterDefaultAndUnlock(scope, auth, s, count))
	case *parser.AlterTableAllInTablespace:
		return dispatched(schemacmds.AlterAllTablespaceAndUnlock(scope, auth, s, count))
	case *parser.RefreshMaterializedView:
		return dispatched(viewcmds.RefreshMaterializedAndUnlock(scope, auth, s, count))
	case *parser.AlterTableOf:
		return dispatched(typecmds.AlterTableOfAndUnlock(scope, auth, s, count))
	case *parser.AlterTableAttachPartition:
		return dispatched(partitioncmds.AttachPartitionAndUnlock(scope, auth, s, count))
	case *parser.AlterTableDetachPartition:
		return dispatched(partitioncmds.DetachPartitionAndUnlock(scope, auth, s, count))
	case *parser.AlterTableRenameConstraint:
		return dispatched(tablecmds.RenameConstraintAndUnlock(scope, auth, s, count))
	case *parser.AlterTableSetSchema:
		return dispatched(tablecmds.AlterSchemaAndUnlock(scope, auth, s, count))
	case *parser.AlterTableRenameColumn:
		return dispatched(tablecmds.RenameRelationAndUnlock(scope, auth, tablecmds.RenameRelationAndUnlockInput{
			Name:         s.Name,
			Column:       s.Column.Text,
			Destination:  s.NewName.Text,
			IfExists:     s.IfExists,
			ColumnRename: true,
			Only:         s.Only,
			Count:        count,
		}))
	case *parser.AlterTableRenameTable:
		return dispatched(tablecmds.RenameRelationAndUnlock(scope, auth, tablecmds.RenameRelationAndUnlockInput{
			Name:        s.Name,
			Destination: s.NewName.Text,
			IfExists:    s.IfExists,
			Count:       count,
		}))
	case *parser.DropTable:
		return dispatched(tablecmds.DropTableAndUnlock(scope, auth, s, count))
	case *parser.CreateTable:
		return dispatched(tablecmds.CreateTableAndUnlock(scope, auth, s, count))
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
