package core

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core/contrib"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/remote"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func dblinkSQLError(code, message string) *sqlstate.Error {
	return sqlstate.New(code, message)
}
func dblinkPasswordError(post bool) error {
	err := dblinkSQLError("2F003", "password or GSSAPI delegated credentials required")
	if post {
		err.Detail = "Non-superusers may only connect using credentials they provide, eg: password in connection string or delegated GSSAPI credentials"
		err.Hint = "Ensure provided credentials match target server's authentication method."
	} else {
		err.Detail = "Non-superusers must provide a password in the connection string or send delegated GSSAPI credentials."
	}
	return err
}
func dblinkOpenError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var establishment *catalog.ExternalSQLConnectError
	if errors.As(err, &establishment) && establishment.Err != nil {
		projected := dblinkSQLError("08001", "could not establish connection")
		projected.Detail = strings.TrimRight(establishment.Error(), "\r\n")
		return projected
	}
	var remoteError *sqlstate.Error
	if errors.As(err, &remoteError) {
		projected := dblinkSQLError("08001", "could not establish connection")
		projected.Detail = remoteError.Message
		if remoteError.Detail != "" {
			projected.Detail += "\n" + remoteError.Detail
		}
		return projected
	}
	return err
}

func (s *StatementScope) dblinkCallerLocked(n plan.InstalledDblinkConnectionExpr, caller authorization.PrincipalRef) (AuthorizationView, error) {
	auth, err := s.RoutineAuthorizationLocked()
	if err == nil {
		auth.State.CurrentUser = caller
		err = contrib.ValidateDblinkConnection(auth, n)
	}
	return auth, err
}

// Called after exec's installed admission, argument evaluation and strictness.
// The shared environment below installs the current body's owner/configuration;
// native expression body initialization alone does not install that environment.
func (s *StatementScope) dblinkConnection(
	n plan.InstalledDblinkConnectionExpr,
	values [3]sqltype.Value,
	caller authorization.PrincipalRef,
) (result sqltype.Value, err error) {
	e := s.Engine()
	s.ReleaseReplacementRead()
	// Installed admission, not an inherited host callback bearer, owns this path.
	// Preserve cancellation while removing any enclosing FDW-private context tag.
	ctx := catalog.WithoutExternalSQLContext(s.executionContext())
	e.Mu.Lock()
	auth, err := s.dblinkCallerLocked(n, caller)
	if err != nil {
		e.Mu.Unlock()
		return sqltype.Value{}, err
	}
	n.Procedure, _ = auth.Catalog.Procedure(n.Ref.Address)
	n.RoutineReference = n.Procedure
	e.Mu.Unlock()
	leave, err := s.enterRoutineEnvironmentMode(n.Procedure, false)
	if err != nil {
		return sqltype.Value{}, err
	}
	defer func() { err = leave(err) }()
	if n.Operation == functions.DblinkExec {
		return s.dblinkExec(ctx, n, values, caller)
	}
	e.Mu.Lock()
	call, err := s.admitDblinkCallLocked(ctx, n, values)
	e.Mu.Unlock()
	if err != nil {
		return sqltype.Value{}, err
	}
	owner, name, named := call.owner, call.name, call.named
	if n.Operation == functions.DblinkConnections {
		if owner == nil {
			return sqltype.Null(n.Usage.Type), nil
		}
		names := owner.DblinkNames()
		if len(names) == 0 {
			return sqltype.Null(n.Usage.Type), nil
		}
		elements := make([]sqltype.Value, len(names))
		for i, name := range names {
			elements[i] = sqltype.String(n.Usage.Type.Element(), name)
		}
		return sqltype.OwnedArrayValue(n.Usage.Type, []sqltype.ArrayDimension{{Lower: 1, Length: int32(len(names))}}, elements)
	}
	if n.Operation == functions.DblinkDisconnect {
		if owner == nil {
			message := "connection not available"
			if named {
				message = fmt.Sprintf("connection \"%s\" not available", name)
			}
			return sqltype.Value{}, dblinkSQLError("08003", message)
		}
		if err := owner.DisconnectDblink(ctx, name, named); err != nil {
			return sqltype.Value{}, err
		}
		return sqltype.String(n.Usage.Type, "OK"), nil
	}
	pending := call.pending
	defer func() {
		if closeErr := pending.Finish(); err == nil {
			err = closeErr
		}
	}()
	if err := call.opening.open(pending); err != nil {
		return sqltype.Value{}, err
	}
	e.Mu.Lock()
	_, err = s.dblinkCallerLocked(n, caller)
	var old catalog.ExternalSQLConnection
	if err == nil {
		old, err = pending.Publish()
	}
	e.Mu.Unlock()
	if err != nil {
		return sqltype.Value{}, err
	}
	if old != nil {
		if err := old.Close(ctx); err != nil {
			return sqltype.Value{}, err
		}
	}
	return sqltype.String(n.Usage.Type, "OK"), nil
}

// dblinkCall is what the admission window of a dblink call leaves for the
// unlocked work after it: the session's external SQL holder, the connection
// name and, for dblink_connect, the reserved open.
type dblinkCall struct {
	owner   *remote.Holder
	name    string
	named   bool
	opening dblinkOpening
	pending *remote.DblinkOpen
}

// The Engine lock serializes this holder capture with native replacement.
func (s *StatementScope) dblinkOwnerLocked() *remote.Holder {
	physical := s.Op.Session
	physical.Mu.Lock()
	owner := PayloadOf(physical).externalSQL
	physical.Mu.Unlock()
	return owner
}

// admitDblinkCallLocked reauthorizes the call inside its routine environment
// and reads the session's holder; for dblink_connect it also validates the
// request and reserves the connection.
func (s *StatementScope) admitDblinkCallLocked(ctx context.Context, n plan.InstalledDblinkConnectionExpr, values [3]sqltype.Value) (dblinkCall, error) {
	auth, err := s.RoutineAuthorizationLocked()
	if err != nil {
		return dblinkCall{}, err
	}
	owner := s.dblinkOwnerLocked()
	if n.Operation == functions.DblinkConnections {
		return dblinkCall{owner: owner}, nil
	}
	name, named := "", n.Count == 2
	if n.Operation == functions.DblinkDisconnect {
		named = n.Count == 1
	}
	if named {
		name, err = values[0].Text()
		if err != nil {
			return dblinkCall{}, err
		}
	}
	if n.Operation == functions.DblinkDisconnect {
		return dblinkCall{owner: owner, name: name, named: named}, nil
	}
	conninfo, err := values[n.Count-1].Text()
	if err != nil {
		return dblinkCall{}, err
	}
	opening, err := s.dblinkOpeningLocked(auth, conninfo)
	if err != nil {
		return dblinkCall{}, err
	}
	if named {
		if clipped := remote.DblinkName(name); clipped != name {
			s.Op.EmitNotice(
				session.LevelNotice,
				sqlstate.Error{
					Severity:            "NOTICE",
					SeverityUnlocalized: "NOTICE",
					Code:                "42622",
					Message:             fmt.Sprintf("identifier \"%s\" will be truncated to \"%s\"", name, clipped),
				},
			)
		}
	}
	if owner == nil {
		owner, err = s.externalSQLHolder()
		if err != nil {
			return dblinkCall{}, err
		}
	}
	pending, err := owner.BeginDblink(ctx, s.Op, opening.provider, opening.request, name, named)
	if err != nil {
		return dblinkCall{}, err
	}
	return dblinkCall{owner: owner, name: name, named: named, opening: opening, pending: pending}, nil
}

type dblinkOpening struct {
	provider  *catalog.ExternalSQLProviderDefinition
	request   catalog.ExternalSQLConnectRequest
	parsed    remote.Conninfo
	superuser bool
}

func (s *StatementScope) dblinkOpeningLocked(auth AuthorizationView, conninfo string) (dblinkOpening, error) {
	actor, err := auth.Roles.Descriptor(auth.State.CurrentUser)
	if err != nil {
		return dblinkOpening{}, err
	}
	provider, request, err := s.dblinkRequestLocked(auth, actor, conninfo)
	if err != nil {
		return dblinkOpening{}, err
	}
	opening := dblinkOpening{provider: provider, request: request, superuser: actor.Superuser}
	if !opening.superuser {
		opening.parsed, err = remote.ParseConninfo(request.Conninfo)
		if err != nil || !opening.parsed.PasswordPresent {
			return dblinkOpening{}, dblinkPasswordError(false)
		}
	}
	return opening, nil
}

func (opening dblinkOpening) open(pending *remote.DblinkOpen) error {
	parsed := opening.parsed
	var err error
	if opening.superuser {
		parsed, err = remote.ParseConninfo(opening.request.Conninfo)
	}
	if err == nil {
		err = parsed.Validate()
	}
	if err != nil {
		diagnostic := dblinkSQLError("08001", "could not establish connection")
		diagnostic.Detail = err.Error()
		return diagnostic
	}
	info, err := pending.Open()
	if err != nil {
		return dblinkOpenError(err)
	}
	if !opening.superuser {
		switch info.CredentialMechanism {
		case "password", "md5", "scram-sha-256":
		default:
			return dblinkPasswordError(true)
		}
	}
	return nil
}

// Resolution observes effective-body mapping before server USAGE. An alias
// obtains authority only from its authentic captured handler binding; it never
// falls back to the direct binding when that authority is absent.
func (s *StatementScope) dblinkRequestLocked(auth AuthorizationView, actor authorization.RoleDescriptor, conninfo string) (
	*catalog.ExternalSQLProviderDefinition,
	catalog.ExternalSQLConnectRequest,
	error,
) {
	request := catalog.ExternalSQLConnectRequest{ConninfoPresent: true, Conninfo: conninfo, Role: actor.Name, RoleOID: uint32(auth.State.CurrentUser.ID())}
	server, exists := auth.Catalog.Foreign(auth.Catalog.NameAddress(ids.NameKey{ClassID: ids.ForeignServerClassID, Name: remote.DblinkName(conninfo)}))
	if !exists {
		return s.Engine().Foreign.DblinkProvider(), request, nil
	}
	mapping, err := fdw.MappingFor(auth.View, server)
	if err != nil {
		return nil, request, err
	}
	if err := auth.Check(access.Requirement{Object: auth.Ref(server.Address()), Privileges: authorization.UsagePrivilege}); err != nil {
		return nil, request, err
	}
	wrapper, exists := auth.Catalog.Foreign(server.Wrapper)
	if !exists {
		return nil, request, ids.ErrCatalogReplaced
	}
	procedure, exists := auth.Catalog.Procedure(wrapper.Handler)
	if !exists || procedure.Foreign == nil || procedure.Foreign.ExternalProvider == nil {
		return nil, request, &catalog.ExternalSQLUnavailableError{Capability: "dblink foreign server provider binding"}
	}
	genuine := false
	for token := range s.Engine().Foreign.ProcedureTokens() {
		if token == procedure.Foreign {
			genuine = true
			break
		}
	}
	if !genuine {
		return nil, request, errors.New("stuntgres: foreign dblink provider installation token")
	}
	request.ServerOID, request.MappingOID, request.MappingPresent = uint32(server.Address().ObjectID), uint32(mapping.Address().ObjectID), true
	request.Conninfo = remote.ConninfoOptions(server.Options, mapping.Options)
	return procedure.Foreign.ExternalProvider, request, nil
}
