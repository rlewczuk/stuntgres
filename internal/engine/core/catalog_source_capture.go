package core

import (
	"fmt"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

// Scalar getter authority is shared by whole-query preparation and low-level
// capture rechecks. nil means full projection; nonnil empty is presence-only.
func admitScalarStatsGetters(auth AuthorizationView, oid ids.OID, uses []int) error {
	var procedures []ids.OID
	switch oid {
	case pgcatalog.StatBGWriterOID:
		procedures = []ids.OID{procPgStatGetBgwriterBufWrittenClean, procPgStatGetBgwriterMaxwrittenClean, procPgStatGetBufAlloc, procPgStatGetBgwriterStatResetTime}
	case pgcatalog.StatCheckpointerOID:
		procedures = []ids.OID{procPgStatGetCheckpointerNumTimed, procPgStatGetCheckpointerNumRequested, procPgStatGetCheckpointerNumPerformed, procPgStatGetCheckpointerRestartpointsTimed, procPgStatGetCheckpointerRestartpointsRequested, procPgStatGetCheckpointerRestartpointsPerformed, procPgStatGetCheckpointerWriteTime, procPgStatGetCheckpointerSyncTime, procPgStatGetCheckpointerBuffersWritten, procPgStatGetCheckpointerSlruWritten, procPgStatGetCheckpointerStatResetTime}
	case pgcatalog.StatXactUserFunctionsOID:
		// VOLATILE target expressions survive ordinary projection pruning.
		procedures, uses = []ids.OID{procPgStatGetXactFunctionCalls, procPgStatGetXactFunctionTotalTime, procPgStatGetXactFunctionSelfTime}, nil
	default:
		return fmt.Errorf("stuntgres: invalid scalar statistics source")
	}
	if uses == nil {
		for _, procedure := range procedures {
			if err := auth.Check(access.Requirement{Object: auth.Ref(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: procedure}), Privileges: authorization.ExecutePrivilege}); err != nil {
				return err
			}
		}
		return nil
	}
	for _, column := range uses {
		if column < 0 || column >= len(procedures) {
			return fmt.Errorf("stuntgres: invalid scalar statistics column demand")
		}
		if err := auth.Check(access.Requirement{Object: auth.Ref(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: procedures[column]}), Privileges: authorization.ExecutePrivilege}); err != nil {
			return err
		}
	}
	return nil
}

func admitFunctionStatsGetters(auth AuthorizationView, mask uint8) error {
	for i, oid := range [...]ids.OID{procPgStatGetFunctionCalls, procPgStatGetFunctionTotalTime, procPgStatGetFunctionSelfTime} {
		if mask&(1<<i) == 0 {
			continue
		}
		if err := auth.Check(access.Requirement{Object: auth.Ref(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: oid}), Privileges: authorization.ExecutePrivilege}); err != nil {
			return err
		}
	}
	return nil
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
func (e *Engine) openCatalogSourceAndUnlock(scope *StatementScope, ref ids.ObjectRef, source *catalog.Relation, keep pgcatalog.Keep, outputUses []int, suppressScalarStatsRead bool, functionStats *catalogrt.FunctionStatsDemand) (*exec.Source, error) {
	oid := source.Address().ObjectID
	if oid == pgcatalog.StatActivityOID || oid == pgcatalog.StatSSLOID {
		return e.captureActivityViewsAndUnlock(scope, ref, source, keep)
	}
	// These two sources own multi-stage capture/completion, not row producers.
	if oid == pgcatalog.LocksOID {
		return e.capturePGLocksAndUnlock(scope.Op.Context(), ref, source)
	}
	if oid == pgcatalog.SequencesOID {
		result, err := e.capturePGSequencesLocked(scope, ref, source)
		e.Mu.Unlock()
		return result, err
	}
	produce, ok := pgcatalog.ProducerFor(oid)
	if !ok {
		e.Mu.Unlock()
		if source.VirtualView {
			return nil, fmt.Errorf("stuntgres: unknown virtual catalog view")
		}
		return nil, fmt.Errorf("stuntgres: unknown catalog source")
	}
	c := &catalogCapture{
		scope: scope, ref: ref, source: source, keep: keep, outputUses: outputUses,
		suppressScalarStatsRead: suppressScalarStatsRead, functionStats: functionStats, oid: oid, produce: produce,
		in:      pgcatalog.Input{Context: scope.Op.Context(), Owner: &e.Catalog.Owner, Ref: ref, Source: source, Keep: keep},
		runtime: CatalogRuntimeFields{Engine: e},
	}
	var src *exec.Source
	var done bool
	var err error
	switch oid {
	case pgcatalog.StatBGWriterOID, pgcatalog.StatCheckpointerOID:
		src, done, err = e.captureStatBGWriterLocked(c)
	case pgcatalog.StatArchiverOID, pgcatalog.StatSLRUOID, pgcatalog.StatWALOID:
		src, done, err = e.captureStatArchiverLocked(c)
	case pgcatalog.ReplicationOriginStatusOID, pgcatalog.ReplicationSlotsOID:
		src, done, err = e.captureReplicationOriginStatusLocked(c)
	case pgcatalog.StatSubscriptionOID:
		src, done, err = e.captureStatSubscriptionLocked(c)
	case pgcatalog.StatSubscriptionStatsOID:
		src, done, err = e.captureStatSubscriptionStatsLocked(c)
	case pgcatalog.StatRecoveryPrefetchOID:
		src, done, err = e.captureStatRecoveryPrefetchLocked(c)
	case pgcatalog.ShdependOID:
		src, done, err = e.captureShdependLocked(c)
	case pgcatalog.ClassOID:
		src, done, err = e.captureClassLocked(c)
	case pgcatalog.StatGSSAPIOID:
		src, done, err = e.captureStatGSSAPILocked(c)
	case pgcatalog.ShmemAllocationsOID, pgcatalog.ShmemAllocationsNUMAOID, pgcatalog.AIOSOID, pgcatalog.BackendMemoryContextsOID, pgcatalog.ConfigOID, pgcatalog.FileSettingsOID, pgcatalog.IdentFileMappingsOID, pgcatalog.HBAFileRulesOID:
		src, done, err = e.captureShmemAllocationsLocked(c)
	case pgcatalog.ProgressAnalyzeOID:
		fallthrough
	case pgcatalog.StatReplicationSlotsOID, pgcatalog.PublicationRelationOID, pgcatalog.PublicationTablesOID, pgcatalog.ReplicationOriginOID, pgcatalog.PublicationOID, pgcatalog.PublicationNamespaceOID, pgcatalog.SubscriptionOID, pgcatalog.SubscriptionRelOID, pgcatalog.StatisticExtDataOID, pgcatalog.StatsOID, pgcatalog.StatsExtOID, pgcatalog.StatsExtExprsOID, pgcatalog.ProgressVacuumOID, pgcatalog.ProgressCopyOID, pgcatalog.ProgressCreateIndexOID, pgcatalog.ProgressClusterOID, pgcatalog.StatAllTablesOID, pgcatalog.StatSysTablesOID, pgcatalog.StatUserTablesOID, pgcatalog.StatioAllSequencesOID, pgcatalog.StatioSysSequencesOID, pgcatalog.StatioUserSequencesOID, pgcatalog.StatAllIndexesOID, pgcatalog.StatSysIndexesOID, pgcatalog.StatUserIndexesOID, pgcatalog.StatioAllIndexesOID, pgcatalog.StatioUserIndexesOID, pgcatalog.StatioAllTablesOID, pgcatalog.StatioSysTablesOID, pgcatalog.StatioUserTablesOID:
		fallthrough
	case pgcatalog.StatDatabaseOID, pgcatalog.StatXactAllTablesOID, pgcatalog.StatXactSysTablesOID, pgcatalog.StatXactUserTablesOID, pgcatalog.StatXactUserFunctionsOID, pgcatalog.StatUserFunctionsOID:
		src, done, err = e.captureStatDatabaseLocked(c)
	case pgcatalog.StatIOOID:
		src, done, err = e.captureStatIOLocked(c)
	case pgcatalog.SettingsOID:
		src, done, err = e.captureSettingsLocked(c)
	case pgcatalog.CursorsOID:
		src, done, err = e.captureCursorsLocked(c)
	case pgcatalog.PreparedStatementsOID:
		src, done, err = e.capturePreparedStatementsLocked(c)
	case pgcatalog.AvailableExtensionsOID, pgcatalog.AvailableExtensionVersionsOID:
		src, done, err = e.captureAvailableExtensionsLocked(c)
	case pgcatalog.TimezoneAbbrevsOID, pgcatalog.TimezoneNamesOID:
		src, done, err = e.captureTimezoneNamesLocked(c)
	case ids.RoleClassID, pgcatalog.AuthMembersOID, pgcatalog.UserOID, pgcatalog.RolesOID, pgcatalog.GroupOID, pgcatalog.ShadowOID:
		src, done, err = e.captureRolesLocked(c)
	case ids.PolicyClassID, ids.TriggerClassID, pgcatalog.ShseclabelOID, pgcatalog.SeclabelsOID:
		src, done, err = e.capturePolicyDefinitionsLocked(c)
	case pgcatalog.PoliciesOID:
		src, done, err = e.capturePoliciesLocked(c)
	case pgcatalog.InfoReferentialConstraintsOID:
		src, done, err = e.captureInfoReferentialConstraintsLocked(c)
	case pgcatalog.InfoTriggersOID:
		src, done, err = e.captureInfoTriggersLocked(c)
	case pgcatalog.InfoTransformsOID:
		src, done, err = e.captureInfoTransformsLocked(c)
	case pgcatalog.InfoForeignDataWrapperOptionsOID, pgcatalog.InfoForeignDataWrappersOID, pgcatalog.InfoForeignServerOptionsOID, pgcatalog.InfoForeignServersOID, pgcatalog.InfoForeignTableOptionsOID, pgcatalog.InfoForeignTablesOID:
		src, done, err = e.captureInfoForeignObjectsLocked(c)
	case pgcatalog.InfoColumnUdtUsageOID, pgcatalog.InfoColumnPrivilegesOID, pgcatalog.InfoAttributesOID, pgcatalog.InfoApplicableRolesOID, pgcatalog.InfoElementTypesOID, pgcatalog.InfoUdtPrivilegesOID, pgcatalog.InfoViewColumnUsageOID, pgcatalog.InfoViewRoutineUsageOID,
		pgcatalog.InfoInformationSchemaCatalogNameOID, pgcatalog.TablePrivilegesOID, pgcatalog.DataTypePrivilegesOID, pgcatalog.InfoUserMappingsOID, pgcatalog.InfoUserMappingOptionsOID, pgcatalog.KeyColumnUsageOID, pgcatalog.InfoRoutineSequenceUsageOID, pgcatalog.InfoRoutineRoutineUsageOID, pgcatalog.InfoCheckConstraintRoutineUsageOID, pgcatalog.InfoCheckConstraintsOID, pgcatalog.InfoCharacterSetsOID, pgcatalog.InfoCollationsOID, pgcatalog.InfoSchemataOID, pgcatalog.InfoColumnOptionsOID, pgcatalog.InfoTableConstraintsOID, pgcatalog.ConstraintColumnUsageOID, pgcatalog.ConstraintTableUsageOID, pgcatalog.InfoEnabledRolesOID, pgcatalog.InfoViewTableUsageOID, pgcatalog.InfoColumnColumnUsageOID, pgcatalog.InfoColumnDomainUsageOID, pgcatalog.InfoDomainUdtUsageOID, pgcatalog.InfoDomainConstraintsOID, pgcatalog.InfoSequencesOID, pgcatalog.InfoRoleColumnGrantsOID, pgcatalog.InfoColumnsOID, pgcatalog.InfoDomainsOID, pgcatalog.InfoUserDefinedTypesOID, pgcatalog.InfoViewsOID, pgcatalog.InfoTablesOID, pgcatalog.InfoRoleTableGrantsOID, pgcatalog.InfoRoutinesOID, pgcatalog.InfoParametersOID, pgcatalog.InfoRoleRoutineGrantsOID, pgcatalog.InfoRoleUdtGrantsOID, pgcatalog.InfoSQLFeaturesOID, pgcatalog.InfoRoleUsageGrantsOID, pgcatalog.InfoSQLSizingOID, pgcatalog.InfoSQLImplementationInfoOID, pgcatalog.InfoSQLPartsOID, pgcatalog.InfoRoutinePrivilegesOID, pgcatalog.InfoUsagePrivilegesOID:
		src, done, err = e.captureInformationSchemaLocked(c)
	case ids.ForeignWrapperClassID, ids.ForeignServerClassID, ids.ForeignMappingClassID, ids.ForeignTableClassID, pgcatalog.UserMappingsOID:
		src, done, err = e.captureForeignObjectsLocked(c)
	case pgcatalog.DBRoleSettingOID:
		src, done, err = e.captureDBRoleSettingLocked(c)
	case pgcatalog.ShdescriptionOID:
		src, done, err = e.captureShdescriptionLocked(c)
	case pgcatalog.SequenceOID:
		src, done, err = e.captureSequenceLocked(c)
	default:
		src, done, err = e.captureDefaultLocked(c)
	}
	if done {
		return src, err
	}
	c.runtime.engineLocked = !c.unlockBefore
	c.in.Runtime = newCatalogRuntime(c.runtime)
	if c.unlockBefore {
		e.Mu.Unlock()
		return catalogrt.CaptureRows(c.in, c.produce)
	}
	result, err := e.catalogCaptures.CaptureLocked(c.in, c.produce, c.sharedRoles, e.Catalog.State, e.RoleStore.Published)
	e.Mu.Unlock()
	return result, err
}

// captureSelectSourcesLocked is CaptureQuerySourcesLocked for a SELECT whose
// root reads the leaves. While it runs, a pg_settings, pg_attribute, pg_class,
// pg_proc or information_schema routines/parameters leaf filtered by one of its
// key columns builds only the rows the filter can accept.
func (e *Engine) captureSelectSourcesLocked(scope *StatementScope, root plan.Node, leaves []exec.Leaf, parameters []sqltype.Value, singleton bool) (*exec.Source, error) {
	previous := scope.catalogKeep
	scope.catalogKeep = &catalogrt.KeepQuery{Root: root, Leaves: leaves, Parameters: parameters}
	defer func() { scope.catalogKeep = previous }()
	return e.CaptureQuerySourcesLocked(scope, leaves, singleton)
}
