package remote_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/remote"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqltype"
)

func TestPostgresFDWOwner(t *testing.T) {
	e := engine.New()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	owner := remote.NewHolder(op.Session)
	if _, err := op.Attach(session.ExternalSQL, owner); err != nil {
		t.Fatal(err)
	}
	read := e.CatalogRead()
	state := catalog.CloneState(read.State())
	server := &catalog.ForeignObject{ObjectAddress: ids.ObjectAddress{ClassID: ids.ForeignServerClassID, ObjectID: 64101}, ObjectRevision: 1, ObjectName: "owner-unit-server"}
	mapping := &catalog.ForeignObject{ObjectAddress: ids.ObjectAddress{ClassID: ids.ForeignMappingClassID, ObjectID: 64102}, ObjectRevision: 1, Server: server.Address()}
	state.SetDescriptor(server.Address(), server)
	state.SetDescriptor(mapping.Address(), mapping)
	read = read.WithState(state)
	bytea, ok := read.LookupType(sqltype.Bytea)
	if !ok {
		t.Fatal("missing builtin bytea")
	}
	ctx, cancel := context.WithTimeout(op.Context(), 10*time.Second)
	defer cancel()
	entered, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var unblock sync.Once
	free := func() { unblock.Do(func() { close(release) }) }
	defer free()
	failure := errors.New("negative-only late transport failure")
	provider := &catalog.ExternalSQLProviderDefinition{Name: "negative-only", Version: "1", Provider: rejectingDblinkOpen(func(ctx context.Context) error {
		close(entered)
		<-ctx.Done()
		close(canceled)
		<-release
		return failure
	})}
	identity := remote.PostgresIdentity{Key: remote.PostgresKey{Database: read.CatalogOwner(), Epoch: read.Epoch(), Provider: provider, Mapping: mapping.Address().ObjectID}, Server: server.Address().ObjectID, ServerRevision: 1, MappingRevision: 1, Keep: true}
	pending, lease, err := owner.BeginPostgres(ctx, op, identity, catalog.ExternalSQLConnectRequest{}, bytea)
	if err != nil || pending == nil || lease != nil {
		t.Fatal("pending reservation", pending, lease, err)
	}
	finished := make(chan error, 1)
	joined := make(chan struct{})
	go func() { defer close(joined); _, err := pending.Open(); pending.Finish(); finished <- err }()
	var cleanupJoined <-chan struct{}
	defer func() {
		cancel()
		free()
		guard, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		select {
		case <-joined:
		case <-guard.Done():
			t.Error("late negative Open did not join")
		}
		if cleanupJoined != nil {
			select {
			case <-cleanupJoined:
			case <-guard.Done():
				t.Error("invalidation cleanup did not join")
			}
		}
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, exists := owner.PostgresInfo(identity.Key); exists {
		t.Fatal("pending Open fabricated published connection identity")
	}
	otherEngine := engine.New()
	if unrelated := owner.InvalidatePostgres(otherEngine.CatalogRead(), true); !unrelated.Empty() {
		t.Fatal("replacement selected another database's pending ownership")
	}
	select {
	case <-canceled:
		t.Fatal("unrelated replacement canceled the admitted pending child")
	default:
	}
	// A genuine revision change invalidates a pending member of this Owner.
	next := catalog.CloneState(read.State())
	changed := *server
	changed.ObjectRevision = 2
	next.SetDescriptor(server.Address(), &changed)
	cleanup := owner.InvalidatePostgres(read.WithState(next), false)
	closed := make(chan error, 1)
	cleanupDone := make(chan struct{})
	cleanupJoined = cleanupDone
	go func() { defer close(cleanupDone); closed <- cleanup.Close() }()
	select {
	case <-canceled:
	case <-ctx.Done():
		t.Fatal("revision change did not cancel pending child", ctx.Err())
	}
	select {
	case err := <-closed:
		t.Fatal("cleanup failed to join pending Open", err)
	default:
	}
	if published, err := pending.Publish(); err == nil || published != nil {
		t.Fatal("invalidated generation published a lease")
	}
	free()
	select {
	case err := <-finished:
		if !errors.Is(err, failure) {
			t.Fatal("negative host error identity changed", err)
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
	if _, exists := owner.PostgresInfo(identity.Key); exists {
		t.Fatal("failed late return became cached")
	}
	identity.ServerRevision = 2
	nextPending, nextLease, err := owner.BeginPostgres(ctx, op, identity, catalog.ExternalSQLConnectRequest{}, bytea)
	if err != nil || nextPending == nil || nextLease != nil {
		t.Fatal("invalidation retired the reusable session owner", err)
	}
	nextPending.Finish()
	other, otherDone := enginetest.RoleOperation(t, otherEngine, "postgres")
	defer otherDone()
	if pending, lease, err := owner.BeginPostgres(ctx, other, identity, catalog.ExternalSQLConnectRequest{}, bytea); err == nil || pending != nil || lease != nil {
		t.Fatal("foreign physical operation admitted")
	}
}

type postgresManagementProvider map[uint32]catalog.ExternalSQLConnection

func (p postgresManagementProvider) Open(_ context.Context, request catalog.ExternalSQLConnectRequest) (catalog.ExternalSQLConnection, error) {
	if wire := p[request.MappingOID]; wire != nil {
		return wire, nil
	}
	return nil, errors.New("unexpected owner test Open")
}

type postgresManagementWire struct {
	pid              int32
	commands, closes int
	close            func() error
}

func (w *postgresManagementWire) Info() catalog.ExternalSQLConnectionInfo {
	return catalog.ExternalSQLConnectionInfo{BackendPID: w.pid}
}
func (w *postgresManagementWire) Close(context.Context) error {
	w.closes++
	if w.close != nil {
		return w.close()
	}
	return nil
}
func (w *postgresManagementWire) Execute(context.Context, string) ([]catalog.ExternalSQLResult, error) {
	w.commands++
	return nil, errors.New("unexpected owner test Execute")
}
func (w *postgresManagementWire) Cancel(context.Context) error {
	w.commands++
	return errors.New("unexpected owner test Cancel")
}
func (w *postgresManagementWire) DrainNotifications(context.Context) ([]catalog.ExternalSQLNotification, error) {
	w.commands++
	return nil, errors.New("unexpected owner test notification drain")
}

type postgresManagementStatusWire struct {
	*postgresManagementWire
	check func() (closed, known bool)
}

func (w *postgresManagementStatusWire) CheckClosed() (closed, known bool) {
	return w.check()
}

func TestPostgresFDWConnectionManagement(t *testing.T) {
	e := engine.New()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	peer, finishPeer := enginetest.RoleOperation(t, e, "postgres")
	defer finishPeer()
	owner := remote.NewHolder(op.Session)
	if _, err := op.Attach(session.ExternalSQL, owner); err != nil {
		t.Fatal(err)
	}
	ctx := op.Context()
	read := e.CatalogRead()
	bytea, ok := read.LookupType(sqltype.Bytea)
	if !ok {
		t.Fatal("missing builtin bytea")
	}
	wires := make(postgresManagementProvider)
	provider := &catalog.ExternalSQLProviderDefinition{Name: "owned", Version: "1", Provider: wires}
	otherProvider := &catalog.ExternalSQLProviderDefinition{Name: provider.Name, Version: provider.Version, Provider: wires}
	snapshot := func(actor *session.Operation, view catalog.Read) ([]remote.PostgresConnectionSnapshot, error) {
		e.Mu.Lock()
		defer e.Mu.Unlock()
		op.Session.Mu.Lock()
		defer op.Session.Mu.Unlock()
		return owner.PostgresConnectionsLocked(actor, view, provider)
	}
	list := func(view catalog.Read) []remote.PostgresConnectionSnapshot {
		t.Helper()
		rows, err := snapshot(op, view)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	detach := func(view catalog.Read, server ids.OID) remote.PostgresDisconnectSelection {
		t.Helper()
		e.Mu.Lock()
		defer e.Mu.Unlock()
		op.Session.Mu.Lock()
		defer op.Session.Mu.Unlock()
		selected, err := owner.DetachPostgresConnectionsLocked(op, view, provider, server)
		if err != nil {
			t.Fatal(err)
		}
		return selected
	}
	if rows := list(read); rows != nil {
		t.Fatal("empty holder allocated or reported rows", rows)
	}
	if rows, err := snapshot(peer, read); err == nil || rows != nil {
		t.Fatal("accepted a different physical session", rows, err)
	}
	otherRead := engine.New().CatalogRead()
	if rows, err := snapshot(op, otherRead); err == nil || rows != nil {
		t.Fatal("accepted a foreign database read", rows, err)
	}

	const server, unrelated = ids.OID(65001), ids.OID(65002)
	const (
		activeID = 65100 + iota
		invalidID
		idleID
		unrelatedID
		detachedID
		pendingID
		futureID
		foreignProviderID
		foreignOwnerID
		genericID
		dblinkID
	)
	state := catalog.CloneState(read.State())
	for _, oid := range []ids.OID{server, unrelated} {
		address := ids.ObjectAddress{ClassID: ids.ForeignServerClassID, ObjectID: oid}
		state.SetDescriptor(address, &catalog.ForeignObject{ObjectAddress: address, ObjectRevision: 1})
	}
	for mapping := ids.OID(activeID); mapping <= foreignOwnerID; mapping++ {
		oid := server
		if mapping == unrelatedID {
			oid = unrelated
		}
		address := ids.ObjectAddress{ClassID: ids.ForeignMappingClassID, ObjectID: mapping}
		state.SetDescriptor(address, &catalog.ForeignObject{
			ObjectAddress: address, ObjectRevision: 1, Server: ids.ObjectAddress{ClassID: ids.ForeignServerClassID, ObjectID: oid},
		})
	}
	read = read.WithState(state)
	identity := func(server, mapping ids.OID) remote.PostgresIdentity {
		return remote.PostgresIdentity{
			Key:    remote.PostgresKey{Database: read.CatalogOwner(), Epoch: read.Epoch(), Provider: provider, Mapping: mapping},
			Server: server, ServerRevision: 1, MappingRevision: 1, Keep: true,
		}
	}
	open := func(id remote.PostgresIdentity, wire catalog.ExternalSQLConnection) *remote.PostgresOpen {
		t.Helper()
		wires[uint32(id.Key.Mapping)] = wire
		e.Mu.Lock()
		p, lease, err := owner.BeginPostgres(ctx, op, id, catalog.ExternalSQLConnectRequest{MappingOID: uint32(id.Key.Mapping)}, bytea)
		e.Mu.Unlock()
		if err != nil || p == nil || lease != nil {
			t.Fatal("expected new stock reservation", p, lease, err)
		}
		if _, err := p.Open(); err != nil {
			p.Finish()
			t.Fatal(err)
		}
		return p
	}
	publish := func(p *remote.PostgresOpen, idle bool) *remote.PostgresLease {
		t.Helper()
		defer p.Finish()
		e.Mu.Lock()
		lease, err := p.Publish()
		e.Mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		if idle {
			if err := lease.Release(ctx, true); err != nil {
				t.Fatal(err)
			}
		}
		return lease
	}
	active := &postgresManagementWire{pid: 41}
	invalid := &postgresManagementWire{pid: 42}
	idle := &postgresManagementWire{pid: 43}
	untouched := &postgresManagementWire{pid: 44}
	detached := &postgresManagementWire{pid: 45}
	pending := &postgresManagementWire{pid: 46}
	future := &postgresManagementWire{pid: 47}
	otherBound := &postgresManagementWire{pid: 48}
	otherOwner := &postgresManagementWire{pid: 49}
	generic := &postgresManagementWire{pid: 50}
	dblink := &postgresManagementWire{pid: 51}
	checks := 0
	status := &postgresManagementStatusWire{postgresManagementWire: invalid, check: func() (bool, bool) {
		checks++
		rows, err := snapshot(op, read)
		return len(rows) != 0, err == nil
	}}
	activeLease := publish(open(identity(server, activeID), active), false)
	invalidLease := publish(open(identity(server, invalidID), status), false)
	publish(open(identity(server, idleID), idle), true)
	publish(open(identity(unrelated, unrelatedID), untouched), true)
	publish(open(identity(server, detachedID), detached), true)
	waiting := open(identity(server, pendingID), pending)
	finishWaiting := sync.OnceFunc(waiting.Finish)
	defer finishWaiting()
	futureIdentity := identity(server, futureID)
	futureIdentity.Key.Epoch++
	foreignProvider := identity(server, foreignProviderID)
	foreignProvider.Key.Provider = otherProvider
	publish(open(foreignProvider, otherBound), true)
	foreignOwner := identity(server, foreignOwnerID)
	foreignOwner.Key.Database = otherRead.CatalogOwner()
	publish(open(foreignOwner, otherOwner), true)
	wires[genericID] = generic
	capability := owner.Capability(op, provider, catalog.ForeignRequest{MappingOID: genericID})
	if _, err := capability.Open(catalog.ExternalSQLExecutionContext(ctx, capability), catalog.ExternalSQLConnectRequest{}); err != nil {
		t.Fatal(err)
	}
	wires[dblinkID] = dblink
	blink, err := owner.BeginDblink(ctx, op, provider, catalog.ExternalSQLConnectRequest{ConninfoPresent: true, MappingOID: dblinkID}, "other-kind", true)
	if err != nil {
		t.Fatal(err)
	}
	func() {
		defer blink.Finish()
		if _, err := blink.Open(); err != nil {
			t.Fatal(err)
		}
		e.Mu.Lock()
		_, err := blink.Publish()
		e.Mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
	}()

	edited := catalog.CloneState(state)
	for _, mapping := range []ids.OID{invalidID, detachedID} {
		address := ids.ObjectAddress{ClassID: ids.ForeignMappingClassID, ObjectID: mapping}
		prior, _ := read.Foreign(address)
		successor := *prior
		successor.ObjectRevision++
		edited.SetDescriptor(address, &successor)
	}
	current := read.WithState(edited)
	e.Mu.Lock()
	op.Session.Mu.Lock()
	invalidation := owner.InvalidatePostgres(current, false)
	op.Session.Mu.Unlock()
	e.Mu.Unlock()
	defer func() {
		if err := invalidation.Close(); err != nil {
			t.Error(err)
		}
	}()
	publish(open(futureIdentity, future), true)
	captured := make(map[ids.OID]remote.PostgresConnectionSnapshot)
	for _, row := range list(current) {
		captured[row.Mapping] = row
	}
	for _, row := range list(read) {
		if row.Mapping == invalidID && row.Valid {
			t.Fatal("invalidation was not sticky after the old definition returned")
		}
	}
	if len(captured) != 4 || !captured[activeID].Valid || !captured[activeID].UsedInXact ||
		captured[invalidID].Valid || !captured[invalidID].UsedInXact || captured[invalidID].BackendPID != invalid.pid ||
		!captured[idleID].Valid || captured[idleID].UsedInXact || captured[unrelatedID].Server != unrelated {
		t.Fatal("incorrect stock snapshot", captured)
	}
	if checks != 0 || detached.closes != 0 {
		t.Fatal("snapshot did physical work")
	}
	if closed, known, err := captured[activeID].CheckClosed(ctx); closed || known || err != nil {
		t.Fatal("unsupported status must be unknown", closed, known, err)
	}
	if closed, known, err := captured[invalidID].CheckClosed(ctx); !closed || !known || err != nil || checks != 1 {
		t.Fatal("passive probe lost status or held owner locks", closed, known, err, checks)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := captured[invalidID].CheckClosed(canceled); !errors.Is(err, context.Canceled) || checks != 1 {
		t.Fatal("canceled status invoked host", err, checks)
	}
	fakeCapability := owner.Capability(op, otherProvider, catalog.ForeignRequest{})
	if _, _, err := captured[invalidID].CheckClosed(catalog.ExternalSQLExecutionContext(ctx, fakeCapability)); err == nil || checks != 1 {
		t.Fatal("foreign provider status context admitted", err, checks)
	}

	hostFailure := errors.New("host close failure")
	idle.close = func() error {
		rows, err := snapshot(op, current)
		if err != nil {
			return err
		}
		if len(rows) != 3 {
			return errors.New("idle handle still visible in provider Close")
		}
		return hostFailure
	}
	selected := detach(current, server)
	if len(selected.InUse) != 2 || selected.InUse[0] != server || selected.InUse[1] != server ||
		idle.closes != 0 || active.closes != 0 || invalid.closes != 0 {
		t.Fatal("selection closed a handle or missed a busy mapping", selected.InUse)
	}
	if closed, err := selected.Close(); closed || !errors.Is(err, hostFailure) || idle.closes != 1 {
		t.Fatal("host failure changed or close was not joined", closed, err, idle.closes)
	}
	repeated := detach(current, server)
	if closed, err := repeated.Close(); closed || err != nil || len(repeated.InUse) != 2 || idle.closes != 1 {
		t.Fatal("detached idle handle selected twice", closed, err, repeated.InUse, idle.closes)
	}
	if err := invalidation.Close(); err != nil || detached.closes != 1 {
		t.Fatal("invalidated idle handle closed by the wrong selection", err, detached.closes)
	}
	if untouched.closes != 0 || pending.closes != 0 || future.closes != 0 || otherBound.closes != 0 ||
		otherOwner.closes != 0 || generic.closes != 0 || dblink.closes != 0 {
		t.Fatal("named selection reached unrelated ownership")
	}
	e.Mu.Lock()
	pendingLease, err := waiting.Publish()
	e.Mu.Unlock()
	finishWaiting()
	if err != nil {
		t.Fatal("disconnect affected pending publication", err)
	}
	if err := pendingLease.Release(ctx, true); err != nil {
		t.Fatal(err)
	}
	all := detach(current, 0)
	if closed, err := all.Close(); !closed || err != nil || len(all.InUse) != 2 || pending.closes != 1 || untouched.closes != 1 {
		t.Fatal("all did not close precisely idle published stock handles", closed, err, all.InUse)
	}
	if err := invalidLease.Release(ctx, true); err != nil || invalid.closes != 1 {
		t.Fatal("invalidated active lease did not settle once", err, invalid.closes)
	}
	if closed, known, err := captured[invalidID].CheckClosed(ctx); closed || known || err != nil || checks != 1 {
		t.Fatal("retired snapshot entered provider", closed, known, err, checks)
	}
	if err := activeLease.Release(ctx, true); err != nil || active.closes != 0 {
		t.Fatal("healthy active lease was not retained", err, active.closes)
	}
	next := catalog.CloneState(edited)
	next.SetEpoch(futureIdentity.Key.Epoch)
	rows := list(current.WithState(next))
	if len(rows) != 1 || rows[0].Mapping != futureID || future.closes != 0 {
		t.Fatal("different incarnation was not isolated", rows, future.closes)
	}
	closing := detach(current, server)
	e.Mu.Lock()
	op.Session.Mu.Lock()
	retirement := owner.InvalidatePostgres(current, true)
	op.Session.Mu.Unlock()
	e.Mu.Unlock()
	if closed, err := closing.Close(); !closed || err != nil {
		t.Fatal("retirement interfered with an already-selected idle close", closed, err)
	}
	if err := retirement.Close(); err != nil || active.closes != 1 || detached.closes != 1 {
		t.Fatal("retirement failed to join physical closure exactly once", err, active.closes, detached.closes)
	}
	for _, wire := range []*postgresManagementWire{active, invalid, idle, untouched, detached, pending, future, otherBound, otherOwner, generic, dblink} {
		if wire.commands != 0 {
			t.Fatal("management issued protocol work", wire.pid, wire.commands)
		}
	}
}
