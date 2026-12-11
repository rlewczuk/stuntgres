package core

import (
	"context"
	"errors"
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/sepgsql"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

var errDatabaseRetired = errors.New("stuntgres: database retired before control publication")

type databaseDropAttempt struct{ target *Engine }

// CheckDatabaseLiveLocked fences an exact runtime, never a name that could have
// been reused. Private construction stages have no DROP attempt or tombstone.
func (e *Engine) CheckDatabaseLiveLocked() error {
	if e.retired || e.dropAttempt != nil {
		return errDatabaseRetired
	}
	if e.Cluster != nil && e.Cluster.Targets[e.DatabaseName] != e {
		return errDatabaseRetired
	}
	return nil
}

func (e *Engine) dropCleanupOwnerLocked(source *session.Session) bool {
	if source == nil || EngineOf(source) != e {
		return false
	}
	e.sess.mu.Lock()
	registered := e.sess.byToken[source.SessionToken] == source
	e.sess.mu.Unlock()
	if !registered {
		return false
	}
	source.Mu.Lock()
	ending := source.State == session.Ending
	source.Mu.Unlock()
	return ending
}

func dropDatabaseError(message, detail string) error {
	return &sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "55006", Message: message, Detail: detail}
}

func (e *Engine) dropRestrictionsLocked(force bool) error {
	_, active := e.LogicalSlotCountLocked()
	if active != 0 {
		detail := "There is 1 active slot."
		if active != 1 {
			detail = fmt.Sprintf("There are %d active slots.", active)
		}
		return dropDatabaseError(fmt.Sprintf(`database "%s" is used by an active logical replication slot`, e.DatabaseName), detail)
	}
	subscriptions := 0
	for _, subscription := range catalog.OfKind[*catalog.Subscription](e.Catalog.State.Descriptors()) {
		if subscription.Database == e.Catalog.DatabaseAddress() {
			subscriptions++
		}
	}
	if subscriptions != 0 {
		detail := "There is 1 subscription."
		if subscriptions != 1 {
			detail = fmt.Sprintf("There are %d subscriptions.", subscriptions)
		}
		return dropDatabaseError(fmt.Sprintf(`database "%s" is being used by logical replication subscription`, e.DatabaseName), detail)
	}
	if force && e.twoPhase.Len() != 0 {
		n := e.twoPhase.Len()
		detail := "There is 1 prepared transaction using the database."
		if n != 1 {
			detail = fmt.Sprintf("There are %d prepared transactions using the database.", n)
		}
		return dropDatabaseError(fmt.Sprintf(`database "%s" is being used by prepared transactions`, e.DatabaseName), detail)
	}
	return nil
}

func (e *Engine) authorizeDatabaseDropLocked(scope *StatementScope, target *Engine) error {
	auth, err := e.AuthorizationLocked(scope.Op)
	if err != nil {
		return err
	}
	database, ok := target.Catalog.State.Get(target.Catalog.DatabaseAddress()).(*catalog.Database)
	if !ok || target.retired {
		return errDatabaseRetired
	}
	allowed, err := auth.Roles.InheritsRole(auth.State.CurrentUser, database.Owner)
	if err != nil {
		return err
	}
	if !allowed {
		return sqlstate.New("42501", "must be owner of database "+database.Name())
	}
	if err := auth.View.SepgsqlCheck(database.Address(), sepgsql.Permission("db_database", "drop")); err != nil {
		return err
	}
	if database.IsTemplate {
		return sqlstate.New("42809", "cannot drop a template database")
	}
	if target == e {
		return sqlstate.New("55006", "cannot drop the currently open database")
	}
	return nil
}

// DropDatabase holds the ordinary AX utility grant, but no metadata, session or
// replacement lock across terminal callbacks and completion joins. Admission.Mu
// indexes the real single-use reservations; it is never held with Session.Mu.
func (e *Engine) DropDatabase(scope *StatementScope, statement *parser.DropDatabaseStmt) (Result, error) {
	ctx := scope.Op.Context()
	e.Mu.Lock()
	target := e.Cluster.Targets[statement.Name]
	e.Mu.Unlock()
	if target != nil {
		if err := scope.AcquireDatabase(target.Catalog.DatabaseAddress()); err != nil {
			return Result{}, err
		}
	}
	e.Mu.Lock()
	drop, err := e.beginDatabaseDropLocked(ctx, scope, statement, target)
	e.Mu.Unlock()
	if err != nil {
		return Result{}, err
	}
	if drop.missing {
		scope.Op.EmitNotice(
			session.LevelNotice,
			sqlstate.Error{
				Severity:            "NOTICE",
				SeverityUnlocalized: "NOTICE",
				Code:                "00000",
				Message:             fmt.Sprintf(`database "%s" does not exist, skipping`, statement.Name),
			},
		)
		scope.CompleteUtility()
		return Result{CommandTag: "DROP DATABASE"}, nil
	}
	force, attempt, tickets, owners := drop.force, drop.attempt, drop.tickets, drop.owners
	defer func() {
		e.Mu.Lock()
		if target.dropAttempt == attempt {
			target.dropAttempt = nil
		}
		e.Mu.Unlock()
	}()
	for _, ticket := range tickets {
		e.Locks.End(ticket)
	}
	// Fence transaction publication until the entire victim cohort is marked.
	// Otherwise an early victim can release a lock and let a still-live blocked
	// peer commit before its termination is requested.
	e.Mu.Lock()
	for _, owner := range owners {
		owner.Mu.Lock()
		owner.TerminateLocked()
		owner.Mu.Unlock()
	}
	e.Mu.Unlock()
	for _, owner := range owners {
		if err := owner.WaitEnd(ctx); err != nil {
			return Result{}, err
		}
	}
	// No replacement writer is held while joining session maintenance. Once the
	// cohort is drained, ordinary replacement captures are fenced by dropAttempt.
	target.ReplacementMu.Lock()
	defer target.ReplacementMu.Unlock()
	e.Mu.Lock()
	defer e.Mu.Unlock()
	if target.dropAttempt != attempt || e.Cluster.Targets[statement.Name] != target {
		return Result{}, catalog.Conflict{}
	}
	if err := e.authorizeDatabaseDropLocked(scope, target); err != nil {
		return Result{}, err
	}
	// Existing slots can be acquired from a peer database while victims drain.
	// Match the released final slot-removal veto, not a control-lifecycle error.
	if err := target.checkReplacementSlotsLocked(); err != nil {
		return Result{}, err
	}
	if err := target.dropRestrictionsLocked(force); err != nil {
		return Result{}, err
	}
	if err := target.DatabaseBusyLocked(nil, false); err != nil {
		return Result{}, err
	}
	scope.Op.Session.Mu.Lock()
	defer scope.Op.Session.Mu.Unlock()
	if err := PublishOperationLocked(e, scope.Op); err != nil {
		return Result{}, err
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if err := e.publishDatabaseDropLocked(target, attempt); err != nil {
		return Result{}, err
	}
	scope.CompleteUtility()
	return Result{CommandTag: "DROP DATABASE"}, nil
}

// databaseDrop is what the admission window of DROP DATABASE leaves for the
// unlocked drain: the drop attempt, the abandoned admissions' tickets and the
// sessions to terminate. missing reports an absent target under IF EXISTS.
type databaseDrop struct {
	missing bool
	force   bool
	attempt *databaseDropAttempt
	tickets []*lock.Ticket
	owners  []*session.Session
}

// beginDatabaseDropLocked rechecks the target after the database lock wait,
// authorizes the drop, revokes the abandoned admissions and registers the
// drop attempt. Engine.Mu is held; the cluster admission and session-registry
// mutexes are taken and released inside.
func (e *Engine) beginDatabaseDropLocked(ctx context.Context, scope *StatementScope, statement *parser.DropDatabaseStmt, target *Engine) (databaseDrop, error) {
	lockedTarget := e.Cluster.Targets[statement.Name]
	// Another DROP can remove the target while this issuer waits for AX.
	// Absence has the ordinary missing/IF EXISTS result; a replacement is
	// still a conflict because this grant protects only the old incarnation.
	if lockedTarget != nil && lockedTarget != target {
		return databaseDrop{}, catalog.Conflict{}
	}
	if lockedTarget == nil {
		if !statement.IfExists {
			return databaseDrop{}, sqlstate.New("3D000", fmt.Sprintf(`database "%s" does not exist`, statement.Name))
		}
		return databaseDrop{missing: true}, nil
	}
	force := len(statement.Options) != 0
	err := e.authorizeDatabaseDropLocked(scope, target)
	if err == nil {
		err = target.CheckDatabaseLiveLocked()
	}
	if err == nil {
		err = target.dropRestrictionsLocked(force)
	}
	if err == nil && !force {
		err = target.DatabaseBusyLocked(nil, false)
	}
	if err == nil && target.Catalog.State.Epoch() == ^ids.CatalogEpoch(0) {
		err = errors.New("stuntgres: database epoch exhausted")
	}
	if err == nil {
		_, err = e.RoleStore.RevisionCandidateLocked()
	}
	if err != nil {
		return databaseDrop{}, err
	}
	auth, err := e.AuthorizationLocked(scope.Op)
	if err != nil {
		return databaseDrop{}, err
	}
	var owners []*session.Session
	var abandoned []*DatabaseAdmission
	e.Cluster.Admission.Mu.Lock()
	for a := e.Cluster.Admission.head; a != nil; a = a.next {
		if a.target != target {
			continue
		}
		if force {
			err = sessionSignalPermission(auth.Roles, auth.State.CurrentUser, a.principal, functions.SignalTerminate)
			if err != nil {
				break
			}
		}
		if a.owner != nil {
			owners = append(owners, a.owner)
		} else {
			abandoned = append(abandoned, a)
		}
	}
	// All authenticated victims have passed before changing any reservation.
	if err == nil {
		err = ctx.Err()
	}
	attempt := &databaseDropAttempt{target: target}
	var tickets []*lock.Ticket
	if err == nil {
		target.dropAttempt = attempt
		for _, a := range abandoned {
			a.state = 2
			a.revoked = true
			a.unlinkLocked()
			e.Cluster.Admission.entries[target]--
			e.Cluster.Admission.principals[a.principal]--
			if e.Cluster.Admission.principals[a.principal] == 0 {
				delete(e.Cluster.Admission.principals, a.principal)
			}
			if a.ticket != nil {
				tickets = append(tickets, a.ticket)
				a.ticket = nil
			}
		}
		if e.Cluster.Admission.entries[target] == 0 {
			delete(e.Cluster.Admission.entries, target)
		}
	}
	e.Cluster.Admission.Mu.Unlock()
	if err != nil {
		return databaseDrop{}, err
	}
	// Private initialization is registered before callbacks. Causally owned TEMP
	// cleanup is joined by its public parent's completion, never killed separately.
	target.sess.mu.Lock()
	for token, s := range target.sess.byToken {
		if token.Private() != nil && PayloadOf(s).cleanupSource == nil {
			owners = append(owners, s)
		}
	}
	for s := range target.sess.privateStarts {
		if PayloadOf(s).cleanupSource == nil {
			owners = append(owners, s)
		}
	}
	target.sess.mu.Unlock()
	return databaseDrop{force: force, attempt: attempt, tickets: tickets, owners: owners}, nil
}

// The only publisher authorized to omit a registered database descriptor.
// General catalog publication retains its lost-descriptor invariant unchanged.
func (e *Engine) publishDatabaseDropLocked(target *Engine, attempt *databaseDropAttempt) error {
	if target.dropAttempt != attempt || attempt.target != target || target.retired {
		return errDatabaseRetired
	}
	address := target.Catalog.DatabaseAddress()
	revision, err := e.RoleStore.RevisionCandidateLocked()
	if err != nil {
		return err
	}
	settings := e.RoleStore.Published.Settings.WithoutDatabase(address)
	roles := e.RoleStore.Published
	if settings != roles.Settings {
		roles = roles.WithSettings(settings)
		roles.Revision = revision
	}
	next := catalog.CloneState(e.Catalog.State)
	descriptor := next.Get(address)
	next.UnbindName(catalog.DescriptorNameKey(descriptor))
	next.RemoveDescriptor(address)
	for key := range next.SecurityLabels() {
		if key.Object == address {
			next.SetSecurityLabel(key, nil)
		}
	}
	roots := e.Catalog.ProjectSharedLocked(next, e.Cluster.Catalogs)
	// The retained runtime is a shared-authority holder, not a seeded database.
	retiredEpoch := target.Catalog.State.Epoch()
	tombstone := catalog.SharedOnlyState(next, retiredEpoch+1)
	targets := make(map[string]*Engine, len(e.Cluster.Targets)-1)
	for name, runtime := range e.Cluster.Targets {
		if runtime != target {
			targets[name] = runtime
		}
	}
	var shared []ids.ObjectAddress
	for address, relation := range target.Catalog.State.Relations() {
		if catalog.SharedRelation(relation) {
			shared = append(shared, address)
		}
	}
	// From here through retirement there is no fallible work or external I/O.
	roots.InstallLocked()
	target.Catalog.PublishRetirementLocked(tombstone)
	e.RoleStore.PublishLocked(roles)
	if roles.Revision == revision {
		e.RoleStore.AdvanceRevisionFrontierLocked(revision)
	}
	e.Cluster.Targets = targets
	target.retired = true
	target.dropAttempt = nil
	target.dropReplacedSlotsLocked()
	target.fenceSnapshotsLocked()
	target.Storage.ReplaceRelationsLocked(nil)
	target.Storage.ReplaceSequencesLocked(nil)
	target.Storage.ReplaceIndexRootsLocked(nil)
	target.Storage.RelationMetadata = nil
	target.Visibility.RetireLocked()
	target.IndexWaits = index.WaitRegistry{}
	target.Exclusions.ResetLocked()
	target.notifications = session.NotificationRegistry{}
	target.CatalogIndexes = nil
	target.Progress.VacuumByTx = nil
	target.Progress.ClusterByTx = nil
	for id, reservation := range e.Cluster.origins.reservations {
		if reservation.SubscriptionDatabase == address {
			delete(e.Cluster.origins.reservations, id)
		}
	}
	target.Foreign.AdoptNamespaces(fdw.Registry{})
	target.Statistics.RetireDatabase(target.Catalog.Domain, shared)
	target.Locks.RetireDomain(target.Catalog.Domain)
	target.reconcileLogicalBuffersLocked()
	e.Cluster.retireAutoprewarmImageLocked(target.Catalog.Domain, retiredEpoch)
	return nil
}
