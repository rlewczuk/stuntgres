package contrib

import (
	"context"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/remote"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqltype"
)

func (rt Runtime[A, H]) DblinkQuery(
	n plan.InstalledDblinkQueryExpr,
	values [3]sqltype.Value,
	caller authorization.PrincipalRef,
	input sqltype.InputEnvironment,
) (rows []sqltype.Value, err error) {
	h := rt.Host
	h.ReleaseReplacementRead()
	// The installed call owns this transport, not any enclosing FDW bearer.
	ctx := catalog.WithoutExternalSQLContext(h.Context())
	h.LockEngine()
	auth, err := dblinkAuthorizationLocked(h, n, caller, ValidateDblinkQuery[A])
	if err != nil {
		h.UnlockEngine()
		return nil, err
	}
	n.Procedure, _ = auth.Access().Catalog.Procedure(n.Ref.Address)
	n.RoutineReference = n.Procedure
	h.UnlockEngine()

	leave, err := h.EnterContribRoutineEnvironment(n.Procedure)
	if err != nil {
		return nil, err
	}
	defer func() { err = leave(err) }()
	if n.Procedure.SecurityDefiner || n.Procedure.Configuration != nil {
		// Settings and catalog lookup must see the effective routine, while
		// the evaluator still owns the actual type-I/O and domain boundaries.
		effective, _ := h.Environments()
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

	h.LockEngine()
	link, pending, opening, err := admitDblinkQueryLocked(h, ctx, n, caller, name, explicit)
	h.UnlockEngine()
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
		h.LockEngine()
		defer h.UnlockEngine()
		var err error
		auth, err = dblinkAuthorizationLocked(h, n, caller, ValidateDblinkQuery[A])
		return err
	}
	results, terminal, err := link.Execute(ctx, sql, admit)
	if err != nil {
		return nil, err
	}
	if err := admit(); err != nil {
		return nil, err
	}
	rows, diagnostic, err := dblinkQueryResult(ctx, auth.Access().Catalog, n.ResultUsage().Type, input, results, terminal, name, explicit && pending == nil, fail)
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
		h.Operation().EmitNotice(session.LevelNotice, *diagnostic)
	}
	return rows, nil
}

func admitDblinkQueryLocked[A Authority](h dblinkHost[A], ctx context.Context, n plan.InstalledDblinkQueryExpr, caller authorization.PrincipalRef, name string, explicit bool) (remote.DblinkQueryLink, *remote.DblinkOpen, dblinkOpening, error) {
	var noLink remote.DblinkQueryLink
	auth, err := dblinkAuthorizationLocked(h, n, caller, ValidateDblinkQuery[A])
	if err != nil {
		return noLink, nil, dblinkOpening{}, err
	}
	owner := h.ExternalSQLHolderLocked()
	if owner != nil {
		if link, ok := owner.LookupDblink(name, explicit); ok {
			return link, nil, dblinkOpening{}, nil
		}
	}
	if !explicit {
		return noLink, nil, dblinkOpening{}, dblinkSQLError("08003", "connection not available")
	}
	opening, err := dblinkOpeningLocked(h, auth, name)
	if err != nil {
		return noLink, nil, dblinkOpening{}, err
	}
	if owner == nil {
		owner, err = h.AttachExternalSQLHolderLocked()
		if err != nil {
			return noLink, nil, dblinkOpening{}, err
		}
	}
	pending, err := owner.BeginDblinkQuery(ctx, h.Operation(), opening.provider, opening.request)
	return noLink, pending, opening, err
}
