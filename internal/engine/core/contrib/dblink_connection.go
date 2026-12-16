package contrib

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/remote"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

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

// Called after exec's installed admission, argument evaluation and strictness.
// The shared environment below installs the current body's owner/configuration;
// native expression body initialization alone does not install that environment.
func (rt Runtime[A, H]) DblinkConnection(
	n plan.InstalledDblinkConnectionExpr,
	values [3]sqltype.Value,
	caller authorization.PrincipalRef,
) (result sqltype.Value, err error) {
	h := rt.Host
	h.ReleaseReplacementRead()
	// Installed admission, not an inherited host callback bearer, owns this path.
	// Preserve cancellation while removing any enclosing FDW-private context tag.
	ctx := catalog.WithoutExternalSQLContext(h.Context())
	h.LockEngine()
	auth, err := dblinkAuthorizationLocked(h, n, caller, ValidateDblinkConnection[A])
	if err != nil {
		h.UnlockEngine()
		return sqltype.Value{}, err
	}
	n.Procedure, _ = auth.Access().Catalog.Procedure(n.Ref.Address)
	n.RoutineReference = n.Procedure
	h.UnlockEngine()
	leave, err := h.EnterContribRoutineEnvironment(n.Procedure)
	if err != nil {
		return sqltype.Value{}, err
	}
	defer func() { err = leave(err) }()
	if n.Operation == functions.DblinkExec {
		return dblinkExec(h, ctx, n, values, caller)
	}
	h.LockEngine()
	call, err := admitDblinkCallLocked(h, ctx, n, values)
	h.UnlockEngine()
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
	h.LockEngine()
	_, err = dblinkAuthorizationLocked(h, n, caller, ValidateDblinkConnection[A])
	var old catalog.ExternalSQLConnection
	if err == nil {
		old, err = pending.Publish()
	}
	h.UnlockEngine()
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

// admitDblinkCallLocked reauthorizes the call inside its routine environment
// and reads the session's holder; for dblink_connect it also validates the
// request and reserves the connection.
func admitDblinkCallLocked[A Authority](h dblinkHost[A], ctx context.Context, n plan.InstalledDblinkConnectionExpr, values [3]sqltype.Value) (dblinkCall, error) {
	auth, err := h.RoutineAuthorizationLocked()
	if err != nil {
		return dblinkCall{}, err
	}
	owner := h.ExternalSQLHolderLocked()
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
	opening, err := dblinkOpeningLocked(h, auth, conninfo)
	if err != nil {
		return dblinkCall{}, err
	}
	if named {
		if clipped := remote.DblinkName(name); clipped != name {
			h.Operation().EmitNotice(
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
		owner, err = h.AttachExternalSQLHolderLocked()
		if err != nil {
			return dblinkCall{}, err
		}
	}
	pending, err := owner.BeginDblink(ctx, h.Operation(), opening.provider, opening.request, name, named)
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

func dblinkOpeningLocked[A Authority](h dblinkHost[A], auth A, conninfo string) (dblinkOpening, error) {
	actor, err := auth.Access().Roles.Descriptor(auth.Access().State.CurrentUser)
	if err != nil {
		return dblinkOpening{}, err
	}
	provider, request, err := dblinkRequestLocked(h, auth, actor, conninfo)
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
func dblinkRequestLocked[A Authority](h dblinkHost[A], auth A, actor authorization.RoleDescriptor, conninfo string) (
	*catalog.ExternalSQLProviderDefinition,
	catalog.ExternalSQLConnectRequest,
	error,
) {
	request := catalog.ExternalSQLConnectRequest{ConninfoPresent: true, Conninfo: conninfo, Role: actor.Name, RoleOID: uint32(auth.Access().State.CurrentUser.ID())}
	server, exists := auth.Access().Catalog.Foreign(auth.Access().Catalog.NameAddress(ids.NameKey{ClassID: ids.ForeignServerClassID, Name: remote.DblinkName(conninfo)}))
	if !exists {
		return h.DblinkProvider(), request, nil
	}
	mapping, err := fdw.MappingFor(auth.Access(), server)
	if err != nil {
		return nil, request, err
	}
	if err := auth.Check(access.Requirement{Object: auth.Access().Ref(server.Address()), Privileges: authorization.UsagePrivilege}); err != nil {
		return nil, request, err
	}
	wrapper, exists := auth.Access().Catalog.Foreign(server.Wrapper)
	if !exists {
		return nil, request, ids.ErrCatalogReplaced
	}
	procedure, exists := auth.Access().Catalog.Procedure(wrapper.Handler)
	if !exists || procedure.Foreign == nil || procedure.Foreign.ExternalProvider == nil {
		return nil, request, &catalog.ExternalSQLUnavailableError{Capability: "dblink foreign server provider binding"}
	}
	genuine := false
	for token := range h.ForeignProcedureTokens() {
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
