package core

import (
	"context"
	"errors"
	"fmt"
	"math"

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

const dblinkCursorPhaseLimit = 511

func dblinkCursorPhase(action, cursorName string) string {
	s := fmt.Sprintf(`while %s cursor "%s"`, action, cursorName)
	if len(s) > dblinkCursorPhaseLimit {
		s = s[:dblinkCursorPhaseLimit]
	}
	return s
}

func dblinkCursorContext(phaseText, connName string, named bool) string {
	if named {
		return phaseText + ` on dblink connection named "` + connName + `"`
	}
	return phaseText + " on unnamed dblink connection"
}

func dblinkCursorDiagnostic(upstream *sqlstate.Error, phaseText, connName string, named, fail bool) *sqlstate.Error {
	severity := "ERROR"
	if !fail {
		severity = "NOTICE"
	}
	if remote.EndsRemoteSession(upstream) {
		upstream = dblinkLostSession(upstream)
	}
	ctx := upstream.Context
	if ctx != "" {
		ctx += "\n"
	}
	ctx += dblinkCursorContext(phaseText, connName, named)
	return &sqlstate.Error{
		Severity: severity, SeverityUnlocalized: severity,
		Code: upstream.Code, Message: upstream.Message, Detail: upstream.Detail,
		Hint: upstream.Hint, Context: ctx,
	}
}

func dblinkCursorInternalError(prefix string, upstream *sqlstate.Error) *sqlstate.Error {
	sev := upstream.SeverityUnlocalized
	if sev == "" {
		sev = upstream.Severity
	}
	if sev == "" {
		sev = "ERROR"
	}
	msg := sev + ":  " + upstream.Message
	for _, field := range []struct{ label, text string }{
		{"DETAIL", upstream.Detail}, {"HINT", upstream.Hint}, {"CONTEXT", upstream.Context},
	} {
		if field.text != "" {
			msg += "\n" + field.label + ":  " + field.text
		}
	}
	return dblinkSQLError("XX000", prefix+": "+msg)
}

func dblinkCursorScalarResult(op *session.Operation, typ *sqltype.Descriptor, outcome remote.DblinkCursorOutcome, phaseText, connName string, named, fail bool) (sqltype.Value, error) {
	switch outcome.Phase {
	case remote.DblinkCursorPhaseBegin:
		if outcome.Terminal != nil {
			return sqltype.Value{}, dblinkCursorInternalError("begin error", outcome.Terminal)
		}
	case remote.DblinkCursorPhaseCommit:
		if outcome.Terminal != nil {
			return sqltype.Value{}, dblinkCursorInternalError("commit error", outcome.Terminal)
		}
	}
	if outcome.Terminal != nil {
		diag := dblinkCursorDiagnostic(outcome.Terminal, phaseText, connName, named, fail)
		if fail {
			return sqltype.Value{}, diag
		}
		op.EmitNotice(session.LevelNotice, *diag)
		return sqltype.String(typ, "ERROR"), nil
	}
	return sqltype.String(typ, "OK"), nil
}

func dblinkCursorFetchResult(ctx context.Context, shape *sqltype.Descriptor, input sqltype.InputEnvironment, outcome remote.DblinkCursorOutcome, cursorName, connName string, named, fail bool) ([]sqltype.Value, *sqlstate.Error, error) {
	if outcome.Terminal != nil {
		return nil, dblinkCursorDiagnostic(outcome.Terminal, dblinkCursorPhase("fetching from", cursorName), connName, named, fail), nil
	}
	if len(outcome.Results) == 0 {
		return nil, nil, errors.New("stuntgres: external SQL returned no cursor fetch result")
	}
	last := outcome.Results[len(outcome.Results)-1]
	if !last.Tuple {
		// Release PG dblink_fetch reports non-tuple success as local 34000 without wrapper Context or demotion.
		return nil, nil, dblinkSQLError("34000", fmt.Sprintf(`cursor "%s" does not exist`, cursorName))
	}
	if shape == nil || shape.IsDeferredRecord() {
		return nil, nil, dblinkSQLError("0A000", "function returning record called in context that cannot accept type record")
	}
	if len(last.Columns) != shape.CompositeLen() {
		return nil, nil, dblinkSQLError("42804", "remote query result rowtype does not match the specified FROM clause rowtype")
	}
	if last.RowCount == 0 {
		return nil, nil, nil
	}
	if _, err := dblinkRemoteInput(&input, last); err != nil {
		return nil, nil, err
	}
	rows, err := dblinkTupleRows(ctx, shape, input, last, true)
	if err != nil {
		return nil, nil, err
	}
	return rows, nil, nil
}

func (s *StatementScope) dblinkCursorAuthorizationLocked(n plan.InstalledDblinkCursorExpr, caller authorization.PrincipalRef) (AuthorizationView, error) {
	auth, err := s.RoutineAuthorizationLocked()
	if err != nil {
		return AuthorizationView{}, err
	}
	callerAuth := auth
	callerAuth.State.CurrentUser = caller
	return auth, contrib.ValidateDblinkCursor(callerAuth, n)
}

func (s *StatementScope) dblinkFetchAuthorizationLocked(n plan.InstalledDblinkFetchExpr, caller authorization.PrincipalRef) (AuthorizationView, error) {
	auth, err := s.RoutineAuthorizationLocked()
	if err != nil {
		return AuthorizationView{}, err
	}
	callerAuth := auth
	callerAuth.State.CurrentUser = caller
	return auth, contrib.ValidateDblinkFetch(callerAuth, n)
}

func (s *StatementScope) lookupDblinkEstablishedLocked(name string, named bool) (remote.DblinkQueryLink, error) {
	var noLink remote.DblinkQueryLink
	owner := s.dblinkOwnerLocked()
	if owner != nil {
		if link, ok := owner.LookupDblink(name, named); ok {
			return link, nil
		}
	}
	if named {
		return noLink, dblinkNamedNotAvailable(name)
	}
	return noLink, dblinkSQLError("08003", "connection not available")
}

func (s *StatementScope) dblinkCursor(
	n plan.InstalledDblinkCursorExpr,
	values [4]sqltype.Value,
	caller authorization.PrincipalRef,
) (result sqltype.Value, err error) {
	e := s.Engine()
	s.ReleaseReplacementRead()
	ctx := catalog.WithoutExternalSQLContext(s.executionContext())
	e.Mu.Lock()
	auth, err := s.dblinkCursorAuthorizationLocked(n, caller)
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

	named := n.Named()
	failOnError := true
	if n.HasFlag {
		failOnError, err = values[n.Count-1].Boolean()
		if err != nil {
			return sqltype.Value{}, err
		}
	}
	idx := 0
	connName := ""
	if named {
		connName, err = values[idx].Text()
		if err != nil {
			return sqltype.Value{}, err
		}
		idx++
	}
	cursorName, err := values[idx].Text()
	if err != nil {
		return sqltype.Value{}, err
	}
	idx++
	query := ""
	if n.Operation == functions.DblinkOpen {
		query, err = values[idx].Text()
		if err != nil {
			return sqltype.Value{}, err
		}
	}

	e.Mu.Lock()
	if _, err = s.dblinkCursorAuthorizationLocked(n, caller); err != nil {
		e.Mu.Unlock()
		return sqltype.Value{}, err
	}
	link, err := s.lookupDblinkEstablishedLocked(connName, named)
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
		_, err := s.dblinkCursorAuthorizationLocked(n, caller)
		return err
	}

	var outcome remote.DblinkCursorOutcome
	var phaseText string
	switch n.Operation {
	case functions.DblinkOpen:
		phaseText = dblinkCursorPhase("opening", cursorName)
		outcome, err = link.OpenCursor(ctx, cursorName, query, admit)
	case functions.DblinkClose:
		phaseText = dblinkCursorPhase("closing", cursorName)
		outcome, err = link.CloseCursor(ctx, cursorName, admit)
	default:
		return sqltype.Value{}, fmt.Errorf("stuntgres: unknown dblink cursor operation")
	}
	if err != nil {
		return sqltype.Value{}, err
	}
	if err := admit(); err != nil {
		return sqltype.Value{}, err
	}
	return dblinkCursorScalarResult(s.Op, n.Usage.Type, outcome, phaseText, connName, named, failOnError)
}

func (s *StatementScope) dblinkFetch(
	n plan.InstalledDblinkFetchExpr,
	values [4]sqltype.Value,
	caller authorization.PrincipalRef,
	input sqltype.InputEnvironment,
) (rows []sqltype.Value, err error) {
	e := s.Engine()
	s.ReleaseReplacementRead()
	ctx := catalog.WithoutExternalSQLContext(s.executionContext())
	e.Mu.Lock()
	auth, err := s.dblinkFetchAuthorizationLocked(n, caller)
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

	named := n.Named()
	failOnError := true
	if n.HasFlag {
		failOnError, err = values[n.Count-1].Boolean()
		if err != nil {
			return nil, err
		}
	}
	idx := 0
	connName := ""
	if named {
		connName, err = values[idx].Text()
		if err != nil {
			return nil, err
		}
		idx++
	}
	cursorName, err := values[idx].Text()
	if err != nil {
		return nil, err
	}
	idx++
	rawCount, err := values[idx].Integer()
	if err != nil {
		return nil, err
	}
	if rawCount < math.MinInt32 || rawCount > math.MaxInt32 {
		return nil, dblinkSQLError("22003", "integer out of range")
	}

	e.Mu.Lock()
	if _, err = s.dblinkFetchAuthorizationLocked(n, caller); err != nil {
		e.Mu.Unlock()
		return nil, err
	}
	link, err := s.lookupDblinkEstablishedLocked(connName, named)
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
		_, err := s.dblinkFetchAuthorizationLocked(n, caller)
		return err
	}

	outcome, err := link.FetchCursor(ctx, cursorName, int32(rawCount), admit)
	if err != nil {
		return nil, err
	}
	if err := admit(); err != nil {
		return nil, err
	}
	rows, diagnostic, err := dblinkCursorFetchResult(ctx, n.Usage.Type, input, outcome, cursorName, connName, named, failOnError)
	if err != nil {
		return nil, err
	}
	if diagnostic != nil {
		if failOnError {
			return nil, diagnostic
		}
		s.Op.EmitNotice(session.LevelNotice, *diagnostic)
	}
	return rows, nil
}
