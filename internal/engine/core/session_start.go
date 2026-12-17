package core

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/role"
	"stuntgres/internal/engine/sepgsql"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/sqltype"
)

func (e *Engine) StartSession(ctx context.Context, admission *DatabaseAdmission, start session.SessionStart) (*session.Session, error) {
	if err := admission.claim(e, start.ID); err != nil {
		return nil, err
	}
	return e.startSession(ctx, start, admission.principal, admission, false)
}

// StartRestoreSession initializes the private replay owner. It has real lifecycle
// registration and cleanup, but no public database reservation or session ID.
func (e *Engine) StartRestoreSession(ctx context.Context, principal authorization.PrincipalRef) (*session.Session, error) {
	start := session.SessionStart{}
	if e.Import.clusterImage {
		// Replay owns a private writer. Startup defaults still apply to every
		// public session on the destination cluster.
		start.Defaults = settings.WritableMaintenanceDefaults{}
	}
	s, err := e.startSession(ctx, start, principal, nil, true)
	if err != nil {
		return nil, err
	}
	e.Mu.Lock()
	origin := e.Import.initializationOrigin
	if origin != nil {
		if origin.engine != e || origin.domain != e.Catalog.Domain || origin.epoch != e.Catalog.State.Epoch() || origin.policy != e.Sepgsql || origin.session != nil {
			err = errors.New("stuntgres: invalid trusted restore initialization session")
		} else {
			origin.session = s
		}
	}
	e.Mu.Unlock()
	if err != nil {
		s.RequestEnd(session.CleanClose)
		_ = s.WaitEnd(context.Background())
		return nil, err
	}
	return s, nil
}

// Private maintenance sessions have genuine resources and leases, but a separate
// pointer identity domain that cannot collide with the driver's public IDs.
func (e *Engine) startSession(
	ctx context.Context,
	start session.SessionStart,
	authenticated authorization.PrincipalRef,
	admission *DatabaseAdmission,
	private bool,
) (*session.Session, error) {
	return e.startSessionCleanup(ctx, start, authenticated, admission, private, nil)
}

func (e *Engine) startSessionCleanup(
	ctx context.Context,
	start session.SessionStart,
	authenticated authorization.PrincipalRef,
	admission *DatabaseAdmission,
	private bool,
	cleanup *session.Session,
) (*session.Session, error) {
	// Until the Session takes ownership, every early return releases the claimed
	// reservation. Afterwards only terminal Unregister may release it.
	owned := admission != nil
	defer func() {
		if owned {
			admission.release(true)
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if e.DatabaseNameError != nil {
		return nil, e.DatabaseNameError
	}
	if start.ID == 0 && !private {
		return nil, errors.New("stuntgres: zero session identity")
	}
	startRoles, captured, err := e.sessionStartRoles(admission, authenticated, cleanup == nil)
	if err != nil {
		return nil, err
	}
	allocation := e.newSessionAllocation(start, authenticated, admission, cleanup, private)
	s, payload := &allocation.session, &allocation.payload
	op := s.Operation(ctx, true)
	// Publish every initializing owner before running any host default callback.
	// Mu -> Admission.Mu; no session lock or callback is nested under Admission.Mu.
	e.Mu.Lock()
	err = e.claimSessionStartLocked(s, admission, cleanup, private)
	e.Mu.Unlock()
	if err != nil {
		op.Done()
		return nil, err
	}
	owned = false
	if admission != nil {
		s.DatabaseName = admission.name
	} else {
		e.Mu.Lock()
		s.DatabaseName = e.DatabaseName
		e.Mu.Unlock()
	}
	var admissionErr error
	if !private {
		_, admissionErr = op.Attach(session.AdvisorySession, &s.Advisory)
		if admissionErr != nil {
			e.EndLockOwner(s.Advisory.Ticket)
			s.Advisory.Ticket = nil
		}
	}
	auth := &session.AuthorizationState{
		Session:  s,
		State:    authorization.RoleState{Authenticated: authenticated, SessionUser: authenticated, CurrentUser: authenticated},
		Revision: 1,
	}
	_, authErr := op.Attach(session.Authorization, auth)
	if authErr == nil {
		s.Authorization = auth
	}
	owner, err := e.attachSessionSettings(op, s, authenticated, start.Defaults, captured)
	if err == nil {
		err = errors.Join(authErr, admissionErr)
	}
	if err == nil && e.Sepgsql != nil {
		err = e.attachSessionSepgsql(op, s, start.SepgsqlContext)
	}
	var resetRole authorization.PrincipalRef
	var resetRoleText string
	if err == nil {
		op.SnapshotNoticeThreshold()
		resetRole, resetRoleText, err = initialRole(op, authenticated, start.Defaults, startRoles, captured["role"])
	}
	if err == nil {
		err = e.attachSessionRegistries(op, allocation, private)
	}
	e.Mu.Lock()
	if e.sessionStartRetiredLocked(cleanup) {
		err = errDatabaseRetired
	}
	var roleDescriptor authorization.RoleDescriptor
	if err == nil {
		roleDescriptor, err = e.revalidateSessionStartLocked(op, owner, authenticated, resetRole, resetRoleText, private, cleanup == nil)
	}
	s.Mu.Lock()
	if err == nil {
		err = ctx.Err()
	}
	if err == nil && s.State != session.Initializing {
		err = errors.New("stuntgres: session initialization ended")
	}
	if s.Timeouts.Fatal != nil {
		fatal := *s.Timeouts.Fatal
		err = &fatal
	}
	if err == nil {
		e.sess.mu.Lock()
		err = e.admitLiveSessionLocked(ctx, s, roleDescriptor, authenticated, private)
		if err == nil {
			if resetRole != (authorization.PrincipalRef{}) {
				auth.State.CurrentUser, auth.State.ResetRole = resetRole, resetRole
				auth.State.ActiveRole = true
				auth.State.RoleText, auth.State.ResetRoleText = resetRoleText, resetRoleText
			}
			s.State = session.Live
			// Lifecycle ownership includes private pointer-token sessions.
			// Public admission, role occupancy and activity remain separate.
			e.sess.byToken[s.SessionToken] = s
			delete(e.sess.privateStarts, s)
			if !private {
				e.beginSessionActivityLocked(s, payload, owner, authenticated)
			}
		}
		e.sess.mu.Unlock()
	}
	s.Mu.Unlock()
	e.Mu.Unlock()
	if err != nil {
		s.RequestEnd(session.InitFailure)
	}
	op.Done()
	if err != nil {
		return nil, errors.Join(err, s.WaitEnd(context.Background()))
	}
	if start.NoticeHandler != nil {
		for _, notice := range op.DetachNotices() {
			start.NoticeHandler(notice)
		}
	}
	return s, nil
}

// sessionStartRoles reads the role graph a starting session authenticates
// against (the admission's, or the published one) and checks LOGIN.
func (e *Engine) sessionStartRoles(
	admission *DatabaseAdmission,
	authenticated authorization.PrincipalRef,
	requireLogin bool,
) (authorization.Read, map[string]session.CapturedDefault, error) {
	var startRoles authorization.Read
	var roleDescriptor authorization.RoleDescriptor
	var err error
	var captured map[string]session.CapturedDefault
	if admission != nil {
		startRoles = admission.roles
		roleDescriptor, err = startupLoginDescriptor(startRoles, authenticated)
		captured = admission.defaults()
	} else {
		e.Mu.Lock()
		startRoles = e.RoleStore.PublishedRead(&e.Catalog.Owner, e.Catalog.Current())
		roleDescriptor, err = startupLoginDescriptor(startRoles, authenticated)
		e.Mu.Unlock()
	}
	if err != nil {
		return startRoles, captured, err
	}
	if !roleDescriptor.Login && requireLogin {
		return startRoles, captured, role.LoginError(roleDescriptor.Name)
	}
	return startRoles, captured, nil
}

// newSessionAllocation builds an initializing session. One allocation holds
// the session, its root payload and the owner extension.
func (e *Engine) newSessionAllocation(
	start session.SessionStart,
	authenticated authorization.PrincipalRef,
	admission *DatabaseAdmission,
	cleanup *session.Session,
	private bool,
) *sessionAllocation {
	allocation := &sessionAllocation{
		session: session.Session{
			Host:                 (*sessionHost)(e),
			SessionToken:         e.Catalog.Domain.Session(start.ID),
			CountedAuthenticated: authenticated,
			State:                session.Initializing,
			Completed:            make(chan struct{}),
			Leases:               1,
			Removed:              make(map[session.ResourceHandle]bool),
			ClientEndpoint:       start.ClientEndpoint,
			ServerEndpoint:       start.ServerEndpoint,
		},
	}
	s, payload := &allocation.session, &allocation.payload
	payload.allocation = allocation
	s.Payload = payload
	payload.admission = admission
	payload.cleanupSource = cleanup
	s.Cond = sync.NewCond(&s.Mu)
	if private {
		s.SessionToken = e.Catalog.Domain.PrivateSession(s)
	}
	return allocation
}

// sessionStartRetiredLocked reports that the database retired, or that a drop
// attempt owns it and cleanup is not that attempt's cleanup session.
func (e *Engine) sessionStartRetiredLocked(cleanup *session.Session) bool {
	return e.retired || e.dropAttempt != nil && !e.dropCleanupOwnerLocked(cleanup)
}

// claimSessionStartLocked makes s the owner of its database admission and
// registers a private start, or reports why the database refuses it.
func (e *Engine) claimSessionStartLocked(s *session.Session, admission *DatabaseAdmission, cleanup *session.Session, private bool) error {
	var lifecycleErr error
	if e.sessionStartRetiredLocked(cleanup) {
		lifecycleErr = errDatabaseRetired
	}
	if admission != nil {
		admission.cluster.Admission.Mu.Lock()
		if admission.state != 1 || admission.owner != nil {
			lifecycleErr = errDatabaseRetired
		}
		if admission.revoked {
			lifecycleErr = databaseAdmissionError("3D000", fmt.Sprintf(`database "%s" does not exist`, admission.name))
		}
		if lifecycleErr == nil {
			admission.owner = s
			s.Advisory.Ticket, s.Advisory.Locks = admission.ticket, e.Locks
			admission.ticket = nil
		}
		admission.cluster.Admission.Mu.Unlock()
	}
	if lifecycleErr != nil {
		return lifecycleErr
	}
	if private {
		e.sess.mu.Lock()
		if e.sess.privateStarts == nil {
			e.sess.privateStarts = make(map[*session.Session]struct{})
		}
		e.sess.privateStarts[s] = struct{}{}
		e.sess.mu.Unlock()
	}
	return nil
}

// attachSessionSettings attaches the session's settings store and fills it
// from the session defaults and the persisted role/database defaults.
func (e *Engine) attachSessionSettings(
	op *session.Operation,
	s *session.Session,
	authenticated authorization.PrincipalRef,
	defaults settings.SessionDefaultProvider,
	captured map[string]session.CapturedDefault,
) (*session.SettingsStore, error) {
	owner := &session.SettingsStore{Session: s, Values: make(map[string]string)}
	_, err := op.Attach(session.Settings, owner)
	if err != nil {
		return owner, err
	}
	s.Settings = owner
	registry := e.SettingsImage()
	owner.BindStartupSettings(e.settingsLive, registry)
	if defaults == nil {
		// Provider-less sessions share their registry's defaults.
		if err = op.Context().Err(); err == nil {
			owner.InitializeShared(registry.SessionDefaults())
		}
	} else {
		err = owner.Initialize(op.Context(), registry.Definitions(), registry.Order(), defaults)
	}
	if err == nil {
		err = owner.CapturePersistedDefaults(op.Context(), registry, captured)
	}
	if err == nil && defaults != nil {
		err = owner.CaptureClientPlaceholders(op.Context(), registry, defaults, authenticated)
	}
	if err == nil {
		owner.Mu.Lock()
		s.Mu.Lock()
		s.PublishTimeoutSettingsLocked(owner, false, time.Now())
		s.Mu.Unlock()
		owner.Mu.Unlock()
	}
	return owner, err
}

// attachSessionSepgsql attaches the session's sepgsql subject.
func (e *Engine) attachSessionSepgsql(op *session.Operation, s *session.Session, sepgsqlContext string) error {
	context := sepgsqlContext
	if context == "" {
		context = e.Sepgsql.Initial()
	}
	subject, err := session.NewSepgsqlSubject(s.SessionToken, e.Sepgsql, context)
	if err == nil {
		_, err = op.Attach(session.SepgsqlSecurity, subject)
	}
	if err == nil {
		s.Sepgsql = subject
	}
	return err
}

// attachSessionRegistries attaches the transaction owner, the notification
// queue, a private session's advisory owner, and the cursor and prepared
// statement registries.
func (e *Engine) attachSessionRegistries(op *session.Operation, allocation *sessionAllocation, private bool) error {
	s, payload := &allocation.session, &allocation.payload
	transactions := &session.TransactionOwner{Session: s, Extension: &allocation.owner}
	_, err := op.Attach(session.Transaction, (*transactionSessionEnd)(transactions))
	if err == nil {
		s.Transactions = transactions
	}
	if err == nil {
		payload.notifications.Session = s
		_, err = op.Attach(session.Notifications, (*notificationSessionEnd)(&payload.notifications))
	}
	if err == nil && private {
		var ticket *lock.Ticket
		if session.TokenAttached(s.SessionToken) {
			ticket, err = e.Locks.RegisterSession(s.SessionToken)
		} else {
			err = errors.New("stuntgres: invalid advisory session")
		}
		if err == nil {
			s.Advisory.Ticket, s.Advisory.Locks = ticket, e.Locks
			_, err = op.Attach(session.AdvisorySession, &s.Advisory)
			if err != nil {
				e.EndLockOwner(ticket)
				s.Advisory.Ticket = nil
			}
		}
	}
	if err == nil {
		cursors := &cursorRegistry{Entries: make(map[string]*sqlCursor), token: s.SessionToken}
		_, err = op.Attach(session.Cursors, cursors)
		if err == nil {
			payload.Cursors = cursors
		}
	}
	if err == nil {
		prepared := newPreparedRegistry(s.SessionToken)
		_, err = op.Attach(session.PreparedSQL, prepared)
		if err == nil {
			payload.PreparedSQL = prepared
		}
	}
	return err
}

// revalidateSessionStartLocked rechecks, against the published roles, what
// the start read before its unlocked attach steps: LOGIN, the initial role,
// the client encoding and sepgsql database access.
func (e *Engine) revalidateSessionStartLocked(
	op *session.Operation,
	owner *session.SettingsStore,
	authenticated, resetRole authorization.PrincipalRef,
	resetRoleText string,
	private, requireLogin bool,
) (authorization.RoleDescriptor, error) {
	roles := e.RoleStore.PublishedRead(&e.Catalog.Owner, e.Catalog.Current())
	roleDescriptor, err := startupLoginDescriptor(roles, authenticated)
	if err == nil && !roleDescriptor.Login && requireLogin {
		err = role.LoginError(roleDescriptor.Name)
	}
	if err == nil && resetRole != (authorization.PrincipalRef{}) {
		err = authorization.ValidateInitialRole(roles, authenticated, resetRole)
		if errors.Is(err, authorization.ErrStalePrincipal) {
			if _, exists := roles.Find(resetRole); !exists {
				err = databaseAdmissionError("22023", fmt.Sprintf(`role "%s" does not exist`, resetRoleText))
			}
		}
	}
	if err == nil {
		owner.Mu.Lock()
		id := owner.TypedValue("client_encoding").ClientEncoding
		owner.Mu.Unlock()
		var policy sqltype.ClientEncodingPolicy
		policy, err = e.prepareClientEncodingLocked(op, id)
		if err == nil {
			owner.Mu.Lock()
			owner.AcceptClientEncodingLocked(policy)
			owner.Mu.Unlock()
		}
	}
	if err == nil && !private && e.Sepgsql != nil {
		var authority AuthorizationView
		authority, err = e.AuthorizationLocked(op)
		if err == nil {
			err = authority.View.SepgsqlCheck(e.Catalog.DatabaseAddress(), sepgsql.Permission("db_database", "access"))
		}
	}
	return roleDescriptor, err
}

// admitLiveSessionLocked checks that s may go live: a unique session identity,
// the role's connection limit and the start's context. Session.Mu and
// Engine.sess.mu are held.
func (e *Engine) admitLiveSessionLocked(
	ctx context.Context,
	s *session.Session,
	roleDescriptor authorization.RoleDescriptor,
	authenticated authorization.PrincipalRef,
	private bool,
) error {
	if e.sess.byToken == nil {
		e.sess.byToken = make(map[ids.SessionToken]*session.Session)
	}
	if e.sess.byToken[s.SessionToken] != nil {
		return errors.New("stuntgres: duplicate session identity")
	}
	if !private &&
		!roleDescriptor.Superuser &&
		roleDescriptor.ConnectionLimit >= 0 &&
		e.Cluster.roleSessionCountLocked(authenticated) > int(roleDescriptor.ConnectionLimit) {
		return role.ConnectionLimitError(roleDescriptor.Name)
	}
	return ctx.Err()
}

// beginSessionActivityLocked registers a live public session's activity row
// and starts its backend statistics in every database of the cluster.
func (e *Engine) beginSessionActivityLocked(
	s *session.Session,
	payload *sessionPayload,
	owner *session.SettingsStore,
	authenticated authorization.PrincipalRef,
) {
	born := activityTime()
	owner.Mu.Lock()
	application := owner.Value("application_name")
	owner.Mu.Unlock()
	incarnation := e.activityProvider().RegisterActivity(s.SessionToken, statistics.Activity{
		Database: e.Catalog.Owner.DatabaseAddress().ObjectID, DatabaseName: s.DatabaseName,
		Principal: authenticated, Application: application,
		BackendType: "client backend", BackendStart: born, State: "idle", StateChange: born,
	})
	e.Statistics.BeginBackend(s.SessionToken, incarnation)
	if e.Cluster != nil {
		for _, target := range e.Cluster.Targets {
			if target != e {
				target.Statistics.BeginBackend(s.SessionToken, incarnation)
			}
		}
		if retained := e.Cluster.DefaultTarget; retained != e && e.Cluster.Targets[retained.DatabaseName] != retained {
			retained.Statistics.BeginBackend(s.SessionToken, incarnation)
		}
	}
	payload.statsPublic = true
	payload.statsSession.Begin(time.Now())
	addDatabaseStats(e, s, statistics.DatabaseFact{Sessions: 1})
}

func (e *Engine) validateOperation(op *session.Operation) error {
	return session.ValidateOperation(DomainOf(e), op)
}
