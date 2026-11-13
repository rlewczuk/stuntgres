package session

import (
	"stuntgres/internal/parser"

	"stuntgres/internal/sqlstate"
)

// ForeignGrantKind reports whether a GRANT object kind is a wrapper or server.
func ForeignGrantKind(kind parser.ObjectGrantKind) bool {
	return kind == parser.ObjectGrantKindForeignServer || kind == parser.ObjectGrantKindForeignDataWrapper
}

// ExplicitUtility reports whether stmt is a utility that the root dispatch
// gates in explicit transactions; the root keeps the exceptions and errors.
func ExplicitUtility(stmt parser.Statement) bool {
	if c, ok := stmt.(*parser.Comment); ok {
		switch c.Kind {
		case parser.CommentTable, parser.CommentView, parser.CommentColumn, parser.CommentForeignTable, parser.CommentSchema, parser.CommentRole, parser.CommentSequence, parser.CommentExtension, parser.CommentTextSearchDictionary,
			parser.CommentType, parser.CommentDomain, parser.CommentIndex, parser.CommentTrigger, parser.CommentFunction, parser.CommentProcedure, parser.CommentRoutine:
			return false
		}
	}
	switch stmt.(type) {
	case *parser.Subscription, *parser.Publication:
		return true
	case *parser.AlterSystem:
		return true
	case *parser.CreateEventTrigger, *parser.AlterEventTrigger, *parser.DropEventTrigger:
		return true
	case *parser.CreateDatabaseStmt, *parser.DropDatabaseStmt:
		return true
	case *parser.AlterDatabaseStmt, *parser.CreateTablespace, *parser.AlterTablespaceRename, *parser.DropTablespace:
		return true
	case *parser.AlterOwner, *parser.ReassignOwned, *parser.DropOwned:
		return true
	case *parser.RefreshMaterializedView, *parser.CreatePolicy, *parser.AlterPolicy, *parser.DropPolicy:
		return true
	case *parser.CreateTrigger, *parser.AlterTrigger, *parser.DropTrigger, *parser.CreateRule, *parser.AlterRule, *parser.DropRule:
		return true
	case *parser.CreateIndex, *parser.DropIndex, *parser.AlterIndex, *parser.Reindex, *parser.CreateView, *parser.AlterView, *parser.DropView:
		return true
	case *parser.CreateStatistics, *parser.DropStatistics, *parser.AlterStatisticsTarget, *parser.AlterStatisticsRename, *parser.AlterStatisticsSchema:
		return true
	case *parser.CreateParser, *parser.AlterParser, *parser.DropParser:
		return true
	case *parser.CreateTemplate, *parser.AlterTemplate, *parser.DropTemplate, *parser.CreateDictionary, *parser.AlterDictionary, *parser.DropDictionary, *parser.CreateConfiguration, *parser.AlterConfiguration, *parser.DropConfiguration:
		return true
	case *parser.CreateComposite, *parser.AlterComposite, *parser.AlterType, *parser.DropType, *parser.AlterTableOf, *parser.AlterTableAttachPartition, *parser.AlterTableDetachPartition, *parser.CreateDomain, *parser.DropDomain, *parser.AlterDomain, *parser.CreateQueryTable, *parser.CreateCollation, *parser.AlterCollation, *parser.DropCollation, *parser.CreateConversion, *parser.AlterConversion, *parser.DropConversion:
		return true
	case *parser.CreateTransform, *parser.DropTransform:
		return true
	case *parser.CreateCast, *parser.DropCast, *parser.CreateFunction, *parser.CreateLanguage, *parser.AlterLanguage, *parser.DropLanguage, *parser.CreateAggregate, *parser.DropRoutine, *parser.AlterRoutine, *parser.CreateOperator, *parser.AlterOperator, *parser.DropOperator:
		return true
	case *parser.CreateAccessMethod, *parser.DropAccessMethod:
		return true
	case *parser.CreateOperatorFamily, *parser.AlterOperatorFamily, *parser.DropOperatorFamily, *parser.CreateOperatorClass, *parser.AlterOperatorClass, *parser.DropOperatorClass:
		return true
	case *parser.RenameRole, *parser.AlterRoleSettings, *parser.AlterDatabaseSettings:
		return true
	case *parser.Comment, *parser.AlterTableSetSchema, *parser.AlterTableRenameColumn, *parser.AlterTableRenameTable, *parser.AlterTableRenameConstraint, *parser.AlterTableDefault, *parser.CreateSchema, *parser.AlterSchema, *parser.DropSchema, *parser.CreateTable, *parser.DropTable, *parser.CreateRole, *parser.AlterRole, *parser.DropRole, *parser.SessionAuthorization:
		return true
	case *parser.RoleMembership:
		return true
	}
	return false
}

// TransactionalSchemaUtility reports whether stmt runs on the transaction
// journal. It is the bounded relation/schema/type/routine/ownership and
// collation/conversion/cast integration boundary, including ordinary and
// concurrent materialized refresh, not a relaxation of independent standalone
// utility policies. Describe uses the
// same boundary as Execute, but query-derived creation still analyzes its
// source.
func TransactionalSchemaUtility(stmt parser.Statement) bool {
	switch s := stmt.(type) {
	case *parser.Cluster:
		return len(s.Table.Parts) != 0
	case *parser.AlterTablespaceRename:
		return true
	case *parser.Subscription, *parser.Publication:
		return true
	case *parser.CreateEventTrigger, *parser.AlterEventTrigger, *parser.DropEventTrigger:
		return true
	case *parser.CreateTransform, *parser.DropTransform:
		return true
	case *parser.CreateLanguage, *parser.AlterLanguage, *parser.DropLanguage:
		return true
	case *parser.CreateFunction:
		return !s.Procedure
	case *parser.CreateAggregate, *parser.AlterRoutine, *parser.DropRoutine,
		*parser.CreateOperator, *parser.AlterOperator, *parser.DropOperator:
		return true
	case *parser.CreateRule, *parser.AlterRule, *parser.DropRule, *parser.CreateTrigger, *parser.AlterTrigger, *parser.DropTrigger:
		return true
	case *parser.CreateAccessMethod, *parser.DropAccessMethod,
		*parser.CreateOperatorFamily, *parser.AlterOperatorFamily, *parser.DropOperatorFamily,
		*parser.CreateOperatorClass, *parser.AlterOperatorClass, *parser.DropOperatorClass:
		return true
	case *parser.CreateTable, *parser.DropTable, *parser.CreateSchema, *parser.AlterSchema, *parser.DropSchema,
		*parser.AlterTable, *parser.AlterTableRenameTable, *parser.AlterTableRenameColumn,
		*parser.AlterTableRenameConstraint, *parser.AlterTableSetSchema, *parser.AlterTableDefault,
		*parser.AlterTableOf, *parser.AlterTableAttachPartition, *parser.AlterTableDetachPartition,
		*parser.AlterTableAllInTablespace, *parser.CreateView, *parser.AlterView, *parser.DropView,
		*parser.RefreshMaterializedView, *parser.CreatePolicy, *parser.AlterPolicy, *parser.DropPolicy,
		*parser.CreateDomain, *parser.CreateComposite, *parser.AlterDomain, *parser.AlterComposite,
		*parser.AlterType, *parser.DropDomain, *parser.DropType,
		*parser.CreateCollation, *parser.AlterCollation, *parser.DropCollation,
		*parser.CreateDictionary, *parser.AlterDictionary, *parser.DropDictionary,
		*parser.CreateTemplate, *parser.AlterTemplate, *parser.DropTemplate,
		*parser.CreateConfiguration, *parser.AlterConfiguration, *parser.DropConfiguration,
		*parser.CreateParser, *parser.AlterParser, *parser.DropParser,
		*parser.CreateStatistics, *parser.DropStatistics, *parser.AlterStatisticsTarget, *parser.AlterStatisticsRename, *parser.AlterStatisticsSchema,
		*parser.CreateConversion, *parser.AlterConversion, *parser.DropConversion,
		*parser.CreateCast, *parser.DropCast:
		return true
	case *parser.AlterDatabaseStmt:
		return !s.SetsTablespace()
	case *parser.AlterOwner:
		return s.Kind == parser.AlterOwnerKindStatistics || s.Kind == parser.AlterOwnerKindTable || s.Kind == parser.AlterOwnerKindType || s.Kind == parser.AlterOwnerKindDomain || s.Kind == parser.AlterOwnerKindDatabase || s.Kind == parser.AlterOwnerKindLargeObject || s.Kind == parser.AlterOwnerKindTablespace
	case *parser.ReassignOwned, *parser.DropOwned:
		return true
	case *parser.CreateQueryTable:
		return s.Form == parser.CreateTableAs || s.Form == parser.SelectInto || s.Form == parser.CreateMaterializedView
	}
	return false
}

// EarlyStandaloneUtility identifies syntax-only utilities whose transaction
// refusal must precede relation waits; other admission precedence is unchanged.
func EarlyStandaloneUtility(stmt parser.Statement) bool {
	switch s := stmt.(type) {
	case *parser.CreateIndex, *parser.DropIndex, *parser.AlterIndex, *parser.Reindex:
		return true
	case *parser.AlterTableDetachPartition:
		return s.Mode == parser.DetachConcurrent
	}
	return false
}

// ReadOnlyRefusal refuses a modifying utility in a read-only transaction.
func ReadOnlyRefusal(stmt parser.Statement, readOnly bool) error {
	if !readOnly {
		return nil
	}
	traits := StatementTraits(stmt)
	if traits.ReadOnlyExempt {
		return nil
	}
	tag := traits.ModifyingTag()
	if tag == "" {
		return nil
	}
	return sqlstate.New("25006", "cannot execute "+tag+" in a read-only transaction")
}

// ExplicitUtilityRefusal refuses an ExplicitUtility that the root did not
// exempt: block-only utilities inside a block, and any other in an explicit
// transaction. inBlock is TransactionOwner.InBlock.
func ExplicitUtilityRefusal(stmt parser.Statement, state TxState, inBlock bool) error {
	command := ""
	switch s := stmt.(type) {
	case *parser.AlterSystem:
		command = "ALTER SYSTEM"
	case *parser.CreateDatabaseStmt:
		command = "CREATE DATABASE"
	case *parser.DropDatabaseStmt:
		command = "DROP DATABASE"
	case *parser.AlterDatabaseStmt:
		// The executor calls this only after effect-free option validation:
		// duplicate, unknown and mixed TABLESPACE errors precede block refusal.
		if s.SetsTablespace() {
			command = "ALTER DATABASE SET TABLESPACE"
		}
	case *parser.CreateTablespace:
		command = "CREATE TABLESPACE"
	case *parser.DropTablespace:
		command = "DROP TABLESPACE"
	case *parser.CreateIndex:
		if s.Concurrent.Character != 0 {
			command = "CREATE INDEX CONCURRENTLY"
		}
	case *parser.DropIndex:
		if s.Concurrent.Character != 0 {
			command = "DROP INDEX CONCURRENTLY"
		}
	}
	if command != "" && inBlock {
		return sqlstate.New("25001", command+" cannot run inside a transaction block")
	}
	if command == "CREATE DATABASE" || command == "DROP DATABASE" || command == "CREATE TABLESPACE" || command == "DROP TABLESPACE" || command == "ALTER DATABASE SET TABLESPACE" || command == "ALTER SYSTEM" || state != TxActive {
		return nil
	}
	return UnsupportedInBlockError()
}

// UnsupportedInBlockError refuses a utility in an explicit transaction.
func UnsupportedInBlockError() error {
	return sqlstate.New("0A000", "statement is unsupported in an explicit transaction")
}
