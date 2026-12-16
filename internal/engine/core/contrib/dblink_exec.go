package contrib

import (
	"context"
	"errors"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/remote"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func dblinkExec[A Authority](h dblinkHost[A], ctx context.Context, n plan.InstalledDblinkConnectionExpr, values [3]sqltype.Value, caller authorization.PrincipalRef) (result sqltype.Value, err error) {
	textCount := n.Count
	failOnError := true
	if n.ExecHasFlag {
		textCount--
		failOnError, err = values[textCount].Boolean()
		if err != nil {
			return sqltype.Value{}, err
		}
	}
	command, err := values[textCount-1].Text()
	if err != nil {
		return sqltype.Value{}, err
	}
	selector, named := "", textCount == 2
	if named {
		selector, err = values[0].Text()
		if err != nil {
			return sqltype.Value{}, err
		}
	}

	h.LockEngine()
	link, pending, opening, err := admitDblinkExecLocked(h, ctx, n, caller, selector, named)
	h.UnlockEngine()
	if err != nil {
		return sqltype.Value{}, err
	}
	finished := false
	execCtx := ctx
	if pending != nil {
		defer func() {
			if !finished {
				if closeErr := pending.Finish(); err == nil {
					err = closeErr
				}
			}
		}()
		if err := opening.open(pending); err != nil {
			return sqltype.Value{}, err
		}
		execCtx, link = pending.QueryLink()
	}
	admit := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		h.LockEngine()
		defer h.UnlockEngine()
		_, err := dblinkAuthorizationLocked(h, n, caller, ValidateDblinkConnection[A])
		return err
	}
	results, terminal, err := link.Execute(execCtx, command, admit)
	if err != nil {
		return sqltype.Value{}, err
	}
	if pending != nil {
		finishErr := pending.Finish()
		finished = true
		if finishErr != nil {
			return sqltype.Value{}, finishErr
		}
	}
	if err := admit(); err != nil {
		return sqltype.Value{}, err
	}
	var remoteErr error
	if terminal != nil {
		remoteErr = terminal
	}
	return dblinkExecResult(h.Operation(), n.Usage.Type, results, remoteErr, selector, named && pending == nil, failOnError)
}

func admitDblinkExecLocked[A Authority](h dblinkHost[A], ctx context.Context, n plan.InstalledDblinkConnectionExpr, caller authorization.PrincipalRef, selector string, named bool) (remote.DblinkQueryLink, *remote.DblinkOpen, dblinkOpening, error) {
	var noLink remote.DblinkQueryLink
	auth, err := h.RoutineAuthorizationLocked()
	if err != nil {
		return noLink, nil, dblinkOpening{}, err
	}
	if _, err := dblinkAuthorizationLocked(h, n, caller, ValidateDblinkConnection[A]); err != nil {
		return noLink, nil, dblinkOpening{}, err
	}
	owner := h.ExternalSQLHolderLocked()
	if owner != nil {
		if link, ok := owner.LookupDblink(selector, named); ok {
			return link, nil, dblinkOpening{}, nil
		}
	}
	if !named {
		return noLink, nil, dblinkOpening{}, dblinkSQLError("08003", "connection not available")
	}
	// Preserve the original selector for alias and direct conninfo resolution.
	// A one-shot connection does not reserve, truncate or publish a name.
	opening, err := dblinkOpeningLocked(h, auth, selector)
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

func dblinkExecResult(op *session.Operation, typ *sqltype.Descriptor, results []catalog.ExternalSQLResult, err error, name string, named, failOnError bool) (sqltype.Value, error) {
	var diagnostic *sqlstate.Error
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || !errors.As(err, &diagnostic) {
			return sqltype.Value{}, err
		}
	} else if len(results) != 0 {
		last := &results[len(results)-1]
		if last.Tuple {
			return sqltype.Value{}, dblinkSQLError("2F003", "statement returning results not allowed")
		}
		if last.CommandTag != "" {
			return sqltype.String(typ, last.CommandTag), nil
		}
	}

	// Like libpq, an empty terminal result supplies no diagnostic of its own.
	// Do not include remote positions, object/source fields, or severity.
	projected := sqlstate.Error{Code: "08006", Message: "could not obtain message string for remote error"}
	projected.Context = "while executing command on unnamed dblink connection"
	if named {
		projected.Context = `while executing command on dblink connection named "` + name + `"`
	}
	if diagnostic != nil {
		if diagnostic.Code != "" {
			projected.Code = diagnostic.Code
		}
		if diagnostic.Message != "" {
			projected.Message = diagnostic.Message
		}
		projected.Detail, projected.Hint = diagnostic.Detail, diagnostic.Hint
		if diagnostic.Context != "" {
			projected.Context = diagnostic.Context + "\n" + projected.Context
		}
	}
	if failOnError {
		projected.Severity, projected.SeverityUnlocalized = "ERROR", "ERROR"
		failure := projected
		return sqltype.Value{}, &failure
	}
	projected.Severity, projected.SeverityUnlocalized = "NOTICE", "NOTICE"
	op.EmitNotice(session.LevelNotice, projected)
	return sqltype.String(typ, "ERROR"), nil
}
