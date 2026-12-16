package restore

import (
	"stuntgres/internal/engine/control"
	"stuntgres/internal/parser"
)

// restoreHooks is Restore's hook table; control.Hook explains the phases.
// Each phase walks it in order, so an entry's position fixes when it runs
// relative to the others in its phase. Entries communicate only through their
// bound run, so order matters: for example the owner directive snapshot must
// run before the ALTER OWNER admission reads it, and the inherited foreign key
// capture reads the physical constructor before the physical self foreign key
// step may replace it.
func restoreHooks(run *restoreRun) []control.Hook {
	return []control.Hook{
		// Line comment decoders.
		{Name: "host runtime prerequisites", Decode: run.decodeRestoreHostRequirement},
		{Name: "external SQL prerequisites", Decode: run.decodeRestoreExternalRequirement, Finish: run.finishRestoreExternalRequirements},
		{Name: "sepgsql simulation requirement", Decode: run.decodeRestoreSepgsqlRequirement},
		{Name: "host pair absence boundary", Decode: run.decodeRestoreHostAbsences},
		{Name: "typedef: domain replay records", Decode: run.decodeRestoreDomainReplay},
		{Name: "typedef: domain default snapshots", Decode: run.decodeRestoreDomainDefault},
		{Name: "extension: owner records", Decode: run.decodeRestoreExtensionOwners},
		{Name: "view: materialized snapshot records", Decode: run.decodeRestoreMaterializedSnapshot},
		{Name: "trigger: retained clone records", Decode: run.decodeRestoreTriggerClone},
		{Name: "routine: checked PL admission records", Decode: run.decodeRestorePLChecked},
		{Name: "trigger: foreign key mode records", Decode: run.decodeRestoreForeignKeyMode},
		{Name: "comparison binding records", Decode: run.decodeRestoreComparisonContext},
		{Name: "statistics: extended records", Decode: run.decodeRestoreExtendedStatistics},
		{Name: "storage: auxiliary fork records", Decode: run.decodeRestoreAuxiliaryForks},
		{Name: "partition: pending detach records", Decode: run.decodeRestorePendingDetach},
		{Name: "initial privileges inventory", Decode: run.decodeRestoreInitialPrivileges},
		{Name: "GIN split records", Decode: run.decodeRestoreGin},
		{Name: "index: BRIN effective width", Decode: run.decodeRestoreBrinWidth},

		// Before admission.
		{Name: "comparison binding context", Before: run.beforeRestoreComparisonContext},
		{Name: "routine: SQL body replay directive", Before: run.beforeRestoreRoutineDirective},
		{Name: "table: physical NOT NULL boundary", Before: run.beforeRestorePhysicalBoundary},
		{Name: "table: physical NOT NULL constructor", Before: run.beforeRestorePhysicalConstructor},
		{Name: "table: deferred physical primary owner", Before: run.beforeRestoreDeferredPhysicalOwner},
		{Name: "table: physical import index base", Before: run.beforeRestorePhysicalIndexBase},
		{Name: "owner directive snapshot", Before: run.beforeRestoreOwnerSnapshot},
		{Name: "replication origin canonical selection", Before: run.beforeRestoreReplicationOrigin},
		{Name: "table: staged foreign key", Before: run.beforeRestoreAttributeForeignKey},
		{Name: "inheritance: inherited foreign key", Before: run.beforeRestoreInheritedForeignKey},
		{Name: "table: physical self foreign key", Before: run.beforeRestorePhysicalSelfForeignKey},
		{Name: "table: deferred constraint comment", Before: run.beforeRestoreDeferredConstraintComment},

		// Admission: the statement allow-list.
		{Name: "ALTER OWNER", Admit: restoreAdmitChecked(run.admitRestoreAlterOwner)},
		{Name: "CREATE TABLE", Admit: restoreAdmitChecked(run.admitRestoreCreateTable)},
		{Name: "ALTER DOMAIN", Admit: control.AdmitStatement(control.CheckAlterDomain)},
		{Name: "schema object DDL", Admit: control.AdmitSchemaObject},
		{Name: "subscription metadata", Admit: control.AdmitKind[*parser.Subscription]},
		{Name: "operator DDL", Admit: control.AdmitOperator},
		{Name: "CREATE FUNCTION", Admit: control.AdmitKind[*parser.CreateFunction]},
		{Name: "SECURITY LABEL", Admit: run.admitRestoreSepgsqlLabel},
		{Name: "CREATE AGGREGATE", Admit: control.AdmitKind[*parser.CreateAggregate]},
		{Name: "CREATE EXTENSION", Admit: control.AdmitKind[*parser.CreateExtension]},
		{Name: "extension replay DDL", Admit: control.AdmitExtension},
		{Name: "relation identity replay", Admit: control.AdmitRelationIdentity},
		{Name: "ALTER MATERIALIZED VIEW", Admit: control.AdmitStatement(control.CheckAlterView)},
		{Name: "CREATE VIEW", Admit: control.AdmitStatement(control.CheckCreateView)},
		{Name: "DROP VIEW", Admit: control.AdmitStatement(control.CheckDropView)},
		{Name: "CREATE MATERIALIZED VIEW", Admit: control.AdmitStatement(control.CheckCreateQueryTable)},
		{Name: "CREATE INDEX", Admit: control.AdmitKind[*parser.CreateIndex]},
		{Name: "ALTER INDEX", Admit: control.AdmitStatement(control.CheckAlterIndex)},
		{Name: "CREATE POLICY", Admit: control.AdmitKind[*parser.CreatePolicy]},
		{Name: "CREATE RULE", Admit: control.AdmitKind[*parser.CreateRule]},
		{Name: "CREATE TRIGGER", Admit: control.AdmitKind[*parser.CreateTrigger]},
		{Name: "ALTER TRIGGER", Admit: control.AdmitStatement(control.CheckAlterTrigger)},
		{Name: "ALTER TABLE", Admit: restoreAdmitChecked(run.admitRestoreAlterTable)},
		{Name: "ALTER TABLE OF", Admit: control.AdmitStatement(control.CheckAlterTableOf)},
		{Name: "DETACH PARTITION", Admit: restoreAdmitChecked(run.admitRestoreDetachPartition)},
		{Name: "DROP TABLE", Admit: restoreAdmitChecked(run.admitRestoreDropTable)},
		{Name: "ATTACH PARTITION", Admit: control.AdmitStatement(control.CheckAttachPartition)},
		{Name: "CREATE SEQUENCE", Admit: control.AdmitStatement(control.CheckCreateSequence)},
		{Name: "ALTER SEQUENCE", Admit: restoreAdmitChecked(run.admitRestoreAlterSequence)},
		{Name: "ALTER TABLE DEFAULT", Admit: control.AdmitStatement(control.CheckAlterTableDefault)},
		{Name: "SELECT", Admit: control.AdmitStatement(control.CheckSelect)},
		{Name: "COMMENT", Admit: control.AdmitStatement(control.CheckComment)},
		{Name: "SET SESSION AUTHORIZATION", Admit: restoreAdmitChecked(run.admitRestoreSessionAuthorization)},
		{Name: "table access method creation setting", Admit: restoreAdmitChecked(run.admitRestoreTableMethodSetting)},
		{Name: "UPDATE catalog repair", Admit: restoreAdmitReplayed(run.replayRestoreCatalogUpdate)},
		{Name: "DELETE physical NOT NULL repair", Admit: restoreAdmitReplayed(run.replayRestorePhysicalNotNull)},
		{Name: "INSERT", Admit: restoreAdmitChecked(run.admitRestoreInsert)},
		{Name: "SQL/MED", Admit: run.restoreAdmitForeignDDL},

		// After admission, before execution.
		{Name: "inheritance: generation recipe data", Prepare: run.prepareRestoreRecipeData},
		{Name: "inheritance: generation pair", Prepare: run.prepareRestoreGenerationPair},
		{Name: "replay flags", Prepare: run.prepareRestoreReplayFlags},
		{Name: "sepgsql label target", Prepare: run.prepareRestoreSepgsqlLabel},
		{Name: "partition: CHECK replay", Prepare: run.prepareRestorePartitionCheck},
		{Name: "partition: USING INDEX replay", Prepare: run.prepareRestorePartitionUsingIndex},
		{Name: "partition: UNIQUE replay", Prepare: run.prepareRestorePartitionUnique},
		{Name: "partition: generated teardown extension", Prepare: run.prepareRestorePartitionTeardown},
		{Name: "routine: checked PL admission", Prepare: run.prepareRestorePLChecked},
		{Name: "GIN relational row capture", Prepare: run.prepareRestoreGinRow},
		{Name: "index: BRIN effective width before maintenance", Prepare: run.prepareRestoreBrinWidth},

		// After execution.
		{Name: "comparison bound definition", After: run.afterRestoreComparisonContext},
		{Name: "partition: generated teardown capture", After: run.afterRestorePartitionTeardown},
		{Name: "table: attribute constructor capture", After: run.afterRestoreAttributeConstructor},
		{Name: "table: physical NOT NULL constructor capture", After: run.afterRestorePhysicalConstructor},
		{Name: "table: physical foreign key provider", After: run.afterRestorePhysicalForeignKeyProvider},
		{Name: "table: physical import index", After: run.afterRestorePhysicalImportIndex},
		{Name: "owner directive", After: run.afterRestoreOwnerDirective},
		{Name: "host pair absence application", After: run.afterRestoreHostAbsences},
		{Name: "typedef: fresh type owner", After: run.afterRestoreTypeOwner},
		{Name: "inheritance: historical relation", After: run.afterRestoreHistoricalRelation},
		{Name: "inheritance: generation placeholders", After: run.afterRestoreGenerationPlaceholders},
		{Name: "inheritance: inherited owner", After: run.afterRestoreInheritedOwner},
		{Name: "inheritance: historical facts", After: run.afterRestoreHistoricalFacts},
		{Name: "table: foreign key targets", After: run.afterRestoreForeignKeys},
		{Name: "table: deferred default", After: run.afterRestoreDefault},
		{Name: "inheritance: generation capture", After: run.afterRestoreGeneration},
		{Name: "table: attribute definition capture", After: run.afterRestoreAttributeDefinition},
		{Name: "trigger: retained clone capture", After: run.afterRestoreTriggerClone},
		{Name: "routine: checked PL admission consumed", After: run.afterRestorePLChecked},
		{Name: "GIN relational row identity", After: run.afterRestoreGinRow},

		// After the last statement.
		{Name: "host runtime prerequisite closure", Finish: run.finishRestoreHostRequirements},
		{Name: "comparison context closure", Finish: run.finishRestoreComparisonContext},
		{Name: "routine: checked PL admission closure", Finish: run.finishRestorePLChecked},
		{Name: "table: attribute retirements", Finish: run.finishRestoreAttributeRetirements},
		{Name: "table: physical NOT NULL boundary at end", Finish: run.finishRestorePhysicalBoundary},
		{Name: "table: foreign keys", Finish: run.finishRestoreForeignKeys},
		{Name: "table: deferred constraint comments", Finish: run.finishRestoreConstraintComments},
		{Name: "extension: owners", Finish: run.finishRestoreExtensionOwners},
		{Name: "view: materialized snapshots", Finish: run.finishRestoreMaterializedSnapshots},
		{Name: "routine: SQL bodies", Finish: run.finishRestoreSQLRoutines},
		{Name: "trigger: retained clone links", Finish: run.finishRestoreTriggerClones},
		{Name: "statistics: extended facts", Finish: run.finishRestoreExtendedStatistics},
		{Name: "index: remaining BRIN effective widths", Finish: run.finishRestoreBrinWidths},
		// Pending membership is installed only after every ordinary repair completes.
		{Name: "partition: pending detach membership", Finish: run.finishRestorePendingDetaches},
		{Name: "initial privileges replacement", Finish: run.finishRestoreInitialPrivileges},
		{Name: "GIN split replacement", Finish: run.finishRestoreGin},
		{Name: "storage: auxiliary fork provenance", Finish: run.finishRestoreAuxiliaryForks},
		{Name: "sepgsql imported authority", Finish: run.finishRestoreSepgsql},
	}
}
