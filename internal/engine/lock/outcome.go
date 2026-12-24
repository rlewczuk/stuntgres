package lock

import (
	"sync/atomic"

	"stuntgres/internal/engine/ids"
)

// Outcome is the part of a ticket that outlives it: which XID the transaction
// had, whether its ownership has ended and how it completed. Row records,
// MultiXact members and transaction history keep the Outcome and never the
// Ticket, which leads to the transaction owner and its whole session.
type Outcome struct {
	fullXID    atomic.Uint64 // exact canonical phase identity, not an allocator
	ended      atomic.Uint32 // ownership retirement, readable without Manager.mu
	completion atomic.Uint32 // completion recorded before ownership release
	ticket     *Ticket       // guarded by Manager.mu; nil once ownership has ended
}

// AssignedPublicXID is the low half of the assigned XID, zero when unassigned.
func (o *Outcome) AssignedPublicXID() uint32 { return uint32(o.fullXID.Load()) }

// AssignedFullXID is the XID the ticket has now. One ticket can carry several
// XIDs one after another (phases of a concurrent index build).
func (o *Outcome) AssignedFullXID() uint64 { return o.fullXID.Load() }

// OwnershipEnded reports that the ticket has released all its locks.
func (o *Outcome) OwnershipEnded() bool { return o.ended.Load() != 0 }

// CompletionState is the recorded completion. It can precede OwnershipEnded.
func (o *Outcome) CompletionState() ids.TxCompletion {
	return ids.TxCompletion(o.completion.Load())
}

// MirrorCompletion records the completion decided by the publisher.
func (o *Outcome) MirrorCompletion(state ids.TxCompletion) { o.completion.Store(uint32(state)) }

// contribution is the set of modes that the transaction still effectively holds
// on one row version. Caller holds Manager.mu.
func (o *Outcome) contribution(key MultiTuple) uint8 {
	if o == nil || o.ticket == nil {
		return 0
	}
	return o.ticket.multiContributions[key]
}

// holds reports whether the transaction runs and effectively holds mode on key.
// Caller holds Manager.mu.
func (o *Outcome) holds(key MultiTuple, mode MultiMode) bool {
	return o != nil && !o.OwnershipEnded() && o.CompletionState() != ids.TxAborted && o.contribution(key)&(1<<mode) != 0
}

// Outcome is the record of t that may be kept after t has ended,
// nil for no ticket.
func (t *Ticket) Outcome() *Outcome {
	if t == nil {
		return nil
	}
	return t.outcome
}

func (t *Ticket) AssignedPublicXID() uint32               { return t.outcome.AssignedPublicXID() }
func (t *Ticket) MirrorFullXID(xid uint64)                { t.outcome.fullXID.Store(xid) }
func (t *Ticket) AssignedFullXID() uint64                 { return t.outcome.AssignedFullXID() }
func (t *Ticket) OwnershipEnded() bool                    { return t.outcome.OwnershipEnded() }
func (t *Ticket) CompletionState() ids.TxCompletion       { return t.outcome.CompletionState() }
func (t *Ticket) MirrorCompletion(state ids.TxCompletion) { t.outcome.MirrorCompletion(state) }

// retireOwnership cuts the Outcome from its ticket. Caller holds Manager.mu.
func (t *Ticket) retireOwnership() {
	t.outcome.ended.Store(1)
	t.outcome.ticket = nil
}

func (t *Ticket) withOutcome() *Ticket {
	t.outcome = &Outcome{ticket: t}
	return t
}
