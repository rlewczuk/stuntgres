package engine

import (
	"stuntgres/internal/engine/control"
	"stuntgres/internal/parser"
)

// restoreHooks is Restore's hook table; control.Hook explains the phases.
// Each phase walks it in order, so an entry's position fixes when it runs
// relative to the others in its phase. Entries communicate only through restoreRun, so order matters: for
// example the owner directive snapshot must run before the ALTER OWNER
// admission reads it, and the inherited foreign key capture reads the
// physical constructor before the physical self foreign key step may
// replace it.
var restoreHooks = []control.Hook[*restoreRun]{
	// Line comment decoders.
	{Name: "host runtime prerequisites", Decode: decodeRestoreHostRequirement},
	{Name: "external SQL prerequisites", Decode: decodeRestoreExternalRequirement, Finish: finishRestoreExternalRequirements},
	{Name: "sepgsql simulation requirement", Decode: decodeRestoreSepgsqlRequirement},
	{Name: "host pair absence boundary", Decode: decodeRestoreHostAbsences},
	{Name: "typedef: domain replay records", Decode: decodeRestoreDomainReplay},
	{Name: "typedef: domain default snapshots", Decode: decodeRestoreDomainDefault},
	{Name: "extension: owner records", Decode: decodeRestoreExtensionOwners},
	{Name: "view: materialized snapshot records", Decode: decodeRestoreMaterializedSnapshot},
	{Name: "trigger: retained clone records", Decode: decodeRestoreTriggerClone},
	{Name: "routine: checked PL admission records", Decode: decodeRestorePLChecked},
	{Name: "trigger: foreign key mode records", Decode: decodeRestoreForeignKeyMode},
	{Name: "comparison binding records", Decode: decodeRestoreComparisonContext},
	{Name: "statistics: extended records", Decode: decodeRestoreExtendedStatistics},
	{Name: "storage: auxiliary fork records", Decode: decodeRestoreAuxiliaryForks},
	{Name: "partition: pending detach records", Decode: decodeRestorePendingDetach},
	{Name: "initial privileges inventory", Decode: decodeRestoreInitialPrivileges},
	{Name: "GIN split records", Decode: decodeRestoreGin},
	{Name: "index: BRIN effective width", Decode: decodeRestoreBrinWidth},

	// Before admission.
	{Name: "comparison binding context", Before: beforeRestoreComparisonContext},
	{Name: "routine: SQL body replay directive", Before: beforeRestoreRoutineDirective},
	{Name: "table: physical NOT NULL boundary", Before: beforeRestorePhysicalBoundary},
	{Name: "table: physical NOT NULL constructor", Before: beforeRestorePhysicalConstructor},
	{Name: "table: deferred physical primary owner", Before: beforeRestoreDeferredPhysicalOwner},
	{Name: "table: physical import index base", Before: beforeRestorePhysicalIndexBase},
	{Name: "owner directive snapshot", Before: beforeRestoreOwnerSnapshot},
	{Name: "replication origin canonical selection", Before: beforeRestoreReplicationOrigin},
	{Name: "table: staged foreign key", Before: beforeRestoreAttributeForeignKey},
	{Name: "inheritance: inherited foreign key", Before: beforeRestoreInheritedForeignKey},
	{Name: "table: physical self foreign key", Before: beforeRestorePhysicalSelfForeignKey},

	// Admission: the statement allow-list.
	{Name: "ALTER OWNER", Admit: restoreAdmitChecked(admitRestoreAlterOwner)},
	{Name: "CREATE TABLE", Admit: restoreAdmitChecked(admitRestoreCreateTable)},
	{Name: "ALTER DOMAIN", Admit: control.AdmitStatement[*restoreRun](control.CheckAlterDomain)},
	{Name: "schema object DDL", Admit: control.AdmitSchemaObject[*restoreRun]},
	{Name: "subscription metadata", Admit: control.AdmitKind[*restoreRun, *parser.Subscription]},
	{Name: "operator DDL", Admit: control.AdmitOperator[*restoreRun]},
	{Name: "CREATE FUNCTION", Admit: control.AdmitKind[*restoreRun, *parser.CreateFunction]},
	{Name: "SECURITY LABEL", Admit: admitRestoreSepgsqlLabel},
	{Name: "CREATE AGGREGATE", Admit: control.AdmitKind[*restoreRun, *parser.CreateAggregate]},
	{Name: "CREATE EXTENSION", Admit: control.AdmitKind[*restoreRun, *parser.CreateExtension]},
	{Name: "extension replay DDL", Admit: control.AdmitExtension[*restoreRun]},
	{Name: "relation identity replay", Admit: control.AdmitRelationIdentity[*restoreRun]},
	{Name: "ALTER MATERIALIZED VIEW", Admit: control.AdmitStatement[*restoreRun](control.CheckAlterView)},
	{Name: "CREATE VIEW", Admit: control.AdmitStatement[*restoreRun](control.CheckCreateView)},
	{Name: "DROP VIEW", Admit: control.AdmitStatement[*restoreRun](control.CheckDropView)},
	{Name: "CREATE MATERIALIZED VIEW", Admit: control.AdmitStatement[*restoreRun](control.CheckCreateQueryTable)},
	{Name: "CREATE INDEX", Admit: control.AdmitKind[*restoreRun, *parser.CreateIndex]},
	{Name: "ALTER INDEX", Admit: control.AdmitStatement[*restoreRun](control.CheckAlterIndex)},
	{Name: "CREATE POLICY", Admit: control.AdmitKind[*restoreRun, *parser.CreatePolicy]},
	{Name: "CREATE RULE", Admit: control.AdmitKind[*restoreRun, *parser.CreateRule]},
	{Name: "CREATE TRIGGER", Admit: control.AdmitKind[*restoreRun, *parser.CreateTrigger]},
	{Name: "ALTER TRIGGER", Admit: control.AdmitStatement[*restoreRun](control.CheckAlterTrigger)},
	{Name: "ALTER TABLE", Admit: restoreAdmitChecked(admitRestoreAlterTable)},
	{Name: "ALTER TABLE OF", Admit: control.AdmitStatement[*restoreRun](control.CheckAlterTableOf)},
	{Name: "DETACH PARTITION", Admit: restoreAdmitChecked(admitRestoreDetachPartition)},
	{Name: "DROP TABLE", Admit: restoreAdmitChecked(admitRestoreDropTable)},
	{Name: "ATTACH PARTITION", Admit: control.AdmitStatement[*restoreRun](control.CheckAttachPartition)},
	{Name: "CREATE SEQUENCE", Admit: control.AdmitStatement[*restoreRun](control.CheckCreateSequence)},
	{Name: "ALTER SEQUENCE", Admit: restoreAdmitChecked(admitRestoreAlterSequence)},
	{Name: "ALTER TABLE DEFAULT", Admit: control.AdmitStatement[*restoreRun](control.CheckAlterTableDefault)},
	{Name: "SELECT", Admit: control.AdmitStatement[*restoreRun](control.CheckSelect)},
	{Name: "COMMENT", Admit: control.AdmitStatement[*restoreRun](control.CheckComment)},
	{Name: "SET SESSION AUTHORIZATION", Admit: restoreAdmitChecked(admitRestoreSessionAuthorization)},
	{Name: "table access method creation setting", Admit: restoreAdmitChecked(admitRestoreTableMethodSetting)},
	{Name: "UPDATE catalog repair", Admit: restoreAdmitReplayed(replayRestoreCatalogUpdate)},
	{Name: "DELETE physical NOT NULL repair", Admit: restoreAdmitReplayed(replayRestorePhysicalNotNull)},
	{Name: "INSERT", Admit: restoreAdmitChecked(admitRestoreInsert)},
	{Name: "SQL/MED", Admit: restoreAdmitForeignDDL},

	// After admission, before execution.
	{Name: "inheritance: generation recipe data", Prepare: prepareRestoreRecipeData},
	{Name: "inheritance: generation pair", Prepare: prepareRestoreGenerationPair},
	{Name: "replay flags", Prepare: prepareRestoreReplayFlags},
	{Name: "sepgsql label target", Prepare: prepareRestoreSepgsqlLabel},
	{Name: "partition: CHECK replay", Prepare: prepareRestorePartitionCheck},
	{Name: "partition: USING INDEX replay", Prepare: prepareRestorePartitionUsingIndex},
	{Name: "partition: UNIQUE replay", Prepare: prepareRestorePartitionUnique},
	{Name: "partition: generated teardown extension", Prepare: prepareRestorePartitionTeardown},
	{Name: "routine: checked PL admission", Prepare: prepareRestorePLChecked},
	{Name: "GIN relational row capture", Prepare: prepareRestoreGinRow},
	{Name: "index: BRIN effective width before maintenance", Prepare: prepareRestoreBrinWidth},

	// After execution.
	{Name: "comparison bound definition", After: afterRestoreComparisonContext},
	{Name: "partition: generated teardown capture", After: afterRestorePartitionTeardown},
	{Name: "table: attribute constructor capture", After: afterRestoreAttributeConstructor},
	{Name: "table: physical NOT NULL constructor capture", After: afterRestorePhysicalConstructor},
	{Name: "table: physical foreign key provider", After: afterRestorePhysicalForeignKeyProvider},
	{Name: "table: physical import index", After: afterRestorePhysicalImportIndex},
	{Name: "owner directive", After: afterRestoreOwnerDirective},
	{Name: "host pair absence application", After: afterRestoreHostAbsences},
	{Name: "typedef: fresh type owner", After: afterRestoreTypeOwner},
	{Name: "inheritance: historical relation", After: afterRestoreHistoricalRelation},
	{Name: "inheritance: generation placeholders", After: afterRestoreGenerationPlaceholders},
	{Name: "inheritance: inherited owner", After: afterRestoreInheritedOwner},
	{Name: "inheritance: historical facts", After: afterRestoreHistoricalFacts},
	{Name: "table: foreign key targets", After: afterRestoreForeignKeys},
	{Name: "table: deferred default", After: afterRestoreDefault},
	{Name: "inheritance: generation capture", After: afterRestoreGeneration},
	{Name: "table: attribute definition capture", After: afterRestoreAttributeDefinition},
	{Name: "trigger: retained clone capture", After: afterRestoreTriggerClone},
	{Name: "routine: checked PL admission consumed", After: afterRestorePLChecked},
	{Name: "GIN relational row identity", After: afterRestoreGinRow},

	// After the last statement.
	{Name: "host runtime prerequisite closure", Finish: finishRestoreHostRequirements},
	{Name: "comparison context closure", Finish: finishRestoreComparisonContext},
	{Name: "routine: checked PL admission closure", Finish: finishRestorePLChecked},
	{Name: "table: attribute retirements", Finish: finishRestoreAttributeRetirements},
	{Name: "table: physical NOT NULL boundary at end", Finish: finishRestorePhysicalBoundary},
	{Name: "table: foreign keys", Finish: finishRestoreForeignKeys},
	{Name: "extension: owners", Finish: finishRestoreExtensionOwners},
	{Name: "view: materialized snapshots", Finish: finishRestoreMaterializedSnapshots},
	{Name: "routine: SQL bodies", Finish: finishRestoreSQLRoutines},
	{Name: "trigger: retained clone links", Finish: finishRestoreTriggerClones},
	{Name: "statistics: extended facts", Finish: finishRestoreExtendedStatistics},
	{Name: "index: remaining BRIN effective widths", Finish: finishRestoreBrinWidths},
	// Pending membership is installed only after every ordinary repair completes.
	{Name: "partition: pending detach membership", Finish: finishRestorePendingDetaches},
	{Name: "initial privileges replacement", Finish: finishRestoreInitialPrivileges},
	{Name: "GIN split replacement", Finish: finishRestoreGin},
	{Name: "storage: auxiliary fork provenance", Finish: finishRestoreAuxiliaryForks},
	{Name: "sepgsql imported authority", Finish: finishRestoreSepgsql},
}
