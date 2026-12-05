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
		return dispatched(viewcmds.ExecuteTrigger(e, scope, stmt, count))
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
		result, err := schemacmds.ExecuteSchema(e, scope, op, stmt, count, scope.Input)
		return completed(scope, result, err)
	case *parser.ForeignDDL:
		result, err := schemacmds.ExecuteForeignDDL(e, scope, s, count)
		return completed(scope, result, err)
	case *parser.CreateDatabaseStmt:
		return dispatched(rolecmds.ExecuteCreateDatabase(e, scope, s, count))
	case *parser.DropDatabaseStmt:
		return dispatched(rolecmds.ExecuteDropDatabase(e, scope, s, count))
	case *parser.AlterDatabaseStmt:
		return dispatched(rolecmds.ExecuteAlterDatabase(e, scope, s, count))
	case *parser.CreateTablespace:
		return dispatched(schemacmds.ExecuteCreateTablespace(e, op, s, count))
	case *parser.AlterTablespaceRename:
		return dispatched(schemacmds.ExecuteRenameTablespace(e, scope, s, count))
	case *parser.DropTablespace:
		return dispatched(schemacmds.ExecuteDropTablespace(e, scope, s, count))
	case *parser.Load:
		return dispatched(schemacmds.ExecuteLoad(e, op, s, count))
	case *parser.SecurityLabel:
		return dispatched(schemacmds.ExecuteSecurityLabel(e, op, s, count))
	case *parser.Checkpoint:
		return dispatched(schemacmds.ExecuteCheckpoint(e, op, s, count))
	case *parser.Vacuum:
		return dispatched(tablecmds.ExecuteVacuum(e, scope, s, count))
	case *parser.Cluster:
		return dispatched(tablecmds.ExecuteCluster(e, scope, s, count))
	case *parser.Analyze:
		return dispatched(tablecmds.ExecuteAnalyze(e, scope, s, count))
	case *parser.CreateExtension:
		return dispatched(schemacmds.ExecuteExtension(e, scope, s, count))
	case *parser.DropExtension:
		return dispatched(schemacmds.ExecuteDropExtension(e, scope, s, count))
	case *parser.AlterExtensionUpdate:
		return dispatched(schemacmds.ExecuteExtensionUpdate(e, scope, s, count))
	case *parser.AlterExtension:
		return dispatched(schemacmds.ExecuteExtensionAlter(e, scope, s, count))
	case *parser.CreateRule:
		return dispatched(viewcmds.ExecuteCreateRule(e, scope, s, count))
	case *parser.AlterRule, *parser.DropRule:
		return dispatched(viewcmds.ExecuteRule(e, scope, stmt, count))
	case *parser.CreatePolicy, *parser.AlterPolicy, *parser.DropPolicy:
		return dispatched(viewcmds.ExecutePolicy(e, scope, stmt, count))
	case *parser.CreateIndex:
		return dispatched(indexcmds.ExecuteCreateIndex(e, scope, s, count))
	case *parser.DropIndex, *parser.AlterIndex, *parser.Reindex:
		return dispatched(indexcmds.ExecuteIndexMaintenance(e, scope, stmt, count))
	case *parser.CreateView:
		return dispatched(viewcmds.ExecuteCreateView(e, scope, s, count))
	case *parser.AlterOwner:
		return dispatched(rolecmds.ExecuteOwnership(e, scope, s, count))
	case *parser.ReassignOwned, *parser.DropOwned:
		return dispatched(rolecmds.ExecuteOwned(e, scope, stmt, count))
	case *parser.AlterView:
		if s.Action == parser.AlterViewActionOwner {
			kind := "view"
			if s.Materialized {
				kind = "materialized view"
			}
			return dispatched(core.ExecuteRelationOwnership(e, scope, s.Name, s.Target.Text, s.OwnerIdentity, kind, s.IfExists, count))
		}
		return dispatched(viewcmds.ExecuteAlterView(e, scope, s, count))
	case *parser.DropView:
		return dispatched(viewcmds.ExecuteDropView(e, scope, s, count))
	case *parser.CreateSequence, *parser.AlterSequence, *parser.DropSequence:
		return dispatched(tablecmds.ExecuteSequenceDDL(e, scope, stmt, count))
	case *parser.CreateRange:
		return dispatched(typecmds.ExecuteCreateRange(e, scope, s, count))
	case *parser.CreateEnum:
		return dispatched(typecmds.ExecuteCreateEnum(e, scope, s, count))
	case *parser.AlterEnum:
		return dispatched(typecmds.ExecuteAlterEnum(e, scope, s, count))
	case *parser.AlterDomain:
		var result core.Result
		var err error
		if s.Action == parser.DomainRename || s.Action == parser.DomainSetSchema {
			result, err = schemacmds.ExecuteSchema(e, scope, op, stmt, count, scope.Input)
		} else {
			result, err = typecmds.ExecuteAlterDomain(e, scope, s, count)
		}
		return completed(scope, result, err)
	case *parser.AlterComposite:
		return dispatched(typecmds.ExecuteAlterComposite(e, scope, op, s, count))
	case *parser.Comment:
		if s.Kind == parser.CommentSequence {
			return dispatched(tablecmds.ExecuteSequenceComment(e, scope, s, count))
		}
		result, err := schemacmds.ExecuteComment(e, scope, s, count)
		return completed(scope, result, err)
	case *parser.RenameRole:
		result, err := rolecmds.ExecuteRoleRename(e, scope, s, count)
		return completed(scope, result, err)
	case *parser.AlterRoleSettings:
		result, err := rolecmds.ExecuteRoleSettings(e, scope, s, count)
		return completed(scope, result, err)
	case *parser.AlterDatabaseSettings:
		result, err := rolecmds.ExecuteDatabaseSettings(e, scope, s, count)
		return completed(scope, result, err)
	case *parser.CreateRole, *parser.AlterRole:
		result, err := rolecmds.ExecuteRoleAttributes(e, scope, stmt, count)
		return completed(scope, result, err)
	case *parser.ObjectGrant:
		if session.ForeignGrantKind(s.Kind) {
			return dispatched(schemacmds.ExecuteForeignGrant(e, scope, s, count))
		}
		if s.Kind == parser.ObjectGrantKindDatabase {
			return dispatched(rolecmds.ExecuteDatabaseGrant(e, scope, s, count))
		}
		return dispatched(rolecmds.ExecuteObjectGrant(e, scope, s, count))
	case *parser.AlterDefaultPrivileges:
		return dispatched(rolecmds.ExecuteDefaultPrivileges(e, scope, s, count))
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
			Name:         s.Name,
			Column:       s.Column.Text,
			Destination:  s.NewName.Text,
			IfExists:     s.IfExists,
			ColumnRename: true,
			Only:         s.Only,
			Count:        count,
		}))
	case *parser.AlterTableRenameTable:
		return dispatched(tablecmds.RenameRelationAndUnlock(e, scope, op, auth, tablecmds.RenameRelationAndUnlockInput{
			Name:        s.Name,
			Destination: s.NewName.Text,
			IfExists:    s.IfExists,
			Count:       count,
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
