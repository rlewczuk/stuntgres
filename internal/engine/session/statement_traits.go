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
func selectLockTag(mode parser.RowLockClauseMode) (tag, suffix string) {
	switch mode {
	case parser.RowLockClauseModeUpdate:
		return "SELECT FOR UPDATE", ""
	case parser.RowLockClauseModeNoKeyUpdate:
		return "SELECT FOR NO KEY UPDATE", ""
	case parser.RowLockClauseModeShare:
		return "SELECT FOR SHARE", ""
	case parser.RowLockClauseModeKeyShare:
		return "SELECT FOR KEY SHARE", ""
	}
	// The grammar produces no other mode; the name stays defined for any.
	// Defer formatting until the refusal name is requested.
	return "SELECT ", string(mode)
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
	// modifyingTag is the whole constant refusal tag unless a suffix is present.
	// modifyingTagSuffix is formatted only by the accessor.
	modifyingTag       string
	modifyingTagSuffix string
	// ReadOnlyExempt: a read-only transaction skips the utility refusal for
	// the statement; data statements check their own targets.
	ReadOnlyExempt bool
	// EventTag is the command tag that event triggers see for the statement.
	EventTag string
	// EventEligible: the statement fires ddl_command_start and
	// ddl_command_end event triggers.
	EventEligible bool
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

// ModifyingTag names the command that a read-only transaction refuses.
// It is empty when the statement does not modify anything.
func (t Traits) ModifyingTag() string {
	if t.modifyingTagSuffix == "" {
		return t.modifyingTag
	}
	return t.modifyingTag + t.modifyingTagSuffix
}

// EventCommand returns the command tag that event triggers see for the
// statement and whether it fires command events. The tag is classified from
// syntax, before any affected object is resolved.
func (t Traits) EventCommand() (tag string, eligible bool) {
	return t.EventTag, t.EventEligible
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
		t = Traits{Tag: "INSERT", Counted: true, InsertTag: true, modifyingTag: "INSERT", ReadOnlyExempt: true}
	case *parser.Update:
		t = Traits{Tag: "UPDATE", Counted: true, modifyingTag: "UPDATE", ReadOnlyExempt: true}
	case *parser.Delete:
		t = Traits{Tag: "DELETE", Counted: true, modifyingTag: "DELETE", ReadOnlyExempt: true}
	case *parser.Merge:
		t = Traits{Tag: "MERGE", Counted: true, modifyingTag: "MERGE", ReadOnlyExempt: true}
	case *parser.Select:
		t = Traits{Tag: "SELECT", Counted: true, ReadOnlyExempt: true}
		if s.Locking != nil {
			t.modifyingTag, t.modifyingTagSuffix = selectLockTag(s.Locking[0].Mode)
		} else if parser.HasModifyingCTE(stmt) {
			t.modifyingTag = "SELECT"
		}
	case *parser.Show:
		t = Traits{Tag: "SHOW"}
	case *parser.Copy:
		// Protocol stream execution shares this count; embedded Execute retains CopyBoundary.
		t = Traits{Tag: "COPY", Counted: true, ReadOnlyExempt: true}
		if s.From {
			t.modifyingTag = "COPY FROM"
		}
	case *parser.CreateQueryTable:
		t = Traits{EventEligible: true}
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
			t.modifyingTag = "CREATE MATERIALIZED VIEW"
		case parser.SelectInto:
			t.modifyingTag = "SELECT INTO"
		default:
			t.modifyingTag = "CREATE TABLE AS"
		}
		if s.Form == parser.SelectInto {
			t.EventTag = "SELECT INTO"
		} else {
			t.EventTag = QueryCreationUtilityTag(s.Form)
		}
	case *parser.ForeignDDL:
		t = Traits{EventEligible: true}
		t.Tag = ForeignDDLTag(s)
		t.modifyingTag = t.Tag
		t.EventTag = t.Tag
	case *parser.CreateDatabaseStmt:
		t = Traits{Tag: "CREATE DATABASE", modifyingTag: "CREATE DATABASE"}
	case *parser.DropDatabaseStmt:
		t = Traits{Tag: "DROP DATABASE", modifyingTag: "DROP DATABASE"}
	case *parser.AlterDatabaseStmt:
		t = Traits{Tag: "ALTER DATABASE", modifyingTag: "ALTER DATABASE"}
	case *parser.CreateTablespace:
		t = Traits{Tag: "CREATE TABLESPACE", modifyingTag: "CREATE TABLESPACE"}
	case *parser.AlterTablespaceRename:
		t = Traits{Tag: "ALTER TABLESPACE", modifyingTag: "ALTER TABLESPACE"}
	case *parser.DropTablespace:
		t = Traits{Tag: "DROP TABLESPACE", modifyingTag: "DROP TABLESPACE"}
	case *parser.Load:
		t = Traits{Tag: "LOAD"}
	case *parser.SecurityLabel:
		t = Traits{Tag: "SECURITY LABEL", modifyingTag: "SECURITY LABEL", EventTag: "SECURITY LABEL"}
		// REL_18_6 routes SecLabelStmt through ProcessUtilitySlow only
		// for EventTriggerSupportsObjectType targets. Subscription is
		// deliberately eligible despite using shared-object label storage.
		switch s.Kind {
		case parser.SecurityLabelKindTable, parser.SecurityLabelKindColumn, parser.SecurityLabelKindSequence, parser.SecurityLabelKindView, parser.SecurityLabelKindMaterializedView, parser.SecurityLabelKindIndex, parser.SecurityLabelKindForeignTable,
			parser.SecurityLabelKindCollation, parser.SecurityLabelKindConversion, parser.SecurityLabelKindStatistics, parser.SecurityLabelKindTextSearchParser, parser.SecurityLabelKindTextSearchDictionary,
			parser.SecurityLabelKindTextSearchTemplate, parser.SecurityLabelKindTextSearchConfiguration, parser.SecurityLabelKindAccessMethod, parser.SecurityLabelKindExtension,
			parser.SecurityLabelKindForeignDataWrapper, parser.SecurityLabelKindLanguage, parser.SecurityLabelKindPublication, parser.SecurityLabelKindSchema, parser.SecurityLabelKindServer, parser.SecurityLabelKindSubscription,
			parser.SecurityLabelKindType, parser.SecurityLabelKindDomain, parser.SecurityLabelKindAggregate, parser.SecurityLabelKindFunction, parser.SecurityLabelKindProcedure, parser.SecurityLabelKindRoutine, parser.SecurityLabelKindLargeObject:
			t.EventEligible = true
		}
	case *parser.Checkpoint:
		t = Traits{Tag: "CHECKPOINT"}
	case *parser.AlterSystem:
		t = Traits{Tag: "ALTER SYSTEM"}
	case *parser.CreateTable:
		t = Traits{Tag: "CREATE TABLE", modifyingTag: "CREATE TABLE", EventTag: "CREATE TABLE", EventEligible: true}
	case *parser.DropTable:
		t = Traits{Tag: "DROP TABLE", modifyingTag: "DROP TABLE", EventTag: "DROP TABLE", EventEligible: true}
	case *parser.AlterTable:
		t = Traits{EventEligible: true}
		t.Tag = "ALTER TABLE"
		if s.Materialized {
			t.Tag = "ALTER MATERIALIZED VIEW"
		}
		t.modifyingTag = t.Tag
		t.EventTag = t.Tag
	case *parser.AlterTableAllInTablespace:
		t = Traits{EventEligible: true}
		t.Tag = "ALTER TABLE"
		if s.Materialized {
			t.Tag = "ALTER MATERIALIZED VIEW"
		}
		t.modifyingTag = t.Tag
		t.EventTag = t.Tag
	case *parser.AlterTableDefault:
		t = Traits{Tag: "ALTER TABLE", modifyingTag: "ALTER TABLE", EventTag: "ALTER TABLE", EventEligible: true}
	case *parser.AlterTableOf:
		t = Traits{Tag: "ALTER TABLE", modifyingTag: "ALTER TABLE", EventTag: "ALTER TABLE", EventEligible: true}
	case *parser.AlterTableAttachPartition:
		t = Traits{Tag: "ALTER TABLE", modifyingTag: "ALTER TABLE", EventTag: "ALTER TABLE", EventEligible: true}
	case *parser.AlterTableDetachPartition:
		t = Traits{Tag: "ALTER TABLE", modifyingTag: "ALTER TABLE", EventTag: "ALTER TABLE"}
		// Concurrent detach, like concurrent index creation, owns independently
		// committed phases rather than the lexical event utility's one journal.
		t.EventEligible = s.Mode != parser.DetachConcurrent
	case *parser.AlterTableRenameColumn:
		t = Traits{Tag: "ALTER TABLE", modifyingTag: "ALTER TABLE", EventTag: "ALTER TABLE", EventEligible: true}
	case *parser.AlterTableRenameTable:
		t = Traits{Tag: "ALTER TABLE", modifyingTag: "ALTER TABLE", EventTag: "ALTER TABLE", EventEligible: true}
	case *parser.AlterTableSetSchema:
		t = Traits{Tag: "ALTER TABLE", modifyingTag: "ALTER TABLE", EventTag: "ALTER TABLE", EventEligible: true}
	case *parser.AlterTableRenameConstraint:
		t = Traits{Tag: "ALTER TABLE", modifyingTag: "ALTER TABLE", EventTag: "ALTER TABLE", EventEligible: true}
	case *parser.CreateRange:
		t = Traits{Tag: "CREATE TYPE", modifyingTag: "CREATE TYPE", EventTag: "CREATE TYPE", EventEligible: true}
	case *parser.CreateEnum:
		t = Traits{Tag: "CREATE TYPE", modifyingTag: "CREATE TYPE", EventTag: "CREATE TYPE", EventEligible: true}
	case *parser.CreateComposite:
		t = Traits{Tag: "CREATE TYPE", modifyingTag: "CREATE TYPE", EventTag: "CREATE TYPE", EventEligible: true}
	case *parser.AlterEnum:
		t = Traits{Tag: "ALTER TYPE", modifyingTag: "ALTER TYPE", EventTag: "ALTER TYPE", EventEligible: true}
	case *parser.AlterComposite:
		t = Traits{Tag: "ALTER TYPE", modifyingTag: "ALTER TYPE", EventTag: "ALTER TYPE", EventEligible: true}
	case *parser.AlterType:
		t = Traits{Tag: "ALTER TYPE", modifyingTag: "ALTER TYPE", EventTag: "ALTER TYPE", EventEligible: true}
	case *parser.DropType:
		t = Traits{Tag: "DROP TYPE", modifyingTag: "DROP TYPE", EventTag: "DROP TYPE", EventEligible: true}
	case *parser.CreateDomain:
		t = Traits{Tag: "CREATE DOMAIN", modifyingTag: "CREATE DOMAIN", EventTag: "CREATE DOMAIN", EventEligible: true}
	case *parser.DropDomain:
		t = Traits{Tag: "DROP DOMAIN", modifyingTag: "DROP DOMAIN", EventTag: "DROP DOMAIN", EventEligible: true}
	case *parser.AlterDomain:
		t = Traits{Tag: "ALTER DOMAIN", modifyingTag: "ALTER DOMAIN", EventTag: "ALTER DOMAIN", EventEligible: true}
	case *parser.CreateIndex:
		t = Traits{Tag: "CREATE INDEX", modifyingTag: "CREATE INDEX", EventTag: "CREATE INDEX"}
		// Incumbent CONCURRENTLY CREATE owns independent publication phases,
		// not this transactional utility's one Finish boundary.
		t.EventEligible = s.Concurrent.Character == 0
	case *parser.AlterIndex:
		t = Traits{Tag: "ALTER INDEX", modifyingTag: "ALTER INDEX", EventTag: "ALTER INDEX", EventEligible: true}
	case *parser.DropIndex:
		t = Traits{Tag: "DROP INDEX", modifyingTag: "DROP INDEX", EventTag: "DROP INDEX", EventEligible: true}
	case *parser.Reindex:
		t = Traits{Tag: "REINDEX", modifyingTag: "REINDEX", EventTag: "REINDEX", EventEligible: true}
	case *parser.Vacuum:
		t = Traits{Tag: "VACUUM"}
	case *parser.Cluster:
		t = Traits{Tag: "CLUSTER", modifyingTag: "CLUSTER", ReadOnlyExempt: true}
	case *parser.Analyze:
		t = Traits{Tag: "ANALYZE"}
	case *parser.CreateView:
		t = Traits{Tag: "CREATE VIEW", modifyingTag: "CREATE VIEW", EventTag: "CREATE VIEW", EventEligible: true}
	case *parser.AlterView:
		t = Traits{EventEligible: true}
		if s.Materialized {
			t.Tag = "ALTER MATERIALIZED VIEW"
		} else {
			t.Tag = "ALTER VIEW"
		}
		t.modifyingTag = t.Tag
		t.EventTag = t.Tag
	case *parser.DropView:
		t = Traits{EventEligible: true}
		if s.Materialized {
			t.Tag = "DROP MATERIALIZED VIEW"
		} else {
			t.Tag = "DROP VIEW"
		}
		t.modifyingTag = t.Tag
		t.EventTag = t.Tag
	case *parser.RefreshMaterializedView:
		t = Traits{Tag: "REFRESH MATERIALIZED VIEW", modifyingTag: "REFRESH MATERIALIZED VIEW", EventTag: "REFRESH MATERIALIZED VIEW", EventEligible: true}
	case *parser.CreateSequence:
		t = Traits{Tag: "CREATE SEQUENCE", modifyingTag: "CREATE SEQUENCE", EventTag: "CREATE SEQUENCE", EventEligible: true}
	case *parser.AlterSequence:
		t = Traits{Tag: "ALTER SEQUENCE", modifyingTag: "ALTER SEQUENCE", EventTag: "ALTER SEQUENCE", EventEligible: true}
	case *parser.DropSequence:
		t = Traits{Tag: "DROP SEQUENCE", modifyingTag: "DROP SEQUENCE", EventTag: "DROP SEQUENCE", EventEligible: true}
	case *parser.CreateSchema:
		t = Traits{Tag: "CREATE SCHEMA", modifyingTag: "CREATE SCHEMA", EventTag: "CREATE SCHEMA", EventEligible: true}
	case *parser.AlterSchema:
		t = Traits{Tag: "ALTER SCHEMA", modifyingTag: "ALTER SCHEMA", EventTag: "ALTER SCHEMA", EventEligible: true}
	case *parser.DropSchema:
		t = Traits{Tag: "DROP SCHEMA", modifyingTag: "DROP SCHEMA", EventTag: "DROP SCHEMA", EventEligible: true}
	case *parser.CreateParser:
		t = Traits{Tag: "CREATE TEXT SEARCH PARSER", modifyingTag: "CREATE TEXT SEARCH PARSER", EventTag: "CREATE TEXT SEARCH PARSER", EventEligible: true}
	case *parser.AlterParser:
		t = Traits{Tag: "ALTER TEXT SEARCH PARSER", modifyingTag: "ALTER TEXT SEARCH PARSER", EventTag: "ALTER TEXT SEARCH PARSER", EventEligible: true}
	case *parser.DropParser:
		t = Traits{Tag: "DROP TEXT SEARCH PARSER", modifyingTag: "DROP TEXT SEARCH PARSER", EventTag: "DROP TEXT SEARCH PARSER", EventEligible: true}
	case *parser.CreateConfiguration:
		t = Traits{Tag: "CREATE TEXT SEARCH CONFIGURATION", modifyingTag: "CREATE TEXT SEARCH CONFIGURATION", EventTag: "CREATE TEXT SEARCH CONFIGURATION", EventEligible: true}
	case *parser.AlterConfiguration:
		t = Traits{Tag: "ALTER TEXT SEARCH CONFIGURATION", modifyingTag: "ALTER TEXT SEARCH CONFIGURATION", EventTag: "ALTER TEXT SEARCH CONFIGURATION", EventEligible: true}
	case *parser.DropConfiguration:
		t = Traits{Tag: "DROP TEXT SEARCH CONFIGURATION", modifyingTag: "DROP TEXT SEARCH CONFIGURATION", EventTag: "DROP TEXT SEARCH CONFIGURATION", EventEligible: true}
	case *parser.CreateDictionary:
		t = Traits{Tag: "CREATE TEXT SEARCH DICTIONARY", modifyingTag: "CREATE TEXT SEARCH DICTIONARY", EventTag: "CREATE TEXT SEARCH DICTIONARY", EventEligible: true}
	case *parser.AlterDictionary:
		t = Traits{Tag: "ALTER TEXT SEARCH DICTIONARY", modifyingTag: "ALTER TEXT SEARCH DICTIONARY", EventTag: "ALTER TEXT SEARCH DICTIONARY", EventEligible: true}
	case *parser.DropDictionary:
		t = Traits{Tag: "DROP TEXT SEARCH DICTIONARY", modifyingTag: "DROP TEXT SEARCH DICTIONARY", EventTag: "DROP TEXT SEARCH DICTIONARY", EventEligible: true}
	case *parser.CreateTemplate:
		t = Traits{Tag: "CREATE TEXT SEARCH TEMPLATE", modifyingTag: "CREATE TEXT SEARCH TEMPLATE", EventTag: "CREATE TEXT SEARCH TEMPLATE", EventEligible: true}
	case *parser.AlterTemplate:
		t = Traits{Tag: "ALTER TEXT SEARCH TEMPLATE", modifyingTag: "ALTER TEXT SEARCH TEMPLATE", EventTag: "ALTER TEXT SEARCH TEMPLATE", EventEligible: true}
	case *parser.DropTemplate:
		t = Traits{Tag: "DROP TEXT SEARCH TEMPLATE", modifyingTag: "DROP TEXT SEARCH TEMPLATE", EventTag: "DROP TEXT SEARCH TEMPLATE", EventEligible: true}
	case *parser.CreateCollation:
		t = Traits{Tag: "CREATE COLLATION", modifyingTag: "CREATE COLLATION", EventTag: "CREATE COLLATION", EventEligible: true}
	case *parser.AlterCollation:
		t = Traits{Tag: "ALTER COLLATION", modifyingTag: "ALTER COLLATION", EventTag: "ALTER COLLATION", EventEligible: true}
	case *parser.DropCollation:
		t = Traits{Tag: "DROP COLLATION", modifyingTag: "DROP COLLATION", EventTag: "DROP COLLATION", EventEligible: true}
	case *parser.CreateStatistics:
		t = Traits{Tag: "CREATE STATISTICS", modifyingTag: "CREATE STATISTICS", EventTag: "CREATE STATISTICS", EventEligible: true}
	case *parser.DropStatistics:
		t = Traits{Tag: "DROP STATISTICS", modifyingTag: "DROP STATISTICS", EventTag: "DROP STATISTICS", EventEligible: true}
	case *parser.AlterStatisticsTarget:
		t = Traits{Tag: "ALTER STATISTICS", modifyingTag: "ALTER STATISTICS", EventTag: "ALTER STATISTICS", EventEligible: true}
	case *parser.AlterStatisticsRename:
		t = Traits{Tag: "ALTER STATISTICS", modifyingTag: "ALTER STATISTICS", EventTag: "ALTER STATISTICS", EventEligible: true}
	case *parser.AlterStatisticsSchema:
		t = Traits{Tag: "ALTER STATISTICS", modifyingTag: "ALTER STATISTICS", EventTag: "ALTER STATISTICS", EventEligible: true}
	case *parser.CreateConversion:
		t = Traits{Tag: "CREATE CONVERSION", modifyingTag: "CREATE CONVERSION", EventTag: "CREATE CONVERSION", EventEligible: true}
	case *parser.AlterConversion:
		t = Traits{Tag: "ALTER CONVERSION", modifyingTag: "ALTER CONVERSION", EventTag: "ALTER CONVERSION", EventEligible: true}
	case *parser.DropConversion:
		t = Traits{Tag: "DROP CONVERSION", modifyingTag: "DROP CONVERSION", EventTag: "DROP CONVERSION", EventEligible: true}
	case *parser.CreateAggregate:
		t = Traits{Tag: "CREATE AGGREGATE", modifyingTag: "CREATE AGGREGATE", EventTag: "CREATE AGGREGATE", EventEligible: true}
	case *parser.CreateTransform:
		t = Traits{Tag: "CREATE TRANSFORM", modifyingTag: "CREATE TRANSFORM", EventTag: "CREATE TRANSFORM", EventEligible: true}
	case *parser.DropTransform:
		t = Traits{Tag: "DROP TRANSFORM", modifyingTag: "DROP TRANSFORM", EventTag: "DROP TRANSFORM", EventEligible: true}
	case *parser.CreateCast:
		t = Traits{Tag: "CREATE CAST", modifyingTag: "CREATE CAST", EventTag: "CREATE CAST", EventEligible: true}
	case *parser.DropCast:
		t = Traits{Tag: "DROP CAST", modifyingTag: "DROP CAST", EventTag: "DROP CAST", EventEligible: true}
	case *parser.CreateFunction:
		t = Traits{}
		t.Tag = "CREATE FUNCTION"
		if s.Procedure {
			t.Tag = "CREATE PROCEDURE"
		}
		t.modifyingTag = t.Tag
		t.EventTag, t.EventEligible = t.Tag, !s.Procedure
	case *parser.CreateLanguage:
		t = Traits{Tag: "CREATE LANGUAGE", modifyingTag: "CREATE LANGUAGE"}
	case *parser.AlterLanguage:
		t = Traits{Tag: "ALTER LANGUAGE", modifyingTag: "ALTER LANGUAGE"}
	case *parser.DropLanguage:
		t = Traits{Tag: "DROP LANGUAGE", modifyingTag: "DROP LANGUAGE"}
	case *parser.Do:
		t = Traits{Tag: "DO"}
	case *parser.AlterRoutine:
		t = Traits{EventEligible: true}
		t.Tag = routineAlterCommandTag(s.Kind)
		t.modifyingTag = t.Tag
		t.EventTag = t.Tag
	case *parser.DropRoutine:
		t = Traits{EventEligible: true}
		t.Tag = routineDropCommandTag(s.Kind)
		t.modifyingTag = t.Tag
		t.EventTag = t.Tag
	case *parser.CreateOperator:
		t = Traits{Tag: "CREATE OPERATOR", modifyingTag: "CREATE OPERATOR", EventTag: "CREATE OPERATOR", EventEligible: true}
	case *parser.AlterOperator:
		t = Traits{Tag: "ALTER OPERATOR", modifyingTag: "ALTER OPERATOR", EventTag: "ALTER OPERATOR", EventEligible: true}
	case *parser.DropOperator:
		t = Traits{Tag: "DROP OPERATOR", modifyingTag: "DROP OPERATOR", EventTag: "DROP OPERATOR", EventEligible: true}
	case *parser.CreateOperatorFamily:
		t = Traits{Tag: "CREATE OPERATOR FAMILY", modifyingTag: "CREATE OPERATOR FAMILY", EventTag: "CREATE OPERATOR FAMILY", EventEligible: true}
	case *parser.AlterOperatorFamily:
		t = Traits{Tag: "ALTER OPERATOR FAMILY", modifyingTag: "ALTER OPERATOR FAMILY", EventTag: "ALTER OPERATOR FAMILY", EventEligible: true}
	case *parser.DropOperatorFamily:
		t = Traits{Tag: "DROP OPERATOR FAMILY", modifyingTag: "DROP OPERATOR FAMILY", EventTag: "DROP OPERATOR FAMILY", EventEligible: true}
	case *parser.CreateAccessMethod:
		t = Traits{Tag: "CREATE ACCESS METHOD", modifyingTag: "CREATE ACCESS METHOD", EventTag: "CREATE ACCESS METHOD", EventEligible: true}
	case *parser.DropAccessMethod:
		t = Traits{Tag: "DROP ACCESS METHOD", modifyingTag: "DROP ACCESS METHOD", EventTag: "DROP ACCESS METHOD", EventEligible: true}
	case *parser.CreateOperatorClass:
		t = Traits{Tag: "CREATE OPERATOR CLASS", modifyingTag: "CREATE OPERATOR CLASS", EventTag: "CREATE OPERATOR CLASS", EventEligible: true}
	case *parser.AlterOperatorClass:
		t = Traits{Tag: "ALTER OPERATOR CLASS", modifyingTag: "ALTER OPERATOR CLASS", EventTag: "ALTER OPERATOR CLASS", EventEligible: true}
	case *parser.DropOperatorClass:
		t = Traits{Tag: "DROP OPERATOR CLASS", modifyingTag: "DROP OPERATOR CLASS", EventTag: "DROP OPERATOR CLASS", EventEligible: true}
	case *parser.CreateRole:
		t = Traits{Tag: "CREATE ROLE", modifyingTag: "CREATE ROLE"}
	case *parser.AlterRole:
		t = Traits{Tag: "ALTER ROLE", modifyingTag: "ALTER ROLE"}
	case *parser.RenameRole:
		t = Traits{Tag: "ALTER ROLE", modifyingTag: "ALTER ROLE"}
	case *parser.AlterRoleSettings:
		t = Traits{Tag: "ALTER ROLE", modifyingTag: "ALTER ROLE"}
	case *parser.AlterDatabaseSettings:
		t = Traits{Tag: "ALTER DATABASE", modifyingTag: "ALTER DATABASE"}
	case *parser.DropRole:
		t = Traits{Tag: "DROP ROLE", modifyingTag: "DROP ROLE"}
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
		t.modifyingTag = t.Tag
	case *parser.Publication:
		t = Traits{EventEligible: true}
		switch s.Action {
		case parser.PublicationActionCreate:
			t.Tag = "CREATE PUBLICATION"
		case parser.PublicationActionDrop:
			t.Tag = "DROP PUBLICATION"
		default:
			t.Tag = "ALTER PUBLICATION"
		}
		t.modifyingTag = t.Tag
		t.EventTag = t.Tag
	case *parser.CreateEventTrigger:
		t = Traits{Tag: "CREATE EVENT TRIGGER", modifyingTag: "CREATE EVENT TRIGGER"}
	case *parser.AlterEventTrigger:
		t = Traits{Tag: "ALTER EVENT TRIGGER", modifyingTag: "ALTER EVENT TRIGGER"}
	case *parser.DropEventTrigger:
		t = Traits{Tag: "DROP EVENT TRIGGER", modifyingTag: "DROP EVENT TRIGGER"}
	case *parser.CreateTrigger:
		t = Traits{Tag: "CREATE TRIGGER", modifyingTag: "CREATE TRIGGER", EventTag: "CREATE TRIGGER", EventEligible: true}
	case *parser.AlterTrigger:
		t = Traits{Tag: "ALTER TRIGGER", modifyingTag: "ALTER TRIGGER", EventTag: "ALTER TRIGGER", EventEligible: true}
	case *parser.DropTrigger:
		t = Traits{Tag: "DROP TRIGGER", modifyingTag: "DROP TRIGGER", EventTag: "DROP TRIGGER", EventEligible: true}
	case *parser.CreateRule:
		t = Traits{Tag: "CREATE RULE", modifyingTag: "CREATE RULE", EventTag: "CREATE RULE", EventEligible: true}
	case *parser.AlterRule:
		t = Traits{Tag: "ALTER RULE", modifyingTag: "ALTER RULE", EventTag: "ALTER RULE", EventEligible: true}
	case *parser.DropRule:
		t = Traits{Tag: "DROP RULE", modifyingTag: "DROP RULE", EventTag: "DROP RULE", EventEligible: true}
	case *parser.CreatePolicy:
		t = Traits{Tag: "CREATE POLICY", modifyingTag: "CREATE POLICY", EventTag: "CREATE POLICY", EventEligible: true}
	case *parser.AlterPolicy:
		t = Traits{Tag: "ALTER POLICY", modifyingTag: "ALTER POLICY", EventTag: "ALTER POLICY", EventEligible: true}
	case *parser.DropPolicy:
		t = Traits{Tag: "DROP POLICY", modifyingTag: "DROP POLICY", EventTag: "DROP POLICY", EventEligible: true}
	case *parser.CreateExtension:
		t = Traits{Tag: "CREATE EXTENSION", modifyingTag: "CREATE EXTENSION", EventTag: "CREATE EXTENSION", EventEligible: true}
	case *parser.DropExtension:
		t = Traits{Tag: "DROP EXTENSION", modifyingTag: "DROP EXTENSION", EventTag: "DROP EXTENSION", EventEligible: true}
	case *parser.AlterExtensionUpdate:
		t = Traits{Tag: "ALTER EXTENSION", modifyingTag: "ALTER EXTENSION", EventTag: "ALTER EXTENSION", EventEligible: true}
	case *parser.AlterExtension:
		t = Traits{Tag: "ALTER EXTENSION", modifyingTag: "ALTER EXTENSION", EventTag: "ALTER EXTENSION", EventEligible: true}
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
			t.modifyingTag = "ALTER STATISTICS"
		case parser.AlterOwnerKindDatabase:
			t.modifyingTag = "ALTER DATABASE"
		case parser.AlterOwnerKindTablespace:
			t.modifyingTag = "ALTER TABLESPACE"
		case parser.AlterOwnerKindLargeObject:
			t.modifyingTag = "ALTER LARGE OBJECT"
		case parser.AlterOwnerKindType:
			t.modifyingTag = "ALTER TYPE"
		case parser.AlterOwnerKindDomain:
			t.modifyingTag = "ALTER DOMAIN"
		case parser.AlterOwnerKindMaterializedView:
			t.modifyingTag = "ALTER MATERIALIZED VIEW"
		default:
			t.modifyingTag = "ALTER TABLE"
		}
		switch s.Kind {
		case parser.AlterOwnerKindStatistics:
			t.EventTag, t.EventEligible = "ALTER STATISTICS", true
		case parser.AlterOwnerKindTable:
			t.EventTag, t.EventEligible = "ALTER TABLE", true
		case parser.AlterOwnerKindType:
			t.EventTag, t.EventEligible = "ALTER TYPE", true
		case parser.AlterOwnerKindDomain:
			t.EventTag, t.EventEligible = "ALTER DOMAIN", true
		case parser.AlterOwnerKindLargeObject:
			t.EventTag, t.EventEligible = "ALTER LARGE OBJECT", true
		case parser.AlterOwnerKindMaterializedView:
			t.EventTag, t.EventEligible = "ALTER MATERIALIZED VIEW", true
		}
	case *parser.ReassignOwned:
		t = Traits{Tag: "REASSIGN OWNED", modifyingTag: "REASSIGN OWNED"}
	case *parser.DropOwned:
		t = Traits{Tag: "DROP OWNED", modifyingTag: "DROP OWNED", EventTag: "DROP OWNED", EventEligible: true}
	case *parser.AlterDefaultPrivileges:
		t = Traits{Tag: "ALTER DEFAULT PRIVILEGES", modifyingTag: "ALTER DEFAULT PRIVILEGES", EventTag: "ALTER DEFAULT PRIVILEGES", EventEligible: true}
	case *parser.ObjectGrant:
		t = Traits{}
		if s.Revoke {
			t.Tag = "REVOKE"
		} else {
			t.Tag = "GRANT"
		}
		t.modifyingTag = t.Tag
		t.EventTag = t.Tag
		switch s.Kind {
		case parser.ObjectGrantKindDefault, parser.ObjectGrantKindSequence, parser.ObjectGrantKindForeignServer, parser.ObjectGrantKindForeignDataWrapper, parser.ObjectGrantKindFunction, parser.ObjectGrantKindProcedure, parser.ObjectGrantKindRoutine, parser.ObjectGrantKindSchema, parser.ObjectGrantKindType, parser.ObjectGrantKindDomain, parser.ObjectGrantKindLanguage, parser.ObjectGrantKindLargeObject:
			t.EventEligible = true
		}
	case *parser.RoleMembership:
		t = Traits{}
		if s.Alias {
			t.Tag = "ALTER ROLE"
		} else if s.Revoke {
			t.Tag = "REVOKE ROLE"
		} else {
			t.Tag = "GRANT ROLE"
		}
		t.modifyingTag = t.Tag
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
		t = Traits{Tag: "TRUNCATE TABLE", modifyingTag: "TRUNCATE TABLE"}
	case *parser.LockTable:
		t = Traits{Tag: "LOCK TABLE"}
	case *parser.Comment:
		t = Traits{Tag: "COMMENT", modifyingTag: "COMMENT", EventTag: "COMMENT"}
		switch s.Kind {
		case parser.CommentTable, parser.CommentView, parser.CommentColumn, parser.CommentSchema, parser.CommentSequence, parser.CommentForeignTable, parser.CommentExtension, parser.CommentTextSearchDictionary,
			parser.CommentType, parser.CommentDomain, parser.CommentIndex, parser.CommentTrigger, parser.CommentFunction, parser.CommentProcedure, parser.CommentRoutine:
			t.EventEligible = true
		}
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
