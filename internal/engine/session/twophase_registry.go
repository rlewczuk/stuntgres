package session

import (
	"errors"
	"iter"
	"time"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/logical"
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/sqlstate"
)

// TwoPhaseTransaction is a transaction detached by PREPARE TRANSACTION. The
// registry owns these roots and the original lock/SSI identity after detach;
// no session attachment is consulted to authorize completion.
type TwoPhaseTransaction struct {
	GID         string
	Owner       authorization.PrincipalRef
	Ref         ids.TxRef
	TwoPhase    time.Time
	Database    string
	Ticket      *lock.Ticket
	Writes      map[ids.ObjectAddress][]storage.RowVersion
	GinRevision uint64 // Detached physical-placement publication fence.
	Deletes     map[ids.ObjectAddress]*visibility.PrivateDeletes
	Stats       statistics.Ledger
	Catalog     *Journal
	Claimed     bool
	Roots       map[ids.ObjectAddress]visibility.Root
	Frontier    ids.CommitSeq
	Options     TxOptions
	// LogicalChanges are the prepared transaction's captured changes;
	// LogicalTxn is its history content once PREPARE recorded it.
	LogicalChanges []logical.Change
	LogicalTxn     *logical.Transaction
}

// TwoPhasePublish is the 2PC phase of one publication: PREPARE installs
// Entry for Origin (Preparing), COMMIT PREPARED finishes a claimed Entry.
// Origin is only the preparing transaction owner: physical replication-origin
// context is neither copied nor transferred. Completion uses the live finisher.
type TwoPhasePublish struct {
	Entry                 *TwoPhaseTransaction
	Preparing             bool
	Origin                *TransactionOwner
	TemporaryReservations []ids.ObjectAddress
}

// TwoPhaseRegistry maps global transaction identifiers to prepared
// transactions. Its zero value is empty. Every method runs under the
// cluster-shared Engine.mu and takes no lock.
type TwoPhaseRegistry struct {
	entries map[string]*TwoPhaseTransaction
}

// Lookup returns the entry for gid, or nil.
func (r *TwoPhaseRegistry) Lookup(gid string) *TwoPhaseTransaction { return r.entries[gid] }

func (r *TwoPhaseRegistry) Len() int { return len(r.entries) }

// All yields every entry in map order.
func (r *TwoPhaseRegistry) All() iter.Seq2[string, *TwoPhaseTransaction] {
	return func(yield func(string, *TwoPhaseTransaction) bool) {
		for gid, entry := range r.entries {
			if !yield(gid, entry) {
				return
			}
		}
	}
}

// ReserveLocked allocates the map before PREPARE reaches its callback-free
// final installation.
func (r *TwoPhaseRegistry) ReserveLocked() {
	if r.entries == nil {
		r.entries = make(map[string]*TwoPhaseTransaction)
	}
}

// InstallLocked registers entry; ReserveLocked ran first.
func (r *TwoPhaseRegistry) InstallLocked(entry *TwoPhaseTransaction) { r.entries[entry.GID] = entry }

func (r *TwoPhaseRegistry) RemoveLocked(gid string) { delete(r.entries, gid) }

// ClaimLocked reserves gid for COMMIT or ROLLBACK PREPARED by current. The
// errors come in PostgreSQL's order: missing, permission, busy.
func (r *TwoPhaseRegistry) ClaimLocked(gid string, roles authorization.Read, current authorization.PrincipalRef) (*TwoPhaseTransaction, error) {
	entry := r.entries[gid]
	if entry == nil {
		return nil, sqlstate.New("42704", `prepared transaction with identifier "`+gid+`" does not exist`)
	}
	if err := entry.checkFinisher(roles, current); err != nil {
		return nil, err
	}
	if entry.Claimed {
		return nil, sqlstate.New("55000", `prepared transaction with identifier "`+gid+`" is busy`)
	}
	entry.Claimed = true
	return entry, nil
}

// ReleaseLocked returns a claimed entry after a failed completion.
func (r *TwoPhaseRegistry) ReleaseLocked(entry *TwoPhaseTransaction) { entry.Claimed = false }

// PublishPreflightLocked checks that p still matches the registry: a
// preparing origin still owns its block and its GID is free; a finishing
// entry is still registered and claimed. The finishing actor check follows
// separately (CheckActor), because it needs the published roles.
func (r *TwoPhaseRegistry) PublishPreflightLocked(p *TwoPhasePublish) error {
	if p.Preparing {
		if p.Origin.Ref != p.Entry.Ref || !p.Origin.InBlock() {
			return errors.New("stuntgres: stale preparing transaction")
		}
		if r.entries[p.Entry.GID] != nil {
			return sqlstate.New("42710", `transaction identifier "`+p.Entry.GID+`" is already in use`)
		}
		return nil
	}
	if r.entries[p.Entry.GID] != p.Entry || !p.Entry.Claimed {
		return errors.New("stuntgres: stale prepared publication")
	}
	return nil
}

// CheckActor validates current in roles and checks that it may finish p.
func (p *TwoPhaseTransaction) CheckActor(roles authorization.Read, current authorization.PrincipalRef) error {
	if err := roles.ValidatePrincipal(current); err != nil {
		return err
	}
	return p.checkFinisher(roles, current)
}

// checkFinisher admits the preparing role and superusers.
func (p *TwoPhaseTransaction) checkFinisher(roles authorization.Read, current authorization.PrincipalRef) error {
	actor, exists := roles.Find(current)
	if current != p.Owner && (!exists || !actor.Superuser) {
		return &sqlstate.Error{
			Severity:            "ERROR",
			SeverityUnlocalized: "ERROR",
			Code:                "42501",
			Message:             "permission denied to finish prepared transaction",
			Hint:                "Must be superuser or the user that prepared the transaction.",
		}
	}
	return nil
}
