package core

import (
	"context"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core/contrib"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/remote"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqltype"
)

func (s *StatementScope) dblinkQuery(
	n plan.InstalledDblinkQueryExpr,
	values [3]sqltype.Value,
	caller authorization.PrincipalRef,
	input sqltype.InputEnvironment,
) (rows []sqltype.Value, err error) {
	e := s.Engine()
	s.ReleaseReplacementRead()
	// The installed call owns this transport, not any enclosing FDW bearer.
	ctx := catalog.WithoutExternalSQLContext(s.executionContext())
	e.Mu.Lock()
	auth, err := s.dblinkQueryAuthorizationLocked(n, caller)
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
		// Settings and catalog lookup must see the effective routine, while
		// the evaluator still owns the actual type-I/O and domain boundaries.
		effective := s.Input
		effective.TypeIO, effective.Conversion, effective.IndexSupport = input.TypeIO, input.Conversion, input.IndexSupport
		effective.LockedDomainInput, effective.DomainChecks = input.LockedDomainInput, input.DomainChecks
		input = effective
	}

	sig := n.Procedure.Signature // Validated installed formal types, not input spelling.
	explicit := sig == "25,25" || sig == "25,25,16"
	var name string
	sqlIndex := 0
	if explicit {
		name, err = values[0].Text()
		if err != nil {
			return nil, err
		}
		sqlIndex = 1
	}
	sql, err := values[sqlIndex].Text()
	if err != nil {
		return nil, err
	}
	fail := true
	if sig == "25,16" || sig == "25,25,16" {
		fail, err = values[sqlIndex+1].Boolean()
		if err != nil {
			return nil, err
		}
	}

	e.Mu.Lock()
	link, pending, opening, err := s.admitDblinkQueryLocked(ctx, n, caller, name, explicit)
	e.Mu.Unlock()
	if err != nil {
		return nil, err
	}
	if pending != nil {
		defer func() {
			if closeErr := pending.Finish(); err == nil {
				err = closeErr
			}
		}()
		if err := opening.open(pending); err != nil {
			return nil, err
		}
		ctx, link = pending.QueryLink()
	}
	// The first fence runs after any Open and after admission to the managed
	// command slot. The others guard codec authority and row publication.
	admit := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		e.Mu.Lock()
		defer e.Mu.Unlock()
		var err error
		auth, err = s.dblinkQueryAuthorizationLocked(n, caller)
		return err
	}
	results, terminal, err := link.Execute(ctx, sql, admit)
	if err != nil {
		return nil, err
	}
	if err := admit(); err != nil {
		return nil, err
	}
	rows, diagnostic, err := contrib.DblinkQueryResult(ctx, auth.Catalog, n.ResultUsage().Type, input, results, terminal, name, explicit && pending == nil, fail)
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

func (s *StatementScope) dblinkQueryAuthorizationLocked(n plan.InstalledDblinkQueryExpr, caller authorization.PrincipalRef) (AuthorizationView, error) {
	auth, err := s.RoutineAuthorizationLocked()
	if err != nil {
		return AuthorizationView{}, err
	}
	callerAuth := auth
	callerAuth.State.CurrentUser = caller
	return auth, contrib.ValidateDblinkQuery(callerAuth, n)
}

func (s *StatementScope) admitDblinkQueryLocked(ctx context.Context, n plan.InstalledDblinkQueryExpr, caller authorization.PrincipalRef, name string, explicit bool) (remote.DblinkQueryLink, *remote.DblinkOpen, dblinkOpening, error) {
	var noLink remote.DblinkQueryLink
	auth, err := s.dblinkQueryAuthorizationLocked(n, caller)
	if err != nil {
		return noLink, nil, dblinkOpening{}, err
	}
	physical := s.Op.Session
	physical.Mu.Lock()
	owner := PayloadOf(physical).externalSQL
	physical.Mu.Unlock()
	if owner != nil {
		if link, ok := owner.LookupDblink(name, explicit); ok {
			return link, nil, dblinkOpening{}, nil
		}
	}
	if !explicit {
		return noLink, nil, dblinkOpening{}, dblinkSQLError("08003", "connection not available")
	}
	opening, err := s.dblinkOpeningLocked(auth, name)
	if err != nil {
		return noLink, nil, dblinkOpening{}, err
	}
	if owner == nil {
		owner, err = s.externalSQLHolder()
		if err != nil {
			return noLink, nil, dblinkOpening{}, err
		}
	}
	pending, err := owner.BeginDblinkQuery(ctx, s.Op, opening.provider, opening.request)
	return noLink, pending, opening, err
}
