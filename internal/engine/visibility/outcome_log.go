package visibility

import "stuntgres/internal/engine/ids"

const (
	// outcomePageXIDs is the number of XIDs on one page of outcomeLog.
	outcomePageXIDs = 4096
	// outcomeRetention is how many of the newest XIDs keep their outcome, the
	// default autovacuum_freeze_max_age of PostgreSQL. It bounds the log to
	// about 50 MB.
	outcomeRetention = 200_000_000
)

// outcomePage has two bits for each XID: zero unknown, else ids.TxCompletion.
type outcomePage [outcomePageXIDs / 4]byte

// outcomeLog holds the outcomes of ended transactions and subtransactions,
// like pg_xact. Identities that may still be in progress are in
// Registry.History instead.
type outcomeLog struct {
	pages map[uint64]*outcomePage // by full XID / outcomePageXIDs
	first uint64                  // lowest page that is kept
}

func (l *outcomeLog) set(full uint64, state ids.TxCompletion) {
	number := full / outcomePageXIDs
	if number < l.first {
		return
	}
	page := l.pages[number]
	if page == nil {
		if l.pages == nil {
			l.pages = make(map[uint64]*outcomePage)
		}
		page = new(outcomePage)
		l.pages[number] = page
	}
	slot := full % outcomePageXIDs
	page[slot/4] = page[slot/4]&^(3<<(slot%4*2)) | byte(state)<<(slot%4*2)
}

// get returns false when the outcome of full is unknown.
func (l *outcomeLog) get(full uint64) (ids.TxCompletion, bool) {
	page := l.pages[full/outcomePageXIDs]
	if page == nil {
		return 0, false
	}
	slot := full % outcomePageXIDs
	state := ids.TxCompletion(page[slot/4] >> (slot % 4 * 2) & 3)
	return state, state != 0
}

// retire drops the pages that newest has left behind by outcomeRetention and
// returns the oldest XID that can still have an outcome.
func (l *outcomeLog) retire(newest uint64) uint64 {
	if newest > outcomeRetention {
		if first := (newest - outcomeRetention) / outcomePageXIDs; first > l.first {
			if first-l.first <= uint64(len(l.pages)) {
				for number := l.first; number < first; number++ {
					delete(l.pages, number)
				}
			} else {
				for number := range l.pages {
					if number < first {
						delete(l.pages, number)
					}
				}
			}
			l.first = first
		}
	}
	return l.first * outcomePageXIDs
}

// settleOutcomesLocked moves the identities whose ownership has ended since the
// last assignment from the history to the outcome log, with their
// subtransactions. Each new assignment calls it, so the history holds only
// transactions that are open or were ended since. Caller holds Engine.mu.
func (reg *Registry) settleOutcomesLocked() {
	waiting := reg.ended[:0]
	for _, full := range reg.ended {
		if reg.identityInProgress(full) {
			waiting = append(waiting, full) // published, but its locks are not released
		} else {
			reg.moveOutcome(full)
		}
	}
	reg.ended = waiting
	reg.transactionHorizon = max(reg.transactionHorizon, reg.outcomes.retire(reg.assignedXID))
}

func (reg *Registry) moveOutcome(full uint64) {
	if record, ok := reg.History[full]; ok {
		state := ids.TxAborted
		if record.State == ids.TxCommitted {
			state = ids.TxCommitted
		}
		reg.outcomes.set(full, state)
		delete(reg.History, full)
	}
	for _, child := range reg.children[full] {
		reg.moveOutcome(child)
	}
	delete(reg.children, full)
}

// forgetOutcomesLocked drops all identities. Caller holds Engine.mu.
func (reg *Registry) forgetOutcomesLocked() {
	reg.History, reg.children, reg.ended = nil, nil, nil
	reg.outcomes.pages = nil
}

// lowAliasInProgress reports that a transaction which is still in progress has
// the low 32 bits of the new full XID. It can only be one epoch older.
func (reg *Registry) lowAliasInProgress(full uint64) bool {
	return full >= 1<<32 && reg.identityInProgress(full-1<<32)
}
