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
	s, err := e.startSession(ctx, session.SessionStart{}, principal, nil, true)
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
	var startRoles authorization.Read
	var roleDescriptor authorization.RoleDescriptor
	var authErr error
	var captured map[string]session.CapturedDefault
	if admission != nil {
		startRoles = admission.roles
		roleDescriptor, authErr = startRoles.Descriptor(authenticated)
		captured = admission.defaults()
	} else {
		e.Mu.Lock()
		startRoles = e.RoleStore.PublishedRead(&e.Catalog.Owner, e.Catalog.Current())
		roleDescriptor, authErr = startRoles.Descriptor(authenticated)
		e.Mu.Unlock()
	}
	if authErr != nil {
		return nil, authErr
	}
	if !roleDescriptor.Login {
		return nil, role.LoginError(roleDescriptor.Name)
	}
	// One allocation holds the session, its root payload and the owner extension.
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
	op := s.Operation(ctx, true)
	// Publish every initializing owner before running any host default callback.
	// Mu -> Admission.Mu; no session lock or callback is nested under Admission.Mu.
	e.Mu.Lock()
	var lifecycleErr error
	if e.retired || e.dropAttempt != nil && !e.dropCleanupOwnerLocked(cleanup) {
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
		e.Mu.Unlock()
		op.Done()
		return nil, lifecycleErr
	}
	if private {
		e.sess.mu.Lock()
		if e.sess.privateStarts == nil {
			e.sess.privateStarts = make(map[*session.Session]struct{})
		}
		e.sess.privateStarts[s] = struct{}{}
		e.sess.mu.Unlock()
	}
	e.Mu.Unlock()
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
	_, authErr = op.Attach(session.Authorization, auth)
	if authErr == nil {
		s.Authorization = auth
	}
	owner := &session.SettingsStore{Session: s, Values: make(map[string]string)}
	_, err := op.Attach(session.Settings, owner)
	if err == nil {
		s.Settings = owner
		if start.Defaults == nil {
			// Provider-less sessions share their registry's defaults.
			if err = op.Context().Err(); err == nil {
				owner.InitializeShared(e.Settings.SessionDefaults())
			}
		} else {
			err = owner.Initialize(op.Context(), e.Settings.Definitions(), e.Settings.Order(), start.Defaults)
		}
		if err == nil {
			err = owner.CapturePersistedDefaults(op.Context(), e.Settings, captured)
		}
		if err == nil {
			owner.Mu.Lock()
			s.Mu.Lock()
			s.PublishTimeoutSettingsLocked(owner, false, time.Now())
			s.Mu.Unlock()
			owner.Mu.Unlock()
		}
	}
	if err == nil {
		err = errors.Join(authErr, admissionErr)
	}
	var resetRole authorization.PrincipalRef
	if err == nil && e.Sepgsql != nil {
		context := start.SepgsqlContext
		if context == "" {
			context = e.Sepgsql.Initial()
		}
		var subject *session.SepgsqlSubject
		subject, err = session.NewSepgsqlSubject(s.SessionToken, e.Sepgsql, context)
		if err == nil {
			_, err = op.Attach(session.SepgsqlSecurity, subject)
		}
		if err == nil {
			s.Sepgsql = subject
		}
	}
	var resetRoleText string
	if err == nil {
		op.SnapshotNoticeThreshold()
		resetRole, resetRoleText, err = initialRole(op, authenticated, start.Defaults, startRoles, captured["role"])
	}
	if err == nil {
		transactions := &session.TransactionOwner{Session: s, Extension: &allocation.owner}
		_, err = op.Attach(session.Transaction, (*transactionSessionEnd)(transactions))
		if err == nil {
			s.Transactions = transactions
		}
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
	e.Mu.Lock()
	if e.retired || e.dropAttempt != nil && !e.dropCleanupOwnerLocked(cleanup) {
		err = errDatabaseRetired
	}
	if err == nil {
		roleDescriptor, err = e.RoleStore.PublishedRead(&e.Catalog.Owner, e.Catalog.Current()).Descriptor(authenticated)
		if err == nil && !roleDescriptor.Login {
			err = role.LoginError(roleDescriptor.Name)
		}
		if err == nil && resetRole != (authorization.PrincipalRef{}) {
			err = authorization.ValidateInitialRole(e.RoleStore.PublishedRead(&e.Catalog.Owner, e.Catalog.Current()), authenticated, resetRole)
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
		if e.sess.byToken == nil {
			e.sess.byToken = make(map[ids.SessionToken]*session.Session)
		}
		if e.sess.byToken[s.SessionToken] != nil {
			err = errors.New("stuntgres: duplicate session identity")
		}
		if err == nil &&
			!private &&
			!roleDescriptor.Superuser &&
			roleDescriptor.ConnectionLimit >= 0 &&
			e.Cluster.roleSessionCountLocked(authenticated) > int(roleDescriptor.ConnectionLimit) {
			err = role.ConnectionLimitError(roleDescriptor.Name)
		}
		if err == nil {
			err = ctx.Err()
		}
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

func (e *Engine) validateOperation(op *session.Operation) error {
	return session.ValidateOperation(DomainOf(e), op)
}
