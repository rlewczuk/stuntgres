package core

import (
	"fmt"
	"math"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/logical"
	"stuntgres/internal/engine/remote"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/util"
)

func (s *StatementScope) acquireCatalogStageInputs(stage *CatalogStage) error {
	if err := s.acquireDefinitionObjectDependencies(stage); err != nil {
		return err
	}
	if err := s.acquireStageRoleDependencies(stage); err != nil {
		return err
	}
	if err := s.acquireRoutineRetirements(stage); err != nil {
		return err
	}
	if err := s.acquireDefinitionDependencyLocks(stage); err != nil {
		return err
	}
	return nil
}

func (s *StatementScope) acquireCatalogStageAdmissions(stage *CatalogStage) error {
	if err := s.acquireCatalogStageInputs(stage); err != nil {
		return err
	}
	if err := s.acquireCatalogNames(stage); err != nil {
		return err
	}
	if err := s.AcquireRoutineDefinitionProviders(stage); err != nil {
		return err
	}
	return s.CheckPendingRelationDrops(stage)
}

// ReleaseReplacementRead gives up the statement's read admission against
// catalog replacement (Engine.ReplacementMu) if the statement still holds it.
// It neither needs nor changes Engine.Mu.
func (s *StatementScope) ReleaseReplacementRead() {
	if s.ReplacementRead {
		s.Engine().ReplacementMu.RUnlock()
		s.ReplacementRead = false
	}
}

// UsesCatalogOverlay reports whether catalog publication belongs to this
// statement's pending journal, including the first write in a routine body.
func (s *StatementScope) UsesCatalogOverlay() bool {
	return s != nil && (s.Owner.State == session.TxActive || s.EventCommand != nil && s.EventCommand.holdsEffects || s.Catalog != nil || s.invocation.depth != 0)
}

type catalogPublicationMode uint8

const (
	catalogPublishOrdinary catalogPublicationMode = iota
	catalogPublishStandalonePhase
	catalogPublishConcurrentDropPhase
)

func (e *Engine) PublishCatalogOperation(op *session.Operation, scope *StatementScope, p *ValidatedCatalogPublish, token PublishToken) (ChangeSet, error) {
	return e.publishCatalogOperation(op, scope, p, token, catalogPublishOrdinary)
}

// PublishConcurrentDetachPending commits the pending edge before the first
// phase retires its locks, even when the protocol cycle is retained.
func (e *Engine) PublishConcurrentDetachPending(scope *StatementScope, p *ValidatedCatalogPublish, token PublishToken) (ChangeSet, error) {
	op := scope.Op
	return e.publishCatalogOperation(op, scope, p, token, catalogPublishStandalonePhase)
}

// PublishConcurrentIndexPhase commits a descriptor or root needed by the
// next build phase, without staging it behind the protocol cycle's Sync.
func (e *Engine) PublishConcurrentIndexPhase(scope *StatementScope, p *ValidatedCatalogPublish, token PublishToken) error {
	mode := catalogPublishOrdinary
	if scope.Owner.RetainsTransaction() {
		mode = catalogPublishStandalonePhase
	}
	_, err := e.publishCatalogOperation(scope.Op, scope, p, token, mode)
	return err
}

// PublishConcurrentDropIndexPhase commits an intermediate flag transition, not
// the statement's event journal. The same lock owner survives both drains.
func (e *Engine) PublishConcurrentDropIndexPhase(scope *StatementScope, stage *CatalogStage, epoch ids.CatalogEpoch) error {
	if scope == nil || scope.self != scope || scope.Finished || !scope.ownsMessageScope() || scope.Engine() != e {
		return fmt.Errorf("stuntgres: invalid concurrent drop publication scope")
	}
	t := scope.Owner
	t.Mu.Lock()
	standalone := scope.ownsStandaloneConcurrentDropLocked() && t.Catalog == nil && len(t.Writes) == 0 && len(t.Deletes) == 0
	t.Mu.Unlock()
	if !standalone || !scope.cleanConcurrentDropJournal() {
		return fmt.Errorf("stuntgres: concurrent drop publication requires a standalone statement without pending writes")
	}
	if scope.TxRef.Epoch() != epoch {
		return ids.ErrCatalogReplaced
	}
	p, err := e.ValidateCatalogStage(scope.Op.Context(), stage)
	if err != nil {
		return err
	}
	_, err = e.publishCatalogOperation(scope.Op, scope, p, PublishToken{Epoch: epoch}, catalogPublishConcurrentDropPhase)
	return err
}

// The caller holds the transaction owner mutex.
func (s *StatementScope) ownsStandaloneConcurrentDropLocked() bool {
	t := s.Owner
	return s.outcome.topLevel && s.invocation.depth == 0 && t.State == session.TxImplicit &&
		!t.RetainedMessage && !s.InOutsideBlockUtilityBlock() && t.Ref == s.TxRef &&
		s.LockTicket != nil && t.Ticket == s.LockTicket
}

func (s *StatementScope) cleanConcurrentDropJournal() bool {
	if len(s.Stage.Rows) != 0 || len(s.Stage.Deletes) != 0 || len(s.Stage.DiscardedHeaps) != 0 {
		return false
	}
	// A matching start trigger needs its overlay even if it only read. Its
	// cached catalog is not an effect and remains in use by final callbacks.
	c := s.Catalog
	return c == nil || s.EventCommand != nil && s.EventCommand.holdsEffects &&
		!journalChangesCatalog(c) && !c.ParameterWritten && len(c.SecurityLabels.Current) == 0 &&
		len(c.Generators) == 0 && len(c.DiscardedHeaps) == 0 && len(c.Dependencies) == 0 &&
		c.Enum == nil && len(c.RetiredRoles) == 0 && len(c.Fences) == 0 && c.Domain == nil && !c.DomainChanged
}

func (e *Engine) publishCatalogOperation(op *session.Operation, scope *StatementScope, p *ValidatedCatalogPublish, token PublishToken, mode catalogPublicationMode) (ChangeSet, error) {
	if p == nil || p.stage == nil || p.stage.Owner != e || p.stage.Lifecycle != catalogValidated {
		return ChangeSet{}, fmt.Errorf("stuntgres: invalid catalog publication")
	}
	if token.Epoch != p.epoch {
		return ChangeSet{}, ids.ErrCatalogReplaced
	}
	if scope != nil {
		if scope.Op != op || op == nil {
			return ChangeSet{}, fmt.Errorf("stuntgres: invalid catalog publication scope")
		}
		if err := scope.acquireCatalogStageAdmissions(p.stage); err != nil {
			return ChangeSet{}, err
		}
	}
	switch {
	case mode == catalogPublishStandalonePhase:
		if scope == nil || scope.Owner.State != session.TxImplicit || scope.InOutsideBlockUtilityBlock() ||
			scope.UsesCatalogOverlay() || scope.Owner.Catalog != nil {
			return ChangeSet{}, fmt.Errorf("stuntgres: concurrent utility phase requires a standalone statement without a catalog overlay")
		}
	case mode == catalogPublishConcurrentDropPhase:
		// The phase entry point checked the standalone owner and clean journal.
		// Bypass retaining this phase only; final deletion uses ordinary publication.
	case op != nil &&
		op.Session.Transactions.RetainsTransaction() &&
		(scope == nil || (scope.EventCommand == nil || !scope.EventCommand.holdsEffects) && scope.Catalog == nil && scope.invocation.depth == 0):
		return e.stageMessageCatalog(op, p, token)
	case scope.UsesCatalogOverlay():
		defer scope.ReleaseReplacementRead()
		if scope.Op == nil || scope.Op != op || p == nil || p.stage == nil || p.stage.Owner != e || p.stage.Lifecycle != catalogValidated {
			return ChangeSet{}, fmt.Errorf("stuntgres: invalid catalog publication")
		}
		if token.Epoch != p.epoch {
			return ChangeSet{}, ids.ErrCatalogReplaced
		}
		prior := scope.Catalog
		if prior == nil {
			prior = scope.Owner.Catalog
		}
		if err := e.StageCatalogOverlay(scope, p.stage, prior.Clone()); err != nil {
			return ChangeSet{}, err
		}
		return catalogStageChanges(p.stage), nil
	}
	changes, err := e.publishValidatedCatalog(op, scope, p, token, mode)
	if err == nil && mode != catalogPublishConcurrentDropPhase && scope != nil && scope.EventCommand != nil && scope.EventCommand.CollectDDL {
		scope.EventCommand.Commands = append(scope.EventCommand.Commands, p.stage.DDLCommands...)
	}
	return changes, err
}
func (e *Engine) PublishValidatedCatalog(op *session.Operation, scope *StatementScope, p *ValidatedCatalogPublish, token PublishToken) (ChangeSet, error) {
	return e.publishValidatedCatalog(op, scope, p, token, catalogPublishOrdinary)
}

func (e *Engine) publishValidatedCatalog(op *session.Operation, scope *StatementScope, p *ValidatedCatalogPublish, token PublishToken, mode catalogPublicationMode) (ChangeSet, error) {
	if p == nil || p.stage == nil || p.stage.Owner != e || p.stage.Lifecycle != catalogValidated {
		return ChangeSet{}, fmt.Errorf("stuntgres: invalid catalog publication")
	}
	s := p.stage
	changes := catalogStageChanges(s)
	var logicalChanges []logical.Change
	var phaseOwner *session.TransactionOwner
	var notificationActions []session.NotificationAction
	var notificationEvents []session.Notification
	if mode != catalogPublishConcurrentDropPhase {
		logicalChanges = logicalEffects(op, nil, scope)
	} else {
		phaseOwner = scope.Owner
		phaseOwner.Mu.Lock()
		actions, events, err := notificationEffects(op, scope.TxRef, nil, scope)
		phaseOwner.Mu.Unlock()
		if err != nil {
			return ChangeSet{}, err
		}
		notificationActions, notificationEvents = actions, events
	}
	if len(s.Initial.logicalChanges) != 0 {
		logicalChanges = append(logicalChanges[:len(logicalChanges):len(logicalChanges)], s.Initial.logicalChanges...)
	}
	var postgresCleanup []remote.PostgresCleanup
	for {
		e.Mu.Lock()
		in, failure := e.capturePublishInputsLocked(op, scope, p, token)
		e.Mu.Unlock()
		if failure != nil {
			return ChangeSet{}, failure
		}
		roots, err := e.prepareCatalogPublish(op, scope, p, &in)
		if err != nil {
			return ChangeSet{}, err
		}
		if len(notificationActions) != 0 || len(notificationEvents) != 0 {
			roots.notifications = e.prepareNotificationPublish(op.Session, notificationActions, notificationEvents)
		}
		if phaseOwner != nil {
			phaseOwner.Mu.Lock()
		}
		e.Mu.Lock()
		if op != nil {
			op.Session.Mu.Lock()
		}
		retry, err := e.catalogPublishFenceLocked(s, roots.current, roots.next, in.indexStores, roots.indexRoots, roots.indexPredecessors)
		if retry || err == nil && !e.Cluster.notificationPublishUnchangedLocked(roots.notifications) {
			if op != nil {
				op.Session.Mu.Unlock()
			}
			e.Mu.Unlock()
			if phaseOwner != nil {
				phaseOwner.Mu.Unlock()
			}
			continue
		}
		if err == nil {
			err = e.validateCatalogPublishLocked(op, scope, p, &in, &roots)
		}
		if err == nil {
			err = e.reserveCatalogPublishLocked(scope, s, &in, &roots)
		}
		if err == nil {
			postgresCleanup = e.installCatalogPublishLocked(op, scope, s, &roots, logicalChanges, phaseOwner)
		}
		if op != nil {
			op.Session.Mu.Unlock()
		}
		e.Mu.Unlock()
		if phaseOwner != nil {
			phaseOwner.Mu.Unlock()
		}
		if err != nil {
			return ChangeSet{}, err
		}
		if scope != nil && len(postgresCleanup) != 0 {
			scope.ReleaseReplacementRead()
		}
		if err := closePostgresCleanup(postgresCleanup); err != nil {
			return changes, err
		}
		return changes, nil
	}
}

// catalogPublishRoots is what one publish attempt prepares without the lock
// and completes under it: the next catalog, the storage and index roots to
// install, the notifications of a concurrent drop phase, and the commit
// reservation.
type catalogPublishRoots struct {
	current, next     *catalog.State
	published         storage.PublishCandidate
	relations         map[ids.ObjectAddress]*storage.Relation
	indexRoots        map[ids.ObjectAddress]*storage.IndexRoot
	indexPredecessors map[ids.ObjectAddress]*storage.IndexRoot
	notifications     *notificationPublish
	commitRef         ids.TxRef
	roleRevision      uint64
	database          DatabasePublish
}

// prepareCatalogPublish applies the stage to the captured catalog and builds
// the storage and index roots of the next catalog without the lock.
func (e *Engine) prepareCatalogPublish(
	op *session.Operation,
	scope *StatementScope,
	p *ValidatedCatalogPublish,
	in *catalogPublishInputs,
) (catalogPublishRoots, error) {
	s := p.stage
	current, currentStorage, stageIndexes, indexStores, indexPredecessors := in.current, in.currentStorage, in.stageIndexes, in.indexStores, in.indexPredecessors
	var disclosure *AuthorizationView
	if op != nil {
		disclosure = &in.disclosure
	}
	next := s.ApplyTo(current)
	published := s.storagePublish()
	relations := published.CandidateRelations(currentStorage, &s.Candidate)
	if err := catalogDependencyPreflight(
		e.Catalog.Read(current),
		e.Catalog.Read(next),
		s.Sequence.IdentityDependencyList(),
		s.Sequence.IdentityOriginalMap(),
		nil,
	); err != nil {
		return catalogPublishRoots{}, err
	}
	build := index.PublishBuildStores(indexStores, published, &s.Candidate, current, relations, indexPredecessors, stageIndexes.Candidates)
	var runtimeOwners map[ids.ObjectAddress]authorization.PrincipalRef
	if r := s.MaterializedOrZero().Replacement; r != nil && r.Concurrent {
		runtimeOwners = map[ids.ObjectAddress]authorization.PrincipalRef{r.Original.Address(): r.Original.Owner}
	}
	evaluation := exec.Context{EvalStatement: exec.EvalStatement{Context: p.ctx, Host: HostOf(scope)}, EvalFrame: exec.EvalFrame{Scope: 1, Frame: 1}}
	if scope != nil {
		evaluation.Input, evaluation.Output = scope.Input, scope.Output
		evaluation.Context = scope.ActivateRuntime(p.ctx)
	} else if op != nil {
		evaluation.Input, evaluation.Output = op.EffectiveSettings().Presentation()
	}
	if scope == nil {
		// Direct publication has no statement reservation to hand off.
		evaluation.Context = util.ActivateExecutionPause(p.ctx)
	}
	indexRoots, indexErr := e.prepareIndexCatalog(
		&evaluation,
		current,
		next,
		build.Build,
		build.Sources,
		build.Rebuild,
		stageIndexes.Rebuilds,
		stageIndexes.Output,
		disclosure,
		runtimeOwners,
		stageIndexes.Candidates,
		stageIndexes.Progress,
	)
	if indexErr != nil {
		return catalogPublishRoots{}, indexErr
	}
	if r := s.MaterializedOrZero().Replacement; r != nil && r.Concurrent {
		for address, root := range indexRoots {
			target, ok := next.Relation(address)
			if !ok || target.SQLIndex == nil || target.SQLIndex.Method != catalog.GinMethod || target.SQLIndex.Parent != r.Original.Address() {
				continue
			}
			root, indexErr = index.TransportConcurrentGin(p.ctx, target, r.Predecessor, indexPredecessors[address], root, r.Storage, nil, nil)
			if indexErr != nil {
				return catalogPublishRoots{}, indexErr
			}
			indexRoots[address] = root
		}
	}
	if err := validatePublishedCatalog(e.Catalog.Read(next), current, next, s); err != nil {
		return catalogPublishRoots{}, err
	}
	return catalogPublishRoots{
		current:           current,
		next:              next,
		published:         published,
		relations:         relations,
		indexRoots:        indexRoots,
		indexPredecessors: indexPredecessors,
	}, nil
}

// validateCatalogPublishLocked rechecks, after the fence, everything the
// publish depends on beyond the catalog and index roots: routine sources,
// altered index roots, the database, role grants and ACLs, the stage's
// authorization, notifications and the commit sequence.
func (e *Engine) validateCatalogPublishLocked(
	op *session.Operation,
	scope *StatementScope,
	p *ValidatedCatalogPublish,
	in *catalogPublishInputs,
	roots *catalogPublishRoots,
) error {
	s := p.stage
	next, stageIndexes, notifications := roots.next, in.stageIndexes, roots.notifications
	var err error
	if err == nil {
		err = p.ctx.Err()
	}
	if err == nil && !index.RoutineSourcesMatch(stageIndexes.Candidates, e.Catalog.Current(), e.Storage.IndexRoots, e.Storage.Relations) {
		err = catalog.Conflict{}
	}
	if err == nil && !e.Storage.IndexRootsCurrent(s.domainAlter.AlteredIndexRoots()) {
		err = catalog.Conflict{}
	}
	if fence := s.domainAlter.ValidationFence(); err == nil && fence != nil && !fence.Current(e.Catalog.Current(), e.Storage.Relations) {
		err = catalog.Conflict{}
	}
	if err == nil &&
		s.Database.Predecessor != nil &&
		!catalog.DatabaseAuthorityCompatible(e.Catalog.State.Get(e.Catalog.DatabaseAddress()), s.Database.Predecessor) {
		err = ids.ErrCatalogReplaced
	}
	if err == nil {
		err = catalogDependencyPreflight(e.Catalog.Current(), e.Catalog.Read(next), s.Sequence.IdentityDependencyList(), s.Sequence.IdentityOriginalMap(), nil)
	}
	if err == nil {
		err = s.validateRoleCandidate(e.RoleStore.Published)
	}
	if err == nil && op != nil {
		err = PublishOperationLocked(e, op)
	}
	if err == nil {
		err = catalog.ValidateDefaultACLs(s.roleRead(e.RoleStore.Published, e.Catalog.Read(next)), e.Catalog.Read(next))
	}
	if err == nil && (s.InitialPrivilegeCount() != 0 || s.DescriptorCount() != 0 || s.RemovalCount() != 0 || len(s.Alter.final) != 0 || s.RoleCandidateRecord != nil) {
		roleRead := s.roleRead(e.RoleStore.Published, e.Catalog.Read(next))
		if s.RoleCandidateRecord != nil || s.RemovalCount() != 0 || len(s.Alter.final) != 0 {
			err = catalog.ValidateInitialPrivileges(roleRead, e.Catalog.Read(next))
		} else {
			err = catalog.ValidateInitialPrivilegeDelta(roleRead, e.Catalog.Read(next), s.InitialPrivilegeAddresses(), s.DescriptorAddresses())
		}
	}
	if err == nil {
		for _, d := range s.Descriptors() {
			if err = access.ValidateACL(s.roleRead(e.RoleStore.Published, e.Catalog.Read(next)), d); err != nil {
				break
			}
		}
	}
	if err == nil && s.Authorization.Session != nil {
		// SQL stages use the operation's session, already locked above.
		if op == nil || s.Authorization.Session != op.Session {
			s.Authorization.Session.Mu.Lock()
		}
		auth := s.Authorization.Session.Authorization
		valid := auth != nil && auth.Revision == s.Authorization.Revision && s.Authorization.rolesCurrent(e.RoleStore.Published)
		if op == nil || s.Authorization.Session != op.Session {
			s.Authorization.Session.Mu.Unlock()
		}
		if !valid {
			err = fmt.Errorf("stuntgres: authorization changed before publication")
		}
	}
	if err == nil && s.MaterializedOrZero().Replacement != nil && s.Authorization.Session != nil {
		if op == nil || s.Authorization.Session != op.Session {
			s.Authorization.Session.Mu.Lock()
		}
		auth := e.AuthorityView(
			access.View{
				CatalogOwner:  &e.Catalog.Owner,
				PairedCatalog: e.Catalog.Current(),
				RoleRecord:    e.RoleStore.Published,
				Catalog:       e.Catalog.Current(),
				Roles:         e.RoleStore.PublishedRead(&e.Catalog.Owner, e.Catalog.Current()),
				State:         s.Authorization.Session.Authorization.State,
			},
		)
		err = auth.Check(
			access.Requirement{
				Object:     e.Catalog.Domain.Ref(e.Catalog.State.Epoch(), s.MaterializedOrZero().Replacement.Original.Address()),
				Privileges: authorization.MaintainPrivilege,
			},
		)
		if op == nil || s.Authorization.Session != op.Session {
			s.Authorization.Session.Mu.Unlock()
		}
	}
	if err == nil {
		err = p.ctx.Err()
	}
	if err == nil {
		err = notificationPublishError(notifications)
	}
	if err == nil {
		if s.NamespaceChanged() {
			err = next.AdvanceNamespaceGeneration()
		}
	}
	if err == nil && (len(s.Initial.tables) != 0 || s.MaterializedOrZero().Replacement != nil) && e.Visibility.CommitSeq() == ids.CommitSeq(math.MaxUint64) {
		err = fmt.Errorf("stuntgres: commit sequence exhausted")
	}
	if err == nil && s.Initial.Tx != (ids.TxRef{}) {
		err = e.Visibility.SerializablePrecommitLocked(s.Initial.Tx)
	}
	return err
}

// reserveCatalogPublishLocked reserves what installing the publish commits:
// the transaction ID, the role revision, replacement storage locators and the
// database publish, and checks the stage's grants.
func (e *Engine) reserveCatalogPublishLocked(scope *StatementScope, s *CatalogStage, in *catalogPublishInputs, roots *catalogPublishRoots) error {
	current, next, relations, currentStorage, published := roots.current, roots.next, roots.relations, in.currentStorage, roots.published
	var err error
	commitRef := s.Initial.Tx
	if scope != nil {
		commitRef = scope.TxRef
	}
	if err == nil && commitRef != (ids.TxRef{}) {
		err = e.AssignTransactionXIDLocked(commitRef)
	}
	var roleRevision uint64
	if err == nil && s.RoleCandidateRecord != nil {
		roleRevision, err = e.RoleStore.RevisionCandidateLocked()
	}
	if err == nil {
		storage.PreserveUnchangedRelations(relations, currentStorage, e.Storage.Relations)
	}
	if err == nil {
		next, err = e.prepareReplacementLocatorsLocked(next, relations, func(address ids.ObjectAddress) bool {
			return s.RowShapes[address].Rewritten || published.Refresh != nil && published.Refreshed == address
		})
	}
	var databasePublication DatabasePublish
	if err == nil {
		databasePublication, err = e.prepareDatabasePublishLocked(next, s.RawDatabaseDML)
	}
	if err == nil {
		err = e.validateCatalogStageGrantsLocked(scope, s, e.Catalog.Read(current), e.Catalog.Read(next))
	}
	roots.next, roots.commitRef, roots.roleRevision, roots.database = next, commitRef, roleRevision, databasePublication
	return err
}

// installCatalogPublishLocked installs a validated and reserved publish: the
// next catalog, its storage, index roots, sequences, role record and logical
// commit. It returns the PostgreSQL FDW cleanups to close after the unlock.
func (e *Engine) installCatalogPublishLocked(
	op *session.Operation,
	scope *StatementScope,
	s *CatalogStage,
	roots *catalogPublishRoots,
	logicalChanges []logical.Change,
	phaseOwner *session.TransactionOwner,
) []remote.PostgresCleanup {
	current, next, relations := roots.current, roots.next, roots.relations
	indexRoots, indexPredecessors, notifications := roots.indexRoots, roots.indexPredecessors, roots.notifications
	commitRef, roleRevision, databasePublication := roots.commitRef, roots.roleRevision, roots.database
	var postgresCleanup []remote.PostgresCleanup
	relationMetadata := e.prepareRelationMetadataLocked(next, nil)
	// Staged replacements may advance revisions without reserving from
	// the allocator. Commit its frontier with the successful publication.
	nextRevision := catalog.RevisionFrontier(e.Catalog.NextRevision(), s.Descriptors())
	if len(s.Initial.tables) != 0 || s.MaterializedOrZero().Replacement != nil {
		frontier, fullXID := e.Visibility.CommitSeq()+1, e.Visibility.FullXIDLocked(commitRef)
		for _, initial := range s.Initial.tables {
			initial.StampPublishedBirth(frontier, fullXID)
			initial.Generation = 1
			e.Visibility.InitializeMaintenanceLocked(initial)
			initial.CountPublishedInserts()
		}
		if replacement := s.MaterializedOrZero().Replacement; replacement != nil {
			// Refresh retains this object's cumulative facts, captured from
			// the validated current predecessor only inside publication.
			replacement.Storage.Maintenance = replacement.Predecessor.Maintenance
			replacement.Storage.Maintenance.FrozenXID = 0
			replacement.Storage.Maintenance.Live = 0
			replacement.Storage.Maintenance.Dead = 0
			replacement.Storage.StampPublishedBirth(frontier, fullXID)
			if replacement.Concurrent {
				replacement.Storage.RetainedOrigin = replacement.Predecessor.RetainedOrigin
				if replacement.Storage.RetainedOrigin == 0 {
					replacement.Storage.RetainedOrigin = replacement.Original.EffectiveStorageLocator(e.Catalog.Current())
				}
				replacement.Storage.TruncateBoundary = replacement.Predecessor.TruncateBoundary
				lineage := replacement.Predecessor.MaterializedLineage
				if lineage == nil {
					lineage = &storage.MaterializedLineage{}
				}
				replacement.Predecessor.MaterializedLineage = lineage
				replacement.Storage.MaterializedLineage = lineage
			}
			e.Visibility.InitializeMaintenanceLocked(replacement.Storage)
			replacement.Storage.CountPublishedInserts()
		}
		e.Visibility.AdvanceCommitSeqLocked()
	}
	for address, relation := range catalog.OfKind[*catalog.Relation](s.Descriptors()) {
		if relation.RelationKind.Stored() {
			e.Visibility.InitializeMaintenanceLocked(relations[address])
		}
	}
	if s.Initial.Tx != (ids.TxRef{}) {
		e.Visibility.SerializableCommittedLocked(s.Initial.Tx, e.Visibility.CommitSeq())
	}
	var locked *session.Session
	if op != nil {
		locked = op.Session
	}
	if cleanup := e.installCatalogLocked(
		catalogInstall{
			next:      next,
			relations: relations,
			metadata:  relationMetadata,
			database:  databasePublication,
			postgres:  postgresFDWStageChanged(e.Catalog.Read(current), e.Catalog.Read(next), s),
			locked:    locked,
		},
	); cleanup != nil {
		postgresCleanup = cleanup
	}
	if scope != nil {
		scope.advanceSepgsqlPublish(current, next)
	}
	e.Cluster.releaseStageReplicationOriginsLocked(s)
	index.PreserveUnchangedIndexRoots(indexRoots, indexPredecessors, e.Storage.IndexRoots)
	e.Storage.ReplaceIndexRootsLocked(indexRoots)
	e.commitCatalogStageGrantsLocked(scope, s, e.Catalog.Read(next), nil)
	for a := range s.Removals() {
		e.Storage.RemoveSequenceLocked(a)
		if category, tracked := statsObjectCategory(a); tracked {
			key := statistics.Key{Object: e.Catalog.Domain.Ref(next.Epoch(), a), Category: category}
			if op != nil {
				PayloadOf(op.Session).statsWriter.Retire(&e.Statistics, key)
			} else {
				e.Statistics.Retire(key)
			}
		}
	}
	for a, generator := range s.Sequence.StagedGenerators() {
		e.Storage.InstallSequenceLocked(a, generator)
	}
	e.Catalog.InstallRevisionFrontierLocked(nextRevision)
	if s.RoleCandidateRecord != nil {
		s.RoleCandidateRecord.Revision = roleRevision
		e.RoleStore.PublishLocked(s.RoleCandidateRecord)
		e.RoleStore.InstallRevisionFrontierLocked(roleRevision + 1)
	}
	if commitRef != (ids.TxRef{}) {
		e.appendLogicalEventLocked(commitRef, logical.CatalogEvent, nil)
		var actor *session.Session
		if op != nil {
			actor = op.Session
		}
		commit, _ := e.recordOriginCommitLocked(commitRef, actor)
		e.appendLogicalCommitLocked(commit, logicalChanges, true)
	}
	if phaseOwner != nil {
		if notifications != nil {
			e.Cluster.installNotificationPublishLocked(notifications)
			phaseOwner.NotificationActions, phaseOwner.NotificationEvents = nil, nil
			scope.commit.NotificationActions, scope.commit.NotificationEvents = nil, nil
		}
		e.retireConcurrentDropSnapshotLocked(scope)
	}
	s.Lifecycle = catalogPublished
	s.dictionaryInitialization.owned = false
	return postgresCleanup
}

// catalogPublishFenceLocked rechecks what the publication was prepared
// against. retry reports that the catalog root or the index roots moved, so
// the caller prepares again; an error reports a conflict with the storage
// reads, row shapes or materialized replacement of the stage. Engine.Mu (and
// the operation's session mutex, when there is an operation) are held.
func (e *Engine) catalogPublishFenceLocked(
	s *CatalogStage,
	current, next *catalog.State,
	indexStores map[ids.ObjectAddress]*storage.Relation,
	indexRoots, indexPredecessors map[ids.ObjectAddress]*storage.IndexRoot,
) (bool, error) {
	if e.Catalog.State != current {
		return true, nil
	}
	if !e.Storage.IndexRootsCurrent(indexPredecessors) || !index.StoresUnchanged(e.Storage.Relations, indexStores, current, next, indexRoots, indexPredecessors) {
		return true, nil
	}
	if !e.storageReadsValidLocked(s) {
		return false, catalog.Conflict{}
	}
	for a, shape := range s.RowShapes {
		if !shape.MatchesWithEnds(e.Storage.Relations[a]) {
			return false, catalog.Conflict{}
		}
	}
	if r := s.MaterializedOrZero().Replacement; r != nil {
		if err := s.materializedReplacementCurrent(e.Catalog.State, e.Storage.Relations[r.Original.Address()]); err != nil {
			return false, err
		}
	}
	return false, nil
}

// catalogPublishInputs is what the first publication window captures for the
// unlocked build: the roots every later fence compares with.
type catalogPublishInputs struct {
	current           *catalog.State
	currentStorage    map[ids.ObjectAddress]*storage.Relation
	stageIndexes      index.Stage
	indexStores       map[ids.ObjectAddress]*storage.Relation
	indexPredecessors map[ids.ObjectAddress]*storage.IndexRoot
	disclosure        AuthorizationView
}

// capturePublishInputsLocked rechecks every fence of a validated stage against
// the current catalog and storage and captures the roots the unlocked build
// starts from. It leaves the committed roots unchanged.
func (e *Engine) capturePublishInputsLocked(
	op *session.Operation,
	scope *StatementScope,
	p *ValidatedCatalogPublish,
	token PublishToken,
) (catalogPublishInputs, error) {
	s := p.stage
	if s.Lifecycle != catalogValidated {
		return catalogPublishInputs{}, fmt.Errorf("stuntgres: invalid catalog publication")
	}
	if scope != nil {
		if err := scope.CheckPendingRelationDrops(s); err != nil {
			return catalogPublishInputs{}, err
		}
	}
	current := e.Catalog.State
	if scope != nil {
		if err := scope.validateSepgsqlObservations(current); err != nil {
			return catalogPublishInputs{}, err
		}
	}
	if err := s.DefaultPreflight(current); err != nil {
		return catalogPublishInputs{}, err
	}
	currentStorage := e.Storage.Relations
	if p.epoch != current.Epoch() || token.Epoch != current.Epoch() {
		return catalogPublishInputs{}, ids.ErrCatalogReplaced
	}
	if err := s.validateIndexMaintenance(current); err != nil {
		return catalogPublishInputs{}, err
	}
	if !e.Storage.IndexRootsCurrent(s.domainAlter.AlteredIndexRoots()) {
		return catalogPublishInputs{}, catalog.Conflict{}
	}
	if fence := s.domainAlter.ValidationFence(); fence != nil && !fence.Current(e.Catalog.Read(current), currentStorage) {
		return catalogPublishInputs{}, catalog.Conflict{}
	}
	if !table.TypedObservationValid(s.Typed, e.Catalog.Read(current)) {
		return catalogPublishInputs{}, catalog.Conflict{}
	}
	if !s.AccessMethodsCurrent(e.Catalog.Read(current)) {
		return catalogPublishInputs{}, catalog.Conflict{}
	}
	if !s.DomainBasesCurrent(current, s.DomainBases, s.Drop.terminalCleanup) {
		return catalogPublishInputs{}, catalog.Conflict{}
	}
	for _, source := range s.definitionSources {
		if current.Get(source.Address()) != source {
			return catalogPublishInputs{}, catalog.Conflict{}
		}
	}
	if err := s.validateLikeSources(e.Catalog.Read(current)); err != nil {
		return catalogPublishInputs{}, err
	}
	for _, source := range s.QuerySources {
		if !view.MaterializedSourceCurrent(s.MaterializedOrZero().SourceView, source, current, currentStorage[source.Address()]) {
			return catalogPublishInputs{}, catalog.Conflict{}
		}
	}
	if !s.DescriptorsCurrent(current, e.Catalog.Domain) || !extensionMaterializedViewsCurrent(s, current) {
		return catalogPublishInputs{}, catalog.Conflict{}
	}
	if !e.storageReadsValidLocked(s) {
		return catalogPublishInputs{}, catalog.Conflict{}
	}
	for a, shape := range s.RowShapes {
		if !shape.MatchesWithEnds(currentStorage[a]) {
			return catalogPublishInputs{}, catalog.Conflict{}
		}
	}
	if r := s.MaterializedOrZero().Replacement; r != nil {
		if err := s.materializedReplacementCurrent(current, currentStorage[r.Original.Address()]); err != nil {
			return catalogPublishInputs{}, err
		}
	}
	stageIndexes := s.IndexesOrZero()
	if !index.RoutineSourcesMatch(stageIndexes.Candidates, e.Catalog.Current(), e.Storage.IndexRoots, e.Storage.Relations) {
		return catalogPublishInputs{}, catalog.Conflict{}
	}
	if !index.CandidatesMatch(stageIndexes.Candidates, &s.Candidate, current, func(parent ids.ObjectAddress) *storage.Relation {
		if shape, changed := s.RowShapes[parent]; changed {
			return shape.Replacement
		}
		if initial := s.Initial.tables[parent]; initial != nil {
			return initial
		}
		return currentStorage[parent]
	}) {
		return catalogPublishInputs{}, catalog.Conflict{}
	}
	indexStores := index.CaptureStagedIndexStores(currentStorage, current, &s.Candidate)
	indexPredecessors := e.Storage.IndexRoots
	var disclosure AuthorizationView
	if op != nil {
		auth, authErr := e.AuthorizationLocked(op)
		if authErr != nil {
			return catalogPublishInputs{}, authErr
		}
		disclosure = auth
	}
	return catalogPublishInputs{
		current:           current,
		currentStorage:    currentStorage,
		stageIndexes:      stageIndexes,
		indexStores:       indexStores,
		indexPredecessors: indexPredecessors,
		disclosure:        disclosure,
	}, nil
}

// extensionMaterializedViewsCurrent rechecks every removed extension at the
// final publication fence. A newly attached MV was not in the validated
// retirement closure, so its live immutable x authority must still be absent.
// The root calls it under Engine.mu, right after the candidate's descriptor
// fences; catalog cannot read materialized-view payloads.
func extensionMaterializedViewsCurrent(s *CatalogStage, current *catalog.State) bool {
	for a := range s.Removals() {
		if a.ClassID != ids.ExtensionClassID {
			continue
		}
		for address, descriptor := range current.Descriptors() {
			if descriptor == s.Base.Get(address) {
				continue
			}
			if relation, ok := descriptor.(*catalog.Relation); ok && view.MaterializedExtensionDepends(relation, a) {
				return false
			}
		}
	}
	return true
}
