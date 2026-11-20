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

// foreignDDLTagParts defers formatting unknown foreign-data DDL actions.
func foreignDDLTagParts(s *parser.ForeignDDL) (tag, action, suffix string) {
	if s.Action == "import" {
		return "IMPORT FOREIGN SCHEMA", "", ""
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
		return foreignDDLTags[0][kind], "", ""
	case "alter":
		return foreignDDLTags[1][kind], "", ""
	case "drop":
		return foreignDDLTags[2][kind], "", ""
	}
	// The grammar produces no other action; the tag stays defined for any.
	return "", s.Action, foreignDDLTags[0][kind][len("CREATE"):]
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

// DescribeClass is how Describe answers a statement without binding it.
type DescribeClass uint8

const (
	// describeAnalyzed: the statement goes on to snapshot and analysis.
	describeAnalyzed DescribeClass = iota
	// DescribeEmpty: no parameters and no result, without further checks.
	DescribeEmpty
	// DescribeOperation: the utility's operation description, before any
	// snapshot; Execute owns its admission, read-only and block checks.
	DescribeOperation
)

// Traits are the statement traits: the facts the engine derives from one
// statement's syntax alone, before any name is resolved. StatementTraits
// declares them once per parser statement type.
type Traits struct {
	// tag is the completion tag without its row count. It is empty for a
	// statement that Execute refuses as unsupported.
	tag string
	// Counted: the completion tag ends with the row count.
	Counted bool
	// InsertTag: the completion tag has the form "INSERT 0 n".
	InsertTag bool
	// AbortedTag replaces tag when the transaction was already aborted before
	// the statement ran. It is empty when the tag does not depend on that.
	AbortedTag string
	// modifyingTag is the whole constant refusal tag unless a suffix is present.
	// modifyingTagSuffix is formatted only by the accessor.
	modifyingTag       string
	modifyingTagSuffix string
	// ReadOnlyExempt: a read-only transaction skips the utility refusal for
	// the statement; data statements check their own targets.
	ReadOnlyExempt bool
	// eventTag is the command tag that event triggers see for the statement.
	eventTag string
	// EventEligible: the statement fires ddl_command_start and
	// ddl_command_end event triggers.
	EventEligible bool
	// ExplicitUtility: the statement is a utility that the root dispatch
	// gates in explicit transactions; the root keeps the exceptions and errors.
	ExplicitUtility bool
	// TransactionalSchemaUtility: the statement runs on the transaction
	// journal. It is the bounded relation/schema/type/routine/ownership and
	// collation/conversion/cast integration boundary, including ordinary and
	// concurrent materialized refresh, not a relaxation of independent
	// standalone utility policies. Describe uses the same boundary as Execute,
	// but query-derived creation still analyzes its source.
	TransactionalSchemaUtility bool
	// EarlyStandaloneUtility: a syntax-only utility whose transaction refusal
	// must precede relation waits; other admission precedence is unchanged.
	EarlyStandaloneUtility bool
	// OutsideBlock names the command in "<command> cannot run inside a
	// transaction block". It is empty when the statement may run in a block.
	OutsideBlock  string
	foreignAction string
	foreignSuffix string
	// SnapshotStatement: the statement takes a statement snapshot before its
	// data phase.
	SnapshotStatement bool
	// SnapshotTargetAdmission: the statement's snapshot also admits its write
	// targets (DML and COPY FROM).
	SnapshotTargetAdmission bool
	// ReplacementRead: outside a transaction the statement holds the
	// catalog-replacement read fence for its whole run.
	ReplacementRead bool
	// Describe is how Describe answers the statement before it takes a
	// snapshot. Copy and the transaction controls are the root's.
	Describe DescribeClass
	// DescribeAfterSnapshot: a definition utility that answers with its
	// operation description after Describe's analysis snapshot.
	DescribeAfterSnapshot bool
	// EmptyDescription: the operation description of the statement is empty
	// (no parameters to infer, no result columns), so Describe does not bind it.
	EmptyDescription bool
	// PreparableBody: the statement may be the body of SQL PREPARE and is
	// analyzed for prepared execution.
	PreparableBody bool
	// ProtocolPlanned: the extended protocol plans the statement: a
	// preparable body, EXPLAIN, DECLARE CURSOR or query-derived creation.
	ProtocolPlanned bool
}

func (t Traits) tagText(tag string) string {
	if t.foreignSuffix == "" {
		return tag
	}
	return strings.ToUpper(t.foreignAction) + t.foreignSuffix
}

// Completion returns the completion tag base of a statement that ran in a
// transaction whose state was before, and how Execute formats the row count.
// ok is false when the statement has no completion tag.
func (t Traits) Completion(before TxState) (base string, counted bool, insert bool, ok bool) {
	base = t.tagText(t.tag)
	ok = base != ""
	if before == TxAborted && t.AbortedTag != "" {
		base = t.AbortedTag
	}
	return base, t.Counted, t.InsertTag, ok
}

// ModifyingTag names the command that a read-only transaction refuses.
// It is empty when the statement does not modify anything.
func (t Traits) ModifyingTag() string {
	if t.modifyingTagSuffix == "" {
		return t.tagText(t.modifyingTag)
	}
	return t.modifyingTag + t.modifyingTagSuffix
}

// EventCommand returns the command tag that event triggers see for the
// statement and whether it fires command events. The tag is classified from
// syntax, before any affected object is resolved.
func (t Traits) EventCommand() (tag string, eligible bool) {
	return t.tagText(t.eventTag), t.EventEligible
}

// StatementTraits returns the statement traits of stmt. It describes only
// admitted AST kinds, never SQL source text. Each parser statement type has
// exactly one clause; the clause starts with the facts that hold for every
// statement of the type and then refines the ones that depend on its fields.
// A type without a clause has the zero Traits and is refused by Execute.
func StatementTraits(stmt parser.Statement) (t Traits) {
	switch s := stmt.(type) {
	case *parser.Explain:
		t = Traits{tag: "EXPLAIN", ReplacementRead: true, ProtocolPlanned: true}
	case *parser.Call:
		t = Traits{tag: "CALL", ReadOnlyExempt: true, SnapshotStatement: true, ReplacementRead: true, PreparableBody: true, ProtocolPlanned: true}
	case *parser.Insert:
		t = Traits{tag: "INSERT", Counted: true, InsertTag: true, modifyingTag: "INSERT", ReadOnlyExempt: true, SnapshotStatement: true, SnapshotTargetAdmission: true, ReplacementRead: true, PreparableBody: true, ProtocolPlanned: true}
	case *parser.Update:
		t = Traits{tag: "UPDATE", Counted: true, modifyingTag: "UPDATE", ReadOnlyExempt: true, SnapshotStatement: true, SnapshotTargetAdmission: true, ReplacementRead: true, PreparableBody: true, ProtocolPlanned: true}
	case *parser.Delete:
		t = Traits{tag: "DELETE", Counted: true, modifyingTag: "DELETE", ReadOnlyExempt: true, SnapshotStatement: true, SnapshotTargetAdmission: true, ReplacementRead: true, PreparableBody: true, ProtocolPlanned: true}
	case *parser.Merge:
		t = Traits{tag: "MERGE", Counted: true, modifyingTag: "MERGE", ReadOnlyExempt: true, SnapshotStatement: true, SnapshotTargetAdmission: true, ReplacementRead: true, PreparableBody: true, ProtocolPlanned: true}
	case *parser.Select:
		t = Traits{tag: "SELECT", Counted: true, ReadOnlyExempt: true, SnapshotStatement: true, ReplacementRead: true, PreparableBody: true, ProtocolPlanned: true}
		if s.Locking != nil {
			t.modifyingTag, t.modifyingTagSuffix = selectLockTag(s.Locking[0].Mode)
		} else if parser.HasModifyingCTE(stmt) {
			t.modifyingTag = "SELECT"
		}
	case *parser.Show:
		t = Traits{tag: "SHOW"}
	case *parser.Copy:
		// Protocol stream execution shares this count; embedded Execute retains CopyBoundary.
		t = Traits{tag: "COPY", Counted: true, ReadOnlyExempt: true, SnapshotStatement: true, ReplacementRead: true}
		if s.From {
			t.modifyingTag = "COPY FROM"
		}
		t.SnapshotTargetAdmission = s.From
	case *parser.CreateQueryTable:
		t = Traits{EventEligible: true, ExplicitUtility: true, SnapshotStatement: true, ProtocolPlanned: true}
		switch s.Form {
		case parser.CreateTableAs, parser.SelectInto:
			if s.NoData {
				t.tag = QueryCreationUtilityTag(s.Form)
			} else {
				t.tag, t.Counted = "SELECT", true
			}
		case parser.CreateMaterializedView:
			if s.NoData {
				t.tag = QueryCreationUtilityTag(s.Form)
			} else {
				t.tag, t.Counted = "SELECT", true
			}
		default:
			t.tag = ""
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
			t.eventTag = "SELECT INTO"
		} else {
			t.eventTag = QueryCreationUtilityTag(s.Form)
		}
		t.TransactionalSchemaUtility = s.Form == parser.CreateTableAs || s.Form == parser.SelectInto || s.Form == parser.CreateMaterializedView
	case *parser.ForeignDDL:
		t = Traits{EventEligible: true, Describe: DescribeOperation, EmptyDescription: true}
		t.tag, t.foreignAction, t.foreignSuffix = foreignDDLTagParts(s)
		t.modifyingTag = t.tag
		t.eventTag = t.tag
	case *parser.CreateDatabaseStmt:
		t = Traits{tag: "CREATE DATABASE", modifyingTag: "CREATE DATABASE", ExplicitUtility: true, OutsideBlock: "CREATE DATABASE", Describe: DescribeOperation, EmptyDescription: true}
	case *parser.DropDatabaseStmt:
		t = Traits{tag: "DROP DATABASE", modifyingTag: "DROP DATABASE", ExplicitUtility: true, OutsideBlock: "DROP DATABASE", Describe: DescribeOperation, EmptyDescription: true}
	case *parser.AlterDatabaseStmt:
		t = Traits{tag: "ALTER DATABASE", modifyingTag: "ALTER DATABASE", ExplicitUtility: true, Describe: DescribeOperation, EmptyDescription: true}
		// The executor reaches the block refusal only after effect-free option
		// validation: duplicate, unknown and mixed TABLESPACE errors precede it.
		if s.SetsTablespace() {
			t.OutsideBlock = "ALTER DATABASE SET TABLESPACE"
		} else {
			t.TransactionalSchemaUtility = true
		}
	case *parser.CreateTablespace:
		t = Traits{tag: "CREATE TABLESPACE", modifyingTag: "CREATE TABLESPACE", ExplicitUtility: true, OutsideBlock: "CREATE TABLESPACE", Describe: DescribeOperation, EmptyDescription: true}
	case *parser.AlterTablespaceRename:
		t = Traits{tag: "ALTER TABLESPACE", modifyingTag: "ALTER TABLESPACE", ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.DropTablespace:
		t = Traits{tag: "DROP TABLESPACE", modifyingTag: "DROP TABLESPACE", ExplicitUtility: true, OutsideBlock: "DROP TABLESPACE", Describe: DescribeOperation, EmptyDescription: true}
	case *parser.Load:
		t = Traits{tag: "LOAD", Describe: DescribeOperation, EmptyDescription: true}
	case *parser.SecurityLabel:
		t = Traits{tag: "SECURITY LABEL", modifyingTag: "SECURITY LABEL", eventTag: "SECURITY LABEL", Describe: DescribeOperation, EmptyDescription: true}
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
		t = Traits{tag: "CHECKPOINT", Describe: DescribeOperation, EmptyDescription: true}
	case *parser.AlterSystem:
		t = Traits{tag: "ALTER SYSTEM", ExplicitUtility: true, OutsideBlock: "ALTER SYSTEM", Describe: DescribeEmpty, EmptyDescription: true}
	case *parser.CreateTable:
		t = Traits{tag: "CREATE TABLE", modifyingTag: "CREATE TABLE", eventTag: "CREATE TABLE", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, DescribeAfterSnapshot: true, EmptyDescription: true}
	case *parser.DropTable:
		t = Traits{tag: "DROP TABLE", modifyingTag: "DROP TABLE", eventTag: "DROP TABLE", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, DescribeAfterSnapshot: true, EmptyDescription: true}
	case *parser.AlterTable:
		t = Traits{EventEligible: true, TransactionalSchemaUtility: true, EmptyDescription: true}
		t.tag = "ALTER TABLE"
		if s.Materialized {
			t.tag = "ALTER MATERIALIZED VIEW"
		}
		t.modifyingTag = t.tag
		t.eventTag = t.tag
	case *parser.AlterTableAllInTablespace:
		t = Traits{EventEligible: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
		t.tag = "ALTER TABLE"
		if s.Materialized {
			t.tag = "ALTER MATERIALIZED VIEW"
		}
		t.modifyingTag = t.tag
		t.eventTag = t.tag
	case *parser.AlterTableDefault:
		t = Traits{tag: "ALTER TABLE", modifyingTag: "ALTER TABLE", eventTag: "ALTER TABLE", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, EmptyDescription: true}
	case *parser.AlterTableOf:
		t = Traits{tag: "ALTER TABLE", modifyingTag: "ALTER TABLE", eventTag: "ALTER TABLE", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, DescribeAfterSnapshot: true, EmptyDescription: true}
	case *parser.AlterTableAttachPartition:
		t = Traits{tag: "ALTER TABLE", modifyingTag: "ALTER TABLE", eventTag: "ALTER TABLE", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, DescribeAfterSnapshot: true, EmptyDescription: true}
	case *parser.AlterTableDetachPartition:
		t = Traits{tag: "ALTER TABLE", modifyingTag: "ALTER TABLE", eventTag: "ALTER TABLE", ExplicitUtility: true, TransactionalSchemaUtility: true, DescribeAfterSnapshot: true, EmptyDescription: true}
		// Concurrent detach, like concurrent index creation, owns independently
		// committed phases rather than the lexical event utility's one journal.
		t.EventEligible = s.Mode != parser.DetachConcurrent
		t.EarlyStandaloneUtility = s.Mode == parser.DetachConcurrent
	case *parser.AlterTableRenameColumn:
		t = Traits{tag: "ALTER TABLE", modifyingTag: "ALTER TABLE", eventTag: "ALTER TABLE", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, EmptyDescription: true}
	case *parser.AlterTableRenameTable:
		t = Traits{tag: "ALTER TABLE", modifyingTag: "ALTER TABLE", eventTag: "ALTER TABLE", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, EmptyDescription: true}
	case *parser.AlterTableSetSchema:
		t = Traits{tag: "ALTER TABLE", modifyingTag: "ALTER TABLE", eventTag: "ALTER TABLE", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, EmptyDescription: true}
	case *parser.AlterTableRenameConstraint:
		t = Traits{tag: "ALTER TABLE", modifyingTag: "ALTER TABLE", eventTag: "ALTER TABLE", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeEmpty}
	case *parser.CreateRange:
		t = Traits{tag: "CREATE TYPE", modifyingTag: "CREATE TYPE", eventTag: "CREATE TYPE", EventEligible: true, EmptyDescription: true}
	case *parser.CreateEnum:
		t = Traits{tag: "CREATE TYPE", modifyingTag: "CREATE TYPE", eventTag: "CREATE TYPE", EventEligible: true, EmptyDescription: true}
	case *parser.CreateComposite:
		t = Traits{tag: "CREATE TYPE", modifyingTag: "CREATE TYPE", eventTag: "CREATE TYPE", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, EmptyDescription: true}
	case *parser.AlterEnum:
		t = Traits{tag: "ALTER TYPE", modifyingTag: "ALTER TYPE", eventTag: "ALTER TYPE", EventEligible: true, EmptyDescription: true}
	case *parser.AlterComposite:
		t = Traits{tag: "ALTER TYPE", modifyingTag: "ALTER TYPE", eventTag: "ALTER TYPE", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, DescribeAfterSnapshot: true, EmptyDescription: true}
	case *parser.AlterType:
		t = Traits{tag: "ALTER TYPE", modifyingTag: "ALTER TYPE", eventTag: "ALTER TYPE", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, DescribeAfterSnapshot: true, EmptyDescription: true}
	case *parser.DropType:
		t = Traits{tag: "DROP TYPE", modifyingTag: "DROP TYPE", eventTag: "DROP TYPE", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, DescribeAfterSnapshot: true, EmptyDescription: true}
	case *parser.CreateDomain:
		t = Traits{tag: "CREATE DOMAIN", modifyingTag: "CREATE DOMAIN", eventTag: "CREATE DOMAIN", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, EmptyDescription: true}
	case *parser.DropDomain:
		t = Traits{tag: "DROP DOMAIN", modifyingTag: "DROP DOMAIN", eventTag: "DROP DOMAIN", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.AlterDomain:
		t = Traits{tag: "ALTER DOMAIN", modifyingTag: "ALTER DOMAIN", eventTag: "ALTER DOMAIN", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.CreateIndex:
		t = Traits{tag: "CREATE INDEX", modifyingTag: "CREATE INDEX", eventTag: "CREATE INDEX", ExplicitUtility: true, EarlyStandaloneUtility: true, EmptyDescription: true}
		// Incumbent CONCURRENTLY CREATE owns independent publication phases,
		// not this transactional utility's one Finish boundary.
		t.EventEligible = s.Concurrent.Character == 0
		if s.Concurrent.Character != 0 {
			t.OutsideBlock = "CREATE INDEX CONCURRENTLY"
		}
	case *parser.AlterIndex:
		t = Traits{tag: "ALTER INDEX", modifyingTag: "ALTER INDEX", eventTag: "ALTER INDEX", EventEligible: true, ExplicitUtility: true, EarlyStandaloneUtility: true, EmptyDescription: true}
	case *parser.DropIndex:
		t = Traits{tag: "DROP INDEX", modifyingTag: "DROP INDEX", eventTag: "DROP INDEX", EventEligible: true, ExplicitUtility: true, EarlyStandaloneUtility: true, EmptyDescription: true}
		if s.Concurrent.Character != 0 {
			t.OutsideBlock = "DROP INDEX CONCURRENTLY"
		}
	case *parser.Reindex:
		t = Traits{tag: "REINDEX", modifyingTag: "REINDEX", eventTag: "REINDEX", EventEligible: true, ExplicitUtility: true, EarlyStandaloneUtility: true, EmptyDescription: true}
	case *parser.Vacuum:
		t = Traits{tag: "VACUUM", Describe: DescribeOperation, EmptyDescription: true}
	case *parser.Cluster:
		t = Traits{tag: "CLUSTER", modifyingTag: "CLUSTER", ReadOnlyExempt: true, Describe: DescribeOperation, EmptyDescription: true}
		t.TransactionalSchemaUtility = len(s.Table.Parts) != 0
	case *parser.Analyze:
		t = Traits{tag: "ANALYZE", SnapshotStatement: true, ReplacementRead: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.CreateView:
		t = Traits{tag: "CREATE VIEW", modifyingTag: "CREATE VIEW", eventTag: "CREATE VIEW", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, DescribeAfterSnapshot: true, EmptyDescription: true}
	case *parser.AlterView:
		t = Traits{EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, EmptyDescription: true}
		if s.Materialized {
			t.tag = "ALTER MATERIALIZED VIEW"
		} else {
			t.tag = "ALTER VIEW"
		}
		t.modifyingTag = t.tag
		t.eventTag = t.tag
	case *parser.DropView:
		t = Traits{EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, EmptyDescription: true}
		if s.Materialized {
			t.tag = "DROP MATERIALIZED VIEW"
		} else {
			t.tag = "DROP VIEW"
		}
		t.modifyingTag = t.tag
		t.eventTag = t.tag
	case *parser.RefreshMaterializedView:
		t = Traits{tag: "REFRESH MATERIALIZED VIEW", modifyingTag: "REFRESH MATERIALIZED VIEW", eventTag: "REFRESH MATERIALIZED VIEW", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, SnapshotStatement: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.CreateSequence:
		t = Traits{tag: "CREATE SEQUENCE", modifyingTag: "CREATE SEQUENCE", eventTag: "CREATE SEQUENCE", EventEligible: true, EmptyDescription: true}
	case *parser.AlterSequence:
		t = Traits{tag: "ALTER SEQUENCE", modifyingTag: "ALTER SEQUENCE", eventTag: "ALTER SEQUENCE", EventEligible: true, EmptyDescription: true}
	case *parser.DropSequence:
		t = Traits{tag: "DROP SEQUENCE", modifyingTag: "DROP SEQUENCE", eventTag: "DROP SEQUENCE", EventEligible: true, EmptyDescription: true}
	case *parser.CreateSchema:
		t = Traits{tag: "CREATE SCHEMA", modifyingTag: "CREATE SCHEMA", eventTag: "CREATE SCHEMA", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, EmptyDescription: true}
	case *parser.AlterSchema:
		t = Traits{tag: "ALTER SCHEMA", modifyingTag: "ALTER SCHEMA", eventTag: "ALTER SCHEMA", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, EmptyDescription: true}
	case *parser.DropSchema:
		t = Traits{tag: "DROP SCHEMA", modifyingTag: "DROP SCHEMA", eventTag: "DROP SCHEMA", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, EmptyDescription: true}
	case *parser.CreateParser:
		t = Traits{tag: "CREATE TEXT SEARCH PARSER", modifyingTag: "CREATE TEXT SEARCH PARSER", eventTag: "CREATE TEXT SEARCH PARSER", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.AlterParser:
		t = Traits{tag: "ALTER TEXT SEARCH PARSER", modifyingTag: "ALTER TEXT SEARCH PARSER", eventTag: "ALTER TEXT SEARCH PARSER", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.DropParser:
		t = Traits{tag: "DROP TEXT SEARCH PARSER", modifyingTag: "DROP TEXT SEARCH PARSER", eventTag: "DROP TEXT SEARCH PARSER", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.CreateConfiguration:
		t = Traits{tag: "CREATE TEXT SEARCH CONFIGURATION", modifyingTag: "CREATE TEXT SEARCH CONFIGURATION", eventTag: "CREATE TEXT SEARCH CONFIGURATION", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.AlterConfiguration:
		t = Traits{tag: "ALTER TEXT SEARCH CONFIGURATION", modifyingTag: "ALTER TEXT SEARCH CONFIGURATION", eventTag: "ALTER TEXT SEARCH CONFIGURATION", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.DropConfiguration:
		t = Traits{tag: "DROP TEXT SEARCH CONFIGURATION", modifyingTag: "DROP TEXT SEARCH CONFIGURATION", eventTag: "DROP TEXT SEARCH CONFIGURATION", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.CreateDictionary:
		t = Traits{tag: "CREATE TEXT SEARCH DICTIONARY", modifyingTag: "CREATE TEXT SEARCH DICTIONARY", eventTag: "CREATE TEXT SEARCH DICTIONARY", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.AlterDictionary:
		t = Traits{tag: "ALTER TEXT SEARCH DICTIONARY", modifyingTag: "ALTER TEXT SEARCH DICTIONARY", eventTag: "ALTER TEXT SEARCH DICTIONARY", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.DropDictionary:
		t = Traits{tag: "DROP TEXT SEARCH DICTIONARY", modifyingTag: "DROP TEXT SEARCH DICTIONARY", eventTag: "DROP TEXT SEARCH DICTIONARY", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.CreateTemplate:
		t = Traits{tag: "CREATE TEXT SEARCH TEMPLATE", modifyingTag: "CREATE TEXT SEARCH TEMPLATE", eventTag: "CREATE TEXT SEARCH TEMPLATE", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.AlterTemplate:
		t = Traits{tag: "ALTER TEXT SEARCH TEMPLATE", modifyingTag: "ALTER TEXT SEARCH TEMPLATE", eventTag: "ALTER TEXT SEARCH TEMPLATE", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.DropTemplate:
		t = Traits{tag: "DROP TEXT SEARCH TEMPLATE", modifyingTag: "DROP TEXT SEARCH TEMPLATE", eventTag: "DROP TEXT SEARCH TEMPLATE", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.CreateCollation:
		t = Traits{tag: "CREATE COLLATION", modifyingTag: "CREATE COLLATION", eventTag: "CREATE COLLATION", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.AlterCollation:
		t = Traits{tag: "ALTER COLLATION", modifyingTag: "ALTER COLLATION", eventTag: "ALTER COLLATION", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.DropCollation:
		t = Traits{tag: "DROP COLLATION", modifyingTag: "DROP COLLATION", eventTag: "DROP COLLATION", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.CreateStatistics:
		t = Traits{tag: "CREATE STATISTICS", modifyingTag: "CREATE STATISTICS", eventTag: "CREATE STATISTICS", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.DropStatistics:
		t = Traits{tag: "DROP STATISTICS", modifyingTag: "DROP STATISTICS", eventTag: "DROP STATISTICS", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.AlterStatisticsTarget:
		t = Traits{tag: "ALTER STATISTICS", modifyingTag: "ALTER STATISTICS", eventTag: "ALTER STATISTICS", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.AlterStatisticsRename:
		t = Traits{tag: "ALTER STATISTICS", modifyingTag: "ALTER STATISTICS", eventTag: "ALTER STATISTICS", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.AlterStatisticsSchema:
		t = Traits{tag: "ALTER STATISTICS", modifyingTag: "ALTER STATISTICS", eventTag: "ALTER STATISTICS", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.CreateConversion:
		t = Traits{tag: "CREATE CONVERSION", modifyingTag: "CREATE CONVERSION", eventTag: "CREATE CONVERSION", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.AlterConversion:
		t = Traits{tag: "ALTER CONVERSION", modifyingTag: "ALTER CONVERSION", eventTag: "ALTER CONVERSION", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.DropConversion:
		t = Traits{tag: "DROP CONVERSION", modifyingTag: "DROP CONVERSION", eventTag: "DROP CONVERSION", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.CreateAggregate:
		t = Traits{tag: "CREATE AGGREGATE", modifyingTag: "CREATE AGGREGATE", eventTag: "CREATE AGGREGATE", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.CreateTransform:
		t = Traits{tag: "CREATE TRANSFORM", modifyingTag: "CREATE TRANSFORM", eventTag: "CREATE TRANSFORM", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.DropTransform:
		t = Traits{tag: "DROP TRANSFORM", modifyingTag: "DROP TRANSFORM", eventTag: "DROP TRANSFORM", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.CreateCast:
		t = Traits{tag: "CREATE CAST", modifyingTag: "CREATE CAST", eventTag: "CREATE CAST", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.DropCast:
		t = Traits{tag: "DROP CAST", modifyingTag: "DROP CAST", eventTag: "DROP CAST", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.CreateFunction:
		t = Traits{ExplicitUtility: true, Describe: DescribeOperation, EmptyDescription: true}
		t.tag = "CREATE FUNCTION"
		if s.Procedure {
			t.tag = "CREATE PROCEDURE"
		}
		t.modifyingTag = t.tag
		t.eventTag, t.EventEligible = t.tag, !s.Procedure
		t.TransactionalSchemaUtility = !s.Procedure
	case *parser.CreateLanguage:
		t = Traits{tag: "CREATE LANGUAGE", modifyingTag: "CREATE LANGUAGE", ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.AlterLanguage:
		t = Traits{tag: "ALTER LANGUAGE", modifyingTag: "ALTER LANGUAGE", ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.DropLanguage:
		t = Traits{tag: "DROP LANGUAGE", modifyingTag: "DROP LANGUAGE", ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.Do:
		t = Traits{tag: "DO", Describe: DescribeOperation, EmptyDescription: true}
	case *parser.AlterRoutine:
		t = Traits{EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
		t.tag = routineAlterCommandTag(s.Kind)
		t.modifyingTag = t.tag
		t.eventTag = t.tag
	case *parser.DropRoutine:
		t = Traits{EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
		t.tag = routineDropCommandTag(s.Kind)
		t.modifyingTag = t.tag
		t.eventTag = t.tag
	case *parser.CreateOperator:
		t = Traits{tag: "CREATE OPERATOR", modifyingTag: "CREATE OPERATOR", eventTag: "CREATE OPERATOR", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.AlterOperator:
		t = Traits{tag: "ALTER OPERATOR", modifyingTag: "ALTER OPERATOR", eventTag: "ALTER OPERATOR", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.DropOperator:
		t = Traits{tag: "DROP OPERATOR", modifyingTag: "DROP OPERATOR", eventTag: "DROP OPERATOR", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.CreateOperatorFamily:
		t = Traits{tag: "CREATE OPERATOR FAMILY", modifyingTag: "CREATE OPERATOR FAMILY", eventTag: "CREATE OPERATOR FAMILY", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.AlterOperatorFamily:
		t = Traits{tag: "ALTER OPERATOR FAMILY", modifyingTag: "ALTER OPERATOR FAMILY", eventTag: "ALTER OPERATOR FAMILY", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.DropOperatorFamily:
		t = Traits{tag: "DROP OPERATOR FAMILY", modifyingTag: "DROP OPERATOR FAMILY", eventTag: "DROP OPERATOR FAMILY", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.CreateAccessMethod:
		t = Traits{tag: "CREATE ACCESS METHOD", modifyingTag: "CREATE ACCESS METHOD", eventTag: "CREATE ACCESS METHOD", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.DropAccessMethod:
		t = Traits{tag: "DROP ACCESS METHOD", modifyingTag: "DROP ACCESS METHOD", eventTag: "DROP ACCESS METHOD", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.CreateOperatorClass:
		t = Traits{tag: "CREATE OPERATOR CLASS", modifyingTag: "CREATE OPERATOR CLASS", eventTag: "CREATE OPERATOR CLASS", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.AlterOperatorClass:
		t = Traits{tag: "ALTER OPERATOR CLASS", modifyingTag: "ALTER OPERATOR CLASS", eventTag: "ALTER OPERATOR CLASS", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.DropOperatorClass:
		t = Traits{tag: "DROP OPERATOR CLASS", modifyingTag: "DROP OPERATOR CLASS", eventTag: "DROP OPERATOR CLASS", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.CreateRole:
		t = Traits{tag: "CREATE ROLE", modifyingTag: "CREATE ROLE", ExplicitUtility: true, EmptyDescription: true}
	case *parser.AlterRole:
		t = Traits{tag: "ALTER ROLE", modifyingTag: "ALTER ROLE", ExplicitUtility: true, EmptyDescription: true}
	case *parser.RenameRole:
		t = Traits{tag: "ALTER ROLE", modifyingTag: "ALTER ROLE", ExplicitUtility: true, EmptyDescription: true}
	case *parser.AlterRoleSettings:
		t = Traits{tag: "ALTER ROLE", modifyingTag: "ALTER ROLE", ExplicitUtility: true, EmptyDescription: true}
	case *parser.AlterDatabaseSettings:
		t = Traits{tag: "ALTER DATABASE", modifyingTag: "ALTER DATABASE", ExplicitUtility: true, EmptyDescription: true}
	case *parser.DropRole:
		t = Traits{tag: "DROP ROLE", modifyingTag: "DROP ROLE", ExplicitUtility: true, EmptyDescription: true}
	case *parser.Subscription:
		t = Traits{ExplicitUtility: true, TransactionalSchemaUtility: true, DescribeAfterSnapshot: true, EmptyDescription: true}
		switch s.Action {
		case "create":
			t.tag = "CREATE SUBSCRIPTION"
		case "drop":
			t.tag = "DROP SUBSCRIPTION"
		default:
			t.tag = "ALTER SUBSCRIPTION"
		}
		t.modifyingTag = t.tag
	case *parser.Publication:
		t = Traits{EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, DescribeAfterSnapshot: true, EmptyDescription: true}
		switch s.Action {
		case parser.PublicationActionCreate:
			t.tag = "CREATE PUBLICATION"
		case parser.PublicationActionDrop:
			t.tag = "DROP PUBLICATION"
		default:
			t.tag = "ALTER PUBLICATION"
		}
		t.modifyingTag = t.tag
		t.eventTag = t.tag
	case *parser.CreateEventTrigger:
		t = Traits{tag: "CREATE EVENT TRIGGER", modifyingTag: "CREATE EVENT TRIGGER", ExplicitUtility: true, TransactionalSchemaUtility: true, DescribeAfterSnapshot: true, EmptyDescription: true}
	case *parser.AlterEventTrigger:
		t = Traits{tag: "ALTER EVENT TRIGGER", modifyingTag: "ALTER EVENT TRIGGER", ExplicitUtility: true, TransactionalSchemaUtility: true, DescribeAfterSnapshot: true, EmptyDescription: true}
	case *parser.DropEventTrigger:
		t = Traits{tag: "DROP EVENT TRIGGER", modifyingTag: "DROP EVENT TRIGGER", ExplicitUtility: true, TransactionalSchemaUtility: true, DescribeAfterSnapshot: true, EmptyDescription: true}
	case *parser.CreateTrigger:
		t = Traits{tag: "CREATE TRIGGER", modifyingTag: "CREATE TRIGGER", eventTag: "CREATE TRIGGER", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, DescribeAfterSnapshot: true, EmptyDescription: true}
	case *parser.AlterTrigger:
		t = Traits{tag: "ALTER TRIGGER", modifyingTag: "ALTER TRIGGER", eventTag: "ALTER TRIGGER", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, DescribeAfterSnapshot: true, EmptyDescription: true}
	case *parser.DropTrigger:
		t = Traits{tag: "DROP TRIGGER", modifyingTag: "DROP TRIGGER", eventTag: "DROP TRIGGER", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, DescribeAfterSnapshot: true, EmptyDescription: true}
	case *parser.CreateRule:
		t = Traits{tag: "CREATE RULE", modifyingTag: "CREATE RULE", eventTag: "CREATE RULE", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, DescribeAfterSnapshot: true, EmptyDescription: true}
	case *parser.AlterRule:
		t = Traits{tag: "ALTER RULE", modifyingTag: "ALTER RULE", eventTag: "ALTER RULE", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, DescribeAfterSnapshot: true, EmptyDescription: true}
	case *parser.DropRule:
		t = Traits{tag: "DROP RULE", modifyingTag: "DROP RULE", eventTag: "DROP RULE", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, DescribeAfterSnapshot: true, EmptyDescription: true}
	case *parser.CreatePolicy:
		t = Traits{tag: "CREATE POLICY", modifyingTag: "CREATE POLICY", eventTag: "CREATE POLICY", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, DescribeAfterSnapshot: true, EmptyDescription: true}
	case *parser.AlterPolicy:
		t = Traits{tag: "ALTER POLICY", modifyingTag: "ALTER POLICY", eventTag: "ALTER POLICY", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, DescribeAfterSnapshot: true, EmptyDescription: true}
	case *parser.DropPolicy:
		t = Traits{tag: "DROP POLICY", modifyingTag: "DROP POLICY", eventTag: "DROP POLICY", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, DescribeAfterSnapshot: true, EmptyDescription: true}
	case *parser.CreateExtension:
		t = Traits{tag: "CREATE EXTENSION", modifyingTag: "CREATE EXTENSION", eventTag: "CREATE EXTENSION", EventEligible: true, EmptyDescription: true}
	case *parser.DropExtension:
		t = Traits{tag: "DROP EXTENSION", modifyingTag: "DROP EXTENSION", eventTag: "DROP EXTENSION", EventEligible: true, EmptyDescription: true}
	case *parser.AlterExtensionUpdate:
		t = Traits{tag: "ALTER EXTENSION", modifyingTag: "ALTER EXTENSION", eventTag: "ALTER EXTENSION", EventEligible: true, EmptyDescription: true}
	case *parser.AlterExtension:
		t = Traits{tag: "ALTER EXTENSION", modifyingTag: "ALTER EXTENSION", eventTag: "ALTER EXTENSION", EventEligible: true, EmptyDescription: true}
	case *parser.AlterOwner:
		// Keep the ownership family closed rather than uppercasing arbitrary AST text.
		t = Traits{ExplicitUtility: true, EmptyDescription: true}
		switch s.Kind {
		case parser.AlterOwnerKindStatistics:
			t.tag = "ALTER STATISTICS"
		case parser.AlterOwnerKindTable:
			t.tag = "ALTER TABLE"
		case parser.AlterOwnerKindType:
			t.tag = "ALTER TYPE"
		case parser.AlterOwnerKindDomain:
			t.tag = "ALTER DOMAIN"
		case parser.AlterOwnerKindDatabase:
			t.tag = "ALTER DATABASE"
		case parser.AlterOwnerKindTablespace:
			t.tag = "ALTER TABLESPACE"
		case parser.AlterOwnerKindLargeObject:
			t.tag = "ALTER LARGE OBJECT"
		default:
			t.tag = ""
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
			t.eventTag, t.EventEligible = "ALTER STATISTICS", true
		case parser.AlterOwnerKindTable:
			t.eventTag, t.EventEligible = "ALTER TABLE", true
		case parser.AlterOwnerKindType:
			t.eventTag, t.EventEligible = "ALTER TYPE", true
		case parser.AlterOwnerKindDomain:
			t.eventTag, t.EventEligible = "ALTER DOMAIN", true
		case parser.AlterOwnerKindLargeObject:
			t.eventTag, t.EventEligible = "ALTER LARGE OBJECT", true
		case parser.AlterOwnerKindMaterializedView:
			t.eventTag, t.EventEligible = "ALTER MATERIALIZED VIEW", true
		}
		t.TransactionalSchemaUtility = s.Kind == parser.AlterOwnerKindStatistics || s.Kind == parser.AlterOwnerKindTable || s.Kind == parser.AlterOwnerKindType || s.Kind == parser.AlterOwnerKindDomain || s.Kind == parser.AlterOwnerKindDatabase || s.Kind == parser.AlterOwnerKindLargeObject || s.Kind == parser.AlterOwnerKindTablespace
		if s.Kind == parser.AlterOwnerKindDomain || s.Kind == parser.AlterOwnerKindStatistics || s.Kind == parser.AlterOwnerKindTablespace {
			t.Describe = DescribeOperation
		}
	case *parser.ReassignOwned:
		t = Traits{tag: "REASSIGN OWNED", modifyingTag: "REASSIGN OWNED", ExplicitUtility: true, TransactionalSchemaUtility: true, EmptyDescription: true}
	case *parser.DropOwned:
		t = Traits{tag: "DROP OWNED", modifyingTag: "DROP OWNED", eventTag: "DROP OWNED", EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, EmptyDescription: true}
	case *parser.AlterDefaultPrivileges:
		t = Traits{tag: "ALTER DEFAULT PRIVILEGES", modifyingTag: "ALTER DEFAULT PRIVILEGES", eventTag: "ALTER DEFAULT PRIVILEGES", EventEligible: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.ObjectGrant:
		t = Traits{Describe: DescribeOperation, EmptyDescription: true}
		if s.Revoke {
			t.tag = "REVOKE"
		} else {
			t.tag = "GRANT"
		}
		t.modifyingTag = t.tag
		t.eventTag = t.tag
		switch s.Kind {
		case parser.ObjectGrantKindDefault, parser.ObjectGrantKindSequence, parser.ObjectGrantKindForeignServer, parser.ObjectGrantKindForeignDataWrapper, parser.ObjectGrantKindFunction, parser.ObjectGrantKindProcedure, parser.ObjectGrantKindRoutine, parser.ObjectGrantKindSchema, parser.ObjectGrantKindType, parser.ObjectGrantKindDomain, parser.ObjectGrantKindLanguage, parser.ObjectGrantKindLargeObject:
			t.EventEligible = true
		}
	case *parser.RoleMembership:
		t = Traits{ExplicitUtility: true, EmptyDescription: true}
		if s.Alias {
			t.tag = "ALTER ROLE"
		} else if s.Revoke {
			t.tag = "REVOKE ROLE"
		} else {
			t.tag = "GRANT ROLE"
		}
		t.modifyingTag = t.tag
	case *parser.RoleSelection:
		t = Traits{EmptyDescription: true}
		t.tag = "SET"
		if s.ResetCommand {
			t.tag = "RESET"
		}
	case *parser.SessionAuthorization:
		t = Traits{ExplicitUtility: true, EmptyDescription: true}
		t.tag = "SET"
		if s.ResetCommand {
			t.tag = "RESET"
		}
	case *parser.SetConstraints:
		t = Traits{tag: "SET CONSTRAINTS", Describe: DescribeEmpty, EmptyDescription: true}
	case *parser.Set:
		t = Traits{tag: "SET", EmptyDescription: true}
	case *parser.TransactionCharacteristics:
		t = Traits{tag: "SET", Describe: DescribeEmpty, EmptyDescription: true}
	case *parser.Reset:
		t = Traits{tag: "RESET", EmptyDescription: true}
	case *parser.TransactionControl:
		t = Traits{}
		switch s.Kind {
		case parser.KindStart:
			t.tag = "BEGIN"
			if s.StartKeyword {
				t.tag = "START TRANSACTION"
			}
		case parser.KindCommit:
			t.tag, t.AbortedTag = "COMMIT", "ROLLBACK"
		case parser.KindRollback:
			t.tag = "ROLLBACK"
		case parser.KindPrepareTransaction:
			t.tag = "PREPARE TRANSACTION"
		case parser.KindCommitPrepared:
			t.tag = "COMMIT PREPARED"
		case parser.KindRollbackPrepared:
			t.tag = "ROLLBACK PREPARED"
		default:
			t.tag = ""
		}
	case *parser.SavepointControl:
		t = Traits{}
		switch s.Kind {
		case parser.CreateSavepoint:
			t.tag = "SAVEPOINT"
		case parser.RollbackSavepoint:
			t.tag = "ROLLBACK"
		case parser.ReleaseSavepoint:
			t.tag = "RELEASE"
		default:
			t.tag = ""
		}
	case *parser.PrepareSQL:
		t = Traits{tag: "PREPARE", Describe: DescribeOperation, EmptyDescription: true}
	case *parser.ExecuteSQL:
		// Successful execution still classifies the resolved body's command.
		// The outer utility needs its own tag for pre-lookup admission errors.
		t = Traits{tag: "EXECUTE", Describe: DescribeOperation}
	case *parser.DeallocateSQL:
		t = Traits{Describe: DescribeOperation, EmptyDescription: true}
		if s.All {
			t.tag = "DEALLOCATE ALL"
		} else {
			t.tag = "DEALLOCATE"
		}
	case *parser.DeclareCursor:
		t = Traits{tag: "DECLARE CURSOR", ReadOnlyExempt: true, SnapshotStatement: true, ProtocolPlanned: true}
	case *parser.FetchCursor:
		t = Traits{ReadOnlyExempt: true, Describe: DescribeOperation}
		t.tag, t.Counted = "FETCH", true
		if s.Move {
			t.tag, t.Counted = "MOVE", true
		}
	case *parser.CloseCursor:
		t = Traits{ReadOnlyExempt: true, Describe: DescribeOperation, EmptyDescription: true}
		if s.All {
			t.tag = "CLOSE CURSOR ALL"
		} else {
			t.tag = "CLOSE CURSOR"
		}
	case *parser.Listen:
		t = Traits{tag: "LISTEN", Describe: DescribeEmpty}
	case *parser.Unlisten:
		t = Traits{tag: "UNLISTEN", Describe: DescribeEmpty}
	case *parser.Notify:
		t = Traits{tag: "NOTIFY", Describe: DescribeEmpty}
	case *parser.Discard:
		t = Traits{ReplacementRead: true, Describe: DescribeOperation, EmptyDescription: true}
		switch s.Category {
		case parser.DiscardAll:
			t.tag = "DISCARD ALL"
		case parser.DiscardPlans:
			t.tag = "DISCARD PLANS"
		case parser.DiscardSequences:
			t.tag = "DISCARD SEQUENCES"
		case parser.DiscardTemp:
			t.tag = "DISCARD TEMP"
		default:
			t.tag = ""
		}
	case *parser.Truncate:
		t = Traits{tag: "TRUNCATE TABLE", modifyingTag: "TRUNCATE TABLE", ReplacementRead: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.LockTable:
		t = Traits{tag: "LOCK TABLE", EmptyDescription: true}
	case *parser.Comment:
		t = Traits{tag: "COMMENT", modifyingTag: "COMMENT", eventTag: "COMMENT", EmptyDescription: true}
		switch s.Kind {
		case parser.CommentTable, parser.CommentView, parser.CommentColumn, parser.CommentSchema, parser.CommentSequence, parser.CommentForeignTable, parser.CommentExtension, parser.CommentTextSearchDictionary,
			parser.CommentType, parser.CommentDomain, parser.CommentIndex, parser.CommentTrigger, parser.CommentFunction, parser.CommentProcedure, parser.CommentRoutine:
			t.EventEligible = true
		}
		t.ExplicitUtility = true
		switch s.Kind {
		case parser.CommentTable, parser.CommentView, parser.CommentColumn, parser.CommentForeignTable, parser.CommentSchema, parser.CommentRole, parser.CommentSequence, parser.CommentExtension, parser.CommentTextSearchDictionary,
			parser.CommentType, parser.CommentDomain, parser.CommentIndex, parser.CommentTrigger, parser.CommentFunction, parser.CommentProcedure, parser.CommentRoutine:
			t.ExplicitUtility = false
		}
		t.ReplacementRead = s.Kind == parser.CommentTable || s.Kind == parser.CommentView || s.Kind == parser.CommentForeignTable || s.Kind == parser.CommentColumn || s.Kind == parser.CommentIndex || s.Kind == parser.CommentTrigger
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
