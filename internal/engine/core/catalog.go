package core

import (
	"context"
	"fmt"
	"slices"

	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/view"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/logical"
	"stuntgres/internal/engine/sequence"
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// DomainOf returns the engine's domain, or nil for a nil engine, so a
// provenance comparison against a possibly-nil engine keeps its meaning.
func DomainOf(e *Engine) *ids.Domain {
	if e == nil {
		return nil
	}
	return e.Catalog.Domain
}

// RelationProvider validates relation descriptors; the root supplies the
// validators of the packages above table, built once.
var RelationProvider = table.RelationProvider{Validators: table.RelationValidators{
	Policies:   view.ValidatePolicies,
	Partition:  partition.ValidateDescriptor,
	Definition: view.ValidateViewDefinition,
}}

type PublishToken struct{ Epoch ids.CatalogEpoch }
type ChangeSet struct {
	Definitions []ids.ObjectAddress
	Statistics  []ids.ObjectAddress
	Namespaces  []ids.ObjectAddress
	Replacement bool
}

// catalogStageChanges lists a stage's changed definitions in address order and
// its namespace changes.
func catalogStageChanges(s *CatalogStage) ChangeSet {
	changes := ChangeSet{Definitions: s.ChangedAddresses()}
	for _, a := range changes.Definitions {
		if a.ClassID == ids.NamespaceClassID {
			changes.Namespaces = append(changes.Namespaces, a)
		}
	}
	return changes
}

type catalogLifecycle uint8

const (
	CatalogOpen catalogLifecycle = iota
	catalogValidated
	catalogPublished
	catalogDiscarded
)

// dropStage is the DROP and cleanup bookkeeping of a catalog stage: the roots
// selected for removal, the cascade notice lines and the cleanup origin.
type dropStage struct {
	Roles              authorization.Read // Immutable identity input, never publication authority.
	SchemaCascadeNames []string           // notice lines of a schema drop, printed before CascadeNames
	CascadeNames       []string
	DependencyPath     []ids.ObjectAddress
	selectedRoots      []selectedDropRoot
	selectedApplied    bool
	// Physical retirement alone may saturate dependent descriptor/store/index
	// counters; fresh identities and exact predecessor fences remain mandatory.
	terminalCleanup bool
	cleanupOrigin   dropCleanupOrigin // Explicit trusted host cleanup, never inferred from absent SQL grants.
	// DISCARD ALL's staged closure owns CLOSE at its successful frontier.
	// This exempts only cursor pins, never unfinished constraint events.
	closesCursors bool
}

// CatalogStage is a private catalog change: the pure overlay it embeds plus
// the publication coordination the engine owns (storage row shapes, index
// candidates, domain validation, materialized replacement, role candidates).
type CatalogStage struct {
	Owner *Engine
	catalog.Candidate
	catalogStageLifecycle
	catalogStageStorage
	catalogStageObjects
	catalogStageFeatures
	replication replicationStage
}

// catalogStageLifecycle holds the lifecycle, admission and statement
// coordination state of a catalog stage.
type catalogStageLifecycle struct {
	Lifecycle catalogLifecycle
	Invalid   error
	statement *StatementScope
	// Selected lifecycle stages retain their original admission only until the
	// owning statement finishes, never in the completed transaction journal.
	FinishAuthority *session.CatalogAuthority
	// A declaration callback has external effects and cannot be replayed by
	// definition-lock admission if its captured authority becomes stale.
	RoutineSettingNormalized bool
	CreationName             parser.ObjectName // Original destination position across namespace waits.
	namesAdmitted            bool
	Authorization            stageAuthorization
	RawDatabaseDML           bool
}

// catalogStageStorage holds the staged storage rows, reads and sequence and
// typed stages of a catalog stage.
type catalogStageStorage struct {
	RowShapes    map[ids.ObjectAddress]storage.RowShape
	StorageReads []session.StorageReadFence
	Sequence     *sequence.Stage
	Typed        *typedef.TypedStage
	Initial      initialStorage
	Alter        phasedAlter
}

// catalogStageObjects holds the staged drop, domain, role, query source and
// descriptor changes of a catalog stage.
type catalogStageObjects struct {
	Drop dropStage
	// Optional DROP OWNED membership deletions join this publication, not a
	// separate role installation. Every other catalog caller leaves it nil.
	RoleCandidateRecord      *access.RoleRecord
	DomainTargets            []ids.ObjectAddress
	DomainBases              []catalog.Descriptor
	domainAlter              *typedef.DomainAlterStage
	routineDomainRecipes     map[*catalog.Type]routineDomainRecipeUpdate
	QuerySources             []catalog.Descriptor
	definitionSources        []catalog.Descriptor // Checked routine/operator definition inputs.
	DDLCommands              []sqltype.DDLCommand
	sepgsqlAuth              access.View // Borrowed only until this stage publishes/discards.
	Database                 databaseStage
	dictionaryInitialization dictionaryInitialization
}

// catalogStageFeatures holds the table, index, materialized view and
// extension feature state of a catalog stage.
type catalogStageFeatures struct {
	TriggerReplacement view.TriggerReplacement
	Slots              stageSlots
}

// initialStorage is the private initial storage of the tables a CREATE TABLE
// AS or a REFRESH stages, and the transaction it belongs to.
type initialStorage struct {
	// New query-derived tables carry private initial storage, never replacements
	// of live storage. Publication installs the definition and data together.
	tables         map[ids.ObjectAddress]*storage.Relation
	logicalChanges []logical.Change // CREATE TABLE AS rows captured with tables.
	Tx             ids.TxRef
}

// phasedAlter is the state a phased ALTER TABLE keeps on its stages.
type phasedAlter struct {
	// Metadata of these ALTER work items precedes their separately owned heap
	// and index work. This consumed stage must not build roots from old tuples.
	deferredRows map[ids.ObjectAddress]bool
	// Fresh physical successors have a new catalog base but still read tuples
	// with the genuinely captured pre-ALTER physical column layout.
	RowSources map[ids.ObjectAddress]*catalog.Relation
	// Phased ALTER's final stage validates these exact, already privately
	// installed descriptors without restaging them or minting another revision.
	final []catalog.Descriptor
}

// databaseStage holds the database descriptors a database statement stages
// against.
type databaseStage struct {
	Predecessor catalog.Descriptor
	Authority   catalog.Descriptor
}

// stageSlots holds the stage state of the families that keep their own:
// extension, table, index and materialized view.
type stageSlots struct {
	Extension    extension.Stage // Owned by the extension host that began the stage.
	Table        *table.Stage
	indexes      *index.Stage
	Materialized *view.MaterializedStage
}

// stageAuthorization captures admission. Finish authority must belong to this
// exact entry; live stage validation also permits settings-only role drift.
type stageAuthorization struct {
	Session      *session.Session
	Revision     uint64
	RoleRevision uint64
	RoleRecord   *access.RoleRecord
	// OwnerRoles is the owning transaction's role record, which a Finish
	// authority names. RoleRecord can be the statement's own pending one.
	OwnerRoles *access.RoleRecord
	// PublishedRoles is the published record the stage was authorized against.
	// A pending journal's base can be older than it.
	PublishedRoles *access.RoleRecord
}

func (a stageAuthorization) rolesCurrent(roles *access.RoleRecord) bool {
	return roles.Revision == a.RoleRevision || roles.SameSettingsLineage(a.RoleRecord)
}

// dictionaryInitialization is the detached dictionary compilation a stage owns
// until it publishes.
type dictionaryInitialization struct {
	// Detached dictionary compilation owns effects until this candidate
	// publishes. Discard rolls back only its newer completion receipts.
	mark  access.SepgsqlObservationMark
	owned bool
}

// replicationStage holds the replication origins and subscription statistics a
// stage reserves until it publishes or is discarded.
type replicationStage struct {
	origins           []ids.OID
	subscriptionStats []statistics.Key // Provisional creations until stage adoption.
}

// RecordDDLCommand retains explicit successful producer annotations until the
// catalog stage is admitted. Incidental descriptor changes never call this.
func (s *CatalogStage) RecordDDLCommand(tag string, address ids.ObjectAddress) {
	if s.statement == nil || s.statement.EventCommand == nil || !s.statement.EventCommand.CollectDDL {
		return
	}
	s.DDLCommands = append(s.DDLCommands, sqltype.DDLCommand{Tag: tag, ClassID: uint32(address.ClassID), ObjectID: uint32(address.ObjectID), SubID: address.SubID})
}

func (s *CatalogStage) CollectsDDLCommands() bool {
	return s.statement != nil && s.statement.EventCommand != nil && s.statement.EventCommand.CollectDDL
}

func (s *CatalogStage) RecordDDLPrivileges(tag, kind string) {
	if !s.CollectsDDLCommands() {
		return
	}
	s.DDLCommands = append(s.DDLCommands, sqltype.DDLCommand{Tag: tag, SpecialKind: kind})
}

// AdmitDDLNoop is for an already successful utility that returns no catalog
// stage. It records the resolved address without manufacturing a mutation.
func (s *CatalogStage) AdmitDDLNoop(tag string, address ids.ObjectAddress) {
	if s.CollectsDDLCommands() {
		s.statement.RecordDDLCommand(tag, address)
	}
}

// Only terminal dependency removal can saturate. Other DDL retains its ordinary
// overflow boundary; terminal replacements still have fresh identity.
func (s *CatalogStage) cascadeMetadataRevision(revision ids.DefinitionRevision) (ids.DefinitionRevision, error) {
	if revision == ids.DefinitionRevision(^uint64(0)) {
		if s.Drop.terminalCleanup {
			return revision, nil
		}
		return 0, fmt.Errorf("stuntgres: definition revision exhausted")
	}
	return revision + 1, nil
}

type ValidatedCatalogPublish struct {
	stage *CatalogStage
	epoch ids.CatalogEpoch
	ctx   context.Context
}

func (e *Engine) BeginCatalogStage(base catalog.Read) *CatalogStage {
	s := &CatalogStage{Owner: e, Candidate: catalog.NewCandidate(base)}
	if base.CatalogOwner() != &e.Catalog.Owner || base.State() == nil {
		s.Invalid = fmt.Errorf("stuntgres: foreign catalog view")
	}
	return s
}

// Retain selected private authority separately from the committed predecessor
// already captured by authorizationLocked; building a stage needs no live read.
func (s *CatalogStage) AuthorizeLocked(auth AuthorizationView, session *session.Session) {
	s.Authorization.Session, s.Authorization.Revision, s.Authorization.RoleRevision = session, auth.Revision, auth.RoleRecord.Revision
	s.Authorization.RoleRecord, s.Authorization.OwnerRoles = auth.RoleRecord, auth.ownerRoles()
	s.Authorization.PublishedRoles = auth.publishedRoleAuthority
	s.sepgsqlAuth = auth.View
	s.statement = auth.Statement
	s.Drop.Roles = auth.Roles
	s.Database.Authority = auth.Catalog.Get(auth.CatalogOwner.DatabaseAddress())
	s.Database.Predecessor = auth.DatabasePredecessor
}

func (s *CatalogStage) Create(d catalog.Descriptor) error {
	if s == nil || s.Lifecycle != CatalogOpen || s.Invalid != nil {
		return fmt.Errorf("stuntgres: invalid catalog stage")
	}
	if err := s.sepgsqlCreate(d); err != nil {
		return err
	}
	return s.Candidate.Create(d)
}
func (s *CatalogStage) Replace(d catalog.Descriptor) error {
	return s.ReplaceDescriptor(d, true, false)
}

// A fully rebuilt immutable type closure is already reciprocal. Installing its
// members must not synthesize a second projection based on map iteration order.
func (s *CatalogStage) ReplaceDescriptor(d catalog.Descriptor, synchronize, preserveDomainPlan bool) error {
	if s == nil || s.Lifecycle != CatalogOpen || s.Invalid != nil || d == nil {
		return fmt.Errorf("stuntgres: invalid catalog stage")
	}
	previous := s.Get(d.Address())
	if previous == nil {
		previous = s.Base.Get(d.Address())
	}
	if old, ok := previous.(*catalog.Subscription); ok {
		if next, ok := d.(*catalog.Subscription); ok && next.ReplicationOriginID != old.ReplicationOriginID {
			return fmt.Errorf("stuntgres: immutable subscription replication origin identity")
		}
	}
	d = catalog.NormalizeTypeReplacement(previous, d, preserveDomainPlan)
	if err := s.sepgsqlReplace(previous, d); err != nil {
		return err
	}
	if err := s.Candidate.Replace(d); err != nil {
		return err
	}
	if relation, ok := d.(*catalog.Relation); ok && synchronize {
		return s.synchronizeRowType(relation)
	}
	return nil
}

// AlterRelation couples a same-identity revision with an immutable storage root.
func (s *CatalogStage) AlterRelation(
	ctx context.Context,
	ref ids.ObjectRef,
	d *catalog.Relation,
	original, replacement *storage.Relation,
	observedLength int,
	observedGeneration uint64,
	observedEnds *storage.DeletionRoot,
) error {
	if s == nil || s.Owner == nil || s.Lifecycle != CatalogOpen || s.Invalid != nil {
		return fmt.Errorf("stuntgres: invalid catalog stage")
	}
	e := s.Owner
	e.Mu.Lock()
	if err := e.Catalog.ValidateObjectRefLocked(s.Base, ref); err != nil {
		e.Mu.Unlock()
		return err
	}
	old, ok := s.Base.Relation(ref.Address)
	validRevision := ok && d != nil && old.Revision() != ids.DefinitionRevision(^uint64(0)) && d.Revision() == old.Revision()+1
	if s.Drop.terminalCleanup && ok && old.Revision() == ids.DefinitionRevision(^uint64(0)) {
		validRevision = d != nil && d != old && d.Revision() == old.Revision()
	}
	if !ok ||
		ref.Address.SubID != 0 ||
		d == nil ||
		d.Address() != old.Address() ||
		d.Namespace() != old.Namespace() ||
		d.Name() != old.Name() ||
		!validRevision ||
		original == nil ||
		replacement == nil ||
		e.StageStorageLocked(s, ref.Address) != original {
		e.Mu.Unlock()
		return catalog.Conflict{}
	}
	if len(original.Versions) != observedLength ||
		len(replacement.Versions) != observedLength ||
		original.Generation != observedGeneration ||
		original.Ends != observedEnds ||
		replacement.Ends != observedEnds {
		e.Mu.Unlock()
		return catalog.Conflict{}
	}
	if original == replacement && !slices.Equal(d.Attributes, old.Attributes) {
		e.Mu.Unlock()
		return fmt.Errorf("stuntgres: invalid metadata-only row shape")
	}
	beforeRows := original.Versions
	observedVisibility := original.Visibility
	observedAuxiliary := original.Auxiliary
	e.Mu.Unlock()
	if original != replacement {
		for i, row := range replacement.Versions {
			if err := ctx.Err(); err != nil {
				return err
			}
			before := beforeRows[i]
			if len(row.Values) != len(d.Columns) || row.Row != before.Row || row.Version != before.Version || row.Born != before.Born {
				return fmt.Errorf("stuntgres: invalid altered row identity")
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.Replace(d); err != nil {
		return err
	}
	if s.RowShapes == nil {
		s.RowShapes = make(map[ids.ObjectAddress]storage.RowShape)
	}
	s.RowShapes[ref.Address] = storage.RowShape{
		Original:           original,
		Root:               beforeRows,
		Replacement:        replacement,
		ObservedLength:     observedLength,
		ObservedEnds:       observedEnds,
		ObservedVisibility: observedVisibility,
		ObservedAuxiliary:  observedAuxiliary,
		Generation:         observedGeneration,
	}
	return nil
}

// Remove stages a whole user relation with its coherent observed identity.
func (s *CatalogStage) Remove(ref ids.ObjectRef) error {
	return s.removeObject(ref, false)
}

// Schema closure uses the same removal authority for namespaces and relations.
func (s *CatalogStage) removeObject(ref ids.ObjectRef, namespace bool) error {
	if s == nil || s.Lifecycle != CatalogOpen || s.Invalid != nil {
		return fmt.Errorf("stuntgres: invalid catalog stage")
	}
	s.Owner.Mu.Lock()
	defer s.Owner.Mu.Unlock()
	return s.RemoveObjectLocked(ref, namespace)
}

// RemoveObjectLocked requires the owning engine mutex, including validation.
func (s *CatalogStage) RemoveObjectLocked(ref ids.ObjectRef, namespace bool) error {
	if s == nil || s.Lifecycle != CatalogOpen || s.Invalid != nil {
		return fmt.Errorf("stuntgres: invalid catalog stage")
	}
	return StageDropProvider(context.Background(), s, nil, nil, nil).removeObjectLocked(ref, namespace)
}

// removeObjectLocked is the one removal analysis for execution and immutable
// DROP preparation. The effect sink owns bookkeeping, never the discovery.
// The caller holds the engine mutex.
func (provider *DropProvider) removeObjectLocked(ref ids.ObjectRef, namespace bool) error {
	if ref.Address.SubID != 0 {
		return fmt.Errorf("stuntgres: whole object required")
	}
	if err := provider.Owner.Catalog.ValidateObjectRefLocked(provider.Base, ref); err != nil {
		return err
	}
	if err := table.CheckRemovalLocked(provider.Base, provider.SearchPath, ref, namespace); err != nil {
		return err
	}
	// Provider/ref validation above belongs to the authentic predecessor.
	// AUTO retirement below follows the actual metadata entering this phase.
	d := provider.RetirementDescriptor(ref.Address)
	if err := provider.SepgsqlDropDescriptor(d, provider.InternalRemoval); err != nil {
		return err
	}
	if provider.Removed(ref.Address) {
		return nil
	}
	if err := provider.RecordRemoval(ref, namespace); err != nil {
		return err
	}
	if subscription, ok := d.(*catalog.Subscription); ok {
		key := catalog.ReplicationOriginNameKey(subscription.ReplicationOriginName())
		originAddress := provider.Base.NameAddress(key)
		if originAddress != (ids.ObjectAddress{}) && !provider.Removed(originAddress) {
			if err := provider.removeObjectLocked(provider.Owner.Catalog.Domain.Ref(provider.Base.Epoch(), originAddress), false); err != nil {
				return err
			}
		}
	}
	if operator, ok := d.(*catalog.Operator); ok {
		if err := provider.clearOperatorLinks(operator); err != nil {
			return err
		}
	}
	if typ, ok := d.(*catalog.Type); ok && typ.SQLType.IsComposite() {
		if backing, ok := provider.RetirementDescriptor(typ.OwningRelation).(*catalog.Relation); ok && backing.RelationKind == catalog.CompositeRelation {
			if err := provider.removeObjectLocked(provider.Owner.Catalog.Domain.Ref(provider.Base.Epoch(), backing.Address()), false); err != nil {
				return err
			}
		}
	}
	if relation, ok := d.(*catalog.Relation); ok {
		if err := provider.removePartitionHierarchyLocked(relation); err != nil {
			return err
		}
	}
	if r, ok := d.(*catalog.Relation); ok && r.RowType != 0 {
		row, ok := provider.RetirementDescriptor(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(r.RowType)}).(*catalog.Type)
		if !ok || row.OwningRelation != r.Address() {
			return catalog.Conflict{}
		}
		provider.removedRowType(row.Address())
		for _, id := range []sqltype.ID{r.RowType, row.Array} {
			if id != 0 {
				if err := provider.removeObjectLocked(
					provider.Owner.Catalog.Domain.Ref(provider.Base.Epoch(), ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(id)}),
					false,
				); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
func (e *Engine) StageRead(s *CatalogStage) catalog.Read {
	return e.Catalog.Read(s.Candidate.State())
}

// normalizeCatalogStage is shared by ordinary publication and ALTER's private
// structural transfers. Registered providers remain the final publication veto.
func (e *Engine) normalizeCatalogStage(ctx context.Context, s *CatalogStage) error {
	if s == nil || s.Owner != e || s.Lifecycle != CatalogOpen || s.Invalid != nil {
		return fmt.Errorf("stuntgres: invalid catalog stage")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := table.ValidateInitialTables(s.Initial.tables, s.Get, s.Base); err != nil {
		return err
	}
	if err := s.validateMaterializedReplacement(); err != nil {
		return err
	}
	// Installed provider declarations can change outside class ALTER. Certify
	// their staged presentation without Mu before publishing live-key wrappers.
	var ginUpdates []index.GinPresentationKeyUpdate
	for address, descriptor := range s.Descriptors() {
		previous := s.Base.Get(address)
		if previous == nil {
			continue
		}
		origin := catalog.DescriptorOrigin(previous)
		if !origin.Valid(address) {
			continue
		}
		if typ, ok := descriptor.(*catalog.Type); ok {
			old, _ := s.Base.Type(address)
			if !hstoreTypeSuccessor(old, typ) && origin.Installation.Implementation != extension.StockIntarray {
				continue
			}
		} else if !index.GinPresentationDescriptor(descriptor) {
			continue
		}
		var err error
		ginUpdates, err = index.CaptureGinPresentationKeys(ctx, s.Base, e.StageRead(s))
		if err != nil {
			return err
		}
		break
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	for _, update := range ginUpdates {
		if err := ctx.Err(); err != nil {
			return err
		}
		if e.StageRead(s).Get(update.Source.Address()) != update.Source {
			return catalog.Conflict{}
		}
		next := *update.Target
		var err error
		next.ObjectRevision, err = e.Catalog.RevisionLocked()
		if err == nil {
			err = s.Replace(&next)
		}
		if err != nil {
			return err
		}
	}
	if err := view.SynchronizeTriggersLocked(&s.Candidate, func() catalog.Read { return e.StageRead(s) }, &e.Catalog, s.TriggerReplacement); err != nil {
		return err
	}
	if err := s.validateRoleCandidate(e.stageRolesLocked(s)); err != nil {
		return err
	}
	// Only a replaced generation can leave consumers on its old descriptor.
	// Added types (a new relation's row and array types) are built complete,
	// so a stage that only adds types skips the whole-catalog reownership.
	for address, typ := range catalog.OfKind[*catalog.Type](s.Descriptors()) {
		old, _ := s.Base.Type(address)
		if old != nil && old.SQLType != typ.SQLType {
			if err := e.ReownStagedTypeGenerationsLocked(s); err != nil {
				return err
			}
			break
		}
	}
	if !e.storageReadsValidLocked(s) {
		return catalog.Conflict{}
	}
	if err := s.validateIndexMaintenance(e.StageCatalogBaseLocked(s)); err != nil {
		return err
	}
	if err := EvolveStageIndexesLocked(s, ids.ObjectAddress{}, nil); err != nil {
		return err
	}
	if err := s.MarkIndexHistoryLocked(e.Catalog.RevisionLocked, s.Replace); err != nil {
		return err
	}
	if err := s.MarkSubclassHistoryLocked(e.Catalog.RevisionLocked, s.Replace); err != nil {
		return err
	}
	for address, shape := range s.RowShapes {
		if !shape.Matches(e.StageStorageLocked(s, address)) {
			return catalog.Conflict{}
		}
	}
	if r := s.MaterializedOrZero().Replacement; r != nil {
		if err := s.materializedReplacementCurrent(e.StageCatalogBaseLocked(s), e.StageStorageLocked(s, r.Original.Address())); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) catalogStageValidationRead(s *CatalogStage) (catalog.Read, error) {
	var read catalog.Read
	if s.DescriptorCount() != 0 || len(s.Alter.final) != 0 || s.InitialPrivilegeCount() != 0 || s.SecurityLabelChangeCount() != 0 {
		read = e.StageRead(s)
		validate := s.Candidate.ValidateStagedDefinitionOIDs
		if len(s.Alter.final) != 0 {
			validate = catalog.ValidateDefinitionOIDs
		}
		if err := validate(read); err != nil {
			return catalog.Read{}, err
		}
	}
	return read, nil
}

func (e *Engine) validateCatalogDescriptor(s *CatalogStage, read catalog.Read, d catalog.Descriptor, p catalog.Provider) error {
	if p == nil {
		return fmt.Errorf("stuntgres: unregistered catalog class %d", d.Address().ClassID)
	}
	if err := catalog.ValidateExtensionMembership(read, d); err != nil {
		return err
	}
	if err := catalog.ValidateRevision(p, read, s.Base.Get(d.Address()), d); err != nil {
		return err
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	roles := e.stageRolesLocked(s)
	err := access.ValidateACL(s.roleRead(roles, read), d)
	return err
}

func (e *Engine) ValidateCatalogStage(ctx context.Context, s *CatalogStage) (*ValidatedCatalogPublish, error) {
	if err := e.normalizeCatalogStage(ctx, s); err != nil {
		return nil, err
	}
	read, err := e.catalogStageValidationRead(s)
	if err != nil {
		return nil, err
	}
	if s.SecurityLabelChangeCount() != 0 {
		if err := validateStageSecurityLabels(s, s.Base.State(), read); err != nil {
			return nil, err
		}
	}
	if s.InitialPrivilegeCount() != 0 {
		e.Mu.Lock()
		err = validateStageInitialPrivileges(s, s.Base.State(), read, s.roleRead(e.stageRolesLocked(s), read))
		e.Mu.Unlock()
		if err != nil {
			return nil, err
		}
	}
	for _, d := range s.Descriptors() {
		if err := e.validateCatalogDescriptor(s, read, d, e.Catalog.Provider(d.Address().ClassID)); err != nil {
			return nil, err
		}
	}
	for _, d := range s.Alter.final {
		if read.Get(d.Address()) != d {
			return nil, catalog.Conflict{}
		}
		if err := e.validateCatalogDescriptor(s, read, d, e.Catalog.Provider(d.Address().ClassID)); err != nil {
			return nil, err
		}
	}
	if err := catalog.ValidateReplicationOrigins(read); err != nil {
		return nil, err
	}
	s.Lifecycle = catalogValidated
	return &ValidatedCatalogPublish{stage: s, epoch: s.Base.Epoch(), ctx: ctx}, nil
}

func (e *Engine) DiscardCatalogStage(s *CatalogStage) {
	if s != nil && s.Owner == e && s.Lifecycle != catalogPublished {
		if s.dictionaryInitialization.owned {
			s.dictionaryInitialization.owned = false
			if s.statement != nil && !s.statement.Finished {
				s.statement.RestoreSepgsqlObservations(s.dictionaryInitialization.mark)
			}
		}
		s.Lifecycle = catalogDiscarded
		if len(s.replication.origins) != 0 || len(s.replication.subscriptionStats) != 0 {
			e.Mu.Lock()
			e.Cluster.releaseStageReplicationOriginsLocked(s)
			for _, key := range s.replication.subscriptionStats {
				e.Statistics.Retire(key)
			}
			s.replication.subscriptionStats = nil
			e.Mu.Unlock()
		}
	}
}

func (e *Engine) RegisterCatalogProvider(p catalog.Provider) error {
	if p == nil {
		return fmt.Errorf("stuntgres: nil catalog provider")
	}
	id := p.ClassID()
	if id == 0 {
		return fmt.Errorf("stuntgres: zero catalog class")
	}
	if e.Mu == nil {
		return fmt.Errorf("stuntgres: engine is not initialized")
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	return e.Catalog.RegisterProviderLocked(id, p)
}
