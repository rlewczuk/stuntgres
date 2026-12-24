package lock

import (
	"runtime"
	"testing"
	"weak"

	"stuntgres/internal/engine/ids"
)

// sessionStandIn is a transaction owner with a size, as weak pointers need.
type sessionStandIn struct {
	ids.TxOwnerMarker
	state [64]byte
}

// endedRecordOwners leaves a singleton, a two-member row record and its history
// entry behind two ended tickets, and returns only weak pointers to them. It is
// a separate function so that no stack slot of the test keeps the tickets.
//
//go:noinline
func endedRecordOwners(t *testing.T, f *lockFixture) ([]weak.Pointer[Ticket], []weak.Pointer[sessionStandIn]) {
	t.Helper()
	var tickets []weak.Pointer[Ticket]
	var markers []weak.Pointer[sessionStandIn]
	register := func(xid uint64) *Ticket {
		f.next++
		marker := new(sessionStandIn)
		ticket, err := f.m.Register(f.domain.Tx(f.session(), ids.TxID(f.next), f.epoch, marker, uint32(f.next)))
		if err != nil {
			t.Fatal(err)
		}
		ticket.MirrorFullXID(xid)
		tickets, markers = append(tickets, weak.Make(ticket)), append(markers, weak.Make(marker))
		return ticket
	}
	a, b := register(30), register(40)
	shared, single := f.multiTuple(1), f.multiTuple(2)
	f.multiGrant(a, shared, ForKeyShare)
	f.multiEmit(a, shared, MultiKeyShare)
	f.multiGrant(b, shared, ForNoKeyUpdate)
	f.multiEmit(b, shared, MultiNoKeyAction)
	f.multiGrant(b, single, ForUpdate)
	f.multiEmit(b, single, MultiUpdateAction)
	a.MirrorCompletion(ids.TxAborted)
	f.m.End(a)
	b.MirrorCompletion(ids.TxCommitted)
	f.m.End(b)
	return tickets, markers
}

func TestEndedTicketUnreachable(t *testing.T) {
	f := newLockFixture(t)
	tickets, markers := endedRecordOwners(t, f)
	for range 3 {
		runtime.GC()
	}
	for i := range tickets {
		if tickets[i].Value() != nil || markers[i].Value() != nil {
			t.Errorf("ended ticket %d is reachable: ticket %v, owner %v", i, tickets[i].Value() != nil, markers[i].Value() != nil)
		}
	}
	// The raw headers survive their tickets.
	observer := f.tx()
	shared := f.tupleFact(observer, f.multiTuple(1))
	if !shared.Present || !shared.Multi || shared.Active || shared.NewestFullXID != 40 {
		t.Error("ended MultiXact header", shared)
	}
	single := f.tupleFact(observer, f.multiTuple(2))
	if !single.Present || single.Multi || single.Active || single.Xmax != 40 {
		t.Error("ended singleton header", single)
	}
	f.multiWant(shared.Xmax, "30/keysh", "40/nokeyupd")
	runtime.KeepAlive(f)
}
