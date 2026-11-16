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
	"stuntgres/internal/engine/session"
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
		in:      pgcatalog.Input{Context: scope.Op.Context(), CatalogOwner: &e.Catalog.Owner, Ref: ref, Source: source, Keep: keep},
		runtime: CatalogRuntimeFields{Engine: e},
	}
	var finish captureFinish
	var err error
	switch oid {
	case pgcatalog.StatBGWriterOID, pgcatalog.StatCheckpointerOID:
		finish, err = e.captureStatBGWriterLocked(c)
	case pgcatalog.StatArchiverOID, pgcatalog.StatSLRUOID, pgcatalog.StatWALOID:
		finish, err = e.captureStatArchiverLocked(c)
	case pgcatalog.ReplicationOriginStatusOID, pgcatalog.ReplicationSlotsOID:
		finish, err = e.captureReplicationOriginStatusLocked(c)
	case pgcatalog.StatSubscriptionOID:
		finish, err = e.captureStatSubscriptionLocked(c)
	case pgcatalog.StatSubscriptionStatsOID:
		finish, err = e.captureStatSubscriptionStatsLocked(c)
	case pgcatalog.StatRecoveryPrefetchOID:
		finish, err = e.captureStatRecoveryPrefetchLocked(c)
	case pgcatalog.ShdependOID:
		finish, err = e.captureShdependLocked(c)
	case pgcatalog.ClassOID:
		finish, err = e.captureClassLocked(c)
	case pgcatalog.StatGSSAPIOID:
		finish, err = e.captureStatGSSAPILocked(c)
	case pgcatalog.ShmemAllocationsOID, pgcatalog.ShmemAllocationsNUMAOID, pgcatalog.AIOSOID, pgcatalog.BackendMemoryContextsOID, pgcatalog.ConfigOID, pgcatalog.FileSettingsOID, pgcatalog.IdentFileMappingsOID, pgcatalog.HBAFileRulesOID:
		finish, err = e.captureShmemAllocationsLocked(c)
	case pgcatalog.ProgressAnalyzeOID:
		fallthrough
	case pgcatalog.StatReplicationSlotsOID, pgcatalog.PublicationRelationOID, pgcatalog.PublicationTablesOID, pgcatalog.ReplicationOriginOID, pgcatalog.PublicationOID, pgcatalog.PublicationNamespaceOID, pgcatalog.SubscriptionOID, pgcatalog.SubscriptionRelOID, pgcatalog.StatisticExtDataOID, pgcatalog.StatsOID, pgcatalog.StatsExtOID, pgcatalog.StatsExtExprsOID, pgcatalog.ProgressVacuumOID, pgcatalog.ProgressCopyOID, pgcatalog.ProgressCreateIndexOID, pgcatalog.ProgressClusterOID, pgcatalog.StatAllTablesOID, pgcatalog.StatSysTablesOID, pgcatalog.StatUserTablesOID, pgcatalog.StatioAllSequencesOID, pgcatalog.StatioSysSequencesOID, pgcatalog.StatioUserSequencesOID, pgcatalog.StatAllIndexesOID, pgcatalog.StatSysIndexesOID, pgcatalog.StatUserIndexesOID, pgcatalog.StatioAllIndexesOID, pgcatalog.StatioUserIndexesOID, pgcatalog.StatioAllTablesOID, pgcatalog.StatioSysTablesOID, pgcatalog.StatioUserTablesOID:
		fallthrough
	case pgcatalog.StatDatabaseOID, pgcatalog.StatXactAllTablesOID, pgcatalog.StatXactSysTablesOID, pgcatalog.StatXactUserTablesOID, pgcatalog.StatXactUserFunctionsOID, pgcatalog.StatUserFunctionsOID:
		finish, err = e.captureStatDatabaseLocked(c)
	case pgcatalog.StatIOOID:
		finish, err = e.captureStatIOLocked(c)
	case pgcatalog.SettingsOID:
		finish, err = e.captureSettingsLocked(c)
	case pgcatalog.CursorsOID:
		finish, err = e.captureCursorsLocked(c)
	case pgcatalog.PreparedStatementsOID:
		finish, err = e.capturePreparedStatementsLocked(c)
	case pgcatalog.AvailableExtensionsOID, pgcatalog.AvailableExtensionVersionsOID:
		finish, err = e.captureAvailableExtensionsLocked(c)
	case pgcatalog.TimezoneAbbrevsOID, pgcatalog.TimezoneNamesOID:
		finish, err = e.captureTimezoneNamesLocked(c)
	case ids.RoleClassID, pgcatalog.AuthMembersOID, pgcatalog.UserOID, pgcatalog.RolesOID, pgcatalog.GroupOID, pgcatalog.ShadowOID:
		finish, err = e.captureRolesLocked(c)
	case ids.PolicyClassID, ids.TriggerClassID, pgcatalog.ShseclabelOID, pgcatalog.SeclabelsOID:
		finish, err = e.capturePolicyDefinitionsLocked(c)
	case pgcatalog.PoliciesOID:
		finish, err = e.capturePoliciesLocked(c)
	case pgcatalog.InfoReferentialConstraintsOID:
		finish, err = e.captureInfoReferentialConstraintsLocked(c)
	case pgcatalog.InfoTriggersOID:
		finish, err = e.captureInfoTriggersLocked(c)
	case pgcatalog.InfoTransformsOID:
		finish, err = e.captureInfoTransformsLocked(c)
	case pgcatalog.InfoForeignDataWrapperOptionsOID, pgcatalog.InfoForeignDataWrappersOID, pgcatalog.InfoForeignServerOptionsOID, pgcatalog.InfoForeignServersOID, pgcatalog.InfoForeignTableOptionsOID, pgcatalog.InfoForeignTablesOID:
		finish, err = e.captureInfoForeignObjectsLocked(c)
	case pgcatalog.InfoColumnUdtUsageOID, pgcatalog.InfoColumnPrivilegesOID, pgcatalog.InfoAttributesOID, pgcatalog.InfoApplicableRolesOID, pgcatalog.InfoElementTypesOID, pgcatalog.InfoUdtPrivilegesOID, pgcatalog.InfoViewColumnUsageOID, pgcatalog.InfoViewRoutineUsageOID,
		pgcatalog.InfoInformationSchemaCatalogNameOID, pgcatalog.TablePrivilegesOID, pgcatalog.DataTypePrivilegesOID, pgcatalog.InfoUserMappingsOID, pgcatalog.InfoUserMappingOptionsOID, pgcatalog.KeyColumnUsageOID, pgcatalog.InfoRoutineSequenceUsageOID, pgcatalog.InfoRoutineRoutineUsageOID, pgcatalog.InfoCheckConstraintRoutineUsageOID, pgcatalog.InfoCheckConstraintsOID, pgcatalog.InfoCharacterSetsOID, pgcatalog.InfoCollationsOID, pgcatalog.InfoSchemataOID, pgcatalog.InfoColumnOptionsOID, pgcatalog.InfoTableConstraintsOID, pgcatalog.ConstraintColumnUsageOID, pgcatalog.ConstraintTableUsageOID, pgcatalog.InfoEnabledRolesOID, pgcatalog.InfoViewTableUsageOID, pgcatalog.InfoColumnColumnUsageOID, pgcatalog.InfoColumnDomainUsageOID, pgcatalog.InfoDomainUdtUsageOID, pgcatalog.InfoDomainConstraintsOID, pgcatalog.InfoSequencesOID, pgcatalog.InfoRoleColumnGrantsOID, pgcatalog.InfoColumnsOID, pgcatalog.InfoDomainsOID, pgcatalog.InfoUserDefinedTypesOID, pgcatalog.InfoViewsOID, pgcatalog.InfoTablesOID, pgcatalog.InfoRoleTableGrantsOID, pgcatalog.InfoRoutinesOID, pgcatalog.InfoParametersOID, pgcatalog.InfoRoleRoutineGrantsOID, pgcatalog.InfoRoleUdtGrantsOID, pgcatalog.InfoSQLFeaturesOID, pgcatalog.InfoRoleUsageGrantsOID, pgcatalog.InfoSQLSizingOID, pgcatalog.InfoSQLImplementationInfoOID, pgcatalog.InfoSQLPartsOID, pgcatalog.InfoRoutinePrivilegesOID, pgcatalog.InfoUsagePrivilegesOID:
		finish, err = e.captureInformationSchemaLocked(c)
	case ids.ForeignWrapperClassID, ids.ForeignServerClassID, ids.ForeignMappingClassID, ids.ForeignTableClassID, pgcatalog.UserMappingsOID:
		finish, err = e.captureForeignObjectsLocked(c)
	case pgcatalog.DBRoleSettingOID:
		finish, err = e.captureDBRoleSettingLocked(c)
	case pgcatalog.ShdescriptionOID:
		finish, err = e.captureShdescriptionLocked(c)
	case pgcatalog.SequenceOID:
		finish, err = e.captureSequenceLocked(c)
	default:
		finish, err = e.captureDefaultLocked(c)
	}
	if err == nil && finish == captureFallThrough {
		c.runtime.engineLocked = !c.unlockBefore
		c.in.Runtime = newCatalogRuntime(c.runtime)
		finish = captureUnderLock
		if c.unlockBefore {
			finish = captureUnlocked
		}
	}
	var result *exec.Source
	if err == nil && finish == captureUnderLock {
		result, err = e.catalogCaptures.CaptureLocked(c.in, c.produce, c.sharedRoles, e.Catalog.State, e.RoleStore.Published)
	}
	e.Mu.Unlock()
	if err != nil {
		return nil, err
	}
	switch finish {
	case captureUnderLock:
		return result, nil
	case captureResult:
		return c.result, nil
	case captureSharedDependencies:
		c.in.SharedDependencies, err = catalogrt.ClassifySharedDependencies(c.in.Context, c.in.Catalog, c.in.Roles, c.sharedDatabases)
		if err != nil {
			return nil, err
		}
	case captureBackendMemoryFinish:
		// Operation validation may take Session.Mu; never nest it under Engine.Mu.
		if err := session.ValidateOperation(DomainOf(e), c.scope.Op); err != nil {
			return nil, err
		}
		if c.in.BackendMemory, err = captureBackendMemory(c.in.Context, c.scope.Op.Session); err != nil {
			return nil, err
		}
	}
	return catalogrt.CaptureRows(c.in, c.produce)
}

// captureSelectSourcesRelock is CaptureQuerySourcesRelock for a SELECT whose
// root reads the leaves. While it runs, a pg_settings, pg_attribute, pg_class,
// pg_proc or information_schema routines/parameters leaf filtered by one of its
// key columns builds only the rows the filter can accept.
func (e *Engine) captureSelectSourcesRelock(scope *StatementScope, root plan.Node, leaves []exec.Leaf, parameters []sqltype.Value, singleton bool) (*exec.Source, error) {
	previous := scope.catalogKeep
	scope.catalogKeep = &catalogrt.KeepQuery{Root: root, Leaves: leaves, Parameters: parameters}
	defer func() { scope.catalogKeep = previous }()
	return e.CaptureQuerySourcesRelock(scope, leaves, singleton)
}
