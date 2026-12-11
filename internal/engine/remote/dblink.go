package remote

import (
	"context"
	"errors"
	"fmt"
	"unicode/utf8"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
)

// DblinkName implements PostgreSQL's UTF8-safe NAMEDATALEN-1 key. Only creation
// emits a notice; lookup and removal use this same key silently.
func DblinkName(name string) string {
	if len(name) <= 63 {
		return name
	}
	n := 63
	for n > 0 && !utf8.RuneStart(name[n]) {
		n--
	}
	return name[:n]
}

type dblinkConnectionKind uint8

const (
	dblinkNone dblinkConnectionKind = iota
	dblinkOperation
	dblinkDefault
	dblinkNamed
)

// DblinkOpen is registered before transport entry, while the core gateway holds
// Engine.Mu. Only the admitted installed gateway receives it. Its completion
// includes late-return cleanup and, for one-shot commands, execution itself.
type DblinkOpen struct {
	holder           *Holder
	op               *session.Operation
	provider         *catalog.ExternalSQLProviderDefinition
	request          catalog.ExternalSQLConnectRequest
	ctx              context.Context
	cancel           context.CancelFunc
	done             chan struct{}
	generation       uint64
	name             string
	named, transient bool
	published        bool
	connection       *connection // Opening goroutine writes under holder.mu; detach reads under it.
	finishError      error       // Read by cleanup only after done.
}

func (o *Holder) BeginDblink(
	ctx context.Context,
	op *session.Operation,
	provider *catalog.ExternalSQLProviderDefinition,
	request catalog.ExternalSQLConnectRequest,
	name string,
	named bool,
) (*DblinkOpen, error) {
	return o.beginDblink(ctx, op, provider, request, name, named, false)
}

// BeginDblinkQuery registers an operation-owned transport, never a connection
// name reservation or a candidate for the published default.
func (o *Holder) BeginDblinkQuery(
	ctx context.Context,
	op *session.Operation,
	provider *catalog.ExternalSQLProviderDefinition,
	request catalog.ExternalSQLConnectRequest,
) (*DblinkOpen, error) {
	return o.beginDblink(ctx, op, provider, request, "", false, true)
}

func (o *Holder) beginDblink(
	ctx context.Context,
	op *session.Operation,
	provider *catalog.ExternalSQLProviderDefinition,
	request catalog.ExternalSQLConnectRequest,
	name string,
	named, transient bool,
) (*DblinkOpen, error) {
	if err := session.ValidateOperation(o.session.Token().Domain(), op); err != nil {
		return nil, err
	}
	if op.Session != o.session {
		return nil, errors.New("stuntgres: foreign dblink operation")
	}
	if provider == nil {
		return nil, &catalog.ExternalSQLUnavailableError{Capability: "dblink direct conninfo"}
	}
	if !request.ConninfoPresent || request.ServerOptions != nil || request.MappingOptions != nil {
		return nil, errors.New("stuntgres: dblink requires explicit conninfo")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return nil, errors.New("stuntgres: external SQL owner has ended")
	}
	name = DblinkName(name)
	if named {
		if o.dblinkNamed[name] != nil {
			return nil, duplicateDblink()
		}
		for pending := range o.dblinkPending {
			if pending.named && pending.name == name && pending.generation == o.dblinkGeneration {
				return nil, duplicateDblink()
			}
		}
	}
	child, cancel := context.WithCancel(ctx)
	pending := &DblinkOpen{
		holder:     o,
		op:         op,
		provider:   provider,
		request:    request,
		ctx:        child,
		cancel:     cancel,
		done:       make(chan struct{}),
		generation: o.dblinkGeneration,
		name:       name,
		named:      named,
		transient:  transient,
	}
	if o.dblinkPending == nil {
		o.dblinkPending = make(map[*DblinkOpen]struct{})
	}
	o.dblinkPending[pending] = struct{}{}
	return pending, nil
}
func duplicateDblink() error {
	return sqlstate.New("42710", "duplicate connection name")
}

func (p *DblinkOpen) Open() (catalog.ExternalSQLConnectionInfo, error) {
	raw, err := p.provider.Provider.Open(p.ctx, p.request)
	// Do not retain runtime secrets after the host call returns.
	p.request = catalog.ExternalSQLConnectRequest{}
	err = exec.ForeignCallbackError(err)
	if Nil(raw) {
		if err != nil {
			return catalog.ExternalSQLConnectionInfo{}, err
		}
		return catalog.ExternalSQLConnectionInfo{}, errors.New("stuntgres: external SQL provider returned nil connection")
	}
	kind := dblinkDefault
	switch {
	case p.transient:
		kind = dblinkOperation
	case p.named:
		kind = dblinkNamed
	}
	c := &connection{holder: p.holder, provider: p.provider, raw: raw, dblink: kind, dblinkName: p.name}
	if err == nil {
		c.info = raw.Info()
		c.info.ProviderVersion = p.provider.Version
	}
	o := p.holder
	o.mu.Lock()
	p.connection = c
	current := !o.closed && o.dblinkGeneration == p.generation
	o.mu.Unlock()
	if err != nil {
		return catalog.ExternalSQLConnectionInfo{}, err
	}
	if err := p.ctx.Err(); err != nil {
		return catalog.ExternalSQLConnectionInfo{}, err
	}
	if !current {
		return catalog.ExternalSQLConnectionInfo{}, ids.ErrCatalogReplaced
	}
	return c.info, nil
}

// Publish runs under Engine.Mu, after current caller/catalog admission, then
// Session.Mu -> Holder.mu. No callbacks or cleanup occur under these locks.
func (p *DblinkOpen) Publish() (catalog.ExternalSQLConnection, error) {
	o, s := p.holder, p.holder.session
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if err := p.checkOperationLocked(); err != nil {
		return nil, err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed || o.dblinkGeneration != p.generation {
		return nil, ids.ErrCatalogReplaced
	}
	if p.connection == nil || p.published || p.transient {
		return nil, errors.New("stuntgres: invalid dblink publication")
	}
	if o.connections == nil {
		o.connections = make(map[*connection]struct{})
	}
	o.connections[p.connection] = struct{}{}
	var old *connection
	if p.named {
		if o.dblinkNamed == nil {
			o.dblinkNamed = make(map[string]*connection)
		}
		o.dblinkNamed[p.name] = p.connection
	} else {
		old, o.dblinkDefault = o.dblinkDefault, p.connection
	}
	p.published = true
	if old != nil {
		return old, nil
	}
	return nil, nil
}

func (p *DblinkOpen) checkOperationLocked() error {
	if err := session.PublicationOperationLocked(p.holder.session.Token().Domain(), p.op); err != nil {
		return err
	}
	return p.ctx.Err()
}

// Finish belongs to the opening goroutine. Detached generations cannot publish;
// even a transport ignoring child cancellation closes before done is signaled.
func (p *DblinkOpen) Finish() error {
	p.request = catalog.ExternalSQLConnectRequest{}
	if !p.published && p.connection != nil {
		p.finishError = p.connection.Close(context.Background())
	}
	p.cancel()
	p.holder.mu.Lock()
	delete(p.holder.dblinkPending, p)
	close(p.done)
	p.holder.mu.Unlock()
	return p.finishError
}

// DblinkQueryLink borrows a managed connection in one generation. It cannot
// open or publish a connection. A broken persistent link closes its transport
// but stays published until it is disconnected or replaced.
type DblinkQueryLink struct {
	connection *connection
	generation uint64
}

func (p *DblinkOpen) QueryLink() (context.Context, DblinkQueryLink) {
	return p.ctx, DblinkQueryLink{p.connection, p.generation}
}

func (o *Holder) LookupDblink(name string, named bool) (DblinkQueryLink, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	c := o.dblinkConnectionLocked(name, named)
	return DblinkQueryLink{c, o.dblinkGeneration}, c != nil && !o.closed
}

func (o *Holder) dblinkConnectionLocked(name string, named bool) *connection {
	if named {
		return o.dblinkNamed[DblinkName(name)]
	}
	return o.dblinkDefault
}

func (l DblinkQueryLink) Execute(ctx context.Context, sql string, admit func() error) ([]catalog.ExternalSQLResult, *sqlstate.Error, error) {
	c := l.connection
	return c.execute(ctx, sql, func() error {
		if err := admit(); err != nil {
			return err
		}
		o := c.holder
		o.mu.Lock()
		current := !o.closed && o.dblinkGeneration == l.generation
		o.mu.Unlock()
		if !current {
			return ids.ErrCatalogReplaced
		}
		return nil
	})
}

func (o *Holder) DblinkNames() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	names := make([]string, 0, len(o.dblinkNamed))
	for name := range o.dblinkNamed {
		names = append(names, name)
	}
	return names
}

// LookupDblinkConnection captures an established connection, without opening or
// waiting on a transport. The wrapped connection arbitrates concurrent Close.
func (o *Holder) LookupDblinkConnection(name string, named bool) catalog.ExternalSQLConnection {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return nil
	}
	if c := o.dblinkConnectionLocked(name, named); c != nil {
		return c
	}
	return nil
}

func (o *Holder) DisconnectDblink(ctx context.Context, name string, named bool) error {
	o.mu.Lock()
	c := o.dblinkConnectionLocked(name, named)
	o.mu.Unlock()
	if c == nil {
		message := "connection not available"
		if named {
			message = fmt.Sprintf("connection \"%s\" not available", name)
		}
		return sqlstate.New("08003", message)
	}
	return c.Close(ctx)
}

// DblinkCleanup is a detached generation, not another resource holder. Detach is
// lock-only; Close must run after Engine/Session/Holder/Replacement locks release.
type DblinkCleanup struct {
	connections []*connection
	transient   []*connection // Already opened; Close must drive active cancellation before join.
	pending     []*DblinkOpen
}

func (o *Holder) DetachDblink() DblinkCleanup {
	o.mu.Lock()
	defer o.mu.Unlock()
	var cleanup DblinkCleanup
	if o.dblinkDefault != nil {
		cleanup.connections = append(cleanup.connections, o.dblinkDefault)
	}
	for _, c := range o.dblinkNamed {
		cleanup.connections = append(cleanup.connections, c)
	}
	for p := range o.dblinkPending {
		cleanup.pending = append(cleanup.pending, p)
		if p.transient && p.connection != nil {
			cleanup.transient = append(cleanup.transient, p.connection)
		}
	}
	o.dblinkDefault, o.dblinkNamed = nil, nil
	o.dblinkGeneration++
	return cleanup
}
func (c DblinkCleanup) Cancel() {
	for _, p := range c.pending {
		p.cancel()
	}
}
func (c DblinkCleanup) Close() error {
	c.Cancel()
	failures := c.joinPending()
	for _, owned := range c.connections {
		if err := owned.Close(context.Background()); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (c DblinkCleanup) joinPending() []error {
	for _, active := range c.transient {
		// Finish observes the same sticky error; report it once after join.
		_ = active.Close(context.Background())
	}
	var failures []error
	for _, p := range c.pending {
		<-p.done
		if p.finishError != nil {
			failures = append(failures, p.finishError)
		}
	}
	return failures
}
