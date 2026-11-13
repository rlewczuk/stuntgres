package session

import (
	"strings"

	"stuntgres/internal/parser"
)

// foreignDDLTags holds the command tags of foreign-data DDL by action (CREATE,
// ALTER, DROP) and object kind (wrapper, server, mapping, table).
var foreignDDLTags = [3][4]string{
	{"CREATE FOREIGN DATA WRAPPER", "CREATE SERVER", "CREATE USER MAPPING", "CREATE FOREIGN TABLE"},
	{"ALTER FOREIGN DATA WRAPPER", "ALTER SERVER", "ALTER USER MAPPING", "ALTER FOREIGN TABLE"},
	{"DROP FOREIGN DATA WRAPPER", "DROP SERVER", "DROP USER MAPPING", "DROP FOREIGN TABLE"},
}

// ForeignDDLTag is the command tag of a foreign-data DDL statement.
func ForeignDDLTag(s *parser.ForeignDDL) string {
	if s.Action == "import" {
		return "IMPORT FOREIGN SCHEMA"
	}
	kind := 3
	switch s.Kind {
	case "wrapper":
		kind = 0
	case "server":
		kind = 1
	case "mapping":
		kind = 2
	}
	switch s.Action {
	case "create":
		return foreignDDLTags[0][kind]
	case "alter":
		return foreignDDLTags[1][kind]
	case "drop":
		return foreignDDLTags[2][kind]
	}
	// The grammar produces no other action; the tag stays defined for any.
	return strings.ToUpper(s.Action) + foreignDDLTags[0][kind][len("CREATE"):]
}

// selectLockTag names SELECT with a locking clause in the read-only refusal.
func selectLockTag(mode parser.RowLockClauseMode) string {
	switch mode {
	case parser.RowLockClauseModeUpdate:
		return "SELECT FOR UPDATE"
	case parser.RowLockClauseModeNoKeyUpdate:
		return "SELECT FOR NO KEY UPDATE"
	case parser.RowLockClauseModeShare:
		return "SELECT FOR SHARE"
	case parser.RowLockClauseModeKeyShare:
		return "SELECT FOR KEY SHARE"
	}
	// The grammar produces no other mode; the name stays defined for any.
	return "SELECT " + string(mode)
}

// ClassifyCommandTag describes only admitted AST kinds, never SQL source text.
// Count formatting belongs to Execute after the actual statement has succeeded.
func ClassifyCommandTag(stmt parser.Statement, before TxState) (base string, counted bool, insert bool, ok bool) {
	switch s := stmt.(type) {
	case *parser.Explain:
		base = "EXPLAIN"
	case *parser.Call:
		base = "CALL"
	case *parser.Insert:
		return "INSERT", true, true, true
	case *parser.Update:
		return "UPDATE", true, false, true
	case *parser.Delete:
		return "DELETE", true, false, true
	case *parser.Merge:
		return "MERGE", true, false, true
	case *parser.Select:
		return "SELECT", true, false, true
	case *parser.Show:
		base = "SHOW"
	case *parser.Copy:
		// Protocol stream execution shares this count; embedded Execute retains CopyBoundary.
		return "COPY", true, false, true
	case *parser.CreateQueryTable:
		switch s.Form {
		case parser.CreateTableAs, parser.SelectInto:
			if s.NoData {
				base = QueryCreationUtilityTag(s.Form)
			} else {
				return "SELECT", true, false, true
			}
		case parser.CreateMaterializedView:
			if s.NoData {
				base = QueryCreationUtilityTag(s.Form)
			} else {
				return "SELECT", true, false, true
			}
		default:
			return "", false, false, false
		}
	case *parser.ForeignDDL:
		base = ForeignDDLTag(s)
	case *parser.CreateDatabaseStmt:
		base = "CREATE DATABASE"
	case *parser.DropDatabaseStmt:
		base = "DROP DATABASE"
	case *parser.AlterDatabaseStmt:
		base = "ALTER DATABASE"
	case *parser.CreateTablespace:
		base = "CREATE TABLESPACE"
	case *parser.AlterTablespaceRename:
		base = "ALTER TABLESPACE"
	case *parser.DropTablespace:
		base = "DROP TABLESPACE"
	case *parser.Load:
		base = "LOAD"
	case *parser.SecurityLabel:
		base = "SECURITY LABEL"
	case *parser.Checkpoint:
		base = "CHECKPOINT"
	case *parser.AlterSystem:
		base = "ALTER SYSTEM"
	case *parser.CreateTable:
		base = "CREATE TABLE"
	case *parser.DropTable:
		base = "DROP TABLE"
	case *parser.AlterTable:
		base = "ALTER TABLE"
		if s.Materialized {
			base = "ALTER MATERIALIZED VIEW"
		}
	case *parser.AlterTableAllInTablespace:
		base = "ALTER TABLE"
		if s.Materialized {
			base = "ALTER MATERIALIZED VIEW"
		}
	case *parser.AlterTableDefault, *parser.AlterTableOf, *parser.AlterTableAttachPartition, *parser.AlterTableDetachPartition,
		*parser.AlterTableRenameColumn, *parser.AlterTableRenameTable,
		*parser.AlterTableSetSchema, *parser.AlterTableRenameConstraint:
		base = "ALTER TABLE"
	case *parser.CreateRange, *parser.CreateEnum, *parser.CreateComposite:
		base = "CREATE TYPE"
	case *parser.AlterEnum, *parser.AlterComposite, *parser.AlterType:
		base = "ALTER TYPE"
	case *parser.DropType:
		base = "DROP TYPE"
	case *parser.CreateDomain:
		base = "CREATE DOMAIN"
	case *parser.DropDomain:
		base = "DROP DOMAIN"
	case *parser.AlterDomain:
		base = "ALTER DOMAIN"
	case *parser.CreateIndex:
		base = "CREATE INDEX"
	case *parser.AlterIndex:
		base = "ALTER INDEX"
	case *parser.DropIndex:
		base = "DROP INDEX"
	case *parser.Reindex:
		base = "REINDEX"
	case *parser.Vacuum:
		base = "VACUUM"
	case *parser.Cluster:
		base = "CLUSTER"
	case *parser.Analyze:
		base = "ANALYZE"
	case *parser.CreateView:
		base = "CREATE VIEW"
	case *parser.AlterView:
		if s.Materialized {
			base = "ALTER MATERIALIZED VIEW"
		} else {
			base = "ALTER VIEW"
		}
	case *parser.DropView:
		if s.Materialized {
			base = "DROP MATERIALIZED VIEW"
		} else {
			base = "DROP VIEW"
		}
	case *parser.RefreshMaterializedView:
		base = "REFRESH MATERIALIZED VIEW"
	case *parser.CreateSequence:
		base = "CREATE SEQUENCE"
	case *parser.AlterSequence:
		base = "ALTER SEQUENCE"
	case *parser.DropSequence:
		base = "DROP SEQUENCE"
	case *parser.CreateSchema:
		base = "CREATE SCHEMA"
	case *parser.AlterSchema:
		base = "ALTER SCHEMA"
	case *parser.DropSchema:
		base = "DROP SCHEMA"
	case *parser.CreateParser:
		base = "CREATE TEXT SEARCH PARSER"
	case *parser.AlterParser:
		base = "ALTER TEXT SEARCH PARSER"
	case *parser.DropParser:
		base = "DROP TEXT SEARCH PARSER"
	case *parser.CreateConfiguration:
		base = "CREATE TEXT SEARCH CONFIGURATION"
	case *parser.AlterConfiguration:
		base = "ALTER TEXT SEARCH CONFIGURATION"
	case *parser.DropConfiguration:
		base = "DROP TEXT SEARCH CONFIGURATION"
	case *parser.CreateDictionary:
		base = "CREATE TEXT SEARCH DICTIONARY"
	case *parser.AlterDictionary:
		base = "ALTER TEXT SEARCH DICTIONARY"
	case *parser.DropDictionary:
		base = "DROP TEXT SEARCH DICTIONARY"
	case *parser.CreateTemplate:
		base = "CREATE TEXT SEARCH TEMPLATE"
	case *parser.AlterTemplate:
		base = "ALTER TEXT SEARCH TEMPLATE"
	case *parser.DropTemplate:
		base = "DROP TEXT SEARCH TEMPLATE"
	case *parser.CreateCollation:
		base = "CREATE COLLATION"
	case *parser.AlterCollation:
		base = "ALTER COLLATION"
	case *parser.DropCollation:
		base = "DROP COLLATION"
	case *parser.CreateStatistics:
		base = "CREATE STATISTICS"
	case *parser.DropStatistics:
		base = "DROP STATISTICS"
	case *parser.AlterStatisticsTarget, *parser.AlterStatisticsRename, *parser.AlterStatisticsSchema:
		base = "ALTER STATISTICS"
	case *parser.CreateConversion:
		base = "CREATE CONVERSION"
	case *parser.AlterConversion:
		base = "ALTER CONVERSION"
	case *parser.DropConversion:
		base = "DROP CONVERSION"
	case *parser.CreateAggregate:
		base = "CREATE AGGREGATE"
	case *parser.CreateTransform:
		base = "CREATE TRANSFORM"
	case *parser.DropTransform:
		base = "DROP TRANSFORM"
	case *parser.CreateCast:
		base = "CREATE CAST"
	case *parser.DropCast:
		base = "DROP CAST"
	case *parser.CreateFunction:
		base = "CREATE FUNCTION"
		if s.Procedure {
			base = "CREATE PROCEDURE"
		}
	case *parser.CreateLanguage:
		base = "CREATE LANGUAGE"
	case *parser.AlterLanguage:
		base = "ALTER LANGUAGE"
	case *parser.DropLanguage:
		base = "DROP LANGUAGE"
	case *parser.Do:
		base = "DO"
	case *parser.AlterRoutine:
		base = routineAlterCommandTag(s.Kind)
	case *parser.DropRoutine:
		base = routineDropCommandTag(s.Kind)
	case *parser.CreateOperator:
		base = "CREATE OPERATOR"
	case *parser.AlterOperator:
		base = "ALTER OPERATOR"
	case *parser.DropOperator:
		base = "DROP OPERATOR"
	case *parser.CreateOperatorFamily:
		base = "CREATE OPERATOR FAMILY"
	case *parser.AlterOperatorFamily:
		base = "ALTER OPERATOR FAMILY"
	case *parser.DropOperatorFamily:
		base = "DROP OPERATOR FAMILY"
	case *parser.CreateAccessMethod:
		base = "CREATE ACCESS METHOD"
	case *parser.DropAccessMethod:
		base = "DROP ACCESS METHOD"
	case *parser.CreateOperatorClass:
		base = "CREATE OPERATOR CLASS"
	case *parser.AlterOperatorClass:
		base = "ALTER OPERATOR CLASS"
	case *parser.DropOperatorClass:
		base = "DROP OPERATOR CLASS"
	case *parser.CreateRole:
		base = "CREATE ROLE"
	case *parser.AlterRole, *parser.RenameRole, *parser.AlterRoleSettings:
		base = "ALTER ROLE"
	case *parser.AlterDatabaseSettings:
		base = "ALTER DATABASE"
	case *parser.DropRole:
		base = "DROP ROLE"
	case *parser.Subscription, *parser.Publication:
		base = ModifyingTag(stmt)
	case *parser.CreateEventTrigger:
		base = "CREATE EVENT TRIGGER"
	case *parser.AlterEventTrigger:
		base = "ALTER EVENT TRIGGER"
	case *parser.DropEventTrigger:
		base = "DROP EVENT TRIGGER"
	case *parser.CreateTrigger:
		base = "CREATE TRIGGER"
	case *parser.AlterTrigger:
		base = "ALTER TRIGGER"
	case *parser.DropTrigger:
		base = "DROP TRIGGER"
	case *parser.CreateRule:
		base = "CREATE RULE"
	case *parser.AlterRule:
		base = "ALTER RULE"
	case *parser.DropRule:
		base = "DROP RULE"
	case *parser.CreatePolicy:
		base = "CREATE POLICY"
	case *parser.AlterPolicy:
		base = "ALTER POLICY"
	case *parser.DropPolicy:
		base = "DROP POLICY"
	case *parser.CreateExtension:
		base = "CREATE EXTENSION"
	case *parser.DropExtension:
		base = "DROP EXTENSION"
	case *parser.AlterExtensionUpdate, *parser.AlterExtension:
		base = "ALTER EXTENSION"
	case *parser.AlterOwner:
		// Keep the ownership family closed rather than uppercasing arbitrary AST text.
		switch s.Kind {
		case parser.AlterOwnerKindStatistics:
			base = "ALTER STATISTICS"
		case parser.AlterOwnerKindTable:
			base = "ALTER TABLE"
		case parser.AlterOwnerKindType:
			base = "ALTER TYPE"
		case parser.AlterOwnerKindDomain:
			base = "ALTER DOMAIN"
		case parser.AlterOwnerKindDatabase:
			base = "ALTER DATABASE"
		case parser.AlterOwnerKindTablespace:
			base = "ALTER TABLESPACE"
		case parser.AlterOwnerKindLargeObject:
			base = "ALTER LARGE OBJECT"
		default:
			return "", false, false, false
		}
	case *parser.ReassignOwned:
		base = "REASSIGN OWNED"
	case *parser.DropOwned:
		base = "DROP OWNED"
	case *parser.AlterDefaultPrivileges:
		base = "ALTER DEFAULT PRIVILEGES"
	case *parser.ObjectGrant:
		if s.Revoke {
			base = "REVOKE"
		} else {
			base = "GRANT"
		}
	case *parser.RoleMembership:
		if s.Alias {
			base = "ALTER ROLE"
		} else if s.Revoke {
			base = "REVOKE ROLE"
		} else {
			base = "GRANT ROLE"
		}
	case *parser.RoleSelection:
		base = "SET"
		if s.ResetCommand {
			base = "RESET"
		}
	case *parser.SessionAuthorization:
		base = "SET"
		if s.ResetCommand {
			base = "RESET"
		}
	case *parser.SetConstraints:
		base = "SET CONSTRAINTS"
	case *parser.Set, *parser.TransactionCharacteristics:
		base = "SET"
	case *parser.Reset:
		base = "RESET"
	case *parser.TransactionControl:
		switch s.Kind {
		case parser.KindStart:
			base = "BEGIN"
		case parser.KindCommit:
			if before == TxAborted {
				base = "ROLLBACK"
			} else {
				base = "COMMIT"
			}
		case parser.KindRollback:
			base = "ROLLBACK"
		case parser.KindPrepareTransaction:
			base = "PREPARE TRANSACTION"
		case parser.KindCommitPrepared:
			base = "COMMIT PREPARED"
		case parser.KindRollbackPrepared:
			base = "ROLLBACK PREPARED"
		default:
			return "", false, false, false
		}
	case *parser.SavepointControl:
		switch s.Kind {
		case parser.CreateSavepoint:
			base = "SAVEPOINT"
		case parser.RollbackSavepoint:
			base = "ROLLBACK"
		case parser.ReleaseSavepoint:
			base = "RELEASE"
		default:
			return "", false, false, false
		}
	case *parser.PrepareSQL:
		base = "PREPARE"
	case *parser.ExecuteSQL:
		// Successful execution still classifies the resolved body's command.
		// The outer utility needs its own tag for pre-lookup admission errors.
		base = "EXECUTE"
	case *parser.DeallocateSQL:
		if s.All {
			base = "DEALLOCATE ALL"
		} else {
			base = "DEALLOCATE"
		}
	case *parser.DeclareCursor:
		base = "DECLARE CURSOR"
	case *parser.FetchCursor:
		if s.Move {
			return "MOVE", true, false, true
		}
		return "FETCH", true, false, true
	case *parser.CloseCursor:
		if s.All {
			base = "CLOSE CURSOR ALL"
		} else {
			base = "CLOSE CURSOR"
		}
	case *parser.Listen:
		base = "LISTEN"
	case *parser.Unlisten:
		base = "UNLISTEN"
	case *parser.Notify:
		base = "NOTIFY"
	case *parser.Discard:
		switch s.Category {
		case parser.DiscardAll:
			base = "DISCARD ALL"
		case parser.DiscardPlans:
			base = "DISCARD PLANS"
		case parser.DiscardSequences:
			base = "DISCARD SEQUENCES"
		case parser.DiscardTemp:
			base = "DISCARD TEMP"
		default:
			return "", false, false, false
		}
	case *parser.Truncate:
		base = "TRUNCATE TABLE"
	case *parser.LockTable:
		base = "LOCK TABLE"
	case *parser.Comment:
		base = "COMMENT"
	default:
		return "", false, false, false
	}
	return base, false, false, true
}

// A skipped destination or WITH NO DATA completes as a utility, not a SELECT
// that actually populated zero rows.
func QueryCreationUtilityTag(form parser.QueryTableForm) string {
	if form == parser.CreateMaterializedView {
		return "CREATE MATERIALIZED VIEW"
	}
	return "CREATE TABLE AS"
}

func routineDropCommandTag(kind parser.DropRoutineKind) string {
	switch kind {
	case parser.DropRoutineKindAggregate:
		return "DROP AGGREGATE"
	case parser.DropRoutineKindFunction:
		return "DROP FUNCTION"
	case parser.DropRoutineKindProcedure:
		return "DROP PROCEDURE"
	default:
		return "DROP ROUTINE"
	}
}

func routineAlterCommandTag(kind parser.AlterRoutineKind) string {
	switch kind {
	case parser.AlterRoutineKindAggregate:
		return "ALTER AGGREGATE"
	case parser.AlterRoutineKindProcedure:
		return "ALTER PROCEDURE"
	case parser.AlterRoutineKindRoutine:
		return "ALTER ROUTINE"
	default:
		return "ALTER FUNCTION"
	}
}
