package session

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"sync"
	"time"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/util"
	"stuntgres/internal/workadmission"
)

type EndReason uint8

const (
	CleanClose EndReason = iota
	InitFailure
	InvalidConnection
	Terminated
	Abandoned
)

// DisconnectCause is independent of resource cleanup's EndReason. The first
// accepted ending request fixes it before cancellation can close a transport.
type DisconnectCause uint8

const (
	DisconnectNormal DisconnectCause = iota
	DisconnectAbandoned
	DisconnectFatal
	DisconnectKilled
)

type ResourceKind uint8

const (
	Settings ResourceKind = iota
	Temporary
	PreparedSQL
	Cursors
	Authorization
	Transaction
	Notifications
	AdvisorySession
	ExternalSQL
	SepgsqlSecurity
	resourceKinds
)

type ResourceHandle struct {
	Session ids.SessionToken
	kind    ResourceKind
	serial  uint64
}

// SessionResource callbacks release owned resources outside runtime locks. Joined
// terminal cleanup may perform I/O, but must not acquire new commands/leases,
// synchronously reenter lifecycle operations or perform catalog maintenance.
type SessionResource interface {
	EndSession(ids.SessionToken, EndReason) error
}
type SessionStart struct {
	ID             ids.SessionID
	Defaults       settings.SessionDefaultProvider
	NoticeHandler  func(sqlstate.Error) // Startup delivery, outside all runtime locks.
	SepgsqlContext string
	ClientEndpoint netip.AddrPort
	ServerEndpoint netip.AddrPort
}
type State uint8

const (
	Initializing State = iota
	Live
	Ending
	Ended
)

type resourceEntry struct {
	Handle ResourceHandle
	Owner  SessionResource
}

// sessionLifecycle is a data-only group of Session lifecycle fields.
type sessionLifecycle struct {
	Cond               *sync.Cond
	endRequested       chan struct{} // Lazy wake projection of ending, not a lease or completion.
	Operations         map[*Operation]struct{}
	detaching          bool
	Serial             uint64
	Resources          [resourceKinds]*resourceEntry
	Reason             EndReason
	DisconnectCause    DisconnectCause
	disconnectSelected bool
	cleanupErrors      []error
	result             error
}

// sessionRuntime is a data-only group of Session runtime fields.
type sessionRuntime struct {
	Advisory               sessionAdvisory
	Sepgsql                *SepgsqlSubject
	DiscardPlansGeneration uint64 // serialized by physical-owner statement admission
	TemporaryNamespace     ids.ObjectAddress
	Random                 RandomState
	ArrayRandom            RandomState // independent of random()/setseed()
	UUID                   uuidClock
	uuidTime               uuidV1Allocator
	DatabaseName           string
	Timeouts               sessionTimeouts
}

type Session struct {
	ids.SessionOwnerMarker
	Mu           sync.Mutex
	Host         Host // Immutable after construction; engineOf recovers the engine.
	SessionToken ids.SessionToken
	// Written before registry publication, never changed by identity switches.
	CountedAuthenticated authorization.PrincipalRef
	State                State
	Completed            chan struct{}
	Leases               int
	Removed              map[ResourceHandle]bool
	Settings             *SettingsStore
	Transactions         *TransactionOwner
	Authorization        *AuthorizationState
	Payload              PayloadSlot // Root payload; set before publication, never changed. See payloadOf.

	// Physical TCP endpoints are immutable after construction; zero means absent.
	ClientEndpoint netip.AddrPort
	ServerEndpoint netip.AddrPort
	sessionLifecycle
	sessionRuntime
}

// CommandSettings is the snapshot of settings taken when a command is admitted. It is immutable for the command.
type CommandSettings struct {
	LockTimeout              time.Duration
	DeadlockDelay            time.Duration
	ParallelWorkers          int                   // Immutable prior-setting snapshot at command admission.
	PlannerCosts             settings.PlannerCosts // Immutable command admission; retained sources copy it.
	StatisticsTarget         int
	ConstraintExclusion      string
	TableAccessMethod        string // Captured current default for execution-time DDL.
	DefaultTablespace        string // Captured execution-time creation policy.
	TempTablespaces          string
	TempTablespaceAssignment *TempTablespaceAssignment
	CursorTupleFraction      float64
	RecursiveWorktableFactor float64
	AsyncAppend              bool                    // Immutable prior-setting snapshot at command admission.
	PlannerMethods           settings.PlannerMethods // Immutable effective command admission.
}

// operationRun is a data-only group of Operation command runtime fields.
type operationRun struct {
	CopyInput         protocolCopyInputContext
	CommandContext    context.Context // Session-cancelable parent of per-statement budgets.
	Cancel            context.CancelCauseFunc
	Released          bool
	private           bool
	TimerCancel       context.CancelFunc
	StatementDeadline time.Time
	CommandStart      time.Time
	SourceContext     context.Context
	// OriginalSQL is command-owned frontend text, shared unchanged by a batch.
	// Internal operations leave SQLAvailable false; an available empty source is text.
	OriginalSQL  string
	SQLAvailable bool
	sqlActivity  bool
	SQLFinished  bool // Session.mu: ERROR/completion fence, not transaction state
}

// operationOutput is a data-only group of Operation output fields.
type operationOutput struct {
	Notices            []sqlstate.Error
	sepgsqlAudit       []sepgsqlAuditDelivery // Command-owned until the winning Done detaches it under Session.Mu.
	SepgsqlDebug       bool                   // Captured before authorization takes Session.Mu.
	NonstandardStrings bool
	DiscardRoleReset   authorization.RoleState // nonzero Authenticated only during DISCARD ALL publication
}

// operationInvocation is a data-only group of Operation invocation fields.
type operationInvocation struct {
	OriginTransaction ids.TxRef                // Immutable acquisition evidence, never transaction authority.
	Definition        catalog.DefinitionReader // Scoped once-only DDL cooking, restored before evaluation.
	LockWait          lock.TimeoutSlot         // queued lock request's SQL-deadline projection
	EffectiveUser     *EffectiveUserInvocation // Balanced routine-local actor; session_user stays unchanged.
}

// Operation is pointer-owned; copying it is invalid. Done releases its lease once.
type Operation struct {
	Self             *Operation
	Session          *Session
	Ctx              context.Context
	Lease            *StatementLease
	NoticeThreshold  NoticeLevel
	CommandAdmission bool
	CommandSettings
	ReplaySlot ReplaySlot            // Restore and materialized population only; see operationReplay.
	Analysis   AnalysisSlot          // Immutable after creation; see Host.NewOperation.
	Restricted *RestrictedInvocation // Serial invocation environment, never session identity.
	operationRun
	operationOutput
	operationInvocation
}

func (s *Session) Token() ids.SessionToken { return s.SessionToken }
func (s *Session) Operation(ctx context.Context, private bool) *Operation {
	// Caller cancellation propagates through this child context. RequestEnd
	// cancels every admitted child under the same admission lock; Done removes it.
	// An application may reuse a callback's effective context on another
	// connection. New operations inherit its original inert request policy,
	// never the completed or still-busy runtime scope's active callable.
	combined, cancel := context.WithCancelCause(util.DeactivateExecutionPause(workadmission.Suspend(ctx)))
	op := s.newOperation()
	op.Ctx, op.CommandContext, op.SourceContext, op.Cancel, op.private = combined, combined, ctx, cancel, private
	if s.Operations == nil {
		s.Operations = make(map[*Operation]struct{})
	}
	s.Operations[op] = struct{}{}
	return op
}

// newOperation allocates an operation of s through its host. A host-less
// session (unit tests) gets a plain operation without an analysis slot.
func (s *Session) newOperation() *Operation {
	if s.Host != nil {
		op := s.Host.NewOperation(s)
		op.PlannerCosts = settings.DefaultPlannerCosts()
		op.StatisticsTarget, op.ConstraintExclusion, op.CursorTupleFraction, op.RecursiveWorktableFactor = 100, "partition", .1, 10
		return op
	}
	op := &Operation{
		Session: s,
		CommandSettings: CommandSettings{
			PlannerCosts:             settings.DefaultPlannerCosts(),
			StatisticsTarget:         100,
			ConstraintExclusion:      "partition",
			CursorTupleFraction:      .1,
			RecursiveWorktableFactor: 10,
		},
	}
	op.Self = op
	return op
}
func (s *Session) Acquire(ctx context.Context) (*Operation, error) {
	op, err := s.acquire(ctx, false, false)
	if err == nil && s.Settings != nil {
		s.Settings.Mu.Lock()
		op.TableAccessMethod = s.Settings.Value("default_table_access_method")
		op.DefaultTablespace = s.Settings.Value("default_tablespace")
		op.TempTablespaces = s.Settings.Value("temp_tablespaces")
		op.TempTablespaceAssignment = s.Settings.TempTablespaces
		s.Settings.Mu.Unlock()
	}
	return op, err
}
func (s *Session) acquire(ctx context.Context, activity, command bool) (*Operation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.Mu.Lock()
	defer s.Mu.Unlock()
	s.observeTimeoutsLocked(time.Now())
	if s.State != Live || s.detaching {
		if s.Timeouts.Fatal != nil {
			copy := *s.Timeouts.Fatal
			return nil, &copy
		}
		return nil, errors.New("stuntgres: session unavailable")
	}
	s.Leases++
	op := s.Operation(ctx, false)
	op.OriginTransaction = s.Timeouts.Authority
	op.sqlActivity = activity
	op.CommandAdmission = command
	if activity {
		s.Timeouts.SQLLeases++
		s.Timeouts.Idle.Stop()
	}
	return op, nil
}
func (op *Operation) Context() context.Context {
	if op.CopyInput.Held() {
		op.Session.Mu.Lock()
		ctx := op.CopyInput.effectiveLocked(op)
		op.Session.Mu.Unlock()
		return ctx
	}
	return op.Ctx
}
func (op *Operation) Done() {
	if op == nil || op.Self != op || op.Session == nil {
		return
	}
	s := op.Session
	s.Mu.Lock()
	if op.Released {
		s.Mu.Unlock()
		return
	}
	op.Released = true
	events := op.sepgsqlAudit
	op.sepgsqlAudit = nil
	// Only the lease-release winner owns this batch. Unlock before invoking
	// host code, which may overlap another Done or reenter it itself.
	defer deliverSepgsqlAudit(events)
	defer s.Mu.Unlock()
	op.LockWait.Reset()
	delete(s.Operations, op)
	op.Cancel(nil)
	if op.TimerCancel != nil {
		op.TimerCancel()
	}
	s.Leases--
	if op.sqlActivity {
		s.Timeouts.SQLLeases--
	}
	if op.sqlActivity || op.private {
		s.ReadyTimeoutLocked(time.Now())
	}
	s.Cond.Broadcast()
}

// ValidateOperation reports whether op is a live operation of a session
// in domain. A session's token carries its engine's domain, so session code
// passes its own token's domain.
func ValidateOperation(domain *ids.Domain, op *Operation) error {
	if op == nil || op.Self != op || op.Session == nil || op.Session.SessionToken.Domain() != domain || op.Session.SessionToken.IsDetached() {
		return errors.New("stuntgres: foreign or missing operation")
	}
	s := op.Session
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if op.Released || s.State != Live {
		if s.Timeouts.Fatal != nil {
			copy := *s.Timeouts.Fatal
			return &copy
		}
		return errors.New("stuntgres: inactive operation")
	}
	if op.CopyInput.Held() {
		return op.FatalErrorLocked(op.CopyInput.effectiveLocked(op).Err())
	}
	return op.FatalErrorLocked(op.Ctx.Err())
}

// TransactionAuthority checks that op belongs to domain and is a live member
// of its live session. Membership is transaction admission authority, not
// numeric/session identity. Context remains a separate check: an accepted Go
// commit canceled after admission must retain its existing failed-end/discard
// disposition.
func TransactionAuthority(domain *ids.Domain, op *Operation) error {
	if op == nil || op.Self != op || op.Session == nil || op.Session.SessionToken.Domain() != domain || op.Session.SessionToken.IsDetached() {
		return errors.New("stuntgres: foreign or missing operation")
	}
	op.Session.Mu.Lock()
	defer op.Session.Mu.Unlock()
	return transactionAuthorityLocked(op)
}

// PublicationOperationLocked is TransactionAuthority under Session.Mu plus
// the context check publication needs. Caller holds Session.Mu; row and
// catalog publication additionally hold Engine.mu.
func PublicationOperationLocked(domain *ids.Domain, op *Operation) error {
	if op == nil || op.Self != op || op.Session == nil || op.Session.SessionToken.Domain() != domain || op.Session.SessionToken.IsDetached() {
		return errors.New("stuntgres: foreign or missing operation")
	}
	if err := transactionAuthorityLocked(op); err != nil {
		return err
	}
	return op.FatalErrorLocked(op.Ctx.Err())
}

func transactionAuthorityLocked(op *Operation) error {
	sess := op.Session
	if op.Released || sess.State != Live {
		if sess.Timeouts.Fatal != nil {
			copy := *sess.Timeouts.Fatal
			return &copy
		}
		return errors.New("stuntgres: inactive operation")
	}
	if _, ok := sess.Operations[op]; !ok {
		return errors.New("stuntgres: inactive operation")
	}
	return nil
}
func nilResource(owner SessionResource) bool {
	if owner == nil {
		return true
	}
	v := reflect.ValueOf(owner)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	}
	return false
}
func (op *Operation) Attach(kind ResourceKind, owner SessionResource) (ResourceHandle, error) {
	if op == nil || op.Self != op || op.Session == nil || kind >= resourceKinds || nilResource(owner) {
		return ResourceHandle{}, errors.New("stuntgres: invalid session attachment")
	}
	s := op.Session
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if err := op.Ctx.Err(); err != nil {
		return ResourceHandle{}, err
	}
	if op.Released || (s.State != Live && !(op.private && s.State == Initializing)) || s.detaching {
		return ResourceHandle{}, errors.New("stuntgres: inactive attachment lease")
	}
	if s.Resources[kind] != nil {
		return ResourceHandle{}, errors.New("stuntgres: duplicate session attachment")
	}
	if s.Serial == ^uint64(0) {
		return ResourceHandle{}, errors.New("stuntgres: resource identity exhausted")
	}
	s.Serial++
	h := ResourceHandle{s.SessionToken, kind, s.Serial}
	s.Resources[kind] = &resourceEntry{h, owner}
	return h, nil
}
func (s *Session) Detach(h ResourceHandle, reason EndReason) error {
	s.Mu.Lock()
	if h.Session != s.SessionToken || h.kind >= resourceKinds || h.serial == 0 {
		s.Mu.Unlock()
		return errors.New("stuntgres: foreign resource handle")
	}
	if s.Removed[h] {
		s.Mu.Unlock()
		return nil
	}
	entry := s.Resources[h.kind]
	if entry == nil || entry.Handle != h {
		s.Mu.Unlock()
		return errors.New("stuntgres: stale resource handle")
	}
	if s.State != Live || s.Leases != 0 || s.detaching {
		s.Mu.Unlock()
		return errors.New("stuntgres: session detach requires quiescence")
	}
	s.detaching = true
	s.Resources[h.kind] = nil
	s.Mu.Unlock()
	err := entry.Owner.EndSession(s.SessionToken, reason)
	s.Mu.Lock()
	s.Removed[h] = true
	if err != nil {
		s.cleanupErrors = append(s.cleanupErrors, err)
	}
	s.detaching = false
	s.Cond.Broadcast()
	s.Mu.Unlock()
	return err
}
func (s *Session) RequestEnd(reason EndReason) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	s.requestEndLocked(reason)
}

func (s *Session) RequestEndCause(reason EndReason, cause DisconnectCause) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	s.requestEndCauseLocked(reason, cause)
}

// ReserveDisconnectCause retains a genuine terminal transport/protocol
// decision before output/cancellation, without starting cleanup or waking the
// socket interrupter. It does not classify an ordinary statement FATAL.
func (s *Session) ReserveDisconnectCause(cause DisconnectCause) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	s.reserveDisconnectCauseLocked(cause)
}
func (s *Session) reserveDisconnectCauseLocked(cause DisconnectCause) {
	if !s.disconnectSelected {
		s.DisconnectCause, s.disconnectSelected = cause, true
	}
}

// EndRequested wakes observers as soon as ending is requested, before leases
// drain. Check reports the authoritative reason; WaitEnd still joins cleanup.
func (s *Session) EndRequested() <-chan struct{} {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if s.endRequested == nil {
		s.endRequested = make(chan struct{})
		if s.State == Ending || s.State == Ended {
			close(s.endRequested)
		}
	}
	return s.endRequested
}

func (s *Session) requestEndLocked(reason EndReason) {
	cause := DisconnectNormal
	switch reason {
	case Abandoned, InvalidConnection:
		cause = DisconnectAbandoned
	case Terminated:
		cause = DisconnectKilled
	}
	s.requestEndCauseLocked(reason, cause)
}

func (s *Session) requestEndCauseLocked(reason EndReason, disconnect DisconnectCause) {
	if s.State == Ending || s.State == Ended {
		return
	}
	s.State = Ending
	if s.endRequested != nil {
		close(s.endRequested)
	}
	s.Reason = reason
	s.reserveDisconnectCauseLocked(disconnect)
	s.Timeouts.Transaction.Stop()
	s.Timeouts.Idle.Stop()
	var cause error
	if s.Timeouts.Fatal != nil {
		cause = s.Timeouts.Fatal
	}
	for op := range s.Operations {
		op.Cancel(cause)
		if op.CopyInput.cancel != nil {
			op.CopyInput.cancel(cause)
		}
	}
	go s.end()
}
func (s *Session) end() {
	s.Mu.Lock()
	for s.Leases != 0 || s.detaching {
		s.Cond.Wait()
	}
	for _, kind := range [...]ResourceKind{
		Transaction,
		Notifications,
		Cursors,
		ExternalSQL,
		PreparedSQL,
		Temporary,
		AdvisorySession,
		Settings,
		Authorization,
		SepgsqlSecurity,
	} {
		entry := s.Resources[kind]
		if entry == nil {
			continue
		}
		s.Resources[kind] = nil
		s.Mu.Unlock()
		err := entry.Owner.EndSession(s.SessionToken, s.Reason)
		if kind == Transaction {
			// The transaction callback has returned and released its admission
			// lock. Maintenance never runs inside a SessionResource callback.
			err = errors.Join(err, s.Host.EndMaintenance(s))
		}
		s.Mu.Lock()
		s.Removed[entry.Handle] = true
		if err != nil {
			s.cleanupErrors = append(s.cleanupErrors, err)
		}
	}
	// Always drain deferred host work, even if no Transaction resource was
	// attached or a quiescent caller detached it earlier.
	s.Mu.Unlock()
	s.Host.DrainStatistics(s)
	s.Mu.Lock()
	s.result = errors.Join(s.cleanupErrors...)
	s.Host.Unregister(s.SessionToken, s)
	s.State = Ended
	close(s.Completed)
	s.Mu.Unlock()
}
func (s *Session) WaitEnd(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.Completed:
		s.Mu.Lock()
		defer s.Mu.Unlock()
		return s.result
	}
}
func (s *Session) Reuse(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if s.State != Live {
		return fmt.Errorf("stuntgres: session is not reusable")
	}
	return nil
}
func (s *Session) IsLive() bool { s.Mu.Lock(); defer s.Mu.Unlock(); return s.State == Live }
