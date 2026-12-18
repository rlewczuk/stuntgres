package restore

import (
	"stuntgres/internal/engine/control"
	"stuntgres/internal/parser"
)

// restoreHooks is Restore's hook table; control.Hooks explains the phases.
// Each phase walks its slice in order, so an entry's position fixes when it
// runs relative to the others in its phase. Entries communicate only through
// their bound run, so order matters: for example the owner directive snapshot
// must run before the ALTER OWNER admission reads it, and the inherited foreign
// key capture reads the physical constructor before the physical self foreign
// key step may replace it.
func restoreHooks(run *restoreRun) control.Hooks {
	return control.Hooks{
		Decode:  restoreDecodeHooks(run),
		Before:  restoreBeforeHooks(run),
		Admit:   restoreAdmitHooks(run),
		Prepare: restorePrepareHooks(run),
		After:   restoreAfterHooks(run),
		Finish:  restoreFinishHooks(run),
	}
}

func restoreDecodeHooks(run *restoreRun) []control.DecodeHook {
	// Line comment decoders.
	return []control.DecodeHook{
		{Name: "host runtime prerequisites", Run: run.decodeRestoreHostRequirement},
		{Name: "external SQL prerequisites", Run: run.decodeRestoreExternalRequirement},
		{Name: "sepgsql simulation requirement", Run: run.decodeRestoreSepgsqlRequirement},
		{Name: "host pair absence boundary", Run: run.decodeRestoreHostAbsences},
		{Name: "typedef: domain replay records", Run: run.decodeRestoreDomainReplay},
		{Name: "typedef: domain default snapshots", Run: run.decodeRestoreDomainDefault},
		{Name: "extension: owner records", Run: run.decodeRestoreExtensionOwners},
		{Name: "view: materialized snapshot records", Run: run.decodeRestoreMaterializedSnapshot},
		{Name: "trigger: retained clone records", Run: run.decodeRestoreTriggerClone},
		{Name: "routine: checked PL admission records", Run: run.decodeRestorePLChecked},
		{Name: "trigger: foreign key mode records", Run: run.decodeRestoreForeignKeyMode},
		{Name: "comparison binding records", Run: run.decodeRestoreComparisonContext},
		{Name: "statistics: extended records", Run: run.decodeRestoreExtendedStatistics},
		{Name: "storage: auxiliary fork records", Run: run.decodeRestoreAuxiliaryForks},
		{Name: "partition: pending detach records", Run: run.decodeRestorePendingDetach},
		{Name: "initial privileges inventory", Run: run.decodeRestoreInitialPrivileges},
		{Name: "GIN split records", Run: run.decodeRestoreGin},
		{Name: "index: BRIN effective width", Run: run.decodeRestoreBrinWidth},
	}
}

func restoreBeforeHooks(run *restoreRun) []control.BeforeHook {
	// Before admission.
	return []control.BeforeHook{
		{Name: "comparison binding context", Run: run.beforeRestoreComparisonContext},
		{Name: "routine: SQL body replay directive", Run: run.beforeRestoreRoutineDirective},
		{Name: "table: physical NOT NULL boundary", Run: run.beforeRestorePhysicalBoundary},
		{Name: "table: physical NOT NULL constructor", Run: run.beforeRestorePhysicalConstructor},
		{Name: "table: deferred physical primary owner", Run: run.beforeRestoreDeferredPhysicalOwner},
		{Name: "table: physical import index base", Run: run.beforeRestorePhysicalIndexBase},
		{Name: "owner directive snapshot", Run: run.beforeRestoreOwnerSnapshot},
		{Name: "replication origin canonical selection", Run: run.beforeRestoreReplicationOrigin},
		{Name: "table: staged foreign key", Run: run.beforeRestoreAttributeForeignKey},
		{Name: "inheritance: inherited foreign key", Run: run.beforeRestoreInheritedForeignKey},
		{Name: "table: physical self foreign key", Run: run.beforeRestorePhysicalSelfForeignKey},
		{Name: "table: deferred constraint comment", Run: run.beforeRestoreDeferredConstraintComment},
	}
}

func restoreAdmitHooks(run *restoreRun) []control.AdmitHook {
	// Admission: the statement allow-list.
	return []control.AdmitHook{
		{Name: "ALTER OWNER", Run: restoreAdmitChecked(run.admitRestoreAlterOwner)},
		{Name: "CREATE TABLE", Run: restoreAdmitChecked(run.admitRestoreCreateTable)},
		{Name: "ALTER DOMAIN", Run: control.AdmitStatement(control.CheckAlterDomain)},
		{Name: "schema object DDL", Run: control.AdmitSchemaObject},
		{Name: "subscription metadata", Run: control.AdmitKind[*parser.Subscription]},
		{Name: "operator DDL", Run: control.AdmitOperator},
		{Name: "CREATE FUNCTION", Run: control.AdmitKind[*parser.CreateFunction]},
		{Name: "SECURITY LABEL", Run: run.admitRestoreSepgsqlLabel},
		{Name: "CREATE AGGREGATE", Run: control.AdmitKind[*parser.CreateAggregate]},
		{Name: "CREATE EXTENSION", Run: control.AdmitKind[*parser.CreateExtension]},
		{Name: "extension replay DDL", Run: control.AdmitExtension},
		{Name: "relation identity replay", Run: control.AdmitRelationIdentity},
		{Name: "ALTER MATERIALIZED VIEW", Run: control.AdmitStatement(control.CheckAlterView)},
		{Name: "CREATE VIEW", Run: control.AdmitStatement(control.CheckCreateView)},
		{Name: "DROP VIEW", Run: control.AdmitStatement(control.CheckDropView)},
		{Name: "CREATE MATERIALIZED VIEW", Run: control.AdmitStatement(control.CheckCreateQueryTable)},
		{Name: "CREATE INDEX", Run: control.AdmitKind[*parser.CreateIndex]},
		{Name: "ALTER INDEX", Run: control.AdmitStatement(control.CheckAlterIndex)},
		{Name: "CREATE POLICY", Run: control.AdmitKind[*parser.CreatePolicy]},
		{Name: "CREATE RULE", Run: control.AdmitKind[*parser.CreateRule]},
		{Name: "CREATE TRIGGER", Run: control.AdmitKind[*parser.CreateTrigger]},
		{Name: "ALTER TRIGGER", Run: control.AdmitStatement(control.CheckAlterTrigger)},
		{Name: "ALTER TABLE", Run: restoreAdmitChecked(run.admitRestoreAlterTable)},
		{Name: "ALTER TABLE OF", Run: control.AdmitStatement(control.CheckAlterTableOf)},
		{Name: "DETACH PARTITION", Run: restoreAdmitChecked(run.admitRestoreDetachPartition)},
		{Name: "DROP TABLE", Run: restoreAdmitChecked(run.admitRestoreDropTable)},
		{Name: "ATTACH PARTITION", Run: control.AdmitStatement(control.CheckAttachPartition)},
		{Name: "CREATE SEQUENCE", Run: control.AdmitStatement(control.CheckCreateSequence)},
		{Name: "ALTER SEQUENCE", Run: restoreAdmitChecked(run.admitRestoreAlterSequence)},
		{Name: "ALTER TABLE DEFAULT", Run: control.AdmitStatement(control.CheckAlterTableDefault)},
		{Name: "SELECT", Run: control.AdmitStatement(control.CheckSelect)},
		{Name: "COMMENT", Run: control.AdmitStatement(control.CheckComment)},
		{Name: "SET SESSION AUTHORIZATION", Run: restoreAdmitChecked(run.admitRestoreSessionAuthorization)},
		{Name: "table access method creation setting", Run: restoreAdmitChecked(run.admitRestoreTableMethodSetting)},
		{Name: "UPDATE catalog repair", Run: restoreAdmitReplayed(run.replayRestoreCatalogUpdate)},
		{Name: "DELETE physical NOT NULL repair", Run: restoreAdmitReplayed(run.replayRestorePhysicalNotNull)},
		{Name: "INSERT", Run: restoreAdmitChecked(run.admitRestoreInsert)},
		{Name: "SQL/MED", Run: run.restoreAdmitForeignDDL},
	}
}

func restorePrepareHooks(run *restoreRun) []control.PrepareHook {
	// After admission, before execution.
	return []control.PrepareHook{
		{Name: "inheritance: generation recipe data", Run: run.prepareRestoreRecipeData},
		{Name: "inheritance: generation pair", Run: run.prepareRestoreGenerationPair},
		{Name: "replay flags", Run: run.prepareRestoreReplayFlags},
		{Name: "sepgsql label target", Run: run.prepareRestoreSepgsqlLabel},
		{Name: "partition: CHECK replay", Run: run.prepareRestorePartitionCheck},
		{Name: "partition: USING INDEX replay", Run: run.prepareRestorePartitionUsingIndex},
		{Name: "partition: UNIQUE replay", Run: run.prepareRestorePartitionUnique},
		{Name: "partition: generated teardown extension", Run: run.prepareRestorePartitionTeardown},
		{Name: "routine: checked PL admission", Run: run.prepareRestorePLChecked},
		{Name: "GIN relational row capture", Run: run.prepareRestoreGinRow},
		{Name: "index: BRIN effective width before maintenance", Run: run.prepareRestoreBrinWidth},
	}
}

func restoreAfterHooks(run *restoreRun) []control.AfterHook {
	// After execution.
	return []control.AfterHook{
		{Name: "comparison bound definition", Run: run.afterRestoreComparisonContext},
		{Name: "partition: generated teardown capture", Run: run.afterRestorePartitionTeardown},
		{Name: "table: attribute constructor capture", Run: run.afterRestoreAttributeConstructor},
		{Name: "table: physical NOT NULL constructor capture", Run: run.afterRestorePhysicalConstructor},
		{Name: "table: physical foreign key provider", Run: run.afterRestorePhysicalForeignKeyProvider},
		{Name: "table: physical import index", Run: run.afterRestorePhysicalImportIndex},
		{Name: "owner directive", Run: run.afterRestoreOwnerDirective},
		{Name: "host pair absence application", Run: run.afterRestoreHostAbsences},
		{Name: "typedef: fresh type owner", Run: run.afterRestoreTypeOwner},
		{Name: "inheritance: historical relation", Run: run.afterRestoreHistoricalRelation},
		{Name: "inheritance: generation placeholders", Run: run.afterRestoreGenerationPlaceholders},
		{Name: "inheritance: inherited owner", Run: run.afterRestoreInheritedOwner},
		{Name: "inheritance: historical facts", Run: run.afterRestoreHistoricalFacts},
		{Name: "table: foreign key targets", Run: run.afterRestoreForeignKeys},
		{Name: "table: deferred default", Run: run.afterRestoreDefault},
		{Name: "inheritance: generation capture", Run: run.afterRestoreGeneration},
		{Name: "table: attribute definition capture", Run: run.afterRestoreAttributeDefinition},
		{Name: "trigger: retained clone capture", Run: run.afterRestoreTriggerClone},
		{Name: "routine: checked PL admission consumed", Run: run.afterRestorePLChecked},
		{Name: "GIN relational row identity", Run: run.afterRestoreGinRow},
	}
}

func restoreFinishHooks(run *restoreRun) []control.FinishHook {
	// After the last statement.
	return []control.FinishHook{
		{Name: "external SQL prerequisites", Run: run.finishRestoreExternalRequirements},
		{Name: "host runtime prerequisite closure", Run: run.finishRestoreHostRequirements},
		{Name: "comparison context closure", Run: run.finishRestoreComparisonContext},
		{Name: "routine: checked PL admission closure", Run: run.finishRestorePLChecked},
		{Name: "table: attribute retirements", Run: run.finishRestoreAttributeRetirements},
		{Name: "table: physical NOT NULL boundary at end", Run: run.finishRestorePhysicalBoundary},
		{Name: "table: foreign keys", Run: run.finishRestoreForeignKeys},
		{Name: "table: deferred constraint comments", Run: run.finishRestoreConstraintComments},
		{Name: "extension: owners", Run: run.finishRestoreExtensionOwners},
		{Name: "view: materialized snapshots", Run: run.finishRestoreMaterializedSnapshots},
		{Name: "routine: SQL bodies", Run: run.finishRestoreSQLRoutines},
		{Name: "trigger: retained clone links", Run: run.finishRestoreTriggerClones},
		{Name: "statistics: extended facts", Run: run.finishRestoreExtendedStatistics},
		{Name: "index: remaining BRIN effective widths", Run: run.finishRestoreBrinWidths},
		// Pending membership is installed only after every ordinary repair completes.
		{Name: "partition: pending detach membership", Run: run.finishRestorePendingDetaches},
		{Name: "initial privileges replacement", Run: run.finishRestoreInitialPrivileges},
		{Name: "GIN split replacement", Run: run.finishRestoreGin},
		{Name: "storage: auxiliary fork provenance", Run: run.finishRestoreAuxiliaryForks},
		{Name: "sepgsql imported authority", Run: run.finishRestoreSepgsql},
	}
}
