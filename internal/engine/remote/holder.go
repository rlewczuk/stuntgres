package remote

import (
	"context"
	"errors"
	"slices"
	"sync"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
)

// Holder is attached before remote Open. Its mutex protects membership, dblink
// indices and generations; physical callbacks and joined cleanup run unlocked.
type Holder struct {
	mu               sync.Mutex
	session          *session.Session
	connections      map[*connection]struct{}
	closed           bool
	dblinkDefault    *connection
	dblinkNamed      map[string]*connection
	dblinkPending    map[*DblinkOpen]struct{}
	dblinkGeneration uint64
	postgres         map[PostgresKey]*postgresEntry
	postgresPending  map[*PostgresOpen]struct{}
}

func NewHolder(s *session.Session) *Holder { return &Holder{session: s} }

// Keep discoverability until joined close, so concurrent detachment can still
// join the handle. An old close must never remove a published replacement.
func (o *Holder) removeConnection(c *connection) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.connections, c)
	switch c.dblink {
	case dblinkDefault:
		if o.dblinkDefault == c {
			o.dblinkDefault = nil
		}
	case dblinkNamed:
		if o.dblinkNamed[c.dblinkName] == c {
			delete(o.dblinkNamed, c.dblinkName)
		}
	}
}

type capability struct {
	holder   *Holder
	op       *session.Operation
	provider *catalog.ExternalSQLProviderDefinition
	request  catalog.ExternalSQLConnectRequest
}

type contextAuthority interface {
	ExternalSQLSessionToken() ids.SessionToken
	ExternalSQLProviderToken() *catalog.ExternalSQLProviderDefinition
}

func (c *capability) ExternalSQLSessionToken() ids.SessionToken { return c.holder.session.Token() }
func (c *capability) ExternalSQLProviderToken() *catalog.ExternalSQLProviderDefinition {
	return c.provider
}

func (o *Holder) Capability(op *session.Operation, provider *catalog.ExternalSQLProviderDefinition, request catalog.ForeignRequest) catalog.ExternalSQLSession {
	captured := catalog.ExternalSQLConnectRequest{
		Role: request.Role, RoleOID: request.RoleOID,
		ServerOID: request.ServerOID, MappingOID: request.MappingOID,
		MappingPresent: request.MappingOID != 0,
		ServerOptions:  slices.Clone(request.ServerOptions),
		MappingOptions: slices.Clone(request.MappingOptions),
	}
	return &capability{o, op, provider, captured}
}

func (c *capability) Open(ctx context.Context, request catalog.ExternalSQLConnectRequest) (catalog.ExternalSQLConnection, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := session.ValidateOperation(c.holder.session.Token().Domain(), c.op); err != nil {
		return nil, err
	}
	if !catalog.ExternalSQLContextMatches(ctx, c) {
		return nil, errors.New("stuntgres: foreign external SQL callback context")
	}
	if request.ConninfoPresent && (request.ServerOptions != nil || request.MappingOptions != nil) {
		return nil, errors.New("stuntgres: external SQL conninfo and options are mutually exclusive")
	}
	if !request.ConninfoPresent && request.Conninfo != "" {
		return nil, errors.New("stuntgres: external SQL conninfo requires presence")
	}
	request.Role, request.RoleOID = c.request.Role, c.request.RoleOID
	request.ServerOID, request.MappingOID = c.request.ServerOID, c.request.MappingOID
	request.MappingPresent = c.request.MappingPresent
	if !request.ConninfoPresent {
		request.ServerOptions = slices.Clone(c.request.ServerOptions)
		request.MappingOptions = slices.Clone(c.request.MappingOptions)
	}
	raw, err := c.provider.Provider.Open(ctx, request)
	err = exec.ForeignCallbackError(err)
	if Nil(raw) {
		if err != nil {
			return nil, err
		}
		return nil, errors.New("stuntgres: external SQL provider returned nil connection")
	}
	owned := &connection{holder: c.holder, provider: c.provider, raw: raw}
	if err == nil {
		owned.info = raw.Info()
	}
	owned.info.ProviderVersion = c.provider.Version
	s := c.holder.session
	s.Mu.Lock()
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		err = session.PublicationOperationLocked(s.Token().Domain(), c.op)
	}
	c.holder.mu.Lock()
	if err == nil && c.holder.closed {
		err = errors.New("stuntgres: external SQL owner has ended")
	}
	if err == nil {
		if c.holder.connections == nil {
			c.holder.connections = make(map[*connection]struct{})
		}
		c.holder.connections[owned] = struct{}{}
	}
	c.holder.mu.Unlock()
	s.Mu.Unlock()
	if err != nil {
		_ = raw.Close(context.WithoutCancel(ctx))
		return nil, err
	}
	return owned, nil
}

type cleanupKey struct{}

// CleanupContext grants only the existing joined holder cleanup path permission
// to settle already-owned resources after session command admission has ended.
func CleanupContext(ctx context.Context, token ids.SessionToken) context.Context {
	return context.WithValue(catalog.WithoutExternalSQLContext(context.WithoutCancel(ctx)), cleanupKey{}, token)
}

func (o *Holder) check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if token, ok := ctx.Value(cleanupKey{}).(ids.SessionToken); ok && token != o.session.Token() {
		return errors.New("stuntgres: foreign external SQL cleanup context")
	}
	if active, ok := catalog.ExternalSQLContextCapability(ctx).(contextAuthority); ok && active.ExternalSQLSessionToken() != o.session.Token() {
		return errors.New("stuntgres: foreign external SQL connection context")
	}
	o.session.Mu.Lock()
	live := o.session.State == session.Live || o.session.State == session.Ending && ctx.Value(cleanupKey{}) == o.session.Token()
	o.session.Mu.Unlock()
	if !live {
		return errors.New("stuntgres: external SQL session has ended")
	}
	return nil
}

func (o *Holder) EndSession(token ids.SessionToken, _ session.EndReason) error {
	if token != o.session.Token() {
		return errors.New("stuntgres: foreign external SQL owner")
	}
	o.mu.Lock()
	o.closed = true
	connections := make([]*connection, 0, len(o.connections))
	for c := range o.connections {
		connections = append(connections, c)
	}
	o.mu.Unlock()
	var failures []error
	detached := o.DetachDblink()
	detached.Cancel()
	postgres := o.InvalidatePostgres(catalog.Read{}, true)
	postgres.Cancel()
	if err := postgres.Close(); err != nil {
		failures = append(failures, err)
	}
	failures = append(failures, detached.joinPending()...)
	for _, c := range connections {
		if err := c.Close(context.Background()); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
