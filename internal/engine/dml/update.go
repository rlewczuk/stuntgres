package dml

import (
	"context"
	"errors"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/sqltype"
)

// UpdateInput is one UPDATE execution: the captured target Source, the FROM
// sources (nil without FROM or subquery demand), the canonical parameters and
// the target schema name. ExecuteUpdate closes Source and From.
type UpdateInput struct {
	Context               context.Context
	Binding               analyze.Binding
	Source                *exec.Source
	From                  *exec.Source
	Parameters            []sqltype.Value
	Schema                string
	DefaultOccurrence     exec.DefaultOccurrence // Original preparation ownership, not runtime row identity.
	SkipStatementTriggers bool                   // True when an outer foreign inheritance parent owns statement triggers.
	BorrowInputs          bool                   // True when caller retains ownership of From.
}

// ExecuteUpdate runs UPDATE after the root has captured the target and its
// sources and released Engine.mu. The candidate set is frozen first; each
// candidate then takes its row lock, rereads its latest version, rechecks the
// predicate when it moved, validates and stages its replacement.
func ExecuteUpdate(h Host, in UpdateInput) (outcome Outcome, err error) {
	ctx, b, source, from := in.Context, in.Binding, in.Source, in.From
	defer source.Close()
	source.Host = h
	if !in.SkipStatementTriggers {
		var closeFrom *exec.Source
		if !in.BorrowInputs {
			closeFrom = from
		}
		if err := enterMutationStatement(h, b, stored.TriggerUpdate, closeFrom); err != nil {
			return Outcome{}, err
		}
		defer CompleteAfterStatement(h, b, stored.TriggerUpdate, &outcome, &err)
	}
	if !updateTargetCurrent(h, b, source) {
		if from != nil && !in.BorrowInputs {
			from.Close()
		}
		return Outcome{}, ids.ErrCatalogReplaced
	}
	positioned, err := positionedMutationRow(h, b, exec.DMLObservationOf(ctx))
	if err != nil {
		if from != nil && !in.BorrowInputs {
			from.Close()
		}
		return Outcome{}, err
	}
	inputs := source
	if from != nil {
		if !in.BorrowInputs {
			if err := exec.SelectQuerySources(ctx, from); err != nil {
				return Outcome{}, err
			}
			from = view.FreezeWriteSources(from, b.QuerySources, h.QueryAuthority(), h)
			defer from.Close()
		}
		inputs = from
	}
	rawDemand, err := captureMutationXmax(h, b, source, inputs)
	if err != nil {
		return Outcome{}, err
	}
	input, outputEnv := h.Environments()
	state := exec.State{Source: inputs, SourceMode: exec.SourceReusable, Parameters: in.Parameters, Input: input, Output: outputEnv, Locking: inputs.Locks != nil}
	state.Methods = h.AdmittedPlannerMethods()
	state.CapturePlannerAdmission()
	defer state.ReleaseMemberships()
	defer outcome.finishSources(&state, &err)
	eval := state.Evaluation(ctx)
	eval.DefaultOccurrence = in.DefaultOccurrence
	eval.PhysicalRawXmax = source.Identity.RawXmax
	var smallUpdateOutputs [4]sqltype.Value
	if b.Update.OutputWidth != 0 {
		if b.Update.OutputWidth <= len(smallUpdateOutputs) {
			eval.Update.OutputScratch = smallUpdateOutputs[:b.Update.OutputWidth]
		} else {
			eval.Update.OutputScratch = make([]sqltype.Value, b.Update.OutputWidth)
		}
	}
	started := h.LastCommand()
	var stage exec.Stage
	pairs := updateFromPairs{rows: 1, columns: len(b.Relation.Columns)}
	var updated map[MutationRowIdentity]bool
	if b.Update.From != nil {
		state.IdentityReads = mutationReadsIdentity(&b)
		stage, err = exec.OpenNode(ctx, &state, b.Update.From)
		if err != nil {
			return Outcome{}, err
		}
		stage, err = exec.SettlePendingQueryMarks(ctx, &state, b.Update.From, stage)
		if err != nil {
			return Outcome{}, err
		}
		defer outcome.finishQueryStage(&stage, &err)
		if err := stage.Drain(ctx); err != nil {
			return Outcome{}, err
		}
		pairs.stage, pairs.rows = &stage, stage.Count()
		if pairs.rows != 0 {
			pairs.frame = make([]sqltype.Value, pairs.columns+b.Update.SourceWidth)
			updated = make(map[MutationRowIdentity]bool)
		}
	}
	var output *exec.FinalRows
	keep := false
	if b.Returning != nil {
		output = exec.NewFinalRows(b.Returning.Schema, 0)
		output.Output = outputEnv
		defer func() {
			if !keep {
				output.Close()
			}
		}()
	}
	candidates, err := collectUpdateCandidates(ctx, h, b, source, &eval, pairs, positioned, started)
	if err != nil {
		return Outcome{}, err
	}
	rows := updateRows{
		ctx: ctx, h: h, b: b, schema: in.Schema, eval: &eval, pairs: pairs, rawDemand: rawDemand, selected: h.LastCommand(),
		batches: newUpdateBatches(b.Ref, source, len(candidates)), output: output,
	}
	if returningHasPhysicalHeaders(b.Returning) {
		rows.accepted = make([]storage.RowVersion, 1)
	}
	var count int64
	for i := range candidates {
		if err := ctx.Err(); err != nil {
			return Outcome{}, err
		}
		applied, err := rows.apply(&candidates[i], updated)
		if err != nil {
			return Outcome{}, err
		}
		if applied {
			count++
		}
	}
	if output != nil && b.Returning.RegclassOutput && output.Count != 0 {
		if err := h.CaptureRegclassOutput(output); err != nil {
			return Outcome{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return Outcome{}, err
	}
	keep = true
	if output != nil {
		return Outcome{Count: count, Rows: output}, nil
	}
	return Outcome{Count: count}, nil
}

// updateTargetCurrent reports whether the admitted target still has the
// storage generation the source captured. A partition root routed by
// PartitionInsert is virtual: it has no storage of its own.
func updateTargetCurrent(h Host, b analyze.Binding, source *exec.Source) bool {
	_, lockedStorage := h.Target()
	virtual := b.Relation.Partition != nil &&
		b.Storage == nil &&
		lockedStorage == nil &&
		h.Command().PartitionInsert != nil &&
		h.Command().PartitionInsert.Target.Address() == b.Ref.Address
	foreignRoot := b.Relation.RelationKind == catalog.ForeignRelation && b.Storage == nil && lockedStorage == nil
	return virtual || foreignRoot || b.Storage != nil && b.Storage == lockedStorage && b.Storage == source.View.Data().GenerationAt(b.Ref.Address)
}

// mutationReadsIdentity reports whether the FROM/USING query, the predicate,
// SET or RETURNING read a source row's identity.
func mutationReadsIdentity(b *analyze.Binding) bool {
	from, predicate := b.Delete.Using, b.Predicate
	if b.Update != nil {
		from, predicate = b.Update.From, b.Update.Predicate
	}
	if exec.QueryHasIdentityReads(from) || exec.BoundHasIdentityReads(predicate) {
		return true
	}
	if b.Update != nil {
		for _, expression := range b.Update.Assignments {
			if exec.BoundHasIdentityReads(expression) {
				return true
			}
		}
		for _, target := range b.Update.ArrayTargets {
			if exec.AssignmentTargetHasIdentityReads(target) {
				return true
			}
		}
	}
	if b.Returning != nil {
		for _, expression := range b.Returning.Expressions {
			if exec.BoundHasIdentityReads(expression) {
				return true
			}
		}
	}
	return false
}

// updateFromPairs pairs a target row with the drained FROM rows. Without FROM
// stage is nil and every target row forms one pair with itself; with FROM the
// predicate, SET and RETURNING read the joined frame: the target columns,
// then the FROM row.
type updateFromPairs struct {
	stage   *exec.Stage
	rows    int
	frame   []sqltype.Value
	columns int
}

// bind makes target, joined with FROM row j, the evaluation row.
func (p updateFromPairs) bind(eval *exec.Context, target []sqltype.Value, j int) {
	eval.Row = target
	if p.stage == nil {
		return
	}
	copy(p.frame, target)
	copy(p.frame[p.columns:], p.stage.Source.Row(p.stage.Index(j)))
	eval.Row = p.frame
	eval.BindQueryIdentity(p.stage.Source, p.stage.Index(j))
}

// collectUpdateCandidates freezes the candidate set before the first row
// wait: every target row the snapshot shows that row security admits, paired
// with each FROM row, that satisfies the predicate. Rechecks can remove
// candidates but never discover rows that did not qualify in this snapshot.
// Without FROM a candidate is Selected after its own predicate, as in
// PostgreSQL. With FROM PostgreSQL's plan decides whether a function in the
// query runs before or after a target row changes, so every command since
// started counts as run after it.
func collectUpdateCandidates(
	ctx context.Context,
	h Host,
	b analyze.Binding,
	source *exec.Source,
	eval *exec.Context,
	pairs updateFromPairs,
	positioned MutationRowIdentity,
	started uint64,
) ([]UpdateCandidate, error) {
	roles := exec.DMLObservationOf(ctx)
	targetActual := roles.Role(exec.DMLTargetScan)
	pairActual := roles.Role(exec.DMLCandidateJoin)
	predicateActual := roles.Role(exec.DMLPredicate)
	var candidates []UpdateCandidate
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	targetActual.BeginLoop()
	pairActual.BeginLoop()
	predicateActual.BeginLoop()
	qualification := exec.NewQualification(b.Update.Predicate)
	scan, err := openTargetScan(ctx, source, b.Update.Predicate, eval, targetActual)
	if err != nil {
		return nil, err
	}
	for {
		i, ok := scan.Next()
		if !ok {
			return candidates, nil
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		targetActual.StartWork()
		scan.Fetch(i)
		physical := MutationPhysicalRow(source, i, b)
		exec.ObserveLogicalAccess(ctx)
		targetActual.Emit()
		targetActual.EndWork()
		old := physical.Version
		if b.CurrentOf != "" && !mutationPositionMatches(positioned, physical, source) {
			continue
		}
		if pairs.rows == 0 {
			continue
		}
		eval.Row = physical.Values(old)
		eval.Physical.Table, eval.Physical.Version = physical.Leaf.Ref, old
		visible, _, err := exec.EvaluateRowSecurity(h.Command().RLS.Old, eval, eval.Row)
		if err != nil {
			return nil, err
		}
		if !visible {
			continue
		}
		for j := range pairs.rows {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			pairActual.StartWork()
			eval.Physical.Table, eval.Physical.Version = physical.Leaf.Ref, old
			pairs.bind(eval, physical.Values(old), j)
			pairActual.Emit()
			pairActual.EndWork()
			predicateActual.StartWork()
			matches, err := qualification.Matches(eval)
			predicateActual.EndWork()
			if err != nil {
				return nil, err
			}
			if pairs.stage != nil {
				exec.KeepResolved(pairs.stage.Source.Row(pairs.stage.Index(j)), pairs.frame[pairs.columns:])
			}
			if matches {
				predicateActual.Emit()
				selected := started
				if pairs.stage == nil {
					selected = h.LastCommand()
				}
				candidates = append(candidates, UpdateCandidate{RowVersion: old, Slot: physical.Hint, SourceIndex: j, Selected: selected, Physical: physical})
			}
		}
	}
}

// updateBatch collects the in-place replacements of one physical target: the
// predecessors, the one-row batch of the proposal being staged, reused for the
// next one, how many of the target's staged rows prior already indexes, and
// the predecessor versions other producers staged.
type updateBatch struct {
	ref    ids.ObjectRef
	old    []storage.RowVersion
	row    index.WriteBatch
	staged int
	prior  map[ids.VersionID]struct{}
}

// updateBatches holds one batch per inheritance segment, or the target's
// single batch.
type updateBatches struct {
	single   updateBatch
	segments []updateBatch
}

func newUpdateBatches(ref ids.ObjectRef, source *exec.Source, candidates int) updateBatches {
	batches := updateBatches{single: updateBatch{ref: ref}}
	if source.Inheritance.Segments == nil {
		batches.single.old = make([]storage.RowVersion, 0, min(candidates, source.Count()))
	}
	if source.Inheritance.Segments != nil && candidates != 0 {
		batches.segments = make([]updateBatch, len(source.Inheritance.Segments))
		for i, segment := range source.Inheritance.Segments {
			batches.segments[i].ref = segment.Leaf.Ref
			batches.segments[i].old = make([]storage.RowVersion, 0, min(candidates, segment.Prefix.Count()))
		}
	}
	return batches
}

// of is the batch of the physical target ref.
func (b *updateBatches) of(ref ids.ObjectRef) *updateBatch {
	for i := range b.segments {
		if b.segments[i].ref == ref {
			return &b.segments[i]
		}
	}
	return &b.single
}

// updateRows is what every candidate of one UPDATE shares: the statement's
// host and binding, its evaluation context and FROM pairs, the write batches
// and the RETURNING rows.
type updateRows struct {
	ctx       context.Context
	h         Host
	b         analyze.Binding
	schema    string
	eval      *exec.Context
	pairs     updateFromPairs
	rawDemand bool
	selected  uint64 // The last command that selecting the candidates ran.
	batches   updateBatches
	accepted  []storage.RowVersion
	output    *exec.FinalRows
}

// updateAttempt is one candidate's state across its rechecks: the row lock it
// asks for, the SET result computed before the first wait, and which BEFORE
// triggers already fired. late is set once a successor forced a recheck.
type updateAttempt struct {
	candidate        *UpdateCandidate
	ref              ids.ObjectRef
	identity         MutationRowIdentity
	prelock          bool
	mode             lock.Mode
	operation        TupleOperation
	request          UpdateRowRequest
	initialRow       []sqltype.Value
	initialReady     bool
	beforeDone       bool
	beforeDeleteDone bool
	late             bool
}

// updateRow is a candidate's latest version under its row lock: the values SET
// read, SET's result and the physical replacement row.
type updateRow struct {
	old         storage.RowVersion
	hint        int
	oldValues   []sqltype.Value
	row         []sqltype.Value
	physicalRow []sqltype.Value
}

// updateStep is the outcome of staging one locked candidate.
type updateStep uint8

const (
	updateStaged  updateStep = iota // the replacement is staged
	updateSkipped                   // the row is gone or a BEFORE trigger vetoed it
	updateRetry                     // a successor appeared under the stronger lock: recheck it
)

// apply locks one candidate, rechecks it against its latest version and
// stages its replacement, again after every successor that appears meanwhile.
// updated marks the targets a FROM pair already updated. It reports whether
// the candidate was updated.
func (u *updateRows) apply(candidate *UpdateCandidate, updated map[MutationRowIdentity]bool) (bool, error) {
	a, err := u.prepareAttempt(candidate)
	if err != nil {
		return false, err
	}
	for {
		if err := u.h.AcquireUpdateRow(a.ref, candidate.Physical.Version, a.mode, TupleWait{Operation: a.operation}); err != nil {
			return false, err
		}
		if !a.initialReady {
			a.initialRow, err = EvaluateUpdateAssignments(u.eval, u.b.Update, u.b.Targets, candidate.Physical.Values(candidate.RowVersion))
			if err != nil {
				return false, err
			}
			a.initialReady = true
		}
		// Each eligible FROM pair demands SET once, including losing
		// pairs, but its already accepted target is not external EPQ.
		if u.pairs.stage != nil && updated[a.identity] {
			return false, nil
		}
		r, proceed, err := u.recheckLatest(&a)
		if err != nil || !proceed {
			return false, err
		}
		step, err := u.stage(&a, &r)
		if err != nil || step == updateSkipped {
			return false, err
		}
		if step == updateRetry {
			a.late = true
			continue
		}
		if u.output != nil {
			if err := u.appendReturning(&r); err != nil {
				return false, err
			}
		}
		if u.pairs.stage != nil {
			updated[a.identity] = true
		}
		return true, nil
	}
}

// prepareAttempt binds the candidate's frozen row and chooses its row lock.
// BEFORE prelocking demands the source targetlist before it can wait.
// Ordinary admission keeps its existing grant-before-demand boundary; neither
// path replays one pair merely for an own winner.
func (u *updateRows) prepareAttempt(candidate *UpdateCandidate) (updateAttempt, error) {
	ref := candidate.Physical.Leaf.Ref
	u.eval.Physical.Table, u.eval.Physical.Version = ref, candidate.RowVersion
	u.eval.Physical.XmaxValid, u.eval.OldPhysical.XmaxValid = false, false
	u.pairs.bind(u.eval, candidate.Physical.Values(candidate.RowVersion), candidate.SourceIndex)
	a := updateAttempt{
		candidate: candidate,
		ref:       ref,
		identity:  MutationRowIdentity{Ref: ref, Row: candidate.Row, Version: candidate.Version},
		prelock:   HasRowTriggers(candidate.Physical.Leaf.Relation, stored.TriggerUpdate, stored.TriggerBefore),
		mode:      lock.ForNoKeyUpdate,
		operation: TupleUpdate,
	}
	if a.prelock {
		var err error
		a.initialRow, err = EvaluateUpdateAssignments(u.eval, u.b.Update, u.b.Targets, candidate.Physical.Values(candidate.RowVersion))
		if err != nil {
			return a, err
		}
		a.initialReady = true
		a.operation = TupleLock
		var layout []int
		if candidate.Physical.Segment != nil {
			layout = candidate.Physical.Segment.Layout
		}
		a.mode, err = updatePrelockMode(u.h, ref, u.b.Targets, layout)
		if err != nil {
			return a, err
		}
	}
	a.request = NewUpdateRowRequest(ref, *candidate)
	a.request.Selection = CommandWindow{After: candidate.Selected, Until: u.selected}
	a.request.GrantMode, a.request.WaitOp = a.mode, a.operation
	return a, nil
}

// recheckLatest rereads the locked candidate's latest version. A successor
// written by another transaction, or any version after a late recheck, must
// still satisfy the predicate and gets SET evaluated again; BEFORE UPDATE
// triggers fire once. It reports false when the candidate is gone, no longer
// matches or was vetoed.
func (u *updateRows) recheckLatest(a *updateAttempt) (updateRow, bool, error) {
	c := a.candidate
	latest, err := u.h.LatestUpdateRow(a.request)
	old, live := latest.Version, latest.Live
	if err != nil {
		return updateRow{}, false, err
	}
	if !live {
		return updateRow{}, false, u.ended(a, latest)
	}
	externalChange := old.Version != c.Version && (old.Born != 0 || old.ForcedFrozen)
	r := updateRow{old: old, hint: latest.Hint, oldValues: c.Physical.Values(c.RowVersion)}
	if externalChange || a.late {
		r.oldValues = c.Physical.Values(old)
	}
	u.eval.Physical.Table, u.eval.Physical.Version = a.ref, old
	u.eval.OldPhysical.Table, u.eval.OldPhysical.Version = a.ref, old
	u.eval.Physical.XmaxValid, u.eval.OldPhysical.XmaxValid = false, false
	u.eval.OldRow = nil
	u.pairs.bind(u.eval, r.oldValues, c.SourceIndex)
	if externalChange || a.prelock {
		if err := u.h.PhysicalRowLock(a.ref, old, a.mode); err != nil {
			return updateRow{}, false, err
		}
	}
	if err := exec.CaptureReturningXmax(u.eval, u.rawDemand); err != nil {
		return updateRow{}, false, err
	}
	if externalChange || a.late {
		matches, err := mutationMatches(u.h, u.eval, u.b.Update.Predicate)
		if err != nil || !matches {
			return updateRow{}, false, err
		}
	}
	// RHS and bounds see the unchanged old frame; partial writes compose
	// only in this private replacement. Losing FROM pairs still demand SET.
	r.row = a.initialRow
	if externalChange || a.late {
		r.row, err = EvaluateUpdateAssignments(u.eval, u.b.Update, u.b.Targets, r.oldValues)
		if err != nil {
			return updateRow{}, false, err
		}
	}
	r.physicalRow = ScatterMutationRow(c.Physical, old, r.row, u.b.Targets)
	if !a.beforeDone {
		before, failure := beforeMutationUpdate(u.h, u.b, c.Physical, old, r.row, r.physicalRow)
		if failure != nil {
			return updateRow{}, false, failure
		}
		a.beforeDone = true
		if !before.Proceed {
			return updateRow{}, false, nil
		}
		r.physicalRow = before.Row
	}
	return r, true, nil
}

// ended is the outcome for a candidate that is not live: nil skips it. A row
// that another command of the transaction ended is an error.
func (u *updateRows) ended(a *updateAttempt, latest LatestRow) error {
	if !latest.Triggered {
		return nil
	}
	// The move of a partition key has locked the row for deletion by then.
	if a.beforeDeleteDone {
		return triggeredChangeError("deleted")
	}
	return triggeredChangeError("updated")
}

// stage validates the locked replacement and stages it. A changed unique or
// partition key first takes the stronger row lock; a row whose partition key
// moves it to another partition is deleted and reinserted there, any other
// row is replaced in place.
func (u *updateRows) stage(a *updateAttempt, r *updateRow) (updateStep, error) {
	c := a.candidate
	destination, physicalRow, err := prepareUpdateRow(u.h, u.b, c.Physical, u.schema, r.physicalRow, r.row, u.eval)
	if err != nil {
		return updateSkipped, err
	}
	r.physicalRow = physicalRow
	keyChanged := destination != nil
	if !keyChanged {
		keyChanged, err = UniqueKeyChanged(u.h, a.ref, r.old.Values, r.physicalRow)
	}
	if err != nil {
		return updateSkipped, err
	}
	// A BEFORE trigger can have ended this row itself; the unique probe below
	// must not be the one to notice.
	if a.prelock && !keyChanged {
		latest, err := u.h.LatestUpdateRow(a.request)
		if err != nil {
			return updateSkipped, err
		}
		if !latest.Live {
			return updateSkipped, u.ended(a, latest)
		}
	}
	if keyChanged {
		operation := TupleUpdate
		if destination != nil {
			operation = TupleDelete
			if !a.beforeDeleteDone {
				operation = deleteTupleWaitOperation(c.Physical.Leaf.Relation)
			}
		}
		if err := u.h.AcquireUpdateRow(a.ref, r.old, lock.ForUpdate, TupleWait{Operation: operation}); err != nil {
			return updateSkipped, err
		}
		strongRequest := a.request
		strongRequest.GrantMode, strongRequest.WaitOp = lock.ForUpdate, operation
		strongRequest.WaitVersion = r.old.Version
		latest, err := u.h.LatestUpdateRow(strongRequest)
		if err != nil {
			return updateSkipped, err
		}
		if !latest.Live {
			return updateSkipped, u.ended(a, latest)
		}
		if latest.Version.Version != r.old.Version {
			return updateRetry, nil
		}
	}
	if destination == nil {
		return u.replace(a, r, keyChanged)
	}
	moved, err := moveUpdateRow(u.h, u.b, c.Physical, r.old, destination, r.physicalRow, r.row, u.eval, u.accepted, &a.beforeDeleteDone)
	if errors.Is(err, ErrTupleRecheck) {
		return updateRetry, nil
	}
	if err != nil || !moved {
		return updateSkipped, err
	}
	return updateStaged, nil
}

// replace stages an in-place replacement through its physical target's batch.
// When the stage reports a successor, the proposal is withdrawn again.
func (u *updateRows) replace(a *updateAttempt, r *updateRow, keyChanged bool) (updateStep, error) {
	c, ref := a.candidate, a.ref
	if err := ClaimUniqueRow(u.ctx, u.h, ref, r.old); err != nil {
		return updateSkipped, err
	}
	r.old.PendingKeyChange = r.old.PendingKeyChange || keyChanged
	batch := u.batches.of(ref)
	batch.old = append(batch.old, r.old)
	actionMode := lock.MultiNoKeyAction
	if keyChanged {
		actionMode = lock.MultiUpdateAction
	}
	proposal := index.WriteCandidate{Values: r.physicalRow}
	// No prefix: every accepted row is staged before the next one is probed.
	if err := CheckUniqueRow(u.ctx, u.h, ref, &proposal, batch.old, index.WriteBatch{}); err != nil {
		return updateSkipped, err
	}
	if err := CheckViewRow(u.h, &u.b, r.row, u.eval); err != nil {
		return updateSkipped, err
	}
	if c.Physical.Segment != nil && c.Physical.Segment.Layout != nil {
		for i, slot := range c.Physical.Segment.Layout {
			r.row[i] = r.physicalRow[slot]
		}
	}
	batch.row = batch.row.Prefix(0)
	batch.row.Append(proposal)
	one := batch.row
	one.ActionMode = actionMode
	one.PredecessorHint, one.PredecessorHintKnown = r.hint, r.hint >= 0
	if u.accepted != nil {
		one.Accepted = u.accepted
	}
	// Other action producers can have staged this physical target already.
	// Index only their prefix/additions; our accepted targets are distinct
	// and appending never mutates a prefix retained by an earlier view.
	existing := u.h.PrivateRows(ref.Address).Staged
	if len(existing) < batch.staged {
		batch.staged = 0
	}
	for _, predecessor := range existing[batch.staged:] {
		if batch.prior == nil {
			batch.prior = make(map[ids.VersionID]struct{})
		}
		batch.prior[predecessor.Version] = struct{}{}
		for prior := predecessor.PrivateHistory; prior != nil; prior = prior.Next {
			batch.prior[prior.Version.Version] = struct{}{}
		}
	}
	var err error
	_, overlap := batch.prior[r.old.Version]
	if overlap {
		_, err = ReplaceRows(u.ctx, u.h, ref, batch.old[len(batch.old)-1:], one, ReplaceMerge)
	} else {
		_, err = ReplaceRows(u.ctx, u.h, ref, batch.old[len(batch.old)-1:], one, ReplaceAppend)
	}
	if errors.Is(err, ErrTupleRecheck) {
		discardExclusion(u.h, &proposal)
		batch.old = batch.old[:len(batch.old)-1]
		return updateRetry, nil
	}
	if err != nil {
		return updateSkipped, err
	}
	if u.accepted != nil {
		u.eval.Physical.Version = u.accepted[0]
		if u.accepted[0].PrivateHistory != nil {
			u.eval.OldPhysical.Version = u.accepted[0].PrivateHistory.Version
		}
		u.eval.OldPhysical.Version.DeleteFullXID = u.h.Ticket().AssignedFullXID()
	}
	batch.staged = len(u.h.PrivateRows(ref.Address).Staged)
	if ref != u.b.Ref && needsTransition(u.b.Relation, stored.TriggerUpdate) {
		if err := captureTransition(u.h, u.b, stored.TriggerUpdate, c.Physical.Values(r.old), r.row); err != nil {
			return updateSkipped, err
		}
	}
	return updateStaged, nil
}

// appendReturning projects RETURNING for one staged replacement: NEW is the
// replacement (joined with its FROM row), OLD the row SET read.
func (u *updateRows) appendReturning(r *updateRow) error {
	u.eval.Row, u.eval.OldRow = r.row, r.oldValues
	if u.pairs.stage != nil {
		copy(u.pairs.frame, r.row)
		u.eval.Row = u.pairs.frame
	}
	if err := exec.CaptureReturningXmax(u.eval, returningReadsXmax(u.b.Returning)); err != nil {
		return err
	}
	for i, expr := range u.b.Returning.Expressions {
		value, err := expr.Eval(u.eval)
		if err != nil {
			return err
		}
		if value.Type() == nil || !value.Type().Concrete() || value.Type() != u.output.Columns[i].Usage.Type {
			return errors.New("stuntgres: invalid finalized UPDATE value")
		}
		u.output.Values = append(u.output.Values, value)
	}
	u.output.Count++
	return u.h.Command().CapturedRow()
}
