package core

import (
	"context"
	"fmt"
	"maps"
	"strconv"
	"stuntgres/internal/engine/tsdict"
	"sync"
	"time"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/core/explain"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/hbarules"
	"stuntgres/internal/engine/identfile"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/role"
	"stuntgres/internal/engine/sepgsql"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/view"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ddl"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/logical"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/sequence"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// The store is the ddl.Allocator of identity-only callers such as partition
// trigger synchronization. A pointer fits an interface without allocating, so
// those callers add no allocation per publication. Engine.mu is held.
var _ ddl.Allocator = (*catalog.Store)(nil)

// importState holds restore/import state. Private-stage captures are initialized
// before use; the mutable initialization-origin association is guarded by Engine.Mu.
type importState struct {
	clusterImage              bool // Private stage restores the cluster before it admits clients.
	Targets                   map[authorization.PrincipalRef]authorization.PrincipalRef
	ParameterPredecessor      *catalog.State // Parameter authority captured before Restore input.
	originProgressPredecessor *originProgressPredecessor
	tablespaceRepairs         TablespaceRepairs // Same pre-reader capture as roles and other shared predecessors.
	initializationOrigin      *restoreInitializationOrigin
}

// sessionRegistry lives with Engine; Engine.sess.mu guards its membership.
type sessionRegistry struct {
	mu            sync.Mutex
	byToken       map[ids.SessionToken]*session.Session
	privateStarts map[*session.Session]struct{} // sess.mu; transfers to sess.byToken at publication.
}

// maintenanceProgress lives with Engine; Engine.Mu guards its membership.
type maintenanceProgress struct {
	VacuumByTx  map[ids.TxRef]VacuumProgress   // Engine.Mu; only actual work.
	ClusterByTx map[ids.TxRef]*ClusterProgress // Engine.Mu membership; entry-local facts.
}

// engineStores holds the engine's store and host inputs.
type engineStores struct {
	Storage   storage.Store
	Authority AuthorityInputs // Points at settings and storage; shared by engine-built views.
	Analysis  BindingHost     // Binding host without an operation; immutable after New.
}

// engineServices holds the providers and registries shared with engine callers.
type engineServices struct {
	Locks          *lock.Manager
	Statistics     statistics.Provider
	IndexWaits     index.WaitRegistry
	Exclusions     index.ExclusionRegistry
	Progress       maintenanceProgress
	CatalogIndexes *catalogrt.Frontier // Engine.Mu; latest published catalog frontier.
}

// engineEnvironment holds startup files and immutable destination capabilities.
type engineEnvironment struct {
	WALNames          functions.WALNameMetadata // Immutable destination startup input; copied before binding.
	TextSearchFiles   *tsdict.DictionaryFiles   // Immutable Driver startup capability, never catalog state.
	IdentFile         *identfile.Source         // Immutable destination startup filesystem authority.
	Sepgsql           *sepgsql.Runtime          // Immutable Driver simulation, never a SQL bypass.
	HBARules          *hbarules.Source          // Stable destination holder; immutable snapshots published independently.
	DatabaseNameError error
	hiddenClusterSeed bool // Immutable; private cluster factory output only.
}

// engineRuntime holds the engine's mutable runtime state.
type engineRuntime struct {
	notifications session.NotificationRegistry // Engine.mu; committed registrations only.
	// Implicit row work finishes before replacement; explicit work is epoch-fenced.
	ReplacementMu replacementAdmission
	// Mu owns the exact incarnation's transient DROP exclusion and tombstone.
	dropAttempt                   *databaseDropAttempt
	retired                       bool
	sess                          sessionRegistry
	twoPhase                      session.TwoPhaseRegistry
	rowRecords                    rowRecordRetirement // Engine.Mu
	Import                        importState
	routineInitializationSequence uint64 // Mu; inert unique runtime frame identity, never a grant.
	// Committed logical stream records of this database, guarded by Engine.Mu.
	logicalHistory logical.History
}

type Engine struct {
	Mu                *sync.Mutex
	Catalog           catalog.Store
	Cluster           *DatabaseCluster
	DatabaseName      string
	DatabaseFrozenXID uint64
	Factory           EngineFactory
	Foreign           fdw.Registry
	RoleStore         *access.RoleStore
	Settings          settings.Registry      // Immutable startup image, initialized once before publication.
	settingsLive      *settings.LiveRegistry // Separate live reload holder; nil when not reloadable.
	Statements        Statements             // Family dispatch; set by the composition, shared by every target.
	Visibility        visibility.Registry
	engineStores
	engineServices
	engineEnvironment
	engineRuntime
}

// EngineFactory builds a fresh composed engine, as NewWithSettings does: the
// private template seeds and Restore stages.
type EngineFactory func(definitions []settings.Definition, database string, trackCommitTimestamp bool) (*Engine, error)
type Result struct {
	CommandTag string
	Count      int64
	// UtilityRows is the actual processed count at successful utility completion,
	// independently of the API affected count and displayed command tag.
	UtilityRows int64
	Rows        exec.RowResult
	RowSets     []exec.RowResult
	Created     ids.ObjectRef // Exact ordinary CREATE TABLE outcome; zero for a no-op.
}

// NewEngine seeds one engine's state: the catalog, storage and role stores,
// settings, visibility, locks, the catalog providers (feature-owned ones
// first), the bundled extension registry and the builtin catalog seed. It
// registers no statement dispatch or factory; the composition does.
func NewEngine(providers []catalog.Provider, definitions []settings.Definition, database string, startup Startup) (*Engine, error) {
	registry := settings.NewStartupRegistry(definitions, settings.Startup{
		TrackCommitTimestamps: startup.TrackCommitTimestamp,
		LogicalWAL:            startup.LogicalWAL,
	})
	return newEngine(providers, database, registry, nil, authorization.BootstrapRole{}, startup.TrackCommitTimestamp, startup.LogicalWAL, startup.OutputPlugins)
}

// ConfiguredStartup owns startup inputs after validation, without raw options
// or plaintext credentials. Its registry image and live holder are shared by
// the root and seeds.
type ConfiguredStartup struct {
	registry  settings.Registry
	live      *settings.LiveRegistry
	bootstrap authorization.BootstrapRole
	plugins   map[string]logical.Factory
	seed      bool
}

func (startup Startup) ConfigureCluster(ctx context.Context) (ConfiguredStartup, error) {
	registry := settings.NewStartupRegistry(nil, settings.Startup{
		TrackCommitTimestamps: startup.TrackCommitTimestamp,
		LogicalWAL:            startup.LogicalWAL,
	})
	registry, live, err := registry.WithClusterOptions(startup.Settings, startup.SettingOptions)
	if err != nil {
		return ConfiguredStartup{}, err
	}
	maxConnections, _ := registry.Lookup("max_connections")
	superuserReserve, _ := registry.Lookup("superuser_reserved_connections")
	roleReserve, _ := registry.Lookup("reserved_connections")
	limit := int(maxConnections.DefaultValue().Number)
	superuser := int(superuserReserve.DefaultValue().Number)
	reserved := int(roleReserve.DefaultValue().Number)
	if superuser+reserved >= limit {
		return ConfiguredStartup{}, fmt.Errorf(
			`"superuser_reserved_connections" (%d) plus "reserved_connections" (%d) must be less than "max_connections" (%d)`,
			superuser, reserved, limit,
		)
	}
	bootstrap, err := authorization.PrepareBootstrapRole(ctx, startup.BootstrapUser, startup.BootstrapPassword)
	if err != nil {
		return ConfiguredStartup{}, err
	}
	return ConfiguredStartup{registry: registry, live: live, bootstrap: bootstrap, plugins: maps.Clone(startup.OutputPlugins)}, nil
}

// ForStage retains immutable startup state needed for private seeding but
// does not carry the cluster's authentication credential into a stage.
func (s ConfiguredStartup) ForStage() ConfiguredStartup {
	s.bootstrap = s.bootstrap.WithoutPassword()
	s.seed = true
	return s
}

func (s ConfiguredStartup) NewEngine(database string) (*Engine, error) {
	track, _ := s.registry.Lookup("track_commit_timestamp")
	wal, _ := s.registry.Lookup("wal_level")
	e, err := newEngine(nil, database, s.registry, s.live, s.bootstrap, track.DefaultValue().Boolean, wal.DefaultValue().Text == "logical", s.plugins)
	if err == nil {
		e.hiddenClusterSeed = s.seed
	}
	return e, err
}

func newEngine(
	providers []catalog.Provider,
	database string,
	registry settings.Registry,
	live *settings.LiveRegistry,
	bootstrapRole authorization.BootstrapRole,
	trackCommitTimestamp, logicalWAL bool,
	plugins map[string]logical.Factory,
) (*Engine, error) {
	// Builtin descriptors use revision 1; allocations start beyond that frontier.
	statementCapacity, _ := registry.Lookup("pg_stat_statements.max")
	cluster := &DatabaseCluster{
		Resets:              statsResetTimes{StartedAt: time.Now().UnixMicro() - activityEpochUnixMicros},
		StatementStatistics: statistics.NewStatements(int(statementCapacity.DefaultValue().Number), time.Now()),
	}
	if err := cluster.logical.configure(logicalWAL, plugins); err != nil {
		return nil, err
	}
	cluster.Resets.ArchiverResetAt = time.UnixMicro(cluster.Resets.StartedAt + activityEpochUnixMicros).UTC()
	cluster.Resets.BGWriterResetAt = cluster.Resets.ArchiverResetAt
	cluster.Resets.CheckpointerResetAt = cluster.Resets.ArchiverResetAt
	cluster.Resets.WALResetAt = cluster.Resets.ArchiverResetAt
	e := &Engine{
		Mu:        &cluster.Mu,
		RoleStore: &cluster.Roles,
		Cluster:   cluster,
		Catalog:   catalog.NewStore(catalog.Owner{Providers: map[ids.OID]catalog.Provider{}}, 16384, 2),
	}
	e.Analysis = BindingHost{Engine: e}
	e.Authority = AuthorityInputs{Domain: e.Catalog.Domain, Settings: &e.Settings, Storage: &e.Storage}
	e.Mu.Lock()
	e.Storage.ReplaceRelationsLocked(map[ids.ObjectAddress]*storage.Relation{})
	e.Mu.Unlock()
	e.Catalog.Principals, e.Catalog.ACLAuthority = &e.RoleStore.Domain, &e.RoleStore.ACLAuthority
	e.Visibility = visibility.NewRegistry(trackCommitTimestamp)
	e.DatabaseFrozenXID = 3
	cluster.Locks = lock.New(e.Catalog.Domain)
	if err := cluster.Locks.SetRoleDomain(&cluster.RoleDomain, 1); err != nil {
		return nil, err
	}
	e.Locks = cluster.Locks
	e.Mu.Lock()
	e.Storage.ReplaceSequencesLocked(make(map[ids.ObjectAddress]*storage.SequenceGenerator))
	e.Mu.Unlock()
	e.RoleStore.InitializeWithBootstrap(bootstrapRole)
	e.Settings = registry
	e.settingsLive = live
	walSize, err := e.Settings.Lookup("wal_segment_size")
	if err != nil {
		return nil, err
	}
	e.WALNames = functions.WALNameMetadata{SegmentSize: uint32(walSize.BootValue().Number), Timeline: 1}
	if err := e.WALNames.Validate(); err != nil {
		return nil, err
	}
	cluster.Resets.ConfigLoadedAt = time.Now().UnixMicro() - activityEpochUnixMicros
	if err := e.registerCatalogProviders(providers); err != nil {
		return nil, err
	}
	for _, stock := range extension.Stock() {
		if err := e.registerExtension(stock.Name, stock.Provider); err != nil {
			return nil, err
		}
	}
	types := sqltype.Builtins()
	// The seed sets thousands of entries, so it is one bulk load.
	e.Catalog.PublishLocked(catalog.NewState(1))
	e.Catalog.BeginSeedLocked(builtinSeed, builtinCatalogCapacity(len(types)))
	principals := e.RoleStore.Published.Root.Read(authorization.PrincipalRef{})
	bootstrap := principals.BootstrapRef()
	catalog.InstallBuiltinNamespaces(e.Catalog.State, bootstrap, principals.LookupRef("pg_database_owner"))
	catalog.InstallBuiltinTypes(e.Catalog.State, types, bootstrap)
	catalog.InstallBuiltinCollations(e.Catalog.State, bootstrap)
	procedures := routine.BuiltinProcedures(bootstrap)
	routine.SeedGenericFileACLs(procedures, bootstrap, principals.LookupRef("pg_monitor"))
	routine.SeedRecoveryControlACLs(procedures, bootstrap)
	routine.SeedStatsResetACLs(procedures, bootstrap)
	routine.SeedServerSignalACLs(procedures, bootstrap)
	routine.SeedReplicationOriginACLs(procedures, bootstrap)
	routine.SeedWALPositionACLs(procedures, bootstrap)
	routine.SeedBackupControlACLs(procedures, bootstrap)
	routine.SeedBackendMemoryACL(procedures, bootstrap, principals.LookupRef("pg_read_all_stats"))
	catalog.InstallBuiltinProcedures(
		e.Catalog.State,
		typedef.BuiltinConversionProcedures(bootstrap),
		procedures,
		routine.NativeAccessMethodProcedures(bootstrap),
		routine.RestrictedStatsProcedures(bootstrap, principals.LookupRef("pg_read_all_stats")),
	)
	catalog.InstallBuiltinDictionaries(e.Catalog.State, bootstrap, tsdict.DefaultSimpleDictionary)
	catalog.InstallBuiltinTSParsers(e.Catalog.State)
	catalog.InstallBuiltinTSConfigurations(e.Catalog.State, bootstrap)
	if err := e.Catalog.InstallBuiltinLanguagesLocked(bootstrap); err != nil {
		return nil, err
	}
	if err := e.installSnowballSeed(bootstrap); err != nil {
		return nil, err
	}
	catalog.InstallBuiltinTablespaces(e.Catalog.State, bootstrap)
	catalog.InstallBuiltinConversions(e.Catalog.State, bootstrap)
	catalog.InstallBuiltinOperators(e.Catalog.State, routine.SeededOperatorNames(), routine.BuiltinOperatorDescriptors(bootstrap))
	catalog.InstallBuiltinFamilies(e.Catalog.State, bootstrap)
	catalog.InstallBuiltinClasses(e.Catalog.State, bootstrap)
	e.Catalog.ShareProcedureNamesLocked(builtinSeed)
	e.initializeDatabase(database, bootstrap)
	if err := e.installBuiltinDomainChecks(); err != nil {
		return nil, err
	}
	if err := catalogrt.InitializeSources(&e.Catalog, principals, bootstrap); err != nil {
		return nil, err
	}
	if err := e.initializeBackendMemoryRowType(); err != nil {
		return nil, err
	}
	// Released declaration payloads are built on first use from the seed.
	var seed catalog.Read
	seedRead := func() catalog.Read { return seed }
	if err := routine.CaptureBuiltinDeclarationBodies(e.Catalog.Current(), seedRead); err != nil {
		return nil, err
	}
	if err := pgcatalog.CaptureBuiltinRewriteDeclarations(e.Catalog.Current(), seedRead); err != nil {
		return nil, err
	}
	if err := e.Catalog.ValidateSeed(builtinSeed); err != nil {
		return nil, err
	}
	e.Catalog.FinishSeedLocked(builtinSeed)
	if err := e.initializeInitialPrivileges(); err != nil {
		return nil, err
	}
	seed = e.Catalog.Current()
	// Record genuine owner initialization only after all fallible setup succeeds.
	// The provider remains zero-value-ready; reads never invent reset metadata.
	initializedAt := time.Now().UTC().Truncate(time.Microsecond)
	e.Statistics.ResetShared(statistics.RecoveryPrefetch, initializedAt)
	e.Statistics.ResetShared(statistics.SLRU, initializedAt)
	e.Statistics.ResetShared(statistics.Archiver, cluster.Resets.ArchiverResetAt)
	e.Statistics.ResetShared(statistics.BGWriter, cluster.Resets.BGWriterResetAt)
	e.Statistics.ResetShared(statistics.Checkpointer, cluster.Resets.CheckpointerResetAt)
	e.Statistics.ResetShared(statistics.SharedWAL, cluster.Resets.WALResetAt)
	cluster.DefaultTarget, cluster.Targets, cluster.NextOID = e, map[string]*Engine{e.DatabaseName: e}, 16384
	return e, nil
}

// SettingsImage returns the current immutable settings image, including a
// reloaded configuration file image when the cluster owns a live holder.
func (e *Engine) SettingsImage() settings.Registry {
	if e.settingsLive != nil {
		return e.settingsLive.Current()
	}
	return e.Settings
}

// ReloadSettings replaces the configuration file layer of a reloadable cluster.
func (e *Engine) ReloadSettings(ctx context.Context, file []settings.FileSetting) error {
	return e.settingsLive.Reload(ctx, file)
}

// registerCatalogProviders registers the feature-owned kind providers first,
// then the engine's own, in this order.
func (e *Engine) registerCatalogProviders(providers []catalog.Provider) error {
	for _, p := range providers {
		if err := e.RegisterCatalogProvider(p); err != nil {
			return err
		}
	}
	for _, p := range []catalog.Provider{
		catalog.NamespaceProvider{},
		RelationProvider,
		stored.TypeProvider{},
		catalog.CollationProvider{},
		catalog.ConversionProvider{},
		catalog.StatisticsProvider{},
		catalog.AccessMethodProvider{},
		catalog.CastProvider{},
		catalog.ForeignCatalogProvider{Class: ids.ForeignWrapperClassID},
		catalog.ForeignCatalogProvider{Class: ids.ForeignServerClassID},
		catalog.ForeignCatalogProvider{Class: ids.ForeignMappingClassID},
		extension.CatalogProvider{Class: ids.ExtensionClassID},
		stored.ProcedureProvider{},
		extension.CatalogProvider{Class: ids.TSTemplateClassID},
		extension.CatalogProvider{Class: ids.TSDictionaryClassID},
		catalog.DatabaseProvider{},
		routine.OperatorProvider{},
		catalog.OperatorFamilyProvider{Class: ids.OperatorFamilyClassID},
		catalog.OperatorFamilyProvider{Class: ids.AccessMethodOperatorClassID},
		catalog.OperatorFamilyProvider{Class: ids.AccessMethodProcedureClassID},
		catalog.OperatorClassProvider{},
		role.ParameterProvider{Settings: &e.Settings},
		catalog.TablespaceProvider{},
		catalog.LanguageProvider{},
		catalog.TransformProvider{},
		catalog.EventTriggerProvider{},
		catalog.SubscriptionProvider{},
		catalog.ReplicationOriginProvider{},
		catalog.PublicationProvider{},
		catalog.PublicationRelationProvider{},
		catalog.PublicationNamespaceProvider{},
		catalog.TSParserProvider{},
		catalog.TSConfigurationProvider{},
		catalog.LargeObjectProvider{},
	} {
		if err := e.RegisterCatalogProvider(p); err != nil {
			return err
		}
	}
	return nil
}

// installSnowballSeed installs the seed Snowball dictionaries and
// configurations in the language order of tsdict, sharing their compiled runtimes.
func (e *Engine) installSnowballSeed(owner authorization.PrincipalRef) error {
	dictionaries, err := tsdict.SeedSnowballDictionaries()
	if err != nil {
		return err
	}
	seeds := make([]catalog.SeedSnowball, len(dictionaries))
	for i, d := range dictionaries {
		seeds[i] = catalog.SeedSnowball{Language: d.Language, Stopwords: d.Stopwords, Runtime: d.Dictionary}
	}
	return e.Catalog.InstallSnowballLocked(owner, seeds)
}
func (e *Engine) CatalogRead() catalog.Read {
	e.Mu.Lock()
	defer e.Mu.Unlock()
	return e.Catalog.Current()
}

func (e *Engine) Describe(op *session.Operation, stmt parser.Statement) (info Description, err error) {
	scope, err := e.StartStatement(op)
	if err != nil {
		return Description{}, err
	}
	defer func() { err = scope.Finish(err) }()
	return scope.Describe(stmt)
}
func (e *Engine) describeOperation(scope *StatementScope, stmt parser.Statement) (Description, error) {
	op := scope.Op
	scope.Input.LockedDomainInput = scope
	if err := e.validateOperation(op); err != nil {
		return Description{}, err
	}
	if session.StatementTraits(stmt).EmptyDescription {
		return Description{}, nil
	}
	switch s := stmt.(type) {
	case *parser.Explain:
		return e.describeExplain(scope, s)
	case *parser.ExecuteSQL:
		if entry := PayloadOf(op.Session).PreparedSQL.Lookup(s.Name.Text); entry != nil {
			if !scope.RowSecurity && session.StatementTraits(entry.Body).PreparableBody {
				// Reuse the named statement's analyzed identities without changing
				// its session definition or executing its argument expressions.
				expected, parameters := scope.Expected, scope.initialParameters
				description := entry.Description
				scope.Expected = &description
				scope.initialParameters = description.Parameters.Types
				_, err := scope.Describe(entry.Body)
				scope.Expected, scope.initialParameters = expected, parameters
				if err != nil {
					return Description{}, err
				}
			}
			return Description{Results: entry.Description.Results}, nil
		}
		return Description{}, nil
	case *parser.FetchCursor:
		if s.Move {
			return Description{}, nil
		}
		if cursor := PayloadOf(op.Session).Cursors.Entries[s.Name.Text]; cursor != nil {
			return Description{Results: cursor.schema}, nil
		}
		return Description{}, nil
	case *parser.Show:
		e.Mu.Lock()
		defer e.Mu.Unlock()
		readRestricted := false
		if !s.All {
			auth, err := e.AuthorizationLocked(op)
			if err != nil {
				return Description{}, err
			}
			readRestricted, err = auth.canReadRestrictedSettings()
			if err != nil {
				return Description{}, err
			}
		}
		op.EffectiveSettings().Mu.Lock()
		defer op.EffectiveSettings().Mu.Unlock()
		typ, _ := e.Catalog.Current().LookupType(sqltype.Text)
		if s.All {
			return Description{Results: settingColumns(typ, "name", "setting", "description")}, nil
		}
		if settings.FoldName(s.Name.Text) == "role" {
			return Description{Results: settingColumns(typ, "role")}, nil
		}
		d, err := op.EffectiveSettings().LookupDefinition(e.Settings, s.Name.Text, false)
		if err != nil {
			return Description{}, err
		}
		if err := session.SettingReadAccess(d, s.Name.Text, readRestricted); err != nil {
			return Description{}, err
		}
		return Description{Results: settingColumns(typ, settings.DisplayName(d.Name))}, nil
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	if err := scope.RefreshRelationGrantsLocked(); err != nil {
		return Description{}, err
	}
	auth, err := scope.statementAuthorizationLocked(stmt)
	if err != nil {
		return Description{}, err
	}
	return e.describeBoundOperationRelock(scope, stmt, auth, nil)
}

// The same description-only binding and rewrite admission serves Prepare and
// EXPLAIN. Its capture marks an EXPLAIN activation: the graph is borrowed only
// here, and its description has no child fold-publication rights.
func (e *Engine) describeBoundOperationRelock(
	scope *StatementScope,
	stmt parser.Statement,
	auth AuthorizationView,
	capture *explain.Bound,
) (Description, error) {
	op := scope.Op
	b, err := e.describeScoped(scope, stmt, auth, nil)
	if err != nil {
		return Description{}, err
	}
	// Literal lifetimes belong to the caller's raw SQL, including its CTEs.
	// Stored rule/view recipes carry their own captures and invalidation events.
	callerSequences, callerRegtypes := b.Prepared.SequenceConstants, b.Prepared.RegtypeConstants
	if b.ViewWrite != nil {
		if err := e.attachViewWriteSourcesLocked(scope, &b); err != nil {
			return Description{}, err
		}
	}
	if err := e.attachCTEViewTargetsRelock(scope, &b, false); err != nil {
		return Description{}, err
	}
	if err := scope.ValidateQuerySources(b.QuerySources); err != nil {
		return Description{}, err
	}
	if err := view.NormalizeRuleCTEsLocked(&e.Catalog.Owner, auth, stmt, &b); err != nil {
		return Description{}, err
	}
	if relation := view.BindingRuleRelation(b); relation != nil && len(stored.RulesOf(relation)) != 0 {
		program := view.RuleProgram{Count: -1, Returning: -1}
		if _, err := (view.RuleRewriter{CatalogOwner: &e.Catalog.Owner}).ExpandLocked(auth, stmt, b, nil, &program); err != nil {
			return Description{}, err
		}
		for i := range program.Commands {
			command := &program.Commands[i]
			if err := view.NormalizeRuleCTEsLocked(&e.Catalog.Owner, command.Auth, command.Syntax, &command.Binding); err != nil {
				return Description{}, err
			}
		}
		if err := view.CheckRowSecurityRuleProgram(scope.RowSecurity, auth.View, b, program); err != nil {
			return Description{}, err
		}
		b.Dependencies = append(b.Dependencies, program.Events...)
		if capture != nil {
			capture.Rules = &program
		}
		for _, command := range program.Commands {
			if command.Binding.Relation != nil {
				b.Dependencies = append(b.Dependencies, catalog.ExpressionDependency{Ref: command.Binding.Ref, Revision: command.Binding.Relation.Revision()})
			}
			b.Dependencies = append(b.Dependencies, command.Binding.Dependencies...)
		}
	} else if err := view.CheckRowSecurityBinding(scope.RowSecurity, auth.View, b); err != nil {
		return Description{}, err
	}
	var results []catalog.Column
	if _, call := stmt.(*parser.Call); call {
		results = analyze.RoutineCallSchema(b)
	}
	if b.Query != nil && !b.CommandQuery {
		results = b.Query.Root.Schema()
	}
	if b.Returning != nil {
		results = b.Returning.Schema
	}
	analysis, err := e.sequenceAnalysisLocked(auth, callerSequences)
	if err != nil {
		return Description{}, err
	}
	var cell *sequence.Analysis
	if len(analysis.Constants) != 0 {
		cell = &analysis
	}
	regtypes, err := e.regtypeAnalysisLocked(auth, callerRegtypes)
	if err != nil {
		return Description{}, err
	}
	var prepared *Analysis
	if session.StatementTraits(stmt).PreparableBody {
		prepared, err = e.preparedAnalysisLocked(scope, auth, b)
		if err != nil {
			return Description{}, err
		}
	}
	if scope.Expected != nil {
		analyze.ReuseRecordConstructors(b.Prepared.Types, scope.Expected.Types)
	}
	// Keep the selected invocation and its nonexecuting output projection in
	// this activation only. Execution must not choose a second CALL winner.
	if r := scope.sqlRoutine; r != nil && r.lexical != nil {
		if _, call := stmt.(*parser.Call); call {
			r.plCallBinding = &b
		}
	}
	if capture != nil {
		capture.Binding = b
	}
	var folds *PreparedFolds
	if capture != nil {
		folds = &PreparedFolds{}
	} else {
		folds = NewPreparedFolds()
	}
	return Description{
		Parameters:     b.Parameters,
		Results:        results,
		CatalogOwner:   auth.Catalog.CatalogOwner(),
		CatalogEpoch:   auth.Catalog.Epoch(),
		Temporals:      b.Prepared.Temporals,
		Types:          b.Prepared.Types,
		Sequences:      cell,
		Regtypes:       regtypes,
		Analysis:       prepared,
		Folds:          folds,
		PlanOwner:      op.Session.SessionToken,
		PlanGeneration: op.Session.DiscardPlansGeneration,
	}, nil
}

// requiredRef is the exact acquired DML/utility target; query source occurrences
// have their own admission manifest. Binding validates namespace authority and
// cannot retarget an acquired identity. CREATE supplies the zero reference.
func Describe(
	ctx context.Context,
	host analyze.Host,
	stmt parser.Statement,
	auth AuthorizationView,
	requiredRef ids.ObjectRef,
	input sqltype.InputEnvironment,
	expected *Description,
	admission *analyze.LockAdmission,
	initial ...[]sqltype.Usage,
) (analyze.Binding, error) {
	return DescribeWithRule(ctx, host, stmt, auth, requiredRef, input, expected, admission, nil, initial...)
}

func DescribeWithRule(
	ctx context.Context,
	host analyze.Host,
	stmt parser.Statement,
	auth AuthorizationView,
	requiredRef ids.ObjectRef,
	input sqltype.InputEnvironment,
	expected *Description,
	admission *analyze.LockAdmission,
	rule *analyze.RuleNamespace,
	initial ...[]sqltype.Usage,
) (analyze.Binding, error) {
	return analyze.Describe(ctx, host, stmt, AuthorityOf(auth), requiredRef, input, expectedOf(expected), admission, rule, false, initial...)
}

func (e *Engine) describeScoped(
	scope *StatementScope,
	stmt parser.Statement,
	auth AuthorizationView,
	expected *Description,
) (binding analyze.Binding, err error) {
	routine := scope.sqlRoutineDemandOrZero()
	if !routine.plDescribeOnly {
		defer func() {
			if err == nil {
				err = scope.routineReadOnlyEligibility(stmt, auth.Catalog, binding.QuerySources, binding.Query)
			}
		}()
	}
	if routine.plCallBinding != nil {
		return *routine.plCallBinding, nil
	}
	if routine.binding != nil {
		return *routine.binding, nil
	}
	if routine.plTemplate != nil {
		return e.describePLTemplateLocked(scope, stmt.(*parser.Select), auth, routine.plTemplate)
	}
	if routine.lexical != nil {
		return analyze.DescribePL(
			scope.executionContext(),
			e.AnalysisHost(scope.Op),
			stmt,
			AuthorityOf(auth),
			scope.LockedRef,
			scope.Input,
			&scope.QueryLockAdmission,
			routine.lexical,
			routine.assignment,
		)
	}
	if routine.definition != nil {
		return analyze.DescribeRoutine(scope.executionContext(), e.AnalysisHost(scope.Op), analyze.DescribeRoutineInput{
			Stmt:           stmt,
			Auth:           AuthorityOf(auth),
			RequiredRef:    scope.LockedRef,
			Input:          scope.Input,
			Expected:       expectedOf(expected),
			Admission:      &scope.QueryLockAdmission,
			Definition:     routine.definition,
			Name:           routine.name,
			InputCollation: routine.inputCollation,
		})
	}
	// Dynamic USING owns a closed positional frame, including when empty.
	// Static PL queries returned above; ordinary public parameters infer freely.
	return analyze.Describe(
		scope.executionContext(),
		e.AnalysisHost(scope.Op),
		stmt,
		AuthorityOf(auth),
		scope.LockedRef,
		scope.Input,
		expectedOf(expected),
		&scope.QueryLockAdmission,
		nil,
		routine.cursor != nil || routine.closedParameters,
		scope.initialParameters,
	)
}

// Resolution helpers run under e.mu, using the supplied coherent view.

func (e *Engine) ResolveReference(auth AuthorizationView, name parser.ObjectName) (ids.ObjectRef, error) {
	ref, err := e.ResolveRelationReference(auth, name, false)
	if diagnostic, ok := err.(*sqlstate.Error); ok && (diagnostic.Code == "42P01" || diagnostic.Code == "42501") && len(name.Parts) > 0 {
		// Analyzed relation names retain their raw identifier occurrence.
		// Utility lookup owns its separate, intentionally unpositioned record.
		if position := name.Parts[0].Pos.Character; position > 0 {
			copy := *diagnostic
			copy.Position = strconv.Itoa(position)
			err = &copy
		}
	}
	return ref, err
}

// Utility lookup checks a qualified namespace before the relation and reports
// namespace denial without the position attached by DML analysis.
func (e *Engine) ResolveRelationReference(auth AuthorizationView, name parser.ObjectName, utility bool) (ids.ObjectRef, error) {
	if err := e.Catalog.ValidateCatalogViewLocked(auth.Catalog); err != nil {
		return ids.ObjectRef{}, err
	}
	return resolveRelationSnapshot(auth, name, utility)
}

func resolveRelationSnapshot(auth AuthorizationView, name parser.ObjectName, utility bool) (ids.ObjectRef, error) {
	if len(name.Parts) < 1 || len(name.Parts) > 2 {
		return ids.ObjectRef{}, fmt.Errorf("stuntgres: invalid relation name")
	}
	if utility && len(name.Parts) == 2 {
		ns := auth.DefinitionLookup(ids.NameKey{ClassID: ids.NamespaceClassID, Name: name.Parts[0].Text})
		if name.Parts[0].Text == "pg_temp" {
			ns = temporaryNamespace(auth)
		}
		if ns == (ids.ObjectAddress{}) {
			return ids.ObjectRef{}, sqlstate.New("3F000", fmt.Sprintf(`schema "%s" does not exist`, name.Parts[0].Text))
		}
	}
	path, err := LookupNamespacesSnapshot(auth, name, analyze.RelationLookup)
	if err != nil {
		if d, yes := err.(*sqlstate.Error); yes && utility {
			copy := *d
			copy.Position = ""
			err = &copy
		}
		return ids.ObjectRef{}, err
	}
	return ResolveRelationPathSnapshot(auth, name, path)
}

// Namespace authority is decided by the caller's lookup policy. Object lookup,
// diagnostics and own-TEMP admission remain identical for ordinary and VACUUM
// consumers; maintenance never changes the data-access policy.
func ResolveRelationPathSnapshot(auth AuthorizationView, name parser.ObjectName, path analyze.NamespaceSelection) (ids.ObjectRef, error) {
	relname := name.Parts[len(name.Parts)-1].Text
	var a ids.ObjectAddress
	var ok bool
	for i := range path.Count() {
		a = auth.DefinitionLookup(ids.NameKey{ClassID: ids.RelationClassID, Namespace: path.At(i), Name: relname})
		ok = a != (ids.ObjectAddress{})
		if ok {
			break
		}
	}
	if !ok {
		return ids.ObjectRef{}, sqlstate.New("42P01", fmt.Sprintf(`relation "%s" does not exist`, catalog.ObjectNameText(name)))
	}
	descriptor, exists := auth.definitionDescriptor(a)
	d, valid := descriptor.(*catalog.Relation)
	if !exists || !valid {
		return ids.ObjectRef{}, fmt.Errorf("stuntgres: invalid relation descriptor")
	}
	if auth.Session != nil {
		namespace, _ := auth.definitionDescriptor(d.Namespace())
		if ns, ok := namespace.(*catalog.Namespace); ok && ns.Temporary == auth.Session.SessionToken {
			auth.Session.Transactions.AccessedTemporary = true
		}
	}
	return auth.ref(a), nil
}

// FrameImporter fills one canonical frame and completes input CHECKs in lexical
// order. It enters and returns without Engine.mu; SQL actual-expression import
// owns only its binding/capture lock and evaluates outside it without replay.
type FrameImporter func(context.Context, analyze.ParameterInfo, []sqltype.Value, sqltype.InputEnvironment) error

func (e *Engine) Execute(op *session.Operation, stmt parser.Statement, count int, importFrame FrameImporter) (result Result, err error) {
	scope, err := e.StartStatement(op)
	if err != nil {
		return Result{}, err
	}
	defer func() {
		err = scope.Finish(err)
		if err != nil {
			if result.Rows != nil {
				result.Rows.Close()
			}
			result = Result{}
		}
	}()
	return scope.Execute(stmt, count, importFrame)
}
