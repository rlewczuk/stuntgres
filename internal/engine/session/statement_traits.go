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
	// routineTag overrides the completion tag as the command name in SPI and
	// routine diagnostics. It is empty when Completion(TxIdle) names the same
	// command.
	routineTag string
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
	// parallelUtility: PostgreSQL utility.c denies the statement parallel-mode
	// permission (REL_18_6). Parallel execution prohibits reached writes even
	// when support declarations claim SAFE; unlike transaction read-only mode,
	// TEMP writes are not exempt, and backend-local utility state need not be
	// synchronized with workers. This is separate from ModifyingTag's
	// read-only-transaction meaning and is checked before ordinary command
	// lookup and effects.
	parallelUtility bool
	// RestrictedCommand names the command in "cannot execute %s within
	// security-restricted operation". It is empty when the statement is allowed.
	RestrictedCommand string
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
	OutsideBlock string
	// LateBlockCheck: the executor applies the OutsideBlock refusal itself,
	// after ddl_command_start or option validation.
	LateBlockCheck bool
	foreignAction  string
	foreignSuffix  string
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

// RoutineCommandTag names the command in SPI and routine diagnostics.
// It uses the completion tag base unless the command identity differs from it.
func (t Traits) RoutineCommandTag() string {
	if t.routineTag != "" {
		return t.routineTag
	}
	tag, _, _, _ := t.Completion(TxIdle)
	return tag
}

// ParallelRefusalTag names the command refused during a parallel operation.
func (t Traits) ParallelRefusalTag() string {
	if t.parallelUtility {
		return t.RoutineCommandTag()
	}
	return t.ModifyingTag()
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
// statement of the type, usually one of the presets below, and then refines
// the ones that depend on its fields.
// A type without a clause has the zero Traits and is refused by Execute.
func StatementTraits(stmt parser.Statement) (t Traits) {
	switch s := stmt.(type) {
	case *parser.Explain:
		t = Traits{tag: "EXPLAIN", ReplacementRead: true, ProtocolPlanned: true}
	case *parser.Call:
		t = Traits{tag: "CALL", ReadOnlyExempt: true, SnapshotStatement: true, ReplacementRead: true, PreparableBody: true, ProtocolPlanned: true}
	case *parser.Insert:
		t = dataStatement("INSERT")
		t.InsertTag = true
	case *parser.Update:
		t = dataStatement("UPDATE")
	case *parser.Delete:
		t = dataStatement("DELETE")
	case *parser.Merge:
		t = dataStatement("MERGE")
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
		t = Traits{tag: "COPY", Counted: true, ReadOnlyExempt: true, SnapshotStatement: true, SnapshotTargetAdmission: s.From, ReplacementRead: true}
		t.parallelUtility = s.From
		if s.From {
			t.modifyingTag = "COPY FROM"
		}
	case *parser.CreateQueryTable:
		t = Traits{EventEligible: true, ExplicitUtility: true, SnapshotStatement: true, ProtocolPlanned: true}
		t.modifyingTag = QueryCreationUtilityTag(s.Form)
		if s.Form == parser.SelectInto {
			t.modifyingTag = "SELECT INTO"
		}
		t.eventTag = t.modifyingTag
		switch s.Form {
		case parser.CreateTableAs, parser.SelectInto, parser.CreateMaterializedView:
			t.TransactionalSchemaUtility = true
			t.tag, t.Counted = "SELECT", true
			if s.NoData {
				t.tag, t.Counted = QueryCreationUtilityTag(s.Form), false
			}
		}
		t.routineTag = t.modifyingTag
	case *parser.ForeignDDL:
		t = Traits{EventEligible: true, Describe: DescribeOperation, EmptyDescription: true}
		t.tag, t.foreignAction, t.foreignSuffix = foreignDDLTagParts(s)
		t.modifyingTag, t.eventTag = t.tag, t.tag
	case *parser.CreateDatabaseStmt:
		t = outsideBlockUtility("CREATE DATABASE")
	case *parser.DropDatabaseStmt:
		t = outsideBlockUtility("DROP DATABASE")
	case *parser.AlterDatabaseStmt:
		t = explicitUtility("ALTER DATABASE")
		t.Describe = DescribeOperation
		// The executor reaches the block refusal only after effect-free option
		// validation: duplicate, unknown and mixed TABLESPACE errors precede it.
		if s.SetsTablespace() {
			t.OutsideBlock, t.LateBlockCheck = "ALTER DATABASE SET TABLESPACE", true
		} else {
			t.TransactionalSchemaUtility = true
		}
	case *parser.CreateTablespace:
		t = outsideBlockUtility("CREATE TABLESPACE")
	case *parser.AlterTablespaceRename:
		t = explicitUtility("ALTER TABLESPACE")
		t.TransactionalSchemaUtility, t.Describe = true, DescribeOperation
	case *parser.DropTablespace:
		t = outsideBlockUtility("DROP TABLESPACE")
	case *parser.Load:
		t = Traits{tag: "LOAD", parallelUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.SecurityLabel:
		t = Traits{tag: "SECURITY LABEL", parallelUtility: true, modifyingTag: "SECURITY LABEL", eventTag: "SECURITY LABEL", Describe: DescribeOperation, EmptyDescription: true}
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
		t = schemaAfterSnapshot("CREATE TABLE")
	case *parser.DropTable:
		t = schemaAfterSnapshot("DROP TABLE")
	case *parser.AlterTable:
		t = eventDefinition("ALTER TABLE")
		if s.Materialized {
			t = eventDefinition("ALTER MATERIALIZED VIEW")
		}
		t.TransactionalSchemaUtility = true
	case *parser.AlterTableAllInTablespace:
		t = eventDefinition("ALTER TABLE")
		if s.Materialized {
			t = eventDefinition("ALTER MATERIALIZED VIEW")
		}
		t.TransactionalSchemaUtility, t.Describe = true, DescribeOperation
	case *parser.AlterTableDefault, *parser.AlterTableRenameColumn, *parser.AlterTableRenameTable, *parser.AlterTableSetSchema:
		t = schemaDefinition("ALTER TABLE")
	case *parser.AlterTableOf, *parser.AlterTableAttachPartition:
		t = schemaAfterSnapshot("ALTER TABLE")
	case *parser.AlterTableDetachPartition:
		// Concurrent detach, like concurrent index creation, owns independently
		// committed phases rather than the lexical event utility's one journal.
		t = schemaAfterSnapshot("ALTER TABLE")
		t.EventEligible = s.Mode != parser.DetachConcurrent
		t.EarlyStandaloneUtility = s.Mode == parser.DetachConcurrent
	case *parser.AlterTableRenameConstraint:
		t = schemaDefinition("ALTER TABLE")
		t.Describe = DescribeEmpty
	case *parser.CreateRange, *parser.CreateEnum:
		t = eventDefinition("CREATE TYPE")
	case *parser.CreateComposite:
		t = schemaDefinition("CREATE TYPE")
	case *parser.AlterEnum:
		t = eventDefinition("ALTER TYPE")
	case *parser.AlterComposite, *parser.AlterType:
		t = schemaAfterSnapshot("ALTER TYPE")
	case *parser.DropType:
		t = schemaAfterSnapshot("DROP TYPE")
	case *parser.CreateDomain:
		t = schemaDefinition("CREATE DOMAIN")
	case *parser.DropDomain:
		t = schemaOperation("DROP DOMAIN")
	case *parser.AlterDomain:
		t = schemaOperation("ALTER DOMAIN")
	case *parser.CreateIndex:
		// Incumbent CONCURRENTLY CREATE owns independent publication phases,
		// not this transactional utility's one Finish boundary.
		t = indexUtility("CREATE INDEX")
		t.EventEligible = s.Concurrent.Character == 0
		if s.Concurrent.Character != 0 {
			t.OutsideBlock = "CREATE INDEX CONCURRENTLY"
		}
	case *parser.AlterIndex:
		t = indexUtility("ALTER INDEX")
	case *parser.DropIndex:
		t = indexUtility("DROP INDEX")
		if s.Concurrent.Character != 0 {
			t.OutsideBlock, t.LateBlockCheck = "DROP INDEX CONCURRENTLY", true
		}
	case *parser.Reindex:
		t = indexUtility("REINDEX")
		t.ReadOnlyExempt = true
	case *parser.Vacuum:
		t = Traits{tag: "VACUUM", parallelUtility: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.Cluster:
		t = Traits{tag: "CLUSTER", parallelUtility: true, modifyingTag: "CLUSTER", ReadOnlyExempt: true, TransactionalSchemaUtility: len(s.Table.Parts) != 0,
			Describe: DescribeOperation, EmptyDescription: true}
	case *parser.Analyze:
		t = Traits{tag: "ANALYZE", parallelUtility: true, SnapshotStatement: true, ReplacementRead: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.CreateView:
		t = schemaAfterSnapshot("CREATE VIEW")
	case *parser.AlterView:
		t = schemaDefinition("ALTER VIEW")
		if s.Materialized {
			t = schemaDefinition("ALTER MATERIALIZED VIEW")
		}
	case *parser.DropView:
		t = schemaDefinition("DROP VIEW")
		if s.Materialized {
			t = schemaDefinition("DROP MATERIALIZED VIEW")
		}
	case *parser.RefreshMaterializedView:
		t = schemaOperation("REFRESH MATERIALIZED VIEW")
		t.SnapshotStatement = true
	case *parser.CreateSequence:
		t = eventDefinition("CREATE SEQUENCE")
	case *parser.AlterSequence:
		t = eventDefinition("ALTER SEQUENCE")
	case *parser.DropSequence:
		t = eventDefinition("DROP SEQUENCE")
	case *parser.CreateSchema:
		t = schemaDefinition("CREATE SCHEMA")
	case *parser.AlterSchema:
		t = schemaDefinition("ALTER SCHEMA")
	case *parser.DropSchema:
		t = schemaDefinition("DROP SCHEMA")
	case *parser.CreateParser:
		t = schemaOperation("CREATE TEXT SEARCH PARSER")
	case *parser.AlterParser:
		t = schemaOperation("ALTER TEXT SEARCH PARSER")
	case *parser.DropParser:
		t = schemaOperation("DROP TEXT SEARCH PARSER")
	case *parser.CreateConfiguration:
		t = schemaOperation("CREATE TEXT SEARCH CONFIGURATION")
	case *parser.AlterConfiguration:
		t = schemaOperation("ALTER TEXT SEARCH CONFIGURATION")
	case *parser.DropConfiguration:
		t = schemaOperation("DROP TEXT SEARCH CONFIGURATION")
	case *parser.CreateDictionary:
		t = schemaOperation("CREATE TEXT SEARCH DICTIONARY")
	case *parser.AlterDictionary:
		t = schemaOperation("ALTER TEXT SEARCH DICTIONARY")
	case *parser.DropDictionary:
		t = schemaOperation("DROP TEXT SEARCH DICTIONARY")
	case *parser.CreateTemplate:
		t = schemaOperation("CREATE TEXT SEARCH TEMPLATE")
	case *parser.AlterTemplate:
		t = schemaOperation("ALTER TEXT SEARCH TEMPLATE")
	case *parser.DropTemplate:
		t = schemaOperation("DROP TEXT SEARCH TEMPLATE")
	case *parser.CreateCollation:
		t = schemaOperation("CREATE COLLATION")
	case *parser.AlterCollation:
		t = schemaOperation("ALTER COLLATION")
	case *parser.DropCollation:
		t = schemaOperation("DROP COLLATION")
	case *parser.CreateStatistics:
		t = schemaOperation("CREATE STATISTICS")
	case *parser.DropStatistics:
		t = schemaOperation("DROP STATISTICS")
	case *parser.AlterStatisticsTarget, *parser.AlterStatisticsRename, *parser.AlterStatisticsSchema:
		t = schemaOperation("ALTER STATISTICS")
	case *parser.CreateConversion:
		t = schemaOperation("CREATE CONVERSION")
	case *parser.AlterConversion:
		t = schemaOperation("ALTER CONVERSION")
	case *parser.DropConversion:
		t = schemaOperation("DROP CONVERSION")
	case *parser.CreateAggregate:
		t = schemaOperation("CREATE AGGREGATE")
	case *parser.CreateTransform:
		t = schemaOperation("CREATE TRANSFORM")
	case *parser.DropTransform:
		t = schemaOperation("DROP TRANSFORM")
	case *parser.CreateCast:
		t = schemaOperation("CREATE CAST")
	case *parser.DropCast:
		t = schemaOperation("DROP CAST")
	case *parser.CreateFunction:
		tag := "CREATE FUNCTION"
		if s.Procedure {
			tag = "CREATE PROCEDURE"
		}
		t = schemaOperation(tag)
	case *parser.CreateLanguage:
		t = explicitUtility("CREATE LANGUAGE")
		t.TransactionalSchemaUtility, t.Describe = true, DescribeOperation
	case *parser.AlterLanguage:
		t = explicitUtility("ALTER LANGUAGE")
		t.TransactionalSchemaUtility, t.Describe = true, DescribeOperation
	case *parser.DropLanguage:
		t = explicitUtility("DROP LANGUAGE")
		t.TransactionalSchemaUtility, t.Describe = true, DescribeOperation
	case *parser.Do:
		t = Traits{tag: "DO", SnapshotStatement: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.AlterRoutine:
		t = schemaOperation(routineAlterCommandTag(s.Kind))
	case *parser.DropRoutine:
		t = schemaOperation(routineDropCommandTag(s.Kind))
	case *parser.CreateOperator:
		t = schemaOperation("CREATE OPERATOR")
	case *parser.AlterOperator:
		t = schemaOperation("ALTER OPERATOR")
	case *parser.DropOperator:
		t = schemaOperation("DROP OPERATOR")
	case *parser.CreateOperatorFamily:
		t = schemaOperation("CREATE OPERATOR FAMILY")
	case *parser.AlterOperatorFamily:
		t = schemaOperation("ALTER OPERATOR FAMILY")
	case *parser.DropOperatorFamily:
		t = schemaOperation("DROP OPERATOR FAMILY")
	case *parser.CreateAccessMethod:
		t = schemaOperation("CREATE ACCESS METHOD")
	case *parser.DropAccessMethod:
		t = schemaOperation("DROP ACCESS METHOD")
	case *parser.CreateOperatorClass:
		t = schemaOperation("CREATE OPERATOR CLASS")
	case *parser.AlterOperatorClass:
		t = schemaOperation("ALTER OPERATOR CLASS")
	case *parser.DropOperatorClass:
		t = schemaOperation("DROP OPERATOR CLASS")
	case *parser.CreateRole:
		t = explicitUtility("CREATE ROLE")
	case *parser.AlterRole, *parser.RenameRole, *parser.AlterRoleSettings:
		t = explicitUtility("ALTER ROLE")
	case *parser.AlterDatabaseSettings:
		t = explicitUtility("ALTER DATABASE")
	case *parser.DropRole:
		t = explicitUtility("DROP ROLE")
	case *parser.Subscription:
		switch s.Action {
		case "create":
			t = explicitUtility("CREATE SUBSCRIPTION")
		case "drop":
			t = explicitUtility("DROP SUBSCRIPTION")
		default:
			t = explicitUtility("ALTER SUBSCRIPTION")
		}
		t.TransactionalSchemaUtility, t.DescribeAfterSnapshot = true, true
	case *parser.Publication:
		switch s.Action {
		case parser.PublicationActionCreate:
			t = schemaAfterSnapshot("CREATE PUBLICATION")
		case parser.PublicationActionDrop:
			t = schemaAfterSnapshot("DROP PUBLICATION")
		default:
			t = schemaAfterSnapshot("ALTER PUBLICATION")
		}
	case *parser.CreateEventTrigger:
		t = explicitUtility("CREATE EVENT TRIGGER")
		t.TransactionalSchemaUtility, t.DescribeAfterSnapshot = true, true
	case *parser.AlterEventTrigger:
		t = explicitUtility("ALTER EVENT TRIGGER")
		t.TransactionalSchemaUtility, t.DescribeAfterSnapshot = true, true
	case *parser.DropEventTrigger:
		t = explicitUtility("DROP EVENT TRIGGER")
		t.TransactionalSchemaUtility, t.DescribeAfterSnapshot = true, true
	case *parser.CreateTrigger:
		t = schemaAfterSnapshot("CREATE TRIGGER")
	case *parser.AlterTrigger:
		t = schemaAfterSnapshot("ALTER TRIGGER")
	case *parser.DropTrigger:
		t = schemaAfterSnapshot("DROP TRIGGER")
	case *parser.CreateRule:
		t = schemaAfterSnapshot("CREATE RULE")
	case *parser.AlterRule:
		t = schemaAfterSnapshot("ALTER RULE")
	case *parser.DropRule:
		t = schemaAfterSnapshot("DROP RULE")
	case *parser.CreatePolicy:
		t = schemaAfterSnapshot("CREATE POLICY")
	case *parser.AlterPolicy:
		t = schemaAfterSnapshot("ALTER POLICY")
	case *parser.DropPolicy:
		t = schemaAfterSnapshot("DROP POLICY")
	case *parser.CreateExtension:
		t = eventDefinition("CREATE EXTENSION")
	case *parser.DropExtension:
		t = eventDefinition("DROP EXTENSION")
	case *parser.AlterExtensionUpdate, *parser.AlterExtension:
		t = eventDefinition("ALTER EXTENSION")
	case *parser.AlterOwner:
		// Keep the ownership family closed rather than uppercasing arbitrary AST text.
		switch s.Kind {
		case parser.AlterOwnerKindStatistics:
			t = schemaOperation("ALTER STATISTICS")
		case parser.AlterOwnerKindTable:
			t = schemaDefinition("ALTER TABLE")
		case parser.AlterOwnerKindType:
			t = schemaDefinition("ALTER TYPE")
		case parser.AlterOwnerKindDomain:
			t = schemaOperation("ALTER DOMAIN")
		case parser.AlterOwnerKindLargeObject:
			t = schemaDefinition("ALTER LARGE OBJECT")
		case parser.AlterOwnerKindDatabase:
			t = explicitUtility("ALTER DATABASE")
			t.TransactionalSchemaUtility = true
		case parser.AlterOwnerKindTablespace:
			t = explicitUtility("ALTER TABLESPACE")
			t.TransactionalSchemaUtility, t.Describe = true, DescribeOperation
		case parser.AlterOwnerKindMaterializedView:
			t = Traits{modifyingTag: "ALTER MATERIALIZED VIEW", eventTag: "ALTER MATERIALIZED VIEW", EventEligible: true, ExplicitUtility: true, EmptyDescription: true}
		default:
			t = Traits{modifyingTag: "ALTER TABLE", ExplicitUtility: true, EmptyDescription: true}
		}
	case *parser.ReassignOwned:
		t = explicitUtility("REASSIGN OWNED")
		t.TransactionalSchemaUtility = true
	case *parser.DropOwned:
		t = schemaDefinition("DROP OWNED")
	case *parser.AlterDefaultPrivileges:
		t = eventDefinition("ALTER DEFAULT PRIVILEGES")
		t.Describe = DescribeOperation
	case *parser.ObjectGrant:
		t = Traits{tag: "GRANT", Describe: DescribeOperation, EmptyDescription: true}
		if s.Revoke {
			t.tag = "REVOKE"
		}
		t.modifyingTag, t.eventTag = t.tag, t.tag
		switch s.Kind {
		case parser.ObjectGrantKindDefault, parser.ObjectGrantKindSequence, parser.ObjectGrantKindForeignServer, parser.ObjectGrantKindForeignDataWrapper, parser.ObjectGrantKindFunction, parser.ObjectGrantKindProcedure, parser.ObjectGrantKindRoutine, parser.ObjectGrantKindSchema, parser.ObjectGrantKindType, parser.ObjectGrantKindDomain, parser.ObjectGrantKindLanguage, parser.ObjectGrantKindLargeObject:
			t.EventEligible = true
		}
	case *parser.RoleMembership:
		switch {
		case s.Alias:
			t = explicitUtility("ALTER ROLE")
		case s.Revoke:
			t = explicitUtility("REVOKE ROLE")
		default:
			t = explicitUtility("GRANT ROLE")
		}
	case *parser.RoleSelection:
		t = Traits{tag: "SET", parallelUtility: true, EmptyDescription: true}
		if s.ResetCommand {
			t.tag = "RESET"
		}
	case *parser.SessionAuthorization:
		t = Traits{tag: "SET", parallelUtility: true, ExplicitUtility: true, EmptyDescription: true}
		if s.ResetCommand {
			t.tag = "RESET"
		}
	case *parser.SetConstraints:
		t = Traits{tag: "SET CONSTRAINTS", parallelUtility: true, Describe: DescribeEmpty, EmptyDescription: true}
	case *parser.Set:
		t = Traits{tag: "SET", parallelUtility: true, EmptyDescription: true}
	case *parser.TransactionCharacteristics:
		t = Traits{tag: "SET", parallelUtility: true, Describe: DescribeEmpty, EmptyDescription: true}
	case *parser.Reset:
		t = Traits{tag: "RESET", parallelUtility: true, EmptyDescription: true}
	case *parser.TransactionControl:
		switch s.Kind {
		case parser.KindStart:
			t.tag = "BEGIN"
			if s.StartKeyword {
				t.tag = "START TRANSACTION"
			}
			t.routineTag = "BEGIN"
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
		}
		t.parallelUtility = s.Kind == parser.KindPrepareTransaction || s.Kind == parser.KindCommitPrepared || s.Kind == parser.KindRollbackPrepared
	case *parser.SavepointControl:
		switch s.Kind {
		case parser.CreateSavepoint:
			t.tag = "SAVEPOINT"
		case parser.RollbackSavepoint:
			t.tag = "ROLLBACK"
		case parser.ReleaseSavepoint:
			t.tag = "RELEASE"
		}
	case *parser.PrepareSQL:
		t = Traits{tag: "PREPARE", parallelUtility: true, RestrictedCommand: "PREPARE", Describe: DescribeOperation, EmptyDescription: true}
	case *parser.ExecuteSQL:
		// Successful execution still classifies the resolved body's command.
		// The outer utility needs its own tag for pre-lookup admission errors.
		t = Traits{tag: "EXECUTE", parallelUtility: true, Describe: DescribeOperation}
	case *parser.DeallocateSQL:
		t = Traits{tag: "DEALLOCATE", parallelUtility: true, RestrictedCommand: "DEALLOCATE", Describe: DescribeOperation, EmptyDescription: true}
		if s.All {
			t.tag = "DEALLOCATE ALL"
		}
	case *parser.DeclareCursor:
		t = Traits{tag: "DECLARE CURSOR", parallelUtility: true, ReadOnlyExempt: true, SnapshotStatement: true, ProtocolPlanned: true}
	case *parser.FetchCursor:
		t = Traits{tag: "FETCH", parallelUtility: true, Counted: true, ReadOnlyExempt: true, Describe: DescribeOperation}
		if s.Move {
			t.tag = "MOVE"
		}
	case *parser.CloseCursor:
		t = Traits{tag: "CLOSE CURSOR", parallelUtility: true, RestrictedCommand: "CLOSE", ReadOnlyExempt: true, Describe: DescribeOperation, EmptyDescription: true}
		if s.All {
			t.tag = "CLOSE CURSOR ALL"
		}
	case *parser.Listen:
		t = Traits{tag: "LISTEN", parallelUtility: true, RestrictedCommand: "LISTEN", Describe: DescribeEmpty}
	case *parser.Unlisten:
		t = Traits{tag: "UNLISTEN", parallelUtility: true, RestrictedCommand: "UNLISTEN", Describe: DescribeEmpty}
	case *parser.Notify:
		t = Traits{tag: "NOTIFY", parallelUtility: true, Describe: DescribeEmpty}
	case *parser.Discard:
		t = Traits{parallelUtility: true, RestrictedCommand: "DISCARD", ReplacementRead: true, Describe: DescribeOperation, EmptyDescription: true}
		switch s.Category {
		case parser.DiscardAll:
			t.tag = "DISCARD ALL"
		case parser.DiscardPlans:
			t.tag = "DISCARD PLANS"
		case parser.DiscardSequences:
			t.tag = "DISCARD SEQUENCES"
		case parser.DiscardTemp:
			t.tag = "DISCARD TEMP"
		}
	case *parser.Truncate:
		t = Traits{tag: "TRUNCATE TABLE", modifyingTag: "TRUNCATE TABLE", ReplacementRead: true, Describe: DescribeOperation, EmptyDescription: true}
	case *parser.LockTable:
		t = Traits{tag: "LOCK TABLE", EmptyDescription: true}
		t.parallelUtility = s.Mode > parser.LockRowExclusive
	case *parser.Comment:
		t = Traits{tag: "COMMENT", modifyingTag: "COMMENT", eventTag: "COMMENT", EmptyDescription: true}
		switch s.Kind {
		case parser.CommentTable, parser.CommentView, parser.CommentMaterializedView, parser.CommentColumn, parser.CommentSchema, parser.CommentSequence, parser.CommentForeignTable, parser.CommentExtension, parser.CommentTextSearchDictionary,
			parser.CommentType, parser.CommentDomain, parser.CommentIndex, parser.CommentTrigger, parser.CommentConstraint, parser.CommentFunction, parser.CommentProcedure, parser.CommentRoutine:
			t.EventEligible = true
		}
		t.ExplicitUtility = !t.EventEligible && s.Kind != parser.CommentRole
		t.ReplacementRead = s.Kind == parser.CommentTable || s.Kind == parser.CommentView || s.Kind == parser.CommentMaterializedView || s.Kind == parser.CommentForeignTable || s.Kind == parser.CommentColumn || s.Kind == parser.CommentIndex || s.Kind == parser.CommentTrigger || s.Kind == parser.CommentConstraint
	}
	return t
}

// The presets below name the completion tag once; the read-only refusal and
// the event-trigger tag repeat it.

// eventDefinition: a definition that fires ddl_command_start and ddl_command_end.
func eventDefinition(tag string) Traits {
	return Traits{tag: tag, modifyingTag: tag, eventTag: tag, EventEligible: true, EmptyDescription: true}
}

// schemaDefinition: an event definition that runs on the transaction journal
// and is gated in explicit transactions.
func schemaDefinition(tag string) Traits {
	return Traits{tag: tag, modifyingTag: tag, eventTag: tag, EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true, EmptyDescription: true}
}

// schemaOperation: a schema definition that Describe answers with its
// operation description before any snapshot.
func schemaOperation(tag string) Traits {
	return Traits{tag: tag, modifyingTag: tag, eventTag: tag, EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true,
		Describe: DescribeOperation, EmptyDescription: true}
}

// schemaAfterSnapshot: a schema definition that Describe answers with its
// operation description after the analysis snapshot.
func schemaAfterSnapshot(tag string) Traits {
	return Traits{tag: tag, modifyingTag: tag, eventTag: tag, EventEligible: true, ExplicitUtility: true, TransactionalSchemaUtility: true,
		DescribeAfterSnapshot: true, EmptyDescription: true}
}

// indexUtility: an index command whose transaction refusal precedes relation waits.
func indexUtility(tag string) Traits {
	return Traits{tag: tag, modifyingTag: tag, eventTag: tag, EventEligible: true, ExplicitUtility: true, EarlyStandaloneUtility: true, EmptyDescription: true}
}

// explicitUtility: a modifying utility without command events, gated in explicit transactions.
func explicitUtility(tag string) Traits {
	return Traits{tag: tag, modifyingTag: tag, ExplicitUtility: true, EmptyDescription: true}
}

// outsideBlockUtility: a utility that cannot run inside a transaction block.
func outsideBlockUtility(tag string) Traits {
	return Traits{tag: tag, modifyingTag: tag, ExplicitUtility: true, OutsideBlock: tag, Describe: DescribeOperation, EmptyDescription: true}
}

// dataStatement: DML that counts its rows and admits its write targets with its snapshot.
func dataStatement(tag string) Traits {
	return Traits{tag: tag, Counted: true, modifyingTag: tag, ReadOnlyExempt: true, SnapshotStatement: true, SnapshotTargetAdmission: true, ReplacementRead: true,
		PreparableBody: true, ProtocolPlanned: true}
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
