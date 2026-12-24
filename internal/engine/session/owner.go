package session

import (
	"context"
	"errors"
	"sync"
	"time"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/logical"
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/sqltype"
)

type TxState uint8

const (
	TxIdle TxState = iota
	TxImplicit
	TxActive
	TxAborted
)

type Isolation uint8

const (
	DefaultIsolation Isolation = iota
	ReadCommitted
	ReadUncommitted
	RepeatableRead
	Serializable
)

// Stable reports whether the level keeps one snapshot for the transaction.
func (i Isolation) Stable() bool {
	return i == RepeatableRead || i == Serializable
}

type TxOptions struct {
	Isolation     Isolation
	ReadOnly      bool
	Deferrable    bool
	DeferrableSet bool
}

type ownerCopy struct {
	CopyLease *StatementLease // the statement holding the COPY reservation
	CopyDone  chan struct{}
}

type ownerIdentity struct {
	Ticket      *lock.Ticket
	State       TxState
	Ref         ids.TxRef
	Next        ids.TxID
	Command     ids.CommandID
	GinRevision uint64 // Physical placement fence; SQL savepoints never rewind it.
	Start       time.Time
	Entry       TransactionModes
}

type ownerSnapshot struct {
	SnapshotSet     bool
	CurrentSnapshot *sqltype.Snapshot
	Frontier        ids.CommitSeq
	Roots           map[ids.ObjectAddress]visibility.Root
	// Retained with the existing snapshot: sequence metadata and pending-edge
	// eligibility only, never general name-resolution or permission authority.
	SequenceCatalog   *catalog.State
	AccessedTemporary bool
	ExportedSnapshots bool // Sticky for the whole top-level incarnation, not savepoint state.
}

type ownerSession struct {
	TempTablespaces  TempTablespaceSelector
	RetainedMessage  bool           // Admission spans a direct multi-command message.
	ProtocolCycle    *ProtocolCycle // Retention only; never owns admission.
	IdentityEntry    authorization.RoleState
	IdentityCaptured bool
	MessageBorn      bool
}

type ownerSavepoints struct {
	Savepoints      []SavepointMark
	SavepointSerial uint64 // Advanced by every SAVEPOINT, never reset; names foreign savepoints.
}

type TransactionOwner struct {
	ids.TxOwnerMarker
	Admission sync.Mutex
	Mu        sync.Mutex
	Session   *Session
	Extension OwnerSlot // Root extension; see ownerExtensionOf.
	TransactionEffects
	TransactionModes
	ownerCopy
	ownerIdentity
	ownerSnapshot
	ownerSession
	ownerSavepoints
}

// TransactionEffects are a transaction owner's private effects: its row
// versions and deletions, statistics, catalog journal, queued notifications
// and logical changes. A savepoint mark saves them and RollbackToLocked
// restores them; Clear and Abort drop them.
type TransactionEffects struct {
	Writes  map[ids.ObjectAddress][]storage.RowVersion
	Deletes map[ids.ObjectAddress]*visibility.PrivateDeletes
	Stats   statistics.Ledger
	journal *Journal // used only through Journal and InstallJournal
	CommitEffects
}

// CommitEffects are the notifications and logical changes a transaction
// delivers when it commits, in order.
type CommitEffects struct {
	NotificationActions []NotificationAction
	NotificationEvents  []Notification
	// LogicalChanges are the successful statements' captured changes, in order.
	LogicalChanges []logical.Change
}

// TransactionModes are the isolation level, access mode and deferrable mode of
// a transaction.
type TransactionModes struct {
	Isolation  Isolation
	ReadOnly   bool
	Deferrable bool
}

func (s *Session) TransactionState() TxState {
	t := s.Transactions
	t.Mu.Lock()
	defer t.Mu.Unlock()
	return t.State
}

// Unlocked runs call with t.Mu released. The caller holds t.Mu and holds it
// again afterwards, also when call panics, so that its deferred unlock is valid.
// Callbacks of the user run only here or where t.Mu was never taken.
func (t *TransactionOwner) Unlocked(call func()) {
	t.Mu.Unlock()
	defer t.Mu.Lock()
	call()
}

func (t *TransactionOwner) Validate(ref ids.TxRef) error {
	if ref.Domain() != t.Session.SessionToken.Domain() || ref.Session() != t.Session.SessionToken || ref.ID() == 0 || ref.Attachment() != ids.TxOwner(t) {
		return errors.New("stuntgres: foreign or missing transaction reference")
	}
	if t.State == TxIdle || ref != t.Ref {
		return errors.New("stuntgres: stale transaction reference")
	}
	return nil
}

// Admission remains held for ordinary statements. Only a reserved COPY drops
// the mutex across external I/O; every owner mutator waits on its logical lease.
func (t *TransactionOwner) AcquireAdmission(ctx context.Context, op *Operation) error {
	waited := false
	for {
		t.Admission.Lock()
		if t.CopyLease == nil {
			if waited && op != nil {
				if err := ValidateOperation(t.Session.SessionToken.Domain(), op); err != nil {
					t.Admission.Unlock()
					return err
				}
			}
			return nil
		}
		done := t.CopyDone
		t.Admission.Unlock()
		select {
		case <-done:
			waited = true
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Caller holds the transaction mutex where required by existing gates.
func (t *TransactionOwner) InBlock() bool {
	return t.State == TxActive || t.State == TxImplicit && t.RetainsTransaction()
}

// InTransactionBlock excludes retention solely for an extended-protocol cycle.
// Caller holds the transaction mutex where required by existing gates.
func (t *TransactionOwner) InTransactionBlock() bool {
	return t.State == TxActive || t.State == TxImplicit && t.RetainedMessage
}
