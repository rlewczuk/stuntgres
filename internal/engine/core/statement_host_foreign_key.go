package core

import (
	"context"
	"errors"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
	"stuntgres/internal/util"
	"stuntgres/internal/workadmission"
)

// statementHost implements dml.FinishHost for root and nested-command completion.
// The authorities it hands out are *AuthorizationView. The row, grant and
// admission bodies stay StatementScope methods because ALTER TABLE, CREATE
// TABLE and the write stage use them too.
var _ dml.FinishHost = (*statementHost)(nil)

func (h *statementHost) ForeignKeyJobs() ([]dml.ForeignKeyJob, map[ids.ObjectRef]lock.Mode, dml.Authority, error) {
	s := h.scope()
	e := s.Engine()
	e.Mu.Lock()
	defer e.Mu.Unlock()
	auth, err := e.AuthorizationLocked(s.Op)
	if err != nil {
		return nil, nil, nil, err
	}
	auth.Catalog = e.PrivateCatalogLocked(s.PendingCatalog())
	auth.Recapture(auth.Catalog)
	rows, deletes := s.Stage.Rows, s.Stage.Deletes
	if s.triggers.effectCommand != 0 {
		rows = nil
		deletes = nil
		var present [1]storage.RowVersion
		var deleted visibility.PrivateDeletes
		for _, event := range s.foreignKeyActionsOrZero().Transitions {
			if event.Command != s.triggers.effectCommand || event.Checked {
				continue
			}
			if event.Next.Row != 0 {
				if rows == nil {
					rows = make(map[ids.ObjectAddress][]storage.RowVersion)
				}
				// Reachability uses relation presence/direction, not row contents.
				rows[event.Relation] = present[:]
			} else {
				if deletes == nil {
					deletes = make(map[ids.ObjectAddress]*visibility.PrivateDeletes)
				}
				deletes[event.Relation] = &deleted
			}
		}
	}
	jobs, modes, err := dml.ForeignKeyReach(auth.Catalog, rows, deletes)
	return jobs, modes, &auth, err
}

func (h *statementHost) RecaptureAuthority(a dml.Authority) dml.Authority {
	s := h.scope()
	e := s.Engine()
	auth := *foreignKeyAuthorizationOf(a)
	e.Mu.Lock()
	defer e.Mu.Unlock()
	auth.Catalog = e.PrivateCatalogLocked(s.PendingCatalog())
	auth.Recapture(auth.Catalog)
	return &auth
}

func (h *statementHost) ForeignKeyAuthority() (dml.Authority, error) {
	s := h.scope()
	auth, err := OperationAuthorization(s.Op)
	if err != nil {
		return nil, err
	}
	e := s.Engine()
	e.Mu.Lock()
	defer e.Mu.Unlock()
	auth.Catalog = e.PrivateCatalogLocked(s.PendingCatalog())
	auth.Recapture(auth.Catalog)
	return &auth, nil
}

func (h *statementHost) ForeignKeyRows(ref ids.ObjectRef, idx ids.ObjectAddress) (table.ForeignKeyRows, error) {
	return h.scope().CaptureForeignKeyRows(ref, idx)
}

// RetainedForeignKeyRows borrows both images under stable isolation: current
// matches discover new and moved-in children, retained matches preserve
// moved-away successor conflicts. Neither creates another snapshot or copies
// values.
func (h *statementHost) RetainedForeignKeyRows(ref ids.ObjectRef, current table.ForeignKeyRows) (table.ForeignKeyRows, error) {
	s := h.scope()
	e := s.Engine()
	e.Mu.Lock()
	defer e.Mu.Unlock()
	var retained table.ForeignKeyRows
	if s.Owner.Isolation.Stable() && s.Owner.SnapshotSet {
		if root, exists := s.Owner.Roots[ref.Address]; exists {
			if root.Storage != current.Storage {
				return table.ForeignKeyRows{}, ids.ErrCatalogReplaced
			}
			retained = current
			// Header repair is nontransactional. Borrow the captured current
			// canonical header root with the retained version/end vectors.
			retained.Committed, retained.Ends, retained.Frontier = root.Versions, root.Ends, s.Owner.Frontier
		}
	}
	return retained, nil
}

func (h *statementHost) RefreshForeignKeyRows(ref ids.ObjectRef, rows *table.ForeignKeyRows) error {
	return h.scope().refreshForeignKeyRows(ref, rows)
}

func (h *statementHost) GrantForeignKey(ref ids.ObjectRef, row storage.RowVersion, mode lock.Mode, stored *storage.Relation) error {
	return h.scope().ForeignKeyGrant(ref, row, mode, stored)
}

func (h *statementHost) RefreshForeignKeyActionJob(job *dml.ForeignKeyJob) error {
	s := h.scope()
	e := s.Engine()
	e.Mu.Lock()
	defer e.Mu.Unlock()
	return dml.RefreshForeignKeyActionJob(e.PrivateCatalogLocked(s.PendingCatalog()), job)
}

func (h *statementHost) AdmitForeignKeyAction(ref ids.ObjectRef, job *dml.ForeignKeyJob, writable bool) error {
	return h.scope().admitForeignKeyAction(ref, job, writable)
}

func (h *statementHost) ForeignKeyActionRow(ref ids.ObjectRef, candidate storage.RowVersion, mode lock.Mode) (storage.RowVersion, bool, error) {
	return h.scope().foreignKeyActionRow(ref, candidate, mode)
}

func (h *statementHost) DeleteForeignKeyAction(ref ids.ObjectRef, old storage.RowVersion) error {
	return h.Stage.deleteForeignKeyAction(ref, old)
}

// enterForeignKeyActionCaptures sets the statement's captures aside for those of
// a referential action, which captureForeignKeyAction then makes, and returns
// the function that puts them back. The other fields of Input and Output stay
// shared: a SET in the action's triggers has to keep its effect on them.
func (s *StatementScope) enterForeignKeyActionCaptures() func() {
	inquiry, presentation, input, output := s.Inquiry, s.presentationSlot, s.Input, s.Output
	s.Inquiry, s.presentationSlot = inquirySnapshot{}, nil
	return func() {
		s.Inquiry, s.presentationSlot = inquiry, presentation
		copyCatalogInput(&s.Input, input)
		copyCatalogOutput(&s.Output, output)
	}
}

// captureForeignKeyAction captures all that the action's expressions read from
// the catalog as the installed actor, the owner of the referencing table. Any
// CHECK, domain, WHEN condition or default may need any of it, so nothing is
// left to demand.
func (s *StatementScope) captureForeignKeyAction() error {
	e := s.Engine()
	e.Mu.Lock()
	defer e.Mu.Unlock()
	auth, err := s.RoutineAuthorizationLocked()
	if err != nil {
		return err
	}
	var input sqltype.InputEnvironment
	if err = e.captureCatalogInputLocked(auth, s.Op, &input); err != nil {
		return err
	}
	copyCatalogInput(&s.Input, input)
	if err = e.CaptureCommentSnapshotLocked(s); err != nil {
		return err
	}
	return e.captureVisibilitySnapshotLocked(s)
}

// RI's generated writable SPI command takes its own READ COMMITTED pair.
// STABLE callees borrow this pair, not the suspended parent DML snapshot. At
// the stable isolation levels only the captures are the action's own.
func (h *statementHost) BeginForeignKeyActionSnapshot(
	job *dml.ForeignKeyJob,
	event dml.ForeignKeyActionTransition,
	action parser.ForeignKeyAction,
) (func(), error) {
	s := h.scope()
	leaveCaptures := s.enterForeignKeyActionCaptures()
	if s.Owner.Isolation.Stable() {
		if err := s.captureForeignKeyAction(); err != nil {
			leaveCaptures()
			return nil, err
		}
		return leaveCaptures, nil
	}
	e := s.Engine()
	snapshot, frontier, capture, demand := s.snap.current, s.snap.frontier, s.snap.exportCapture, s.snap.exportRootDemand
	target, targets, targetAdmission := s.snap.target, s.snap.targets, s.snap.targetAdmission
	parentView := s.View
	s.snap.current, s.snap.exportCapture = nil, nil
	s.snap.frontier = 0
	s.snap.target = visibility.Root{}
	s.snap.targets = nil
	s.snap.targetAdmission = false
	s.View = nil
	s.snap.exportRootDemand = false
	e.Mu.Lock()
	read := e.PrivateCatalogLocked(s.PendingCatalog())
	childEvent := stored.TriggerUpdate
	if action == parser.ForeignKeyCascade && event.Next.Row == 0 {
		childEvent = stored.TriggerDelete
	}
	attributes := job.Definition.Attributes
	if event.Next.Row == 0 && len(job.Definition.DeleteAttributes) != 0 {
		attributes = job.Definition.DeleteAttributes
	}
	if action == parser.ForeignKeySetDefault {
		for _, attribute := range attributes {
			for slot, actual := range job.Child.Attributes {
				if actual == attribute {
					node, _ := analyze.ColumnDefault(read, job.Child, slot)
					s.NoteUtilityExpressionDemandLocked(read, node)
					break
				}
			}
		}
	}
	s.snap.exportRootDemand = s.snap.exportRootDemand ||
		retainedWriteExportRootDemand(read, nil, job.Child, childEvent) ||
		triggerExportRootDemand(read, job.Child, childEvent, attributes) ||
		foreignKeyActionExportRootDemand(read, job.Child, childEvent, attributes, nil)
	if !s.snap.exportRootDemand && childEvent == stored.TriggerDelete && job.Child.Partition != nil {
		for _, address := range job.Child.Partition.Children {
			leaf, ok := read.Relation(address)
			if ok && (triggerExportRootDemand(read, leaf, childEvent, nil) || foreignKeyActionExportRootDemand(read, leaf, childEvent, nil, nil)) {
				s.snap.exportRootDemand = true
				break
			}
		}
	}
	e.Mu.Unlock()
	restore := func() {
		if s.View != nil && s.View != parentView {
			s.View.Release()
		}
		s.snap.current, s.snap.frontier, s.snap.exportCapture = snapshot, frontier, capture
		s.snap.exportRootDemand = demand
		s.snap.target, s.snap.targets, s.snap.targetAdmission = target, targets, targetAdmission
		s.View = parentView
		leaveCaptures()
	}
	err := s.snapshotDataPhase()
	if err == nil {
		err = s.captureForeignKeyAction()
	}
	if err != nil {
		restore()
		return nil, err
	}
	return restore, nil
}

// PlanForeignKeyActionInput reads the action's input environment and for SET
// DEFAULT binds the child's defaults with the root binder and retains their
// consumed original calls as the child-owner phase. It works on a copy of a, as
// the plan always has.
func (h *statementHost) PlanForeignKeyActionInput(
	ctx context.Context,
	a dml.Authority,
	job *dml.ForeignKeyJob,
	plan *dml.ForeignKeyActionPlan,
	event dml.ForeignKeyActionTransition,
	action parser.ForeignKeyAction,
) error {
	s := h.scope()
	e := s.Engine()
	auth := *foreignKeyAuthorizationOf(a)
	plan.Input = s.Input
	if action != parser.ForeignKeySetDefault {
		return nil
	}
	program := new(exec.RoutineProgram)
	evaluation := exec.Context{
		EvalStatement: exec.EvalStatement{Context: ctx, Host: HostOf(s), Catalog: auth.Catalog, Input: plan.Input, Output: s.Output},
		EvalFrame:     exec.EvalFrame{Scope: 1, Frame: 1},
		EvalAdmission: exec.EvalAdmission{RoutineAuthority: &auth, RoutineProgram: program},
	}
	b := analyze.Binding{Relation: job.Child}
	analyze.BindInsertDefaults(&e.Catalog.Owner, &b, auth.Catalog, parser.OverrideNone)
	plan.Defaults = make([]expr.Expr, len(plan.Targets))
	plan.DefaultOrigins = make([]analyze.DefaultOrigin, len(plan.Targets))
	for i, slot := range plan.Targets {
		if len(b.Insert.Defaults) != 0 {
			plan.Defaults[i] = b.Insert.Defaults[slot]
			plan.DefaultOrigins[i] = view.BindingDefaultOrigin(&b, slot)
		}
	}
	// Retained defaults can themselves cast to a checked domain even when
	// the action destination is an ordinary base type.
	binder := analyze.Binder{
		Host:  e.AnalysisHost(s.Op),
		Ctx:   util.DeactivateExecutionPause(workadmission.Suspend(ctx)),
		Input: plan.Input,
		Query: analyze.QueryScopeState{Auth: &auth},
	}
	e.Mu.Lock()
	err := binder.CaptureRetainedWriteInput(plan.Defaults, nil, nil)
	if err == nil && retainedWriteExportRootDemand(auth.Catalog, plan.Defaults, job.Child, stored.TriggerUpdate) {
		s.snap.exportRootDemand = true
		if !s.Owner.Isolation.Stable() && s.snap.exportCapture == nil {
			err = errors.New("stuntgres: foreign action export demand was not admitted before the active snapshot")
		}
	}
	e.Mu.Unlock()
	if err != nil {
		return err
	}
	plan.Input, evaluation.Input = binder.Input, binder.Input
	if plan.DomainChecks {
		evaluation.Input.DomainChecks = &evaluation
	}
	for i, expression := range plan.Defaults {
		if expression == nil {
			continue
		}
		folded, err := dml.FoldDefault(&evaluation, &b, plan.Targets[i], expression, auth.Catalog, exec.AdmitExpression)
		if err != nil {
			return err
		}
		plan.Defaults[i] = folded
	}
	// Immutable folding may have erased the call from plan.Defaults. Retain
	// its original manifest and actual owner actor, not the cooked value as
	// evidence of authority. Existing wait/publication fences readmit it.
	if len(program.Calls) != 0 {
		s.receipts.routinePrograms = append(
			s.receipts.routinePrograms,
			commandRoutineProgram{consumer: job.Child, ri: true, admission: program, riQuery: dml.ForeignKeyActionQuery(job, event, action, auth.Catalog)},
		)
	}
	return nil
}

func (h *statementHost) SwapForeignKeyActionAuthority(next dml.Authority) dml.Authority {
	// Not replaceActor: a nil next only restores the state before the action.
	previous := h.ForeignKeyActionAuth
	h.ForeignKeyActionAuth = nil
	if next != nil {
		h.ForeignKeyActionAuth = foreignKeyAuthorizationOf(next)
	}
	if previous == nil {
		return nil
	}
	return previous
}
