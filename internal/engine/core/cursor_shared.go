package core

import (
	"context"
	"time"

	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqltype"
)

type portalObservation struct {
	stmtStats           statementStatsState
	deferStatementStats bool
	autoExp             autoExplainState
	deferAutoExplain    bool
}

type portalObservationActivation struct {
	frame            *statementStatsFrame
	previousCounters *statementStatsFrame
	statsStart       time.Time
	auto             *autoExplainFrame
	previousAuto     *autoExplainFrame
	previousContext  context.Context
	previousFamily   *bool
}

func (o *portalObservation) activate(s *StatementScope) portalObservationActivation {
	frame := o.stmtStats.frame
	previousCounters := s.stmtStats.activateStatementCounters(frame)
	var statsStart time.Time
	if frame != nil {
		statsStart = time.Now()
	}
	auto := o.autoExp.frame
	auto.resume()
	previousAuto, previousContext := s.autoExp.frame, s.run.invocation
	previousFamily := s.autoExp.family
	s.autoExp.family = o.autoExp.family
	if auto != nil {
		s.autoExp.frame = auto
		s.run.invocation = auto.observation.Context(s.executionContext())
	}
	return portalObservationActivation{
		frame:            frame,
		previousCounters: previousCounters,
		statsStart:       statsStart,
		auto:             auto,
		previousAuto:     previousAuto,
		previousContext:  previousContext,
		previousFamily:   previousFamily,
	}
}

func (a *portalObservationActivation) attachAutoExplain(s *StatementScope, o *portalObservation) {
	a.auto = o.autoExp.frame
	if a.auto != nil {
		a.auto.resume()
		s.autoExp.frame = a.auto
		s.run.invocation = a.auto.observation.Context(s.executionContext())
	}
}

func (o *portalObservation) suspend(s *StatementScope, act portalObservationActivation, failed bool) {
	if act.frame != nil {
		act.frame.elapsed += time.Since(act.statsStart)
		act.frame.failed = act.frame.failed || failed
	}
	s.stmtStats.restoreStatementCounters(act.frame, act.previousCounters)
	act.auto.pause()
	if act.auto != nil {
		act.auto.failed = act.auto.failed || failed
	}
	s.autoExp.frame, s.run.invocation = act.previousAuto, act.previousContext
	s.autoExp.family = act.previousFamily
}

func (o *portalObservation) beginRelease() time.Time {
	o.autoExp.frame.resume()
	if o.stmtStats.frame != nil {
		return time.Now()
	}
	return time.Time{}
}

func (o *portalObservation) finish(statsStart time.Time, failed, executed bool) {
	if f := o.stmtStats.frame; f != nil {
		if !statsStart.IsZero() {
			f.elapsed += time.Since(statsStart)
		}
		f.executed = executed
		f.failed = f.failed || failed
		if !o.deferStatementStats {
			f.finish(!f.failed)
		}
		o.stmtStats.frame = nil
	}
	if auto := o.autoExp.frame; auto != nil {
		auto.pause()
		auto.executed = executed
		auto.failed = auto.failed || failed
		if !o.deferAutoExplain {
			auto.finish(nil, false)
		}
		o.autoExp.frame = nil
	}
	o.autoExp.statement = nil
}

func (s *StatementScope) newQueryProducer(
	project *plan.ProjectNode,
	source *exec.Source,
	values []sqltype.Value,
	captureAsync bool,
) *sqlCursor {
	c := &sqlCursor{
		tx:                  s.TxRef,
		epoch:               s.TxRef.Epoch(),
		PreparedResource:    PreparedResource{Root: project},
		schema:              project.Schema(),
		Source:              source,
		authority:           s.authority,
		leaves:              s.QuerySources,
		locks:               s.QueryLockContext,
		deparse:             s.Inquiry.deparseCapture,
		routineDependencies: s.RoutineDependencies,
		routineAuth:         s.RoutineAuth,
	}
	c.snap.current, c.snap.frontier = s.snap.current, s.snap.frontier
	c.snap.exportCapture = s.snap.exportCapture
	exec.AdmitScan(project, source)
	c.state = exec.State{
		Methods:    s.PlannerMethods,
		Source:     source,
		SourceMode: exec.SourceReusable,
		Parameters: values,
		Input:      s.Input,
		Output:     s.Output,
		Locking:    source.Locks != nil && source.Locks.RowMarked(),
		HashFilter: exec.HashQueryFilter(project),
	}
	c.state.CapturePlannerAdmission()
	if captureAsync {
		c.state.CaptureAsyncAdmission()
	}
	c.state.Input.LockedDomainInput, c.state.Input.DomainChecks = nil, nil
	c.state.Input.XMLInput = cursorXMLInput{authority: c.authority}
	c.state.Output.XMLNotice = nil
	// Presentation readers stored in query frames must not retain this admission.
	c.state.Output.Regclass, c.state.Output.Regtype = nil, nil
	c.state.Output.Regproc, c.state.Output.Regrole, c.state.Output.Operator = nil, nil, nil
	c.state.Output.Regcollation, c.state.Output.Regnamespace, c.state.Output.RegTS = nil, nil, nil
	c.deparse.deparseAuth.Session, c.deparse.deparseAuth.settings = nil, nil
	regobj.DetachCursorInput(&c.state.Input, c.authority)
	c.foreignHolder = s.foreignTablesSlot.takeHolder()
	s.rls.takeRowSecurityPrograms(c)
	return c
}

func lookupSessionPortal(sess *session.Session, name string) (*protocolPortal, *sqlCursor) {
	payload := PayloadOf(sess)
	p := protocolPortalOf(payload.PreparedSQL.Binding(name))
	if p != nil && p.Retired {
		p = nil
	}
	return p, payload.Cursors.Entries[name]
}

func portalNameInUse(sess *session.Session, name string) bool {
	p, c := lookupSessionPortal(sess, name)
	return p != nil || c != nil
}
