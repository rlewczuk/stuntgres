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

// Traits are the statement traits: the facts the engine derives from one
// statement's syntax alone, before any name is resolved. StatementTraits
// declares them once per parser statement type.
type Traits struct {
	// Tag is the completion tag without its row count. It is empty for a
	// statement that Execute refuses as unsupported.
	Tag string
	// Counted: the completion tag ends with the row count.
	Counted bool
	// InsertTag: the completion tag has the form "INSERT 0 n".
	InsertTag bool
	// AbortedTag replaces Tag when the transaction was already aborted before
	// the statement ran. It is empty when the tag does not depend on that.
	AbortedTag string
	// ModifyingTag names the command that a read-only transaction refuses. It
	// is empty when the statement does not modify anything.
	ModifyingTag string
	// ReadOnlyExempt: a read-only transaction skips the utility refusal for
	// the statement; data statements check their own targets.
	ReadOnlyExempt bool
}

// Completion returns the completion tag base of a statement that ran in a
// transaction whose state was before, and how Execute formats the row count.
// ok is false when the statement has no completion tag.
func (t Traits) Completion(before TxState) (base string, counted bool, insert bool, ok bool) {
	base = t.Tag
	if before == TxAborted && t.AbortedTag != "" {
		base = t.AbortedTag
	}
	return base, t.Counted, t.InsertTag, t.Tag != ""
}

// StatementTraits returns the statement traits of stmt. It describes only
// admitted AST kinds, never SQL source text. Each parser statement type has
// exactly one clause; the clause starts with the facts that hold for every
// statement of the type and then refines the ones that depend on its fields.
// A type without a clause has the zero Traits and is refused by Execute.
func StatementTraits(stmt parser.Statement) (t Traits) {
	switch s := stmt.(type) {
	case *parser.Explain:
		t = Traits{Tag: "EXPLAIN"}
	case *parser.Call:
		t = Traits{Tag: "CALL", ReadOnlyExempt: true}
	case *parser.Insert:
		t = Traits{Tag: "INSERT", Counted: true, InsertTag: true, ModifyingTag: "INSERT", ReadOnlyExempt: true}
	case *parser.Update:
		t = Traits{Tag: "UPDATE", Counted: true, ModifyingTag: "UPDATE", ReadOnlyExempt: true}
	case *parser.Delete:
		t = Traits{Tag: "DELETE", Counted: true, ModifyingTag: "DELETE", ReadOnlyExempt: true}
	case *parser.Merge:
		t = Traits{Tag: "MERGE", Counted: true, ModifyingTag: "MERGE", ReadOnlyExempt: true}
	case *parser.Select:
		t = Traits{Tag: "SELECT", Counted: true, ReadOnlyExempt: true}
		if s.Locking != nil {
			t.ModifyingTag = selectLockTag(s.Locking[0].Mode)
		} else if parser.HasModifyingCTE(stmt) {
			t.ModifyingTag = "SELECT"
		}
	case *parser.Show:
		t = Traits{Tag: "SHOW"}
	case *parser.Copy:
		// Protocol stream execution shares this count; embedded Execute retains CopyBoundary.
		t = Traits{Tag: "COPY", Counted: true, ReadOnlyExempt: true}
		if s.From {
			t.ModifyingTag = "COPY FROM"
		}
	case *parser.CreateQueryTable:
		t = Traits{}
		switch s.Form {
		case parser.CreateTableAs, parser.SelectInto:
			if s.NoData {
				t.Tag = QueryCreationUtilityTag(s.Form)
			} else {
				t.Tag, t.Counted = "SELECT", true
			}
		case parser.CreateMaterializedView:
			if s.NoData {
				t.Tag = QueryCreationUtilityTag(s.Form)
			} else {
				t.Tag, t.Counted = "SELECT", true
			}
		default:
			t.Tag = ""
		}
		switch s.Form {
		case parser.CreateMaterializedView:
			t.ModifyingTag = "CREATE MATERIALIZED VIEW"
		case parser.SelectInto:
			t.ModifyingTag = "SELECT INTO"
		default:
			t.ModifyingTag = "CREATE TABLE AS"
		}
	case *parser.ForeignDDL:
		t = Traits{}
		t.Tag = ForeignDDLTag(s)
		t.ModifyingTag = t.Tag
	case *parser.CreateDatabaseStmt:
		t = Traits{Tag: "CREATE DATABASE", ModifyingTag: "CREATE DATABASE"}
	case *parser.DropDatabaseStmt:
		t = Traits{Tag: "DROP DATABASE", ModifyingTag: "DROP DATABASE"}
	case *parser.AlterDatabaseStmt:
		t = Traits{Tag: "ALTER DATABASE", ModifyingTag: "ALTER DATABASE"}
	case *parser.CreateTablespace:
		t = Traits{Tag: "CREATE TABLESPACE", ModifyingTag: "CREATE TABLESPACE"}
	case *parser.AlterTablespaceRename:
		t = Traits{Tag: "ALTER TABLESPACE", ModifyingTag: "ALTER TABLESPACE"}
	case *parser.DropTablespace:
		t = Traits{Tag: "DROP TABLESPACE", ModifyingTag: "DROP TABLESPACE"}
	case *parser.Load:
		t = Traits{Tag: "LOAD"}
	case *parser.SecurityLabel:
		t = Traits{Tag: "SECURITY LABEL", ModifyingTag: "SECURITY LABEL"}
	case *parser.Checkpoint:
		t = Traits{Tag: "CHECKPOINT"}
	case *parser.AlterSystem:
		t = Traits{Tag: "ALTER SYSTEM"}
	case *parser.CreateTable:
		t = Traits{Tag: "CREATE TABLE", ModifyingTag: "CREATE TABLE"}
	case *parser.DropTable:
		t = Traits{Tag: "DROP TABLE", ModifyingTag: "DROP TABLE"}
	case *parser.AlterTable:
		t = Traits{}
		t.Tag = "ALTER TABLE"
		if s.Materialized {
			t.Tag = "ALTER MATERIALIZED VIEW"
		}
		t.ModifyingTag = t.Tag
	case *parser.AlterTableAllInTablespace:
		t = Traits{}
		t.Tag = "ALTER TABLE"
		if s.Materialized {
			t.Tag = "ALTER MATERIALIZED VIEW"
		}
		t.ModifyingTag = t.Tag
	case *parser.AlterTableDefault:
		t = Traits{Tag: "ALTER TABLE", ModifyingTag: "ALTER TABLE"}
	case *parser.AlterTableOf:
		t = Traits{Tag: "ALTER TABLE", ModifyingTag: "ALTER TABLE"}
	case *parser.AlterTableAttachPartition:
		t = Traits{Tag: "ALTER TABLE", ModifyingTag: "ALTER TABLE"}
	case *parser.AlterTableDetachPartition:
		t = Traits{Tag: "ALTER TABLE", ModifyingTag: "ALTER TABLE"}
	case *parser.AlterTableRenameColumn:
		t = Traits{Tag: "ALTER TABLE", ModifyingTag: "ALTER TABLE"}
	case *parser.AlterTableRenameTable:
		t = Traits{Tag: "ALTER TABLE", ModifyingTag: "ALTER TABLE"}
	case *parser.AlterTableSetSchema:
		t = Traits{Tag: "ALTER TABLE", ModifyingTag: "ALTER TABLE"}
	case *parser.AlterTableRenameConstraint:
		t = Traits{Tag: "ALTER TABLE", ModifyingTag: "ALTER TABLE"}
	case *parser.CreateRange:
		t = Traits{Tag: "CREATE TYPE", ModifyingTag: "CREATE TYPE"}
	case *parser.CreateEnum:
		t = Traits{Tag: "CREATE TYPE", ModifyingTag: "CREATE TYPE"}
	case *parser.CreateComposite:
		t = Traits{Tag: "CREATE TYPE", ModifyingTag: "CREATE TYPE"}
	case *parser.AlterEnum:
		t = Traits{Tag: "ALTER TYPE", ModifyingTag: "ALTER TYPE"}
	case *parser.AlterComposite:
		t = Traits{Tag: "ALTER TYPE", ModifyingTag: "ALTER TYPE"}
	case *parser.AlterType:
		t = Traits{Tag: "ALTER TYPE", ModifyingTag: "ALTER TYPE"}
	case *parser.DropType:
		t = Traits{Tag: "DROP TYPE", ModifyingTag: "DROP TYPE"}
	case *parser.CreateDomain:
		t = Traits{Tag: "CREATE DOMAIN", ModifyingTag: "CREATE DOMAIN"}
	case *parser.DropDomain:
		t = Traits{Tag: "DROP DOMAIN", ModifyingTag: "DROP DOMAIN"}
	case *parser.AlterDomain:
		t = Traits{Tag: "ALTER DOMAIN", ModifyingTag: "ALTER DOMAIN"}
	case *parser.CreateIndex:
		t = Traits{Tag: "CREATE INDEX", ModifyingTag: "CREATE INDEX"}
	case *parser.AlterIndex:
		t = Traits{Tag: "ALTER INDEX", ModifyingTag: "ALTER INDEX"}
	case *parser.DropIndex:
		t = Traits{Tag: "DROP INDEX", ModifyingTag: "DROP INDEX"}
	case *parser.Reindex:
		t = Traits{Tag: "REINDEX", ModifyingTag: "REINDEX"}
	case *parser.Vacuum:
		t = Traits{Tag: "VACUUM"}
	case *parser.Cluster:
		t = Traits{Tag: "CLUSTER", ModifyingTag: "CLUSTER", ReadOnlyExempt: true}
	case *parser.Analyze:
		t = Traits{Tag: "ANALYZE"}
	case *parser.CreateView:
		t = Traits{Tag: "CREATE VIEW", ModifyingTag: "CREATE VIEW"}
	case *parser.AlterView:
		t = Traits{}
		if s.Materialized {
			t.Tag = "ALTER MATERIALIZED VIEW"
		} else {
			t.Tag = "ALTER VIEW"
		}
		t.ModifyingTag = t.Tag
	case *parser.DropView:
		t = Traits{}
		if s.Materialized {
			t.Tag = "DROP MATERIALIZED VIEW"
		} else {
			t.Tag = "DROP VIEW"
		}
		t.ModifyingTag = t.Tag
	case *parser.RefreshMaterializedView:
		t = Traits{Tag: "REFRESH MATERIALIZED VIEW", ModifyingTag: "REFRESH MATERIALIZED VIEW"}
	case *parser.CreateSequence:
		t = Traits{Tag: "CREATE SEQUENCE", ModifyingTag: "CREATE SEQUENCE"}
	case *parser.AlterSequence:
		t = Traits{Tag: "ALTER SEQUENCE", ModifyingTag: "ALTER SEQUENCE"}
	case *parser.DropSequence:
		t = Traits{Tag: "DROP SEQUENCE", ModifyingTag: "DROP SEQUENCE"}
	case *parser.CreateSchema:
		t = Traits{Tag: "CREATE SCHEMA", ModifyingTag: "CREATE SCHEMA"}
	case *parser.AlterSchema:
		t = Traits{Tag: "ALTER SCHEMA", ModifyingTag: "ALTER SCHEMA"}
	case *parser.DropSchema:
		t = Traits{Tag: "DROP SCHEMA", ModifyingTag: "DROP SCHEMA"}
	case *parser.CreateParser:
		t = Traits{Tag: "CREATE TEXT SEARCH PARSER", ModifyingTag: "CREATE TEXT SEARCH PARSER"}
	case *parser.AlterParser:
		t = Traits{Tag: "ALTER TEXT SEARCH PARSER", ModifyingTag: "ALTER TEXT SEARCH PARSER"}
	case *parser.DropParser:
		t = Traits{Tag: "DROP TEXT SEARCH PARSER", ModifyingTag: "DROP TEXT SEARCH PARSER"}
	case *parser.CreateConfiguration:
		t = Traits{Tag: "CREATE TEXT SEARCH CONFIGURATION", ModifyingTag: "CREATE TEXT SEARCH CONFIGURATION"}
	case *parser.AlterConfiguration:
		t = Traits{Tag: "ALTER TEXT SEARCH CONFIGURATION", ModifyingTag: "ALTER TEXT SEARCH CONFIGURATION"}
	case *parser.DropConfiguration:
		t = Traits{Tag: "DROP TEXT SEARCH CONFIGURATION", ModifyingTag: "DROP TEXT SEARCH CONFIGURATION"}
	case *parser.CreateDictionary:
		t = Traits{Tag: "CREATE TEXT SEARCH DICTIONARY", ModifyingTag: "CREATE TEXT SEARCH DICTIONARY"}
	case *parser.AlterDictionary:
		t = Traits{Tag: "ALTER TEXT SEARCH DICTIONARY", ModifyingTag: "ALTER TEXT SEARCH DICTIONARY"}
	case *parser.DropDictionary:
		t = Traits{Tag: "DROP TEXT SEARCH DICTIONARY", ModifyingTag: "DROP TEXT SEARCH DICTIONARY"}
	case *parser.CreateTemplate:
		t = Traits{Tag: "CREATE TEXT SEARCH TEMPLATE", ModifyingTag: "CREATE TEXT SEARCH TEMPLATE"}
	case *parser.AlterTemplate:
		t = Traits{Tag: "ALTER TEXT SEARCH TEMPLATE", ModifyingTag: "ALTER TEXT SEARCH TEMPLATE"}
	case *parser.DropTemplate:
		t = Traits{Tag: "DROP TEXT SEARCH TEMPLATE", ModifyingTag: "DROP TEXT SEARCH TEMPLATE"}
	case *parser.CreateCollation:
		t = Traits{Tag: "CREATE COLLATION", ModifyingTag: "CREATE COLLATION"}
	case *parser.AlterCollation:
		t = Traits{Tag: "ALTER COLLATION", ModifyingTag: "ALTER COLLATION"}
	case *parser.DropCollation:
		t = Traits{Tag: "DROP COLLATION", ModifyingTag: "DROP COLLATION"}
	case *parser.CreateStatistics:
		t = Traits{Tag: "CREATE STATISTICS", ModifyingTag: "CREATE STATISTICS"}
	case *parser.DropStatistics:
		t = Traits{Tag: "DROP STATISTICS", ModifyingTag: "DROP STATISTICS"}
	case *parser.AlterStatisticsTarget:
		t = Traits{Tag: "ALTER STATISTICS", ModifyingTag: "ALTER STATISTICS"}
	case *parser.AlterStatisticsRename:
		t = Traits{Tag: "ALTER STATISTICS", ModifyingTag: "ALTER STATISTICS"}
	case *parser.AlterStatisticsSchema:
		t = Traits{Tag: "ALTER STATISTICS", ModifyingTag: "ALTER STATISTICS"}
	case *parser.CreateConversion:
		t = Traits{Tag: "CREATE CONVERSION", ModifyingTag: "CREATE CONVERSION"}
	case *parser.AlterConversion:
		t = Traits{Tag: "ALTER CONVERSION", ModifyingTag: "ALTER CONVERSION"}
	case *parser.DropConversion:
		t = Traits{Tag: "DROP CONVERSION", ModifyingTag: "DROP CONVERSION"}
	case *parser.CreateAggregate:
		t = Traits{Tag: "CREATE AGGREGATE", ModifyingTag: "CREATE AGGREGATE"}
	case *parser.CreateTransform:
		t = Traits{Tag: "CREATE TRANSFORM", ModifyingTag: "CREATE TRANSFORM"}
	case *parser.DropTransform:
		t = Traits{Tag: "DROP TRANSFORM", ModifyingTag: "DROP TRANSFORM"}
	case *parser.CreateCast:
		t = Traits{Tag: "CREATE CAST", ModifyingTag: "CREATE CAST"}
	case *parser.DropCast:
		t = Traits{Tag: "DROP CAST", ModifyingTag: "DROP CAST"}
	case *parser.CreateFunction:
		t = Traits{}
		t.Tag = "CREATE FUNCTION"
		if s.Procedure {
			t.Tag = "CREATE PROCEDURE"
		}
		t.ModifyingTag = t.Tag
	case *parser.CreateLanguage:
		t = Traits{Tag: "CREATE LANGUAGE", ModifyingTag: "CREATE LANGUAGE"}
	case *parser.AlterLanguage:
		t = Traits{Tag: "ALTER LANGUAGE", ModifyingTag: "ALTER LANGUAGE"}
	case *parser.DropLanguage:
		t = Traits{Tag: "DROP LANGUAGE", ModifyingTag: "DROP LANGUAGE"}
	case *parser.Do:
		t = Traits{Tag: "DO"}
	case *parser.AlterRoutine:
		t = Traits{}
		t.Tag = routineAlterCommandTag(s.Kind)
		t.ModifyingTag = t.Tag
	case *parser.DropRoutine:
		t = Traits{}
		t.Tag = routineDropCommandTag(s.Kind)
		t.ModifyingTag = t.Tag
	case *parser.CreateOperator:
		t = Traits{Tag: "CREATE OPERATOR", ModifyingTag: "CREATE OPERATOR"}
	case *parser.AlterOperator:
		t = Traits{Tag: "ALTER OPERATOR", ModifyingTag: "ALTER OPERATOR"}
	case *parser.DropOperator:
		t = Traits{Tag: "DROP OPERATOR", ModifyingTag: "DROP OPERATOR"}
	case *parser.CreateOperatorFamily:
		t = Traits{Tag: "CREATE OPERATOR FAMILY", ModifyingTag: "CREATE OPERATOR FAMILY"}
	case *parser.AlterOperatorFamily:
		t = Traits{Tag: "ALTER OPERATOR FAMILY", ModifyingTag: "ALTER OPERATOR FAMILY"}
	case *parser.DropOperatorFamily:
		t = Traits{Tag: "DROP OPERATOR FAMILY", ModifyingTag: "DROP OPERATOR FAMILY"}
	case *parser.CreateAccessMethod:
		t = Traits{Tag: "CREATE ACCESS METHOD", ModifyingTag: "CREATE ACCESS METHOD"}
	case *parser.DropAccessMethod:
		t = Traits{Tag: "DROP ACCESS METHOD", ModifyingTag: "DROP ACCESS METHOD"}
	case *parser.CreateOperatorClass:
		t = Traits{Tag: "CREATE OPERATOR CLASS", ModifyingTag: "CREATE OPERATOR CLASS"}
	case *parser.AlterOperatorClass:
		t = Traits{Tag: "ALTER OPERATOR CLASS", ModifyingTag: "ALTER OPERATOR CLASS"}
	case *parser.DropOperatorClass:
		t = Traits{Tag: "DROP OPERATOR CLASS", ModifyingTag: "DROP OPERATOR CLASS"}
	case *parser.CreateRole:
		t = Traits{Tag: "CREATE ROLE", ModifyingTag: "CREATE ROLE"}
	case *parser.AlterRole:
		t = Traits{Tag: "ALTER ROLE", ModifyingTag: "ALTER ROLE"}
	case *parser.RenameRole:
		t = Traits{Tag: "ALTER ROLE", ModifyingTag: "ALTER ROLE"}
	case *parser.AlterRoleSettings:
		t = Traits{Tag: "ALTER ROLE", ModifyingTag: "ALTER ROLE"}
	case *parser.AlterDatabaseSettings:
		t = Traits{Tag: "ALTER DATABASE", ModifyingTag: "ALTER DATABASE"}
	case *parser.DropRole:
		t = Traits{Tag: "DROP ROLE", ModifyingTag: "DROP ROLE"}
	case *parser.Subscription:
		t = Traits{}
		switch s.Action {
		case "create":
			t.Tag = "CREATE SUBSCRIPTION"
		case "drop":
			t.Tag = "DROP SUBSCRIPTION"
		default:
			t.Tag = "ALTER SUBSCRIPTION"
		}
		t.ModifyingTag = t.Tag
	case *parser.Publication:
		t = Traits{}
		switch s.Action {
		case parser.PublicationActionCreate:
			t.Tag = "CREATE PUBLICATION"
		case parser.PublicationActionDrop:
			t.Tag = "DROP PUBLICATION"
		default:
			t.Tag = "ALTER PUBLICATION"
		}
		t.ModifyingTag = t.Tag
	case *parser.CreateEventTrigger:
		t = Traits{Tag: "CREATE EVENT TRIGGER", ModifyingTag: "CREATE EVENT TRIGGER"}
	case *parser.AlterEventTrigger:
		t = Traits{Tag: "ALTER EVENT TRIGGER", ModifyingTag: "ALTER EVENT TRIGGER"}
	case *parser.DropEventTrigger:
		t = Traits{Tag: "DROP EVENT TRIGGER", ModifyingTag: "DROP EVENT TRIGGER"}
	case *parser.CreateTrigger:
		t = Traits{Tag: "CREATE TRIGGER", ModifyingTag: "CREATE TRIGGER"}
	case *parser.AlterTrigger:
		t = Traits{Tag: "ALTER TRIGGER", ModifyingTag: "ALTER TRIGGER"}
	case *parser.DropTrigger:
		t = Traits{Tag: "DROP TRIGGER", ModifyingTag: "DROP TRIGGER"}
	case *parser.CreateRule:
		t = Traits{Tag: "CREATE RULE", ModifyingTag: "CREATE RULE"}
	case *parser.AlterRule:
		t = Traits{Tag: "ALTER RULE", ModifyingTag: "ALTER RULE"}
	case *parser.DropRule:
		t = Traits{Tag: "DROP RULE", ModifyingTag: "DROP RULE"}
	case *parser.CreatePolicy:
		t = Traits{Tag: "CREATE POLICY", ModifyingTag: "CREATE POLICY"}
	case *parser.AlterPolicy:
		t = Traits{Tag: "ALTER POLICY", ModifyingTag: "ALTER POLICY"}
	case *parser.DropPolicy:
		t = Traits{Tag: "DROP POLICY", ModifyingTag: "DROP POLICY"}
	case *parser.CreateExtension:
		t = Traits{Tag: "CREATE EXTENSION", ModifyingTag: "CREATE EXTENSION"}
	case *parser.DropExtension:
		t = Traits{Tag: "DROP EXTENSION", ModifyingTag: "DROP EXTENSION"}
	case *parser.AlterExtensionUpdate:
		t = Traits{Tag: "ALTER EXTENSION", ModifyingTag: "ALTER EXTENSION"}
	case *parser.AlterExtension:
		t = Traits{Tag: "ALTER EXTENSION", ModifyingTag: "ALTER EXTENSION"}
	case *parser.AlterOwner:
		// Keep the ownership family closed rather than uppercasing arbitrary AST text.
		t = Traits{}
		switch s.Kind {
		case parser.AlterOwnerKindStatistics:
			t.Tag = "ALTER STATISTICS"
		case parser.AlterOwnerKindTable:
			t.Tag = "ALTER TABLE"
		case parser.AlterOwnerKindType:
			t.Tag = "ALTER TYPE"
		case parser.AlterOwnerKindDomain:
			t.Tag = "ALTER DOMAIN"
		case parser.AlterOwnerKindDatabase:
			t.Tag = "ALTER DATABASE"
		case parser.AlterOwnerKindTablespace:
			t.Tag = "ALTER TABLESPACE"
		case parser.AlterOwnerKindLargeObject:
			t.Tag = "ALTER LARGE OBJECT"
		default:
			t.Tag = ""
		}
		switch s.Kind {
		case parser.AlterOwnerKindStatistics:
			t.ModifyingTag = "ALTER STATISTICS"
		case parser.AlterOwnerKindDatabase:
			t.ModifyingTag = "ALTER DATABASE"
		case parser.AlterOwnerKindTablespace:
			t.ModifyingTag = "ALTER TABLESPACE"
		case parser.AlterOwnerKindLargeObject:
			t.ModifyingTag = "ALTER LARGE OBJECT"
		case parser.AlterOwnerKindType:
			t.ModifyingTag = "ALTER TYPE"
		case parser.AlterOwnerKindDomain:
			t.ModifyingTag = "ALTER DOMAIN"
		case parser.AlterOwnerKindMaterializedView:
			t.ModifyingTag = "ALTER MATERIALIZED VIEW"
		default:
			t.ModifyingTag = "ALTER TABLE"
		}
	case *parser.ReassignOwned:
		t = Traits{Tag: "REASSIGN OWNED", ModifyingTag: "REASSIGN OWNED"}
	case *parser.DropOwned:
		t = Traits{Tag: "DROP OWNED", ModifyingTag: "DROP OWNED"}
	case *parser.AlterDefaultPrivileges:
		t = Traits{Tag: "ALTER DEFAULT PRIVILEGES", ModifyingTag: "ALTER DEFAULT PRIVILEGES"}
	case *parser.ObjectGrant:
		t = Traits{}
		if s.Revoke {
			t.Tag = "REVOKE"
		} else {
			t.Tag = "GRANT"
		}
		t.ModifyingTag = t.Tag
	case *parser.RoleMembership:
		t = Traits{}
		if s.Alias {
			t.Tag = "ALTER ROLE"
		} else if s.Revoke {
			t.Tag = "REVOKE ROLE"
		} else {
			t.Tag = "GRANT ROLE"
		}
		t.ModifyingTag = t.Tag
	case *parser.RoleSelection:
		t = Traits{}
		t.Tag = "SET"
		if s.ResetCommand {
			t.Tag = "RESET"
		}
	case *parser.SessionAuthorization:
		t = Traits{}
		t.Tag = "SET"
		if s.ResetCommand {
			t.Tag = "RESET"
		}
	case *parser.SetConstraints:
		t = Traits{Tag: "SET CONSTRAINTS"}
	case *parser.Set:
		t = Traits{Tag: "SET"}
	case *parser.TransactionCharacteristics:
		t = Traits{Tag: "SET"}
	case *parser.Reset:
		t = Traits{Tag: "RESET"}
	case *parser.TransactionControl:
		t = Traits{}
		switch s.Kind {
		case parser.KindStart:
			t.Tag = "BEGIN"
		case parser.KindCommit:
			t.Tag, t.AbortedTag = "COMMIT", "ROLLBACK"
		case parser.KindRollback:
			t.Tag = "ROLLBACK"
		case parser.KindPrepareTransaction:
			t.Tag = "PREPARE TRANSACTION"
		case parser.KindCommitPrepared:
			t.Tag = "COMMIT PREPARED"
		case parser.KindRollbackPrepared:
			t.Tag = "ROLLBACK PREPARED"
		default:
			t.Tag = ""
		}
	case *parser.SavepointControl:
		t = Traits{}
		switch s.Kind {
		case parser.CreateSavepoint:
			t.Tag = "SAVEPOINT"
		case parser.RollbackSavepoint:
			t.Tag = "ROLLBACK"
		case parser.ReleaseSavepoint:
			t.Tag = "RELEASE"
		default:
			t.Tag = ""
		}
	case *parser.PrepareSQL:
		t = Traits{Tag: "PREPARE"}
	case *parser.ExecuteSQL:
		// Successful execution still classifies the resolved body's command.
		// The outer utility needs its own tag for pre-lookup admission errors.
		t = Traits{Tag: "EXECUTE"}
	case *parser.DeallocateSQL:
		t = Traits{}
		if s.All {
			t.Tag = "DEALLOCATE ALL"
		} else {
			t.Tag = "DEALLOCATE"
		}
	case *parser.DeclareCursor:
		t = Traits{Tag: "DECLARE CURSOR", ReadOnlyExempt: true}
	case *parser.FetchCursor:
		t = Traits{ReadOnlyExempt: true}
		t.Tag, t.Counted = "FETCH", true
		if s.Move {
			t.Tag, t.Counted = "MOVE", true
		}
	case *parser.CloseCursor:
		t = Traits{ReadOnlyExempt: true}
		if s.All {
			t.Tag = "CLOSE CURSOR ALL"
		} else {
			t.Tag = "CLOSE CURSOR"
		}
	case *parser.Listen:
		t = Traits{Tag: "LISTEN"}
	case *parser.Unlisten:
		t = Traits{Tag: "UNLISTEN"}
	case *parser.Notify:
		t = Traits{Tag: "NOTIFY"}
	case *parser.Discard:
		t = Traits{}
		switch s.Category {
		case parser.DiscardAll:
			t.Tag = "DISCARD ALL"
		case parser.DiscardPlans:
			t.Tag = "DISCARD PLANS"
		case parser.DiscardSequences:
			t.Tag = "DISCARD SEQUENCES"
		case parser.DiscardTemp:
			t.Tag = "DISCARD TEMP"
		default:
			t.Tag = ""
		}
	case *parser.Truncate:
		t = Traits{Tag: "TRUNCATE TABLE", ModifyingTag: "TRUNCATE TABLE"}
	case *parser.LockTable:
		t = Traits{Tag: "LOCK TABLE"}
	case *parser.Comment:
		t = Traits{Tag: "COMMENT", ModifyingTag: "COMMENT"}
	}
	return t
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
