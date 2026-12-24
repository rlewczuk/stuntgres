package fdw

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/session"

	"stuntgres/internal/sqlstate"
	"stuntgres/internal/util"
)

// Transaction is the transaction owner's FDW state, held in the owner's
// root extension. Foreign savepoints are named after the owner's generic
// savepointSerial. Enrollment and disposal keep their existing admission and
// owner-lock rules.
type Transaction struct {
	participants []*Participant
	cleanup      []*Participant
}

type ParticipantKey struct{ Handler, Server, Mapping, Role uint32 }

// SettlementPolicy is copied from the authentic server at enrollment. The
// zero policy keeps generic providers on their synchronous callback path.
type SettlementPolicy struct {
	StockPostgres   bool
	StockServerName string
	ParallelCommit  bool
	ParallelAbort   bool
}

type Participant struct {
	Key          ParticipantKey
	Tx           catalog.ForeignTransaction
	Capabilities catalog.ForeignTransactionCapabilities
	Closed       bool // The provider handle is disposed or terminal settlement was claimed.
	policy       SettlementPolicy
	lost         bool // The enlisted stock transaction was lost before top-level settlement.
}

func CapabilityError() error {
	return sqlstate.New("0A000", "foreign writes require statement and transaction rollback support")
}

func Rollback(ctx context.Context, participants []*Participant) error {
	return settle(ctx, participants, settleRollback, "", nil)
}

// RollbackReporting emits stock cleanup warnings only after the individual
// callbacks have returned, on the operation owner and never on worker threads.
func RollbackReporting(ctx context.Context, participants []*Participant, emit func(sqlstate.Error)) error {
	return settle(ctx, participants, settleRollback, "", emit)
}

func MarkName(id uint64) string { return fmt.Sprintf("stuntgres_sql_%d", id) }

// BeginParticipant runs a provider's handshake for a new participant: it
// checks the capabilities, begins the transaction and replays the owner's
// open savepoint marks. A failure after Begin returned a transaction rolls it
// back unless the stock callback already discarded the lease. The caller holds
// no lock and enlists the participant after revalidating the owner.
func BeginParticipant(
	ctx context.Context,
	provider catalog.ForeignTransactionProvider,
	key ParticipantKey,
	request catalog.ForeignRequest,
	marks []session.SavepointMark,
	policy SettlementPolicy,
) (*Participant, error) {
	capabilities, err := provider.ForeignTransactionCapabilities(ctx, exec.CopyForeignRequest(request))
	if err != nil {
		return nil, exec.ForeignCallbackError(err)
	}
	if !capabilities.StatementRollback || !capabilities.TransactionRollback {
		return nil, CapabilityError()
	}
	if len(marks) != 0 && !capabilities.Savepoints {
		return nil, sqlstate.New("0A000", "foreign transaction does not support savepoints")
	}
	tx, err := provider.BeginForeignTransaction(ctx, exec.CopyForeignRequest(request))
	if err != nil {
		if tx != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx))
		}
		return nil, exec.ForeignCallbackError(err)
	}
	if tx == nil {
		return nil, errors.New("stuntgres: foreign provider returned no transaction")
	}
	if capabilities.Savepoints {
		sp, ok := tx.(catalog.ForeignTransactionSavepoints)
		if !ok {
			_ = tx.Rollback(context.WithoutCancel(ctx))
			return nil, errors.New("stuntgres: foreign savepoint capability has no implementation")
		}
		replayed := false
		defer func() {
			if !replayed {
				util.CleanUpUnwound(func() { _ = tx.Rollback(context.WithoutCancel(ctx)) })
			}
		}()
		for _, mark := range marks {
			err := sp.Savepoint(ctx, MarkName(mark.Serial))
			replayed = err != nil
			if err != nil {
				if !policy.StockPostgres {
					_ = tx.Rollback(context.WithoutCancel(ctx))
				}
				return nil, exec.ForeignCallbackError(err)
			}
		}
		replayed = true
	}
	return &Participant{Key: key, Tx: tx, Capabilities: capabilities, policy: policy}, nil
}

var errTransactionDisposed = errors.New("stuntgres: foreign transaction is already disposed")

// CheckUsable rejects further use of an enlisted participant whose transaction
// is no longer available.
func (p *Participant) CheckUsable() error {
	if p.lost {
		return p.lossError()
	}
	if p.Closed {
		return errTransactionDisposed
	}
	return nil
}

func (p *Participant) lossError() error {
	return sqlstate.New("08000", `connection to server "`+p.policy.StockServerName+`" cannot be used due to abort cleanup failure`)
}

// A failed stock mark transition already discarded the lease. Generic
// providers still need their ordinary cleanup callbacks.
func (p *Participant) noteUnconfirmedMark() {
	if p.policy.StockPostgres {
		p.lost, p.Closed = true, true
	}
}

// BeginStatement starts a statement on an already usable participant.
func (p *Participant) BeginStatement(ctx context.Context) error {
	if err := p.Tx.BeginStatement(ctx); err != nil {
		p.noteUnconfirmedMark()
		return exec.ForeignCallbackError(err)
	}
	return nil
}

// EndStatements ends the statement in each open participant, reporting
// success while primary is nil. On failure stock has already discarded the
// lease; a generic participant rolls back once. The error becomes primary
// only when primary is nil. Cancellation of ctx is ignored. A participant that
// panics rolls back once, and the statement fails in the later ones.
func EndStatements(ctx context.Context, participants []*Participant, primary error) error {
	ctx = catalog.WithoutExternalSQLContext(context.WithoutCancel(ctx))
	next := 0
	defer func() {
		if next < len(participants) {
			util.CleanUpUnwound(
				func() { _ = settle(ctx, participants[next:next+1], settleRollbackAfterMarkFailure, "", nil) },
				func() { _ = EndStatements(ctx, participants[next+1:], util.ErrUnwound) },
			)
		}
	}()
	for ; next < len(participants); next++ {
		p := participants[next]
		if p.Closed {
			continue
		}
		if err := p.Tx.EndStatement(ctx, primary == nil); err != nil {
			if primary == nil {
				primary = exec.ForeignCallbackError(err)
			}
			p.noteUnconfirmedMark()
			if !p.Closed {
				p.Closed = true
				_ = p.Tx.Rollback(ctx)
			}
		}
	}
	return primary
}

// Participant returns the enlisted participant for key, or nil.
func (f *Transaction) Participant(key ParticipantKey) *Participant {
	for _, p := range f.participants {
		if p.Key == key {
			return p
		}
	}
	return nil
}

func (f *Transaction) Enlist(p *Participant) {
	f.participants = append(f.participants, p)
}

func (f *Transaction) HasParticipants() bool { return len(f.participants) != 0 }

// PrepareParticipation distinguishes the released stock refusal from the
// generic refusal. This records demand, not merely planning a foreign scan.
func (f *Transaction) PrepareParticipation() session.ForeignParticipation {
	for _, p := range f.participants {
		if p.policy.StockPostgres {
			return session.PostgresFDWParticipation
		}
	}
	if f.HasParticipants() {
		return session.GenericForeignParticipation
	}
	return session.NoForeignParticipation
}

// Retire moves the participants to cleanup.
func (f *Transaction) Retire() {
	f.cleanup = append(f.cleanup, f.participants...)
	f.participants = nil
}

// RetireAborted queues early abort cleanup without forgetting stock loss.
// The owner can still recover to a local mark but cannot replace a lost
// enlisted transaction. An open stock handle is claimed by the unlocked drain.
func (f *Transaction) RetireAborted() {
	retained := f.participants[:0]
	for _, p := range f.participants {
		if !p.policy.StockPostgres {
			f.cleanup = append(f.cleanup, p)
			continue
		}
		retained = append(retained, p)
		if !p.Closed && !p.lost {
			p.lost = true
			f.cleanup = append(f.cleanup, p)
		}
	}
	if len(retained) == 0 {
		f.participants = nil
	} else {
		clear(f.participants[len(retained):])
		f.participants = retained
	}
}

// TakeCleanup returns and clears the retired participants.
func (f *Transaction) TakeCleanup() []*Participant {
	cleanup := f.cleanup
	f.cleanup = nil
	return cleanup
}

// Commit rejects lost stock before settling any link. A failed Commit callback
// has an unknown outcome: it is never retried or compensated, and the rest
// roll back, also when it panics.
func (f *Transaction) Commit(ctx context.Context) error {
	for _, p := range f.participants {
		if p.lost {
			return p.lossError()
		}
	}
	unwound := true
	defer func() {
		if unwound {
			util.CleanUpUnwound(func() { _ = Rollback(ctx, f.participants) })
		}
	}()
	err := settle(ctx, f.participants, settleCommit, "", nil)
	unwound = false
	if err != nil {
		_ = Rollback(ctx, f.participants)
		return exec.ForeignCallbackError(err)
	}
	return nil
}

func (f *Transaction) Pending() bool {
	for _, p := range f.participants {
		if p.lost || !p.Closed {
			return true
		}
	}
	return false
}

// SettlementAction names the remote action at an owner savepoint boundary.
type SettlementAction uint8

const (
	CreateMark SettlementAction = iota
	RollbackToMark
	ReleaseMark
	ReleaseAbortedMark // Discard a PL mark after its rollback, using abort policy.
	settleCommit
	settleRollback
	settleRollbackAfterMarkFailure
)

// Savepoint applies action to an owner mark in every participant. If a
// callback fails or panics, roll back all participants after the callbacks have
// joined.
func (f *Transaction) Savepoint(ctx context.Context, action SettlementAction, id uint64) error {
	if !f.HasParticipants() {
		return nil
	}
	recovering := action == RollbackToMark || action == ReleaseAbortedMark
	for _, p := range f.participants {
		if p.lost && recovering {
			continue
		}
		if err := p.CheckUsable(); err != nil {
			return err
		}
		if !p.Capabilities.Savepoints {
			return sqlstate.New("0A000", "foreign transaction does not support savepoints")
		}
	}
	unwound := true
	defer func() {
		if unwound {
			util.CleanUpUnwound(func() { _ = settle(ctx, f.participants, settleRollbackAfterMarkFailure, "", nil) })
		}
	}()
	err := settle(ctx, f.participants, action, MarkName(id), nil)
	unwound = false
	if err != nil {
		_ = settle(ctx, f.participants, settleRollbackAfterMarkFailure, "", nil)
		return exec.ForeignCallbackError(err)
	}
	return nil
}

// settle is called under owner admission, with no publication locks. Only
// opted-in stock links are dispatched asynchronously. The owner alone records
// terminal attempts and lost links; workers own only their callback and result slot.
// If a callback panics, the workers join and a rollback still visits the later links.
func settle(ctx context.Context, participants []*Participant, action SettlementAction, name string, emit func(sqlstate.Error)) error {
	ctx = catalog.WithoutExternalSQLContext(ctx)
	rollback := action == settleRollback || action == settleRollbackAfterMarkFailure
	terminal := action == settleCommit || rollback
	abort := rollback || action == RollbackToMark || action == ReleaseAbortedMark
	detachCancel := abort
	var group *sync.WaitGroup
	var pending []error
	var firstWorker int
	var first error
	firstAt := len(participants)
	next, dispatched := 0, false
	defer func() {
		if !dispatched {
			util.CleanUpUnwound(
				func() {
					if group != nil {
						group.Wait()
					}
				},
				func() {
					if rollback {
						_ = settle(ctx, participants[next+1:], action, name, emit)
					}
				},
			)
		}
	}()
	for i, p := range participants {
		next = i
		if terminal {
			if p.Closed {
				continue
			}
			if action == settleRollbackAfterMarkFailure && p.policy.StockPostgres {
				p.lost = true
			}
			p.Closed = true
		} else if p.lost {
			continue // Recovery can still restore the local mark and live peers.
		}
		if detachCancel {
			ctx = context.WithoutCancel(ctx)
			detachCancel = false
		}
		policy := p.policy
		if policy.StockPostgres && ((abort && policy.ParallelAbort) ||
			((action == settleCommit || action == ReleaseMark) && policy.ParallelCommit)) {
			if group == nil {
				group = new(sync.WaitGroup)
				firstWorker = i
				pending = make([]error, len(participants)-i)
			}
			group.Add(1)
			go runParallelSettlement(group, &pending[i-firstWorker], ctx, p.Tx, action, name)
			continue
		}
		err := runSettlement(ctx, p.Tx, action, name)
		if emit != nil && policy.StockPostgres {
			err = extension.ReportPostgresFDWAbortWarning(err, emit)
		}
		if err != nil {
			if !terminal {
				p.noteUnconfirmedMark()
			}
			if first == nil {
				first, firstAt = err, i
				if rollback && group == nil {
					first = exec.ForeignCallbackError(first)
				}
			}
			// Full rollback visits all open links. Any other known failure
			// stops dispatch, with fallback deferred until after the join.
			if !rollback {
				break
			}
		}
	}
	dispatched = true
	if group != nil {
		group.Wait()
		for j, err := range pending {
			i := firstWorker + j
			if terminal && i >= firstAt && emit == nil {
				break
			}
			if emit != nil {
				err = extension.ReportPostgresFDWAbortWarning(err, emit)
			}
			if err == nil {
				continue
			}
			if !terminal {
				participants[i].noteUnconfirmedMark()
			}
			if i < firstAt {
				first, firstAt = err, i
			}
		}
		if rollback && firstAt >= firstWorker {
			first = exec.ForeignCallbackError(first)
		}
	}
	return first
}

func runParallelSettlement(group *sync.WaitGroup, result *error, ctx context.Context, tx catalog.ForeignTransaction, action SettlementAction, name string) {
	defer group.Done()
	*result = runSettlement(ctx, tx, action, name)
}

func runSettlement(ctx context.Context, tx catalog.ForeignTransaction, action SettlementAction, name string) error {
	switch action {
	case settleCommit:
		return tx.Commit(ctx)
	case settleRollback, settleRollbackAfterMarkFailure:
		return tx.Rollback(ctx)
	}
	sp := tx.(catalog.ForeignTransactionSavepoints)
	switch action {
	case CreateMark:
		return sp.Savepoint(ctx, name)
	case RollbackToMark:
		return sp.RollbackTo(ctx, name)
	case ReleaseMark, ReleaseAbortedMark:
		return sp.Release(ctx, name)
	default:
		panic("stuntgres: invalid foreign settlement action")
	}
}
