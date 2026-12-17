package pgcatalog

import (
	"context"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/hbarules"
	"stuntgres/internal/engine/identfile"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/sqltype"
	"time"
)

// A producer owns only its rows. The caller chooses coherent immutable roots
// and owns runtime capture policy, locking and query-source construction.
type Input struct {
	Context       context.Context
	Catalog       catalog.Read
	Roles         authorization.Read
	CatalogOwner  *catalog.Owner
	Ref           ids.ObjectRef
	Source        *catalog.Relation
	Runtime       Runtime
	RoleSettings  RoleSettingsProjection
	IdentFile     *identfile.Source
	HBARules      *hbarules.Snapshot
	BackendMemory BackendMemorySnapshot
	// ReplicationOriginProgress is copied with the captured catalog under the
	// cluster mutex. Presence, including zero, denotes an allocated state slot.
	ReplicationOriginProgress map[ids.OID]uint64
	// ReplicationSlots is copied from the live slot registry under the cluster
	// mutex; producers never inspect the registry.
	ReplicationSlots []ReplicationSlot
	// SharedDependencies contains immutable facts classified after core releases
	// the cluster mutex. Producers never inspect live runtimes.
	SharedDependencies []SharedDependency
	Activities         map[ids.SessionToken]statistics.Activity
	ActivityObserver   authorization.PrincipalRef
	// RecoveryPrefetch is a detached current fact, independent of cumulative
	// reader modes. Projection never borrows a live provider or session.
	RecoveryPrefetch statistics.SharedFact
	// Archiver is detached from the admitted session's cumulative Reader.
	Archiver statistics.SharedFact
	// WAL carries only genuine reset metadata; physical estimates remain zero.
	WAL statistics.SharedFact
	// SLRU is one detached family captured by the session cumulative reader.
	SLRU [statistics.SLRUCount]statistics.SLRUFact
	// BGWriter is detached after demand-scoped backing EXECUTE admission.
	BGWriter statistics.SharedFact
	// Checkpointer is detached after demand-scoped backing EXECUTE admission.
	Checkpointer statistics.SharedFact
	// GSSAPISessions contains detached real clients visible to this execution.
	// Raw transaction membership and current authorization remain core-owned.
	GSSAPISessions []GSSAPISession
	// SubscriptionStats contains detached facts read through genuine owning keys.
	SubscriptionStats map[ids.ObjectAddress]statistics.Fact
	// DatabaseConflicts contains detached cumulative recovery-conflict vectors keyed
	// by database OID, populated only when counter columns are demanded.
	DatabaseConflicts map[ids.OID]statistics.DatabaseRecoveryConflicts
	// TypeNamePath is the immutable effective lookup path paired with this
	// statement capture. Domains requires it for format_type-compatible names.
	TypeNamePath []ids.ObjectAddress
	// Keep, when set, tests one key column's cell of a candidate row; the
	// producer omits the rows it rejects (see KeyColumns). Rows it rejects
	// are ones the statement's filter rejects.
	Keep Keep
}

// SharedDependency is one source-backed shared-object dependency fact.
type SharedDependency struct {
	Database       ids.OID
	Address        ids.ObjectAddress
	ReferenceClass ids.OID
	Reference      ids.OID
	Kind           byte
}

// Keep is a producer row test of one key column. The zero Keep keeps every row.
type Keep struct {
	Column int
	Test   func(sqltype.Value) bool
}

// Rejects reports whether the test reads column and rejects the cell that
// cell builds. cell runs only when the test reads column.
func (k Keep) Rejects(column int, cell func() (sqltype.Value, error)) bool {
	if k.Test == nil || k.Column != column {
		return false
	}
	v, err := cell()
	return err == nil && !k.Test(v)
}

// Key columns whose producers skip rows by Input.Keep.
const (
	attributeRelationColumn  = 0  // pg_attribute.attrelid
	classOIDColumn           = 0  // pg_class.oid
	classNameColumn          = 1  // pg_class.relname
	classNamespaceColumn     = 2  // pg_class.relnamespace
	classKindColumn          = 17 // pg_class.relkind
	procedureOIDColumn       = 0  // pg_proc.oid
	procedureNameColumn      = 1  // pg_proc.proname
	procedureNamespaceColumn = 2  // pg_proc.pronamespace
	typeOIDColumn            = 0  // pg_type.oid
	typeNameColumn           = 1  // pg_type.typname
	typeNamespaceColumn      = 2  // pg_type.typnamespace

	StatSubscriptionStatsNameColumn = 1 // pg_stat_subscription_stats.subname (catalog-owned)

	infoRoutinesSpecificSchemaColumn   = 1 // information_schema.routines.specific_schema
	infoRoutinesSpecificNameColumn     = 2 // information_schema.routines.specific_name
	infoRoutinesSchemaColumn           = 4 // information_schema.routines.routine_schema
	infoParametersSpecificSchemaColumn = 1 // information_schema.parameters.specific_schema
	infoParametersSpecificNameColumn   = 2 // information_schema.parameters.specific_name
)

// KeyColumns lists the key columns of a system relation whose producer skips
// rows by Input.Keep, in the order a capture tries them.
func KeyColumns(relation ids.OID) []int {
	switch relation {
	case SettingsOID:
		return []int{settingsNameColumn}
	case AttributeOID:
		return []int{attributeRelationColumn}
	case ClassOID:
		return []int{classOIDColumn, classNameColumn, classNamespaceColumn, classKindColumn}
	case StatAllTablesOID,
		StatSysTablesOID,
		StatUserTablesOID,
		StatXactAllTablesOID,
		StatXactSysTablesOID,
		StatXactUserTablesOID,
		StatXactUserFunctionsOID,
		StatUserFunctionsOID,
		StatioAllTablesOID,
		StatioSysTablesOID,
		StatioUserTablesOID:
		return []int{0, 1, 2}
	case StatioAllSequencesOID, StatioSysSequencesOID, StatioUserSequencesOID:
		return []int{0, 2}
	case StatAllIndexesOID, StatSysIndexesOID, StatUserIndexesOID:
		return []int{0, 1, 2, 3, 4}
	case StatioAllIndexesOID, StatioSysIndexesOID, StatioUserIndexesOID:
		return []int{0, 1, 3, 4}
	case StatDatabaseOID, StatDatabaseConflictsOID:
		return []int{0, 1}
	case StatSubscriptionStatsOID:
		return []int{StatSubscriptionStatsNameColumn}
	case ids.ProcedureClassID:
		return []int{procedureOIDColumn, procedureNameColumn, procedureNamespaceColumn}
	case TypeOID:
		return []int{typeOIDColumn, typeNameColumn, typeNamespaceColumn}
	case InfoRoutinesOID:
		return []int{infoRoutinesSpecificSchemaColumn, infoRoutinesSpecificNameColumn, infoRoutinesSchemaColumn}
	case InfoParametersOID:
		return []int{infoParametersSpecificSchemaColumn, infoParametersSpecificNameColumn}
	}
	return nil
}

// Producer builds the rows of one system relation from a captured Input.
type Producer func(Input) ([][]sqltype.Value, error)

// Facts are value snapshots that Runtime visitors hand to producers.
type CursorFact struct {
	Name, Statement string
	Hold, Scroll    bool
	Created         sqltype.Value
}

// PreparedStatementFact borrows immutable definition signatures for this visit
// only. It carries no executable graph or session authority.
type PreparedStatementFact struct {
	Name, Statement string
	Created         time.Time
	FromSQL         bool
	ParameterCount  int
	ParameterTypes  []sqltype.Usage
	ParameterOIDs   []uint32
	Results         []catalog.Column
	HasResults      bool
}
type SettingsFact struct {
	Definition    settings.Definition
	Value, Reset  settings.Value
	Source        string
	SourceFile    string
	SourceLine    int
	ResetCaptured bool // Persisted/provider capture overrides nullable native reset.
}
type TwoPhaseFact struct {
	XID          uint32
	GID          string
	Prepared     time.Time
	Owner        string
	OwnerPresent bool
	Database     string
}
type ForeignKeyComparison struct {
	Child, Parent int
	Comparison    sqltype.IndexForeignKeyComparison
}

// TriggerFact contains presentation values, never executable trigger recipes.
type TriggerFact struct {
	OID                      ids.OID
	Name                     string
	Insert, Update, Delete   bool
	Timing, Orientation      string
	OldTable, NewTable       string
	HasOldTable, HasNewTable bool
	Condition, Statement     string
	HasCondition             bool
}

// TriggerCatalogFact is a definition snapshot, borrowed only during the visit.
// Qual retains its own checked immutable stored definition.
type TriggerCatalogFact struct {
	OID, Relation, Function, Parent ids.OID
	Name                            string
	OldTable, NewTable              string
	Mode                            catalog.TriggerMode
	Constraint                      catalog.TriggerConstraint
	Type                            int16
	Attributes                      []int32
	Arguments                       []string
	Qual                            sqltype.Value
}

// RewriteCatalogFact borrows identity facts and retains immutable definition trees.
type RewriteCatalogFact struct {
	OID          ids.OID
	Name, Event  string
	Mode         catalog.RuleMode
	Instead      bool
	Qual, Action sqltype.Value
}

// SessionCatalogFacts are the session registries the engine answers itself:
// cursors, prepared statements, settings and two-phase transactions.
type SessionCatalogFacts interface {
	CursorCount() int
	VisitCursors(func(CursorFact) error) error
	PreparedStatementCount() int
	VisitPreparedStatements(context.Context, func(PreparedStatementFact) error) error
	SessionSettings(context.Context) ([]SettingsFact, error)
	TwoPhaseCount() int
	VisitTwoPhaseTransactions(context.Context, func(TwoPhaseFact) error) error
}

// StatisticsFacts are the captured statistics snapshots the engine answers itself.
type StatisticsFacts interface {
	Maintenance(ids.ObjectAddress) (MaintenanceFact, bool)
	TableStatistics(ids.ObjectAddress) MaintenanceFact
	XactRelationStatistics(ids.ObjectAddress) XactRelationFact
	XactFunctionStatistics(ids.ObjectAddress) (FunctionFact, bool)
	FunctionStatistics(ids.ObjectAddress) (FunctionFact, bool)
	TableBlockStatistics(ids.ObjectAddress) IndexBlockFact
	SequenceIOStatistics(ids.ObjectAddress) int64
	IndexStatistics(ids.ObjectAddress) IndexStatisticsFact
	IndexBlockStatistics(ids.ObjectAddress) IndexBlockFact
	DatabaseStatistics(ids.OID) DatabaseStatisticsFact
	IOStatisticsReset() time.Time
	VisitExtendedStatistics(context.Context, func(ids.OID, bool, sqltype.Value, sqltype.Value, sqltype.Value, sqltype.Value) error) error
	VisitStatistic(context.Context, *catalog.Relation, func([]sqltype.Value) error) error
	VisitAttributeStatistics(context.Context, *catalog.Relation, func([]sqltype.Value) error) error
	VisitExtendedStatisticsView(context.Context, *catalog.Relation, func([]sqltype.Value) error) error
	DatabaseFrozenXID() uint64
}

// ProgressFacts are the maintenance progress reports the engine answers itself.
type ProgressFacts interface {
	VisitVacuumProgress(context.Context, func(VacuumProgressFact) error) error
	VisitClusterProgress(context.Context, func(ClusterProgressFact) error) error
	VisitCopyProgress(context.Context, func(CopyProgressFact) error) error
	VisitCreateIndexProgress(context.Context, func(CreateIndexProgressFact) error) error
	VisitAnalyzeProgress(context.Context, func(AnalyzeProgressFact) error) error
}

// ParameterFacts validates catalog parameters against the engine.
type ParameterFacts interface {
	ValidateParameter(catalog.Read, *catalog.Parameter) error
}

// EngineFacts are the Runtime methods the engine answers itself: session
// registries, statistics, progress and parameter validation.
type EngineFacts interface {
	SessionCatalogFacts
	StatisticsFacts
	ProgressFacts
	ParameterFacts
}

// RuntimeIdentity are the captured session and database identity facts.
type RuntimeIdentity interface {
	TimezoneInput() sqltype.InputEnvironment
	DatabaseName() string
	TemporaryOwner() ids.SessionToken
	CurrentPrincipal() authorization.PrincipalRef
}

// CaptureAdmission validates the captured source and authority for one capture.
type CaptureAdmission interface {
	ValidateCapture(catalog.Read, authorization.Read, ids.ObjectRef, *catalog.Relation, ids.OID) error
}

// AuthorizationFacts are the captured authorization decisions and ACL facts.
type AuthorizationFacts interface {
	Effective(ids.ObjectRef, bool) (authorization.Privileges, error)
	CanUse(ids.ObjectRef) error
	SelectColumns(ids.ObjectRef, *catalog.Relation) error
	ForeignServerVisible(*catalog.ForeignObject, authorization.PrincipalRef) (bool, error)
	ObjectACL(catalog.Read, ids.ObjectAddress) (authorization.ACLValue, error)
	ValidateACL(authorization.Read, catalog.Descriptor) error
}

// ReferenceProjection are the captured reference and dependency projections.
type ReferenceProjection interface {
	VisitCheckAttributes(context.Context, *catalog.Relation, expr.Expr, func(int32) error) error
	ExpressionReferences(context.Context, catalog.Read, expr.Expr) ([]ids.ObjectAddress, error)
	ViewReferences(context.Context, catalog.Read, *catalog.Relation) ([]ids.ObjectAddress, error)
	IndexSimpleAttribute(ids.ObjectAddress, catalog.IndexKey) (int32, bool)
	IndexReferences(context.Context, catalog.Read, *catalog.IndexDefinition) ([]ids.ObjectAddress, error)
	PartitionReferences(context.Context, catalog.Read, *catalog.Relation) ([]ids.ObjectAddress, error)
	IndexKey(*catalog.Relation, catalog.IndexKey) (int32, expr.Expr, error)
	VisitSequenceDefinitions(context.Context, func(catalog.Descriptor) error) error
	Pinned(catalog.Read, ids.ObjectAddress) bool
	OperatorSeeded(*catalog.Operator) bool
	OperatorDependencies(catalog.Read, *catalog.Operator) []ids.ObjectAddress
}

// DisplayProjection are the captured definition and display projections.
type DisplayProjection interface {
	ViewDefinition(context.Context, catalog.Read, *catalog.Relation) (string, error)
	ColumnExpression(context.Context, catalog.Read, *catalog.Relation, expr.Expr) (string, error)
	RoutineDefault(context.Context, catalog.Read, *catalog.Procedure, int) (string, error)
	RoutineArguments(context.Context, catalog.Read, *catalog.Procedure, bool) (string, error)
	RoutineTrees(context.Context, catalog.Read, *catalog.Procedure, *sqltype.Descriptor) (sqltype.Value, sqltype.Value, error)
	DomainExpression(context.Context, catalog.Read, *catalog.Type, expr.Expr) (string, error)
	ColumnUpdatable(context.Context, catalog.Read, *catalog.Relation, int32) (bool, error)
	ViewCapabilities(context.Context, catalog.Read, *catalog.Relation) (ViewCapability, error)
	IndexDefinition(context.Context, catalog.Read, *catalog.Relation) (string, error)
	IndexMetadata(context.Context, catalog.Read, *catalog.Relation, [6]*sqltype.Descriptor) (IndexMetadataFact, error)
	PartitionMetadata(context.Context, catalog.Read, *catalog.Relation, [4]*sqltype.Descriptor) (PartitionMetadataFact, error)
	ValidateType(catalog.Read, *catalog.Type) error
	TypeOutput(*catalog.Owner, catalog.Read, authorization.Read) sqltype.OutputEnvironment
}

// RuleProjection are the captured rule, trigger, policy and publication projections.
type RuleProjection interface {
	VisitRuleDefinitions(context.Context, catalog.Read, *catalog.Relation, func(catalog.RuleFact, string) error) error
	VisitRewriteCatalog(context.Context, catalog.Read, *catalog.Relation, *sqltype.Descriptor, func(RewriteCatalogFact) error) error
	VisitTriggerDefinitions(context.Context, catalog.Read, *catalog.Relation, bool, func(TriggerFact) error) error
	VisitTriggerCatalog(context.Context, catalog.Read, *catalog.Relation, *sqltype.Descriptor, func(TriggerCatalogFact) error) error
	PolicyTree(context.Context, catalog.Read, *catalog.Relation, *sqltype.Descriptor, catalog.PolicyPayload) (sqltype.Value, error)
	PolicyDisplay(context.Context, catalog.Read, *catalog.Relation, catalog.PolicyPayload) (string, error)
	VisitPublicationTables(context.Context, catalog.Read, *catalog.Publication, func(PublicationTableFact) error) error
	ForeignKeyComparisons(view catalog.Read, child, parent, index *catalog.Relation, key catalog.ForeignKeyConstraint) ([]ForeignKeyComparison, error)
}

// Capabilities take values, not query bindings or live authority objects.
// Constructing the adapter does not perform any of these operations.
type Runtime interface {
	EngineFacts
	RuntimeIdentity
	CaptureAdmission
	AuthorizationFacts
	ReferenceProjection
	DisplayProjection
	RuleProjection
}
