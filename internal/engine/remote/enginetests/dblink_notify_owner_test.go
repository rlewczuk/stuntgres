package remote_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/remote"
	"stuntgres/internal/engine/session"
)

// This probe exercises owner/cancellation boundaries only. It supplies no SQL
// results, endpoint identity or notification payloads.
type notifyOwnerWire struct {
	entered, canceled, release chan struct{}
	drains, closes             atomic.Int32
}

func (w *notifyOwnerWire) Open(context.Context, catalog.ExternalSQLConnectRequest) (catalog.ExternalSQLConnection, error) {
	return w, nil
}

func (*notifyOwnerWire) Execute(context.Context, string) ([]catalog.ExternalSQLResult, error) {
	return nil, errors.New("unexpected owner probe command")
}

func (*notifyOwnerWire) Info() catalog.ExternalSQLConnectionInfo {
	return catalog.ExternalSQLConnectionInfo{}
}

func (*notifyOwnerWire) Cancel(context.Context) error { return nil }

func (w *notifyOwnerWire) Close(context.Context) error {
	w.closes.Add(1)
	return nil
}

func (w *notifyOwnerWire) DrainNotifications(ctx context.Context) ([]catalog.ExternalSQLNotification, error) {
	if w.entered == nil || w.drains.Add(1) != 1 {
		return nil, errors.New("unexpected owner probe drain")
	}
	close(w.entered)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	<-ctx.Done()
	close(w.canceled)
	<-w.release
	return nil, ctx.Err()
}

func TestDblinkNotifyOwnerLookup(t *testing.T) {
	e := engine.New()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	peer, peerDone := enginetest.RoleOperation(t, e, "postgres")
	defer peerDone()
	attach := func(op *session.Operation) *remote.Holder {
		owner := remote.NewHolder(op.Session)
		if _, err := op.Attach(session.ExternalSQL, owner); err != nil {
			t.Fatal(err)
		}
		return owner
	}
	owner, other := attach(op), attach(peer)
	ctx, cancel := context.WithTimeout(op.Context(), 5*time.Second)
	defer cancel()
	request := catalog.ExternalSQLConnectRequest{ConninfoPresent: true, Conninfo: "dbname=not_opened"}
	if pending, err := owner.BeginDblink(ctx, op, nil, request, "", false); err == nil || pending != nil {
		t.Fatal("reservation without a provider", err)
	}
	if owner.LookupDblinkConnection("", false) != nil || owner.LookupDblinkConnection("", true) != nil {
		t.Fatal("absent handle is not a nil interface")
	}
	stage := func(owner *remote.Holder, op *session.Operation, wire *notifyOwnerWire, name string, named bool) *remote.DblinkOpen {
		provider := &catalog.ExternalSQLProviderDefinition{Name: "owner-probe", Version: "1", Provider: wire}
		e.Mu.Lock()
		pending, err := owner.BeginDblink(op.Context(), op, provider, request, name, named)
		e.Mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pending.Open(); err != nil {
			pending.Finish()
			t.Fatal(err)
		}
		return pending
	}
	publish := func(pending *remote.DblinkOpen) {
		defer pending.Finish()
		e.Mu.Lock()
		old, err := pending.Publish()
		e.Mu.Unlock()
		if err != nil || old != nil {
			t.Fatal("cannot publish new owner probe", err)
		}
	}
	publish(stage(owner, op, &notifyOwnerWire{}, "", false))
	unnamed := owner.LookupDblinkConnection("", false)
	if unnamed == nil || owner.LookupDblinkConnection("", true) != nil {
		t.Fatal("named-empty lookup fell back to unnamed")
	}
	publish(stage(owner, op, &notifyOwnerWire{}, "", true))
	if named := owner.LookupDblinkConnection("", true); named == nil || named == unnamed || owner.LookupDblinkConnection("ignored", false) != unnamed {
		t.Fatal("named empty and unnamed slots conflated")
	}
	prefix := strings.Repeat("n", 62)
	wire := &notifyOwnerWire{entered: make(chan struct{}), canceled: make(chan struct{}), release: make(chan struct{})}
	pending := stage(owner, op, wire, prefix+"éfirst", true)
	if owner.LookupDblinkConnection(prefix+"öalt", true) != nil {
		pending.Finish()
		t.Fatal("lookup found an opened but unpublished handle")
	}
	publish(pending)
	captured := owner.LookupDblinkConnection(prefix+"öalt", true)
	publish(stage(other, peer, &notifyOwnerWire{}, prefix+"éfirst", true))
	peerConnection := other.LookupDblinkConnection(prefix, true)
	if captured == nil || captured != owner.LookupDblinkConnection(prefix, true) || peerConnection == nil || captured == peerConnection || other.LookupDblinkConnection("", false) != nil {
		t.Fatal("UTF-8 clipping, publication or physical isolation failed")
	}

	preCanceled, stop := context.WithCancel(ctx)
	stop()
	if _, err := captured.DrainNotifications(preCanceled); !errors.Is(err, context.Canceled) {
		t.Fatal("pre-cancel did not prevent admission", err)
	}
	select {
	case <-wire.entered:
		t.Fatal("pre-canceled call entered callback")
	default:
	}
	drained, closed := make(chan error, 1), make(chan error, 1)
	release := sync.OnceFunc(func() { close(wire.release) })
	var cleanupStarted bool
	defer func() {
		cancel()
		release()
		guard, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		select {
		case <-drained:
		case <-guard.Done():
			t.Error("drain worker did not join")
		}
		if cleanupStarted {
			select {
			case <-closed:
			case <-guard.Done():
				t.Error("cleanup worker did not join")
			}
		}
	}()
	go func() { defer close(drained); _, err := captured.DrainNotifications(ctx); drained <- err }()
	select {
	case <-wire.entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	oldPending := stage(owner, op, &notifyOwnerWire{}, "late", true)
	oldFinish := sync.OnceFunc(func() {
		if err := oldPending.Finish(); err != nil {
			t.Error(err)
		}
	})
	defer oldFinish()
	e.Mu.Lock()
	detached := owner.DetachDblink()
	late, err := oldPending.Publish()
	e.Mu.Unlock()
	if late != nil || !errors.Is(err, ids.ErrCatalogReplaced) || owner.LookupDblinkConnection("late", true) != nil || owner.LookupDblinkConnection(prefix, true) != nil || owner.LookupDblinkConnection("", false) != nil || owner.LookupDblinkConnection("", true) != nil {
		t.Fatal("lookup or publication escaped the detached generation", err)
	}
	oldFinish()
	cleanupStarted = true
	go func() { defer close(closed); closed <- detached.Close() }()
	select {
	case <-wire.canceled:
	case <-ctx.Done():
		t.Fatal("detached close did not cancel admitted drain", ctx.Err())
	}
	select {
	case err := <-closed:
		t.Fatal("cleanup did not join admitted drain", err)
	default:
	}
	publish(stage(owner, op, &notifyOwnerWire{}, prefix+"önew", true))
	fresh := owner.LookupDblinkConnection(prefix, true)
	if fresh == nil || fresh == captured || other.LookupDblinkConnection(prefix, true) != peerConnection {
		t.Fatal("replacement handle or peer did not retain distinct ownership")
	}
	release()
	select {
	case err := <-drained:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("admitted drain lost cancellation", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := captured.DrainNotifications(ctx); err == nil || wire.drains.Load() != 1 || wire.closes.Load() != 1 || owner.LookupDblinkConnection(prefix, true) != fresh {
		t.Fatal("closed capture aliased its replacement", err, wire.closes.Load())
	}
}
