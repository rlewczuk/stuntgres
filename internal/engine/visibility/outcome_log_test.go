package visibility

import (
	"testing"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
)

func (f *fixture) wantStatus(when string, xid uint64, want string) {
	f.t.Helper()
	got, known, err := f.reg.TransactionStatusLocked(xid)
	if err != nil || got != want || known != (want != "") {
		f.t.Fatalf("%s: status of %d is %q, %v (%v), want %q", when, xid, got, known, err, want)
	}
}

// assigned starts a transaction with an XID and no lock ticket.
func (f *fixture) assigned() (ids.TxRef, uint64) {
	f.t.Helper()
	ref := f.tx()
	if err := f.reg.AssignTransactionXIDLocked(ref); err != nil {
		f.t.Fatal(err)
	}
	return ref, f.reg.FullXIDLocked(ref)
}

func TestOutcomeLogKeepsStatus(t *testing.T) {
	f := newFixture(t)
	want := make(map[uint64]string)
	for i := range 3 * outcomePageXIDs {
		ref, xid := f.assigned()
		f.reg.EndTransactionLocked(ref, i%3 != 0)
		want[xid] = "committed"
		if i%3 == 0 {
			want[xid] = "aborted"
		}
		f.wantStatus("just ended", xid, want[xid])
	}
	_, running := f.assigned()
	if len(f.reg.History) != 1 {
		t.Fatalf("history keeps %d identities, 1 is running", len(f.reg.History))
	}
	want[running] = "in progress"
	for xid, status := range want {
		f.wantStatus("later", xid, status)
	}
	if pages := len(f.reg.outcomes.pages); pages > 4 {
		t.Fatal("pages for 3 pages of XIDs:", pages)
	}
}

func TestOutcomeLogMovesSubtransactions(t *testing.T) {
	f := newFixture(t)
	ref, top := f.assigned()
	kept := f.reg.AssignChildXIDLocked(ref, top)
	nested := f.reg.AssignChildXIDLocked(ref, kept)
	f.reg.ReleaseChildLocked(nested, kept)
	lost := f.reg.AssignChildXIDLocked(ref, top)
	lostChild := f.reg.AssignChildXIDLocked(ref, lost)
	f.reg.AbortChildLocked(ref, lost)
	for _, when := range []string{"while the parent runs", "after another assignment"} {
		f.wantStatus(when, kept, "in progress")
		f.wantStatus(when, nested, "in progress")
		f.wantStatus(when, lost, "aborted")
		f.wantStatus(when, lostChild, "aborted")
		other, _ := f.assigned()
		f.reg.EndTransactionLocked(other, true)
	}
	f.reg.EndTransactionLocked(ref, true)
	f.assigned()
	if len(f.reg.History) != 1 || len(f.reg.children) != 0 {
		t.Fatal("ended family stays in the history", f.reg.History, f.reg.children)
	}
	for xid, status := range map[uint64]string{top: "committed", kept: "committed", nested: "committed", lost: "aborted", lostChild: "aborted"} {
		f.wantStatus("moved", xid, status)
	}
}

// Between the publication and the release of its locks a transaction still
// counts as in progress, however many XIDs are assigned meanwhile.
func TestOutcomeLogWaitsForOwnership(t *testing.T) {
	f := newFixture(t)
	manager := lock.New(f.domain)
	ref := f.tx()
	ticket, err := manager.Register(ref)
	if err != nil {
		t.Fatal(err)
	}
	f.reg.AttachTicketLocked(ref, ticket)
	if err := f.reg.AssignTransactionXIDLocked(ref); err != nil {
		t.Fatal(err)
	}
	xid := f.reg.FullXIDLocked(ref)
	f.reg.EndTransactionLocked(ref, true)
	for range 3 {
		other, _ := f.assigned()
		f.reg.EndTransactionLocked(other, true)
		f.wantStatus("published", xid, "in progress")
	}
	manager.End(ticket)
	f.wantStatus("released", xid, "committed")
	f.assigned()
	if _, kept := f.reg.History[xid]; kept {
		t.Fatal("released identity stays in the history")
	}
	f.wantStatus("moved", xid, "committed")
}

func TestOutcomeLogBound(t *testing.T) {
	f := newFixture(t)
	old, oldXID := f.assigned()
	f.reg.EndTransactionLocked(old, true)
	_, running := f.assigned()
	f.wantStatus("recent", oldXID, "committed")
	// Far enough for the first page to go, past an epoch boundary.
	f.reg.SetLastAssignedXIDLocked(1<<32 + 100)
	last, lastXID := f.assigned()
	f.reg.EndTransactionLocked(last, false)
	f.assigned()
	f.wantStatus("behind the horizon", oldXID, "")
	f.wantStatus("running behind the horizon", running, "in progress")
	f.wantStatus("new epoch", lastXID, "aborted")
	if len(f.reg.outcomes.pages) != 1 {
		t.Fatal("dropped pages stay", len(f.reg.outcomes.pages))
	}
	// The running transaction blocks its low 32 bits, one epoch later.
	f.reg.SetLastAssignedXIDLocked(1<<32 | running - 1)
	if err := f.reg.PreflightXIDsLocked(1); err == nil {
		t.Fatal("alias of a running transaction accepted")
	}
	if err := f.reg.AssignTransactionXIDLocked(f.tx()); err == nil {
		t.Fatal("alias of a running transaction assigned")
	}
}

func TestOutcomeLogRetention(t *testing.T) {
	var log outcomeLog
	first := uint64(5*outcomePageXIDs + 7)
	log.set(first, ids.TxCommitted)
	log.set(first+outcomePageXIDs, ids.TxAborted)
	if horizon := log.retire(first + outcomeRetention); horizon > first {
		t.Fatal("dropped an XID within the retention", horizon)
	}
	if state, known := log.get(first); !known || state != ids.TxCommitted {
		t.Fatal("lost an outcome", state, known)
	}
	if _, known := log.get(first + 1); known {
		t.Fatal("an unassigned XID has an outcome")
	}
	if horizon := log.retire(first + outcomeRetention + outcomePageXIDs); horizon != 6*outcomePageXIDs {
		t.Fatal("horizon", horizon)
	}
	if _, known := log.get(first); known || len(log.pages) != 1 {
		t.Fatal("the old page stays", len(log.pages))
	}
	if state, known := log.get(first + outcomePageXIDs); !known || state != ids.TxAborted {
		t.Fatal("lost an outcome of the next page", state, known)
	}
	log.set(first, ids.TxCommitted)
	if _, known := log.get(first); known {
		t.Fatal("an outcome behind the horizon came back")
	}
}
