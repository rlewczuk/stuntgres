package remote

import (
	"context"
	"errors"
	"iter"
	"sync"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqltype"
)

// PostgresKey is local database-incarnation and authentic mapping authority,
// never a role, DSN, handler name or credential cache key.
type PostgresKey struct {
	Database *catalog.Owner
	Epoch    ids.CatalogEpoch
	Provider *catalog.ExternalSQLProviderDefinition
	Mapping  ids.OID
}
type PostgresIdentity struct {
	Key                             PostgresKey
	Server                          ids.OID
	ServerRevision, MappingRevision ids.DefinitionRevision
	Keep                            bool
}
type postgresEntry struct {
	identity       PostgresIdentity
	connection     *connection
	inUse, invalid bool
}
type PostgresLease struct {
	holder *Holder
	entry  *postgresEntry
	bytea  *sqltype.Descriptor
	once   sync.Once
	err    error
}

func (l *PostgresLease) Connection() catalog.ExternalSQLConnection { return l.entry.connection }
func (l *PostgresLease) ParameterizedConnection() catalog.ExternalSQLParameterizedConnection {
	c := l.entry.connection
	if _, ok := c.raw.(catalog.ExternalSQLParameterizedConnection); !ok {
		return nil
	}
	return c
}
func (l *PostgresLease) ByteaDescriptor() *sqltype.Descriptor { return l.bytea }
func (l *PostgresLease) Release(ctx context.Context, healthy bool) error {
	l.once.Do(func() {
		o := l.holder
		o.mu.Lock()
		l.entry.inUse = false
		close := o.closed || l.entry.invalid || !l.entry.identity.Keep || !healthy
		if close && o.postgres[l.entry.identity.Key] == l.entry {
			delete(o.postgres, l.entry.identity.Key)
		}
		o.mu.Unlock()
		if close {
			l.err = l.entry.connection.Close(ctx)
		}
	})
	return l.err
}

// BeginPostgres runs under Engine.Mu so invalidation cannot miss an admitted
// pending Open. Publish is likewise pure and runs under Engine.Mu, then
// Session.Mu -> Holder.mu. Open/initialization/Finish/cleanup run unlocked.
func (o *Holder) BeginPostgres(
	ctx context.Context,
	op *session.Operation,
	identity PostgresIdentity,
	request catalog.ExternalSQLConnectRequest,
	bytea *sqltype.Descriptor,
) (*PostgresOpen, *PostgresLease, error) {
	if err := session.ValidateOperation(o.session.Token().Domain(), op); err != nil {
		return nil, nil, err
	}
	if op.Session != o.session || identity.Key.Database == nil || identity.Key.Provider == nil || identity.Key.Mapping == 0 || bytea == nil {
		return nil, nil, errors.New("stuntgres: invalid postgres_fdw connection authority")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return nil, nil, errors.New("stuntgres: external SQL owner has ended")
	}
	if entry := o.postgres[identity.Key]; entry != nil {
		if entry.identity.Server != identity.Server ||
			entry.identity.ServerRevision != identity.ServerRevision ||
			entry.identity.MappingRevision != identity.MappingRevision ||
			entry.invalid {
			return nil, nil, ids.ErrCatalogReplaced
		}
		if entry.inUse {
			return nil, nil, errors.New("stuntgres: postgres_fdw mapping already enlisted")
		}
		entry.inUse = true
		return nil, &PostgresLease{holder: o, entry: entry, bytea: bytea}, nil
	}
	child, cancel := context.WithCancel(ctx)
	p := &PostgresOpen{holder: o, op: op, identity: identity, request: request, bytea: bytea, ctx: child, cancel: cancel, done: make(chan struct{})}
	if o.postgresPending == nil {
		o.postgresPending = make(map[*PostgresOpen]struct{})
	}
	o.postgresPending[p] = struct{}{}
	return p, nil, nil
}
func (o *Holder) PostgresInfo(key PostgresKey) (catalog.ExternalSQLConnectionInfo, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	entry := o.postgres[key]
	if entry == nil {
		// Invalidated active transactions retain their old physical handle but
		// must still authenticate every effective PUBLIC-mapping caller.
		for c := range o.connections {
			if c.postgres != nil && c.postgres.inUse && c.postgres.identity.Key == key {
				return c.info, true
			}
		}
		return catalog.ExternalSQLConnectionInfo{}, false
	}
	return entry.connection.info, true
}

// PostgresConnectionSnapshot identifies a published physical handle without
// holding the Holder lock while its optional socket status is observed.
type PostgresConnectionSnapshot struct {
	Server, Mapping   ids.OID
	BackendPID        int32
	Valid, UsedInXact bool
	connection        *connection
}

func (s PostgresConnectionSnapshot) CheckClosed(ctx context.Context) (closed, known bool, err error) {
	return s.connection.checkClosed(ctx)
}

// PostgresConnectionsLocked snapshots this operation's stock handles. The
// caller holds Engine.Mu and Session.Mu; no host method is called here.
func (o *Holder) PostgresConnectionsLocked(op *session.Operation, read catalog.Read, provider *catalog.ExternalSQLProviderDefinition) ([]PostgresConnectionSnapshot, error) {
	if err := o.postgresManagementAuthorityLocked(op, read); err != nil {
		return nil, err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	var snapshots []PostgresConnectionSnapshot
	for c, entry := range o.postgresConnections(read, provider) {
		snapshots = append(snapshots, PostgresConnectionSnapshot{
			Server: entry.identity.Server, Mapping: entry.identity.Key.Mapping,
			BackendPID: c.info.BackendPID, Valid: !entry.invalid, UsedInXact: entry.inUse, connection: c,
		})
	}
	return snapshots, nil
}

// PostgresDisconnectSelection separates busy identities from detached idle
// handles. Close is run after releasing the authority locks.
type PostgresDisconnectSelection struct {
	InUse []ids.OID
	idle  []*connection
}

func (s PostgresDisconnectSelection) Close() (bool, error) {
	return closePostgresConnections(s.idle)
}

// DetachPostgresConnectionsLocked selects all stock handles if server is
// zero, otherwise only handles for that exact server OID. The caller holds
// Engine.Mu and Session.Mu; active transaction leases cannot be detached.
func (o *Holder) DetachPostgresConnectionsLocked(op *session.Operation, read catalog.Read, provider *catalog.ExternalSQLProviderDefinition, server ids.OID) (PostgresDisconnectSelection, error) {
	var selected PostgresDisconnectSelection
	if err := o.postgresManagementAuthorityLocked(op, read); err != nil {
		return selected, err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for c, entry := range o.postgresConnections(read, provider) {
		if server != 0 && server != entry.identity.Server {
			continue
		}
		if entry.inUse {
			selected.InUse = append(selected.InUse, entry.identity.Server)
			continue
		}
		delete(o.postgres, entry.identity.Key)
		selected.idle = append(selected.idle, c)
	}
	return selected, nil
}

func (o *Holder) postgresManagementAuthorityLocked(op *session.Operation, read catalog.Read) error {
	domain := o.session.Token().Domain()
	if op == nil || op.Session != o.session || read.Domain() != domain || read.Epoch() == 0 {
		return errors.New("stuntgres: invalid postgres_fdw connection authority")
	}
	return session.PublicationOperationLocked(domain, op)
}

// Reuse membership is not physical ownership: invalidated active leases
// remain visible, but an idle handle detached for closure does not. Caller
// holds Holder.mu throughout iteration.
func (o *Holder) postgresConnections(read catalog.Read, provider *catalog.ExternalSQLProviderDefinition) iter.Seq2[*connection, *postgresEntry] {
	return func(yield func(*connection, *postgresEntry) bool) {
		if o.closed || provider == nil {
			return
		}
		database, epoch := read.CatalogOwner(), read.Epoch()
		for c := range o.connections {
			entry := c.postgres
			if entry == nil {
				continue
			}
			key := entry.identity.Key
			if key.Database == database && key.Epoch == epoch && key.Provider == provider &&
				(entry.inUse || o.postgres[key] == entry) && !yield(c, entry) {
				return
			}
		}
	}
}

type PostgresOpen struct {
	holder             *Holder
	op                 *session.Operation
	identity           PostgresIdentity
	request            catalog.ExternalSQLConnectRequest
	bytea              *sqltype.Descriptor
	ctx                context.Context
	cancel             context.CancelFunc
	done               chan struct{}
	invalid, published bool // Holder.mu protects invalid; opening goroutine owns published.
	connection         *connection
}

func (p *PostgresOpen) Open() (catalog.ExternalSQLConnectionInfo, error) {
	raw, err := p.identity.Key.Provider.Provider.Open(p.ctx, p.request)
	p.request = catalog.ExternalSQLConnectRequest{}
	err = exec.ForeignCallbackError(err)
	if Nil(raw) {
		if err != nil {
			return catalog.ExternalSQLConnectionInfo{}, err
		}
		return catalog.ExternalSQLConnectionInfo{}, errors.New("stuntgres: external SQL provider returned nil connection")
	}
	p.connection = &connection{holder: p.holder, provider: p.identity.Key.Provider, raw: raw}
	if err != nil {
		return catalog.ExternalSQLConnectionInfo{}, err
	}
	p.connection.info = raw.Info()
	p.connection.info.ProviderVersion = p.identity.Key.Provider.Version
	return p.connection.info, p.ctx.Err()
}
func (p *PostgresOpen) Initialize() error {
	// Do not force a date order: SET datestyle=ISO preserves startup DMY/MDY.
	_, err := p.connection.Execute(
		p.ctx,
		"SET search_path = pg_catalog; SET timezone = 'GMT'; SET datestyle = ISO; SET intervalstyle = postgres; SET extra_float_digits = 3",
	)
	return err
}
func (p *PostgresOpen) Publish() (*PostgresLease, error) {
	o, s := p.holder, p.holder.session
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if err := session.PublicationOperationLocked(s.Token().Domain(), p.op); err != nil {
		return nil, err
	}
	if err := p.ctx.Err(); err != nil {
		return nil, err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if p.invalid || o.closed {
		return nil, ids.ErrCatalogReplaced
	}
	if p.connection == nil || p.published || o.postgres[p.identity.Key] != nil {
		return nil, errors.New("stuntgres: invalid postgres_fdw publication")
	}
	entry := &postgresEntry{identity: p.identity, connection: p.connection, inUse: true}
	p.connection.postgres = entry
	if o.connections == nil {
		o.connections = make(map[*connection]struct{})
	}
	if o.postgres == nil {
		o.postgres = make(map[PostgresKey]*postgresEntry)
	}
	o.connections[p.connection] = struct{}{}
	o.postgres[p.identity.Key] = entry
	p.published = true
	return &PostgresLease{holder: o, entry: entry, bytea: p.bytea}, nil
}
func (p *PostgresOpen) Finish() {
	if !p.published && p.connection != nil {
		_ = p.connection.Close(context.Background())
	}
	p.cancel()
	p.holder.mu.Lock()
	delete(p.holder.postgresPending, p)
	close(p.done)
	p.holder.mu.Unlock()
}

type PostgresCleanup struct {
	connections []*connection
	pending     []*PostgresOpen
}

func (c PostgresCleanup) Empty() bool { return len(c.connections) == 0 && len(c.pending) == 0 }
func postgresIdentityCurrent(identity PostgresIdentity, read catalog.Read) bool {
	if identity.Key.Epoch != read.Epoch() {
		return false
	}
	server, ok := read.Foreign(ids.ObjectAddress{ClassID: ids.ForeignServerClassID, ObjectID: identity.Server})
	if !ok || server.Revision() != identity.ServerRevision {
		return false
	}
	mapping, ok := read.Foreign(ids.ObjectAddress{ClassID: ids.ForeignMappingClassID, ObjectID: identity.Key.Mapping})
	return ok && mapping.Revision() == identity.MappingRevision
}

// InvalidatePostgres detaches idle entries, defers in-use physical close to the
// sole transaction's Release, and cancels/joins pending returns via cleanup.
// Replacement forces in-use closure as its old database incarnation is retired.
func (o *Holder) InvalidatePostgres(read catalog.Read, replacement bool) PostgresCleanup {
	o.mu.Lock()
	defer o.mu.Unlock()
	var cleanup PostgresCleanup
	if replacement {
		// Reuse membership is not ownership: ordinary invalidation has already
		// detached active entries, but their physical connections still belong
		// to this Holder until Release or forced incarnation retirement.
		for owned := range o.connections {
			entry := owned.postgres
			if entry == nil || read.CatalogOwner() != nil && entry.identity.Key.Database != read.CatalogOwner() {
				continue
			}
			entry.invalid = true
			if o.postgres[entry.identity.Key] == entry {
				delete(o.postgres, entry.identity.Key)
			}
			cleanup.connections = append(cleanup.connections, owned)
		}
	} else {
		for key, entry := range o.postgres {
			if read.CatalogOwner() != nil && key.Database != read.CatalogOwner() || postgresIdentityCurrent(entry.identity, read) {
				continue
			}
			entry.invalid = true
			delete(o.postgres, key)
			if !entry.inUse {
				cleanup.connections = append(cleanup.connections, entry.connection)
			}
		}
	}
	for p := range o.postgresPending {
		if read.CatalogOwner() != nil && p.identity.Key.Database != read.CatalogOwner() || !replacement && postgresIdentityCurrent(p.identity, read) {
			continue
		}
		p.invalid = true
		cleanup.pending = append(cleanup.pending, p)
	}
	return cleanup
}
func (c PostgresCleanup) Cancel() {
	for _, p := range c.pending {
		p.cancel()
	}
}
func (c PostgresCleanup) Close() error {
	c.Cancel()
	for _, p := range c.pending {
		<-p.done
	}
	_, err := closePostgresConnections(c.connections)
	return err
}

func closePostgresConnections(connections []*connection) (bool, error) {
	closed := false
	var failures []error
	for _, connection := range connections {
		if err := connection.Close(context.Background()); err != nil {
			failures = append(failures, err)
		} else {
			closed = true
		}
	}
	return closed, errors.Join(failures...)
}
