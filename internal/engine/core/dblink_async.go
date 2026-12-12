package core

import (
	"context"
	"errors"
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core/contrib"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/remote"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func dblinkNamedNotAvailable(name string) *sqlstate.Error {
	return dblinkSQLError("08003", fmt.Sprintf(`connection "%s" not available`, name))
}

func (s *StatementScope) dblinkAsync(
	n plan.InstalledDblinkAsyncExpr,
	values [2]sqltype.Value,
	caller authorization.PrincipalRef,
) (result sqltype.Value, err error) {
	e := s.Engine()
	s.ReleaseReplacementRead()
	ctx := catalog.WithoutExternalSQLContext(s.executionContext())
	e.Mu.Lock()
	auth, err := s.dblinkAsyncAuthorizationLocked(n, caller)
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

	name, err := values[0].Text()
	if err != nil {
		return sqltype.Value{}, err
	}
	var sqlText string
	if n.Operation == functions.DblinkSendQuery {
		sqlText, err = values[1].Text()
		if err != nil {
			return sqltype.Value{}, err
		}
	}

	e.Mu.Lock()
	link, err := s.lookupDblinkNamedAsyncLocked(n, caller, name)
	e.Mu.Unlock()
	if err != nil {
		return sqltype.Value{}, err
	}

	admit := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		e.Mu.Lock()
		defer e.Mu.Unlock()
		_, err := s.dblinkAsyncAuthorizationLocked(n, caller)
		return err
	}

	switch n.Operation {
	case functions.DblinkSendQuery:
		sent, notice, err := link.SendAsync(ctx, sqlText, admit)
		if err != nil {
			return sqltype.Value{}, err
		}
		if err := admit(); err != nil {
			return sqltype.Value{}, err
		}
		if !sent {
			if notice != "" {
				s.Op.EmitNotice(session.LevelNotice, sqlstate.Error{
					Severity:            "NOTICE",
					SeverityUnlocalized: "NOTICE",
					Code:                "00000",
					Message:             notice,
				})
			}
			return sqltype.Integer(n.Usage.Type, 0)
		}
		return sqltype.Integer(n.Usage.Type, 1)
	case functions.DblinkIsBusy:
		busy, err := link.IsBusy(ctx)
		if err != nil {
			return sqltype.Value{}, err
		}
		if err := admit(); err != nil {
			return sqltype.Value{}, err
		}
		if busy {
			return sqltype.Integer(n.Usage.Type, 1)
		}
		return sqltype.Integer(n.Usage.Type, 0)
	case functions.DblinkCancelQuery:
		status, err := link.CancelAsync(ctx)
		if err != nil {
			return sqltype.Value{}, err
		}
		if err := admit(); err != nil {
			return sqltype.Value{}, err
		}
		return sqltype.String(n.Usage.Type, status), nil
	case functions.DblinkErrorMessage:
		msg, err := link.ErrorMessage(ctx)
		if err != nil {
			return sqltype.Value{}, err
		}
		if err := admit(); err != nil {
			return sqltype.Value{}, err
		}
		return sqltype.String(n.Usage.Type, msg), nil
	default:
		return sqltype.Value{}, errors.New("stuntgres: invalid dblink async operation")
	}
}

func (s *StatementScope) dblinkGetResult(
	n plan.InstalledDblinkGetResultExpr,
	values [2]sqltype.Value,
	caller authorization.PrincipalRef,
	input sqltype.InputEnvironment,
) (rows []sqltype.Value, err error) {
	e := s.Engine()
	s.ReleaseReplacementRead()
	ctx := catalog.WithoutExternalSQLContext(s.executionContext())
	e.Mu.Lock()
	auth, err := s.dblinkGetResultAuthorizationLocked(n, caller)
	if err != nil {
		e.Mu.Unlock()
		return nil, err
	}
	n.Procedure, _ = auth.Catalog.Procedure(n.Ref.Address)
	n.RoutineReference = n.Procedure
	e.Mu.Unlock()

	leave, err := s.enterRoutineEnvironmentMode(n.Procedure, false)
	if err != nil {
		return nil, err
	}
	defer func() { err = leave(err) }()
	if n.Procedure.SecurityDefiner || n.Procedure.Configuration != nil {
		effective := s.Input
		effective.TypeIO, effective.Conversion, effective.IndexSupport = input.TypeIO, input.Conversion, input.IndexSupport
		effective.LockedDomainInput, effective.DomainChecks = input.LockedDomainInput, input.DomainChecks
		input = effective
	}

	name, err := values[0].Text()
	if err != nil {
		return nil, err
	}
	fail := true
	if n.Procedure.Signature == "25,16" {
		fail, err = values[1].Boolean()
		if err != nil {
			return nil, err
		}
	}

	e.Mu.Lock()
	link, err := s.lookupDblinkNamedGetResultLocked(n, caller, name)
	e.Mu.Unlock()
	if err != nil {
		return nil, err
	}

	admit := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		e.Mu.Lock()
		defer e.Mu.Unlock()
		var err error
		auth, err = s.dblinkGetResultAuthorizationLocked(n, caller)
		return err
	}

	drained, err := link.GetResult(ctx)
	if err != nil {
		return nil, err
	}
	if err := admit(); err != nil {
		return nil, err
	}
	rows, diagnostic, err := dblinkAsyncResult(ctx, auth.Catalog, n.ResultUsage().Type, input, drained, name, fail)
	if err != nil {
		return nil, err
	}
	if err := admit(); err != nil {
		return nil, err
	}
	if diagnostic != nil {
		if fail {
			return nil, diagnostic
		}
		s.Op.EmitNotice(session.LevelNotice, *diagnostic)
	}
	return rows, nil
}

func (s *StatementScope) dblinkAsyncAuthorizationLocked(n plan.InstalledDblinkAsyncExpr, caller authorization.PrincipalRef) (AuthorizationView, error) {
	auth, err := s.RoutineAuthorizationLocked()
	if err != nil {
		return AuthorizationView{}, err
	}
	callerAuth := auth
	callerAuth.State.CurrentUser = caller
	return auth, contrib.ValidateDblinkAsync(callerAuth, n)
}

func (s *StatementScope) dblinkGetResultAuthorizationLocked(n plan.InstalledDblinkGetResultExpr, caller authorization.PrincipalRef) (AuthorizationView, error) {
	auth, err := s.RoutineAuthorizationLocked()
	if err != nil {
		return AuthorizationView{}, err
	}
	callerAuth := auth
	callerAuth.State.CurrentUser = caller
	return auth, contrib.ValidateDblinkGetResult(callerAuth, n)
}

func (s *StatementScope) lookupDblinkNamedAsyncLocked(n plan.InstalledDblinkAsyncExpr, caller authorization.PrincipalRef, name string) (remote.DblinkQueryLink, error) {
	var noLink remote.DblinkQueryLink
	if _, err := s.dblinkAsyncAuthorizationLocked(n, caller); err != nil {
		return noLink, err
	}
	return s.lookupDblinkNamedLocked(name)
}

func (s *StatementScope) lookupDblinkNamedGetResultLocked(n plan.InstalledDblinkGetResultExpr, caller authorization.PrincipalRef, name string) (remote.DblinkQueryLink, error) {
	var noLink remote.DblinkQueryLink
	if _, err := s.dblinkGetResultAuthorizationLocked(n, caller); err != nil {
		return noLink, err
	}
	return s.lookupDblinkNamedLocked(name)
}

func (s *StatementScope) lookupDblinkNamedLocked(name string) (remote.DblinkQueryLink, error) {
	var noLink remote.DblinkQueryLink
	physical := s.Op.Session
	physical.Mu.Lock()
	owner := PayloadOf(physical).externalSQL
	physical.Mu.Unlock()
	if owner != nil {
		if link, ok := owner.LookupDblink(name, true); ok {
			return link, nil
		}
	}
	return noLink, dblinkNamedNotAvailable(name)
}

// dblinkAsyncResult materializes one drained item from dblink_get_result.
// Unlike synchronous dblink, FATAL/PANIC diagnostics retain their server
// SQLSTATE/primary message (matching PG 18.6 PQgetResult), while local
// shape/codec/domain errors always remain ERROR even when fail=false.
func dblinkAsyncResult(
	ctx context.Context,
	view catalog.Read,
	shape *sqltype.Descriptor,
	input sqltype.InputEnvironment,
	drained remote.DblinkAsyncResult,
	name string,
	fail bool,
) ([]sqltype.Value, *sqlstate.Error, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if drained.Empty {
		return nil, nil, nil
	}
	if drained.Terminal != nil {
		return nil, dblinkAsyncDiagnostic(drained.Terminal, name, fail), nil
	}
	if drained.LostSession != nil {
		return nil, dblinkQueryDiagnostic(drained.LostSession, name, true, fail), nil
	}
	r := drained.Result
	if !r.Tuple {
		if r.CommandTag == "" {
			if r.RowsAffected != 0 {
				return nil, nil, errors.New("stuntgres: external SQL result has no command tag")
			}
			empty := dblinkSQLError("08006", "could not obtain message string for remote error")
			return nil, dblinkAsyncDiagnostic(empty, name, fail), nil
		}
		row, err := dblinkCommandResult(ctx, view, shape, input, r.CommandTag)
		if err != nil {
			return nil, nil, err
		}
		return []sqltype.Value{row}, nil, nil
	}
	if shape.IsDeferredRecord() {
		return nil, nil, dblinkSQLError("0A000", "function returning record called in context that cannot accept type record")
	}
	if len(r.Columns) != shape.CompositeLen() {
		return nil, nil, dblinkSQLError("42804", "remote query result rowtype does not match the specified FROM clause rowtype")
	}
	if r.RowCount == 0 {
		return nil, nil, nil
	}
	if _, err := dblinkRemoteInput(&input, r); err != nil {
		return nil, nil, err
	}
	rows, err := dblinkTupleRows(ctx, shape, input, r, true)
	if err != nil {
		return nil, nil, err
	}
	return rows, nil, nil
}

func dblinkAsyncDiagnostic(upstream *sqlstate.Error, name string, fail bool) *sqlstate.Error {
	severity := "ERROR"
	if !fail {
		severity = "NOTICE"
	}
	context := upstream.Context
	if context != "" {
		context += "\n"
	}
	context += `while executing query on dblink connection named "` + name + `"`
	return &sqlstate.Error{
		Severity:            severity,
		SeverityUnlocalized: severity,
		Code:                upstream.Code,
		Message:             upstream.Message,
		Detail:              upstream.Detail,
		Hint:                upstream.Hint,
		Context:             context,
	}
}
