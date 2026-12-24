package dml

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
	"stuntgres/internal/util"
)

// planForeignKeyAction is job's cached SET/CASCADE plan for the event's
// direction: the target slots, the input environment (with SET DEFAULT's
// bound defaults, from the host), SET NULL's domain inputs and CASCADE's
// parent slots and coercions.
func planForeignKeyAction(
	ctx context.Context,
	h FinishHost,
	auth Authority,
	job *ForeignKeyJob,
	event ForeignKeyActionTransition,
	action parser.ForeignKeyAction,
) (*ForeignKeyActionPlan, error) {
	cached := job.DeletePlan
	if event.Next.Row != 0 {
		cached = job.UpdatePlan
	}
	if cached != nil {
		return cached, nil
	}
	attributes := job.Definition.Attributes
	if event.Next.Row == 0 && len(job.Definition.DeleteAttributes) != 0 {
		attributes = job.Definition.DeleteAttributes
	}
	plan := &ForeignKeyActionPlan{Targets: make([]int, len(attributes))}
	for i, a := range attributes {
		plan.Targets[i] = slices.Index(job.Child.Attributes, a)
		if plan.Targets[i] < 0 {
			return nil, ids.ErrCatalogReplaced
		}
	}
	for _, slot := range plan.Targets {
		plan.DomainChecks = plan.DomainChecks || sqltype.ContainsDomainConstraints(job.Child.Columns[slot].Usage.Type)
	}
	if err := h.PlanForeignKeyActionInput(ctx, auth, job, plan, event, action); err != nil {
		return nil, err
	}
	if action == parser.ForeignKeySetNull && plan.DomainChecks {
		plan.Defaults = make([]expr.Expr, len(plan.Targets))
		for i, slot := range plan.Targets {
			if job.Child.Columns[slot].Usage.Type.HasDomainConstraints() {
				plan.Defaults[i] = analyze.DomainNullInputExpression(job.Child.Columns[slot].Usage)
			}
		}
	}
	if action == parser.ForeignKeyCascade {
		plan.ParentSlots = make([]int, len(attributes))
		plan.Conversions = make([]sqltype.CoercionPlan, len(attributes))
		plan.Convert = make([]bool, len(attributes))
		for i, a := range attributes {
			at := slices.Index(job.Definition.Attributes, a)
			parentSlot := slices.Index(job.Parent.Attributes, job.Definition.Referenced[at])
			if parentSlot < 0 {
				return nil, ids.ErrCatalogReplaced
			}
			plan.ParentSlots[i] = parentSlot
			source, dest := job.Parent.Columns[parentSlot].Usage, job.Child.Columns[plan.Targets[i]].Usage
			if source != dest {
				var err error
				plan.Conversions[i], err = sqltype.PlanCoercion(source, dest, sqltype.Assignment)
				if err != nil {
					return nil, err
				}
				plan.Convert[i] = true
			}
		}
	}
	if event.Next.Row == 0 {
		job.DeletePlan = plan
	} else {
		job.UpdatePlan = plan
	}
	return plan, nil
}

// applyForeignKeyAction runs one referential action of job for a parent
// transition: RESTRICT reports a still-matching child; CASCADE, SET NULL and
// SET DEFAULT grant, re-read, revalidate and stage each matching child as the
// child's owner. SET DEFAULT then rechecks the new keys like NO ACTION.
func applyForeignKeyAction(
	ctx context.Context,
	h FinishHost,
	auth Authority,
	job *ForeignKeyJob,
	event ForeignKeyActionTransition,
	action parser.ForeignKeyAction,
) (failure error) {
	view := auth.Access().Catalog
	ref := view.Domain().Ref(view.Epoch(), job.Child.Address())
	if job.partition == nil {
		if err := h.AdmitForeignKeyAction(ref, job, action != parser.ForeignKeyRestrict); err != nil {
			return err
		}
	}
	h.EnterForeignKeyTrigger()
	defer h.LeaveForeignKeyTrigger()
	if action == parser.ForeignKeyRestrict {
		input, output := h.Environments()
		reportAuth := auth.ActingAs(event.Owner)
		children, err := h.ForeignKeyRows(ref, ids.ObjectAddress{})
		if err != nil {
			return err
		}
		return children.Each(func(child storage.RowVersion) (bool, error) {
			match, err := table.ForeignKeyRowsMatch(h.Context(), job.Comparisons, child.Values, event.Old.Values, input)
			if err != nil || !match {
				return false, err
			}
			if err = h.GrantForeignKey(ref, child, lock.ForKeyShare, children.Storage); err != nil {
				return false, err
			}
			latest, live, err := h.ForeignKeyActionRow(ref, child, lock.ForKeyShare)
			if err != nil || !live {
				return false, err
			}
			if err := h.PhysicalRowLock(ref, latest, lock.ForKeyShare); err != nil {
				return false, err
			}
			match, err = table.ForeignKeyRowsMatch(h.Context(), job.Comparisons, latest.Values, event.Old.Values, input)
			if err != nil || !match {
				return false, err
			}
			d := table.ForeignKeyDiagnostic(h.Context(), table.ForeignKeyDiagnosticInput{
				View:                 reportAuth.Access(),
				Env:                  reportAuth,
				Child:                job.Child,
				Parent:               job.Parent,
				ForeignKeyConstraint: job.Definition,
				Values:               event.Old.Values,
				ParentSide:           true,
				Partial:              false,
				Output:               output,
			})
			var diagnostic *sqlstate.Error
			if !errors.As(d, &diagnostic) {
				return false, d
			}
			copy := *diagnostic
			copy.Code = "23001"
			copy.Message = fmt.Sprintf(
				`update or delete on table "%s" violates RESTRICT setting of foreign key constraint "%s" on table "%s"`,
				job.Parent.Name(),
				job.Definition.Name,
				job.Child.Name(),
			)
			copy.Detail = strings.Replace(copy.Detail, " is still referenced", " is referenced", 1)
			return false, &copy
		})
	}
	ownerAuth := auth.ActingAs(job.Child.Owner)
	previous := h.SwapForeignKeyActionAuthority(ownerAuth)
	defer h.SwapForeignKeyActionAuthority(previous)
	restoreSnapshot, err := h.BeginForeignKeyActionSnapshot(job, event, action)
	if err != nil {
		return err
	}
	if restoreSnapshot != nil {
		defer restoreSnapshot()
	}
	deletion := action == parser.ForeignKeyCascade && event.Next.Row == 0
	var plan *ForeignKeyActionPlan
	err = nil
	if !deletion {
		plan, err = planForeignKeyAction(ctx, h, ownerAuth, job, event, action)
		if err != nil {
			return foreignKeyActionError(h, err, job, event, action, view)
		}
	}
	var physicalTargets []ForeignKeyJob
	if job.partition != nil {
		physicalTargets, err = partitionCascadeTargets(h, view, job, event)
		if err != nil {
			return foreignKeyActionError(h, err, job, event, action, view)
		}
		for i := range physicalTargets {
			physical := &physicalTargets[i]
			ref := view.Domain().Ref(view.Epoch(), physical.Child.Address())
			if err := h.AdmitForeignKeyAction(ref, physical, true); err != nil {
				return foreignKeyActionError(h, err, job, event, action, view)
			}
		}
	}
	// RI commands retain the caller's query depth. Completion qualifies their
	// statement group; a pending ROW transition consumer can expose that segment
	// before the next action, while unexposed groups retain supersession.
	statementEvent := stored.TriggerUpdate
	binding := analyze.Binding{Ref: ref, Relation: job.Child}
	if deletion {
		statementEvent = stored.TriggerDelete
	} else {
		binding.Targets = plan.Targets
	}
	if err := BeforeStatement(h, binding, statementEvent); err != nil {
		return err
	}
	if err := RegisterAfterStatement(h, binding, statementEvent); err != nil {
		return err
	}
	defer util.FinishDeferred(&failure, func(failure error) error {
		if failure == nil {
			if err := h.CompleteAfterStatement(ref, statementEvent); err != nil {
				failure = foreignKeyActionError(h, err, job, event, action, view)
			}
		}
		return failure
	})
	if job.partition == nil {
		return applyForeignKeyActionRows(ctx, h, auth, ownerAuth, job, ref, event, action, plan, nil)
	}
	for i := range physicalTargets {
		physical := &physicalTargets[i]
		leafRef := view.Domain().Ref(view.Epoch(), physical.Child.Address())
		if err := applyForeignKeyActionRows(ctx, h, auth, ownerAuth, physical, leafRef, event, action, plan, &binding); err != nil {
			return err
		}
	}
	return nil
}

func applyForeignKeyActionRows(
	ctx context.Context,
	h FinishHost,
	auth, ownerAuth Authority,
	job *ForeignKeyJob,
	ref ids.ObjectRef,
	event ForeignKeyActionTransition,
	action parser.ForeignKeyAction,
	plan *ForeignKeyActionPlan,
	logical *analyze.Binding,
) error {
	view := ownerAuth.Access().Catalog
	input, output := h.Environments()
	deletion := action == parser.ForeignKeyCascade && event.Next.Row == 0
	var mapping exec.InheritanceQuerySegment
	capture := logical != nil && needsTransition(logical.Relation, stored.TriggerDelete)
	if capture {
		var err error
		mapping.Layout, err = catalog.InheritanceQueryLayout(logical.Relation, job.Child)
		if err != nil {
			return err
		}
		if mapping.Layout != nil {
			mapping.Scratch = make([]sqltype.Value, len(mapping.Layout))
		}
	}
	children, err := h.ForeignKeyRows(ref, ids.ObjectAddress{})
	if err != nil {
		return err
	}
	retained, err := h.RetainedForeignKeyRows(ref, children)
	if err != nil {
		return err
	}
	// A retained match owns its exact version and genuine current successors.
	// Repair resets that chain to self; unrelated physical siblings remain fresh
	// candidates. Grants and latest-row crosschecks still precede mutation.
	var candidates []storage.RowVersion
	var retainedMatches map[ids.VersionID]struct{}
	if retained.Storage != nil {
		err = retained.Each(func(child storage.RowVersion) (bool, error) {
			match, err := table.ForeignKeyRowsMatch(h.Context(), job.Comparisons, child.Values, event.Old.Values, input)
			if err != nil || !match {
				return false, err
			}
			if retainedMatches == nil {
				retainedMatches = make(map[ids.VersionID]struct{})
			}
			for version := child.Version; ; {
				if _, exists := retainedMatches[version]; exists {
					break
				}
				retainedMatches[version] = struct{}{}
				next := children.Headers.Header(version).Successor
				if next == 0 || next == version {
					break
				}
				version = next
			}
			candidates = append(candidates, child)
			return false, nil
		})
		if err != nil {
			return err
		}
	}
	err = children.Each(func(child storage.RowVersion) (bool, error) {
		if _, exists := retainedMatches[child.Version]; exists {
			return false, nil
		}
		match, err := table.ForeignKeyRowsMatch(h.Context(), job.Comparisons, child.Values, event.Old.Values, input)
		if match {
			candidates = append(candidates, child)
		}
		return false, err
	})
	if err != nil {
		return err
	}
	planInput := input
	if plan != nil {
		planInput = plan.Input
	}
	evaluation := exec.Context{
		EvalStatement: exec.EvalStatement{Context: ctx, Host: h, Catalog: ownerAuth.Access().Catalog, Input: planInput, Output: output},
		EvalFrame:     exec.EvalFrame{Scope: 1, Frame: 1},
		EvalAdmission: exec.EvalAdmission{RoutineAuthority: ownerAuth},
	}
	if plan != nil && plan.DomainChecks {
		evaluation.Input.DomainChecks = &evaluation
	}
	schema := view.Get(job.Child.Namespace()).Name()
riCandidate:
	for _, candidate := range candidates {
		var initialRow []sqltype.Value
		if !deletion {
			initialRow, err = foreignKeyActionValues(plan, action, event, candidate, &evaluation)
			if err != nil {
				return foreignKeyActionError(h, err, job, event, action, view)
			}
		}
		beforeDone, late := false, false
	retryRI:
		for {
			mode := lock.ForNoKeyUpdate
			if deletion {
				mode = lock.ForUpdate
			} else if HasRowTriggers(job.Child, stored.TriggerUpdate, stored.TriggerBefore) {
				mode, err = updatePrelockMode(h, ref, plan.Targets, nil)
				if err != nil {
					return foreignKeyActionError(h, err, job, event, action, view)
				}
			}
			if err = h.GrantForeignKey(ref, candidate, mode, children.Storage); err != nil {
				return foreignKeyActionError(h, err, job, event, action, view)
			}
			if err = h.RefreshForeignKeyActionJob(job); err != nil {
				return err
			}
			old, live, rowErr := h.ForeignKeyActionRow(ref, candidate, mode)
			if rowErr != nil {
				return foreignKeyActionError(h, rowErr, job, event, action, view)
			}
			if !live {
				continue riCandidate
			}
			if old.Version != candidate.Version ||
				!deletion && HasRowTriggers(job.Child, stored.TriggerUpdate, stored.TriggerBefore) ||
				deletion && HasRowTriggers(job.Child, stored.TriggerDelete, stored.TriggerBefore) {
				if err := h.PhysicalRowLock(ref, old, mode); err != nil {
					return foreignKeyActionError(h, err, job, event, action, view)
				}
			}
			match, err := table.ForeignKeyRowsMatch(h.Context(), job.Comparisons, old.Values, event.Old.Values, input)
			if err != nil {
				return err
			}
			if !match {
				continue riCandidate
			}
			if deletion {
				if !beforeDone {
					before, failure := before(h, job.Child, BeforeRow{Relation: ref, Event: BeforeDelete, Old: old.Values})
					if failure != nil {
						return foreignKeyActionError(h, failure, job, event, action, view)
					}
					beforeDone = true
					if !before.Proceed {
						continue riCandidate
					}
				}
				if err = h.DeleteForeignKeyAction(ref, old); err != nil {
					if errors.Is(err, ErrTupleRecheck) {
						late = true
						continue retryRI
					}
					return foreignKeyActionError(h, err, job, event, action, view)
				}
				if capture {
					if err := captureTransition(h, *logical, stored.TriggerDelete, mapping.MapValues(old.Values), nil); err != nil {
						return err
					}
				}
				continue riCandidate
			}
			row := initialRow
			if old.Version != candidate.Version || late {
				row, err = foreignKeyActionValues(plan, action, event, old, &evaluation)
				if err != nil {
					return foreignKeyActionError(h, err, job, event, action, view)
				}
			}
			if !beforeDone {
				if job.Child.HasTriggers() {
					targets := updateTargetAttributes(h, ref, job.Child, plan.Targets, nil)
					before, failure := before(h, job.Child, BeforeRow{Relation: ref, Event: BeforeUpdate, Old: old.Values, New: row, Targets: targets})
					if failure != nil {
						return foreignKeyActionError(h, failure, job, event, action, view)
					}
					if !before.Proceed {
						continue riCandidate
					}
					row = before.Row
				}
				beforeDone = true
			}
			b := analyze.Binding{Ref: ref, Relation: job.Child, Targets: plan.Targets}
			if err = ValidateMutationRow(h, b, schema, row, &evaluation); err != nil {
				return foreignKeyActionError(h, err, job, event, action, view)
			}
			keyChanged, err := UniqueKeyChanged(h, ref, old.Values, row)
			if err != nil {
				return foreignKeyActionError(h, err, job, event, action, view)
			}
			if keyChanged {
				if err = h.GrantForeignKey(ref, old, lock.ForUpdate, children.Storage); err != nil {
					return foreignKeyActionError(h, err, job, event, action, view)
				}
			}
			if err = ClaimUniqueRow(ctx, h, ref, old); err != nil {
				return foreignKeyActionError(h, err, job, event, action, view)
			}
			old.PendingKeyChange = old.PendingKeyChange || keyChanged
			actionMode := lock.MultiNoKeyAction
			if keyChanged {
				actionMode = lock.MultiUpdateAction
			}
			predecessor := [1]storage.RowVersion{old}
			proposal := index.WriteCandidate{Values: row}
			if err = CheckUniqueRow(ctx, h, ref, &proposal, predecessor[:], index.WriteBatch{}); err != nil {
				return foreignKeyActionError(h, err, job, event, action, view)
			}
			replacement := [1][]sqltype.Value{row}
			batch := index.WriteBatch{Values: replacement[:], ActionMode: actionMode}
			batch.Set(0, proposal)
			if _, err = ReplaceRows(ctx, h, ref, predecessor[:], batch, ReplaceForeignKey); err != nil {
				if errors.Is(err, ErrTupleRecheck) {
					discardExclusion(h, &proposal)
					late = true
					continue retryRI
				}
				return foreignKeyActionError(h, err, job, event, action, view)
			}
			break
		}
	}
	if action == parser.ForeignKeySetDefault {
		// RI SET DEFAULT performs its NO ACTION recheck even if the new datum is
		// unchanged. This preserves the parent-side diagnostic for a deleted default.
		final, err := h.ForeignKeyRows(ref, ids.ObjectAddress{})
		if err != nil {
			return err
		}
		parentRef := view.Domain().Ref(view.Epoch(), job.Parent.Address())
		parents, err := h.ForeignKeyRows(parentRef, job.Definition.Index)
		if err != nil {
			return err
		}
		reportAuth := auth.ActingAs(event.Owner)
		return final.Each(func(child storage.RowVersion) (bool, error) {
			match, err := table.ForeignKeyRowsMatch(h.Context(), job.Comparisons, child.Values, event.Old.Values, input)
			if err != nil || !match {
				return false, err
			}
			found, err := foreignKeyParentExists(h, parentRef, *job, &parents, child.Values, false)
			if err != nil || found {
				return false, err
			}
			return false, table.ForeignKeyDiagnostic(h.Context(), table.ForeignKeyDiagnosticInput{
				View:                 reportAuth.Access(),
				Env:                  reportAuth,
				Child:                job.Child,
				Parent:               job.Parent,
				ForeignKeyConstraint: job.Definition,
				Values:               event.Old.Values,
				ParentSide:           true,
				Partial:              false,
				Output:               output,
			})
		})
	}
	return nil
}

// foreignKeyActionError adds the internally executed action's statement to the
// context of a non-FK error. The context describes the real plan; it is not
// parsed SQL or a second dispatcher. AFTER-event diagnostics deliberately have
// no SPI frame.
func foreignKeyActionError(
	h FinishHost,
	err error,
	job *ForeignKeyJob,
	event ForeignKeyActionTransition,
	action parser.ForeignKeyAction,
	view catalog.Read,
) error {
	err = h.CommandError(err)
	var d *sqlstate.Error
	if !errors.As(err, &d) || d.Code == "23503" || d.Code == "23001" || d.Code == "23P01" {
		return err
	}
	copy := *d
	context := `SQL statement "` + ForeignKeyActionQuery(job, event, action, view) + `"`
	if copy.Context != "" {
		copy.Context += "\n"
	}
	copy.Context += context
	return &copy
}

// The generated RI UPDATE targetlist has the ordinary producer lifetime:
// initial evaluation precedes a tuple wait; late EPQ reevaluates selected
// defaults/conversions without replaying an already completed BEFORE chain.
func foreignKeyActionValues(
	plan *ForeignKeyActionPlan,
	action parser.ForeignKeyAction,
	event ForeignKeyActionTransition,
	old storage.RowVersion,
	evaluation *exec.Context,
) ([]sqltype.Value, error) {
	row := slices.Clone(old.Values)
	evaluation.Row = old.Values
	for i, slot := range plan.Targets {
		var err error
		switch action {
		case parser.ForeignKeyCascade:
			row[slot] = event.Next.Values[plan.ParentSlots[i]]
			if plan.Convert[i] {
				row[slot], err = plan.Conversions[i].Apply(evaluation.Context, row[slot], evaluation.Input, evaluation.Output)
			}
		case parser.ForeignKeySetNull, parser.ForeignKeySetDefault:
			row[slot] = sqltype.Null(row[slot].Type())
			if len(plan.Defaults) != 0 && plan.Defaults[i] != nil {
				if len(plan.DefaultOrigins) != 0 {
					row[slot], err = analyze.EvalDefault(evaluation, plan.Defaults[i], plan.DefaultOrigins[i])
				} else {
					row[slot], err = plan.Defaults[i].Eval(evaluation)
				}
			}
		}
		if err != nil {
			return nil, err
		}
	}
	return row, nil
}
