package core

import (
	"fmt"
	"maps"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/engine/view"
)

// stageJournalLocked is the pending journal s reads. A transaction that keeps
// nothing after this statement has no pending journal of its own to read.
func stageJournalLocked(s *CatalogStage) *session.Journal {
	if s.statement != nil && !s.statement.Finished {
		if own := s.statement.StatementCatalog(); own != nil {
			return own
		}
	}
	if s.Authorization.Session != nil &&
		(s.Authorization.Session.Transactions.State == session.TxActive || s.Authorization.Session.Transactions.RetainsTransaction()) {
		return s.Authorization.Session.Transactions.Journal()
	}
	return nil
}
func (e *Engine) StageCatalogBaseLocked(s *CatalogStage) *catalog.State {
	return e.PrivateCatalogLocked(stageJournalLocked(s)).State()
}
func (e *Engine) StageStorageLocked(s *CatalogStage, a ids.ObjectAddress) *storage.Relation {
	return e.PrivateStorageLocked(stageJournalLocked(s), a)
}
func (e *Engine) storageReadsValidLocked(stage *CatalogStage) bool {
	for _, read := range stage.StorageReads {
		if current := e.StageStorageLocked(stage, read.Address()); current == nil || !read.Matches(current) {
			return false
		}
	}
	return true
}
func (e *Engine) catalogReadPreflightLocked(c *session.Journal) error {
	for _, fence := range typedef.DomainJournalOf(c.Domain).ValidationFences() {
		if !fence.Current(e.Catalog.Current(), e.Storage.Relations) {
			return catalog.Conflict{}
		}
	}
	for address, root := range typedef.DomainJournalOf(c.Domain).CommittedIndexRoots() {
		if e.Storage.IndexRoots[address] != root {
			return catalog.Conflict{}
		}
	}
	return e.catalogFencesCurrentLocked(c, session.FenceStorageRead, session.FenceIndexSet, session.FenceNamespace)
}

// catalogRoleReadFence retains a pending producer's committed role authority
// until its rows/catalog publish. It is not a private role write: later own role
// changes use RolesBase independently, and completed metadata-only statements
// retain neither this read fence nor their execution authorization.
type catalogRoleReadFence struct {
	roles *access.RoleRecord
}

func (catalogRoleReadFence) Kind() session.FenceKind { return fenceCatalogRoleRead }

func (f catalogRoleReadFence) CurrentLocked(e *Engine, _ *session.Journal) error {
	if !e.RoleStore.Published.SameSettingsLineage(f.roles) {
		return catalog.Conflict{}
	}
	return nil
}

// Capture committed predecessor fences while checking the exact private roots
// used by the ordinary stage. Pending writes are not committed observations.
func (e *Engine) captureCatalogStageLocked(s *CatalogStage, c *session.Journal, current *catalog.State, authority *session.CatalogAuthority) error {
	if s.statement != nil {
		if err := s.statement.validateSepgsqlObservations(e.Catalog.State); err != nil {
			return err
		}
		for _, observation := range s.statement.receipts.sepgsqlObservations {
			if err := c.ObserveSecurityLabelPredecessor(e.Catalog.State, observation.Key, observation.ExpectedLabel, observation.ExpectedObject); err != nil {
				return err
			}
		}
	}
	if err := s.ParameterPreflight(e.Catalog.State); err != nil {
		return err
	}
	if s.WritesParameters() && !c.ParameterWritten {
		c.ParameterWritten = true
		c.ParameterIncarnation = s.Base.State().ParameterIncarnation()
		c.InvalidatePrivateRead()
	}
	// Cleanup candidates derive from the operation's exact private predecessor,
	// while the journal keeps the original committed root as its commit fence.
	if err := s.validateRoleCandidate(e.stageRolesLocked(s)); err != nil {
		return err
	}
	capture := session.JournalCapture{Journal: c, Candidate: &s.Candidate, Committed: e.Catalog.State, Current: current}
	if s.Authorization.Session != nil {
		capture.SourceSession = s.Authorization.Session.SessionToken
	}
	if err := capture.DefaultPreflight(); err != nil {
		return err
	}
	if err := e.captureDomainStageLocked(s, c, current); err != nil {
		return err
	}
	if r := s.MaterializedOrZero().Replacement; r != nil {
		if err := s.materializedReplacementCurrent(current, e.StageStorageLocked(s, r.Original.Address())); err != nil {
			return err
		}
	}
	if s.Database.Predecessor != nil {
		if err := capture.ObserveDatabase(e.Catalog.Owner.DatabaseAddress(), s.Database.Authority, s.Database.Predecessor); err != nil {
			return err
		}
		if authority != nil {
			authority.DatabaseAuthority = s.Database.Authority
			authority.DatabasePredecessor = s.Database.Predecessor
		}
	}
	if err := capture.ObserveCandidate(); err != nil {
		return err
	}
	for _, d := range s.Descriptors() {
		if err := visitDefinitionProviders(s.Base, d, capture.ObserveBase); err != nil {
			return err
		}
	}
	domainBases := s.DomainBases
	if authority != nil &&
		authority.Session == s.Authorization.Session &&
		authority.Authorization == s.Authorization.Revision &&
		authority.Roles == s.Authorization.OwnerRoles.Revision &&
		len(domainBases) != 0 &&
		len(authority.Observations) == len(domainBases) &&
		&authority.Observations[0] == &domainBases[0] {
		// These exact validated providers belong to this statement's Finish
		// authority, not to the outer transaction's predecessor fences.
		domainBases = nil
	}
	for _, source := range s.QuerySources {
		if !view.MaterializedSourceCurrent(s.MaterializedOrZero().SourceView, source, current, e.StageStorageLocked(s, source.Address())) {
			return catalog.Conflict{}
		}
		if snapshot := s.MaterializedOrZero().SourceView; snapshot != nil {
			if relation, ok := source.(*catalog.Relation); ok && relation.RelationKind == catalog.MaterializedViewRelation {
				fence := materializedSourceFence{
					ref:      e.Catalog.Domain.Ref(snapshot.Catalog.Epoch(), relation.Address()),
					relation: relation,
					storage:  snapshot.GenerationAt(relation.Address()),
				}
				if fence.storage != nil && e.materializedSourceFenceCurrent(fence) && c.Descriptors[relation.Address()] == nil {
					c.AddFence(fence)
					continue
				}
			}
		}
		if err := capture.ObserveBase(source.Address()); err != nil {
			return err
		}
	}
	for _, sources := range [][]catalog.Descriptor{s.tableOrZero().LikeSources, domainBases, s.definitionSources} {
		for _, d := range sources {
			if err := capture.ObserveBase(d.Address()); err != nil {
				return err
			}
		}
	}
	stageIndexes := s.IndexesOrZero()
	for a, d := range stageIndexes.Parents {
		if err := capture.Observe(a, d); err != nil {
			return err
		}
	}
	for a, d := range stageIndexes.Rebuilds {
		if err := capture.Observe(a, d); err != nil {
			return err
		}
		if index.JournalIndexesOrZero(c).Rebuilds == nil {
			index.JournalIndexes(c).Rebuilds = map[ids.ObjectAddress]*catalog.Relation{}
		}
		index.JournalIndexes(c).Rebuilds[a] = d
	}
	if err := capture.FenceNames(maps.Keys(stageIndexes.Sets)); err != nil {
		return err
	}
	captureStorage := func(a ids.ObjectAddress) {
		c.AddFence(session.NewStorageReadFence(a, e.Storage.Relations[a]))
	}
	for _, f := range s.StorageReads {
		captureStorage(f.Address())
	}
	for _, d := range stageIndexes.Parents {
		if stageIndexes.ParentStorageIdentityOnly {
			c.AddFence(session.NewStorageIdentityFence(d.Address(), e.Storage.Relations[d.Address()]))
		} else {
			captureStorage(d.Address())
		}
	}
	// A mismatch discards c, so fencing each parent before its match keeps
	// the successful fence order.
	if !index.CandidatesMatch(stageIndexes.Candidates, &s.Candidate, current, func(parent ids.ObjectAddress) *storage.Relation {
		captureStorage(parent)
		if shape, changed := s.RowShapes[parent]; changed {
			// capture precedes stageCatalogChangesLocked: supplied generation
			// roots belong to this stage's destination heap, not c's predecessor.
			return shape.Replacement
		}
		// Candidate data belongs to the actual overlay target, not the
		// committed/private predecessor used by captureStorage's read fence.
		if shape, staged := c.Storage[parent]; staged {
			return shape.Shape.Replacement
		}
		return e.StageStorageLocked(s, parent)
	}) {
		return catalog.Conflict{}
	}
	c.Dependencies = append(c.Dependencies, s.Sequence.IdentityDependencyList()...)
	// Detached producer rows are still pending publication after statement
	// Finish. Keep their role read separate from actual private role writes.
	if s.Initial.Tx != (ids.TxRef{}) || s.MaterializedOrZero().Replacement != nil {
		c.AddFence(catalogRoleReadFence{roles: e.RoleStore.Published})
	}
	if s.RoleCandidateRecord != nil && c.RolesBase == nil {
		c.RolesBase = e.RoleStore.Published
	}
	if !c.DomainChanged {
		c.DomainChanged = len(s.DomainTargets) != 0
		for _, typ := range catalog.OfKind[*catalog.Type](s.Descriptors()) {
			if typ.SQLType.IsUserDefined() && !s.isStoredDomainRecipeUpdate(current, s.Get, typ) {
				c.DomainChanged = true
				break
			}
		}
	}
	return nil
}

func (e *Engine) stageMessageCatalog(op *session.Operation, p *ValidatedCatalogPublish, token PublishToken) (ChangeSet, error) {
	if p == nil || p.stage == nil || p.stage.Owner != e || p.stage.Lifecycle != catalogValidated {
		return ChangeSet{}, fmt.Errorf("stuntgres: invalid catalog publication")
	}
	op.Session.Mu.Lock()
	scope := ActiveScopeOfLease(op.Lease)
	op.Session.Mu.Unlock()
	if scope == nil || scope.Op != op || scope.Owner != op.Session.Transactions || !scope.ownsMessageScope() || !scope.Owner.RetainsTransaction() {
		return ChangeSet{}, fmt.Errorf("stuntgres: missing message scope")
	}
	if token.Epoch != p.epoch {
		return ChangeSet{}, ids.ErrCatalogReplaced
	}
	if err := e.StageCatalogOverlay(scope, p.stage, scope.PendingCatalog().Clone()); err != nil {
		return ChangeSet{}, err
	}
	return catalogStageChanges(p.stage), nil
}
