package dml

import (
	"fmt"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// CheckForeignKeys checks the statement's FK jobs (prepared by
// SettleForeignKeyActions) after the actions: every newly written child row needs
// a parent, and every changed or deleted parent key must leave no referencing
// child. A child or parent that an action mutated reports as its owner.
// Command completion calls it last, after actions and their exclusion events.
func CheckForeignKeys(h FinishHost) (err error) {
	slot := h.ForeignKeyActions(false)
	if slot == nil {
		return nil
	}
	defer func() {
		if err == nil {
			for i := range slot.Transitions {
				if slot.Transitions[i].Command == slot.Command {
					slot.Transitions[i].Checked = true
				}
			}
		}
	}()
	if len(slot.Jobs) == 0 {
		return nil
	}
	jobs := slot.Jobs
	auth, err := h.ForeignKeyAuthority()
	if err != nil {
		return err
	}
	view := auth.Access().Catalog
	input, output := h.Environments()
	for i := range jobs {
		job := &jobs[i]
		if err = RefreshForeignKeyActionJob(view, job); err != nil {
			return err
		}
		f := job.Definition
		childAuth, parentAuth := auth, auth
		if admission := slot.Admissions[job.Child.Address()]; admission != nil && admission.Mutated {
			childAuth = auth.ActingAs(admission.Relation.Owner)
		}
		if admission := slot.Admissions[job.Parent.Address()]; admission != nil && admission.Mutated {
			parentAuth = auth.ActingAs(admission.Relation.Owner)
		}
		childRef := view.Domain().Ref(view.Epoch(), job.Child.Address())
		parentRef := view.Domain().Ref(view.Epoch(), f.Target)
		// Capture physical inventories only for an eligible row check.
		// An unchanged parent key has no row/grant work, even when the
		// owner retains unrelated deferred exclusion obligations.
		var parentRows, children table.ForeignKeyRows
		captured := false
		captureRows := func() error {
			if captured {
				return nil
			}
			var err error
			if job.partition == nil {
				parentRows, err = h.ForeignKeyRows(parentRef, f.Index)
				if err != nil {
					return err
				}
			}
			children, err = h.ForeignKeyRows(childRef, ids.ObjectAddress{})
			if err != nil {
				return err
			}
			captured = true
			return nil
		}
		// Child checks only newly written final rows, not unaffected old rows.
		staged := h.PrivateRows(childRef.Address)
		for _, event := range slot.Transitions {
			if event.Command != slot.Command || event.Checked || event.Relation != childRef.Address || event.Next.Row == 0 {
				continue
			}
			checkSlot := 2
			if event.Old.Row != 0 {
				checkSlot = 3
			}
			if !event.TriggerFires(f.OID, checkSlot) {
				continue
			}
			row := event.Next
			_, _, found := storage.RowByVersion(staged.Staged, row.Row, row.Version, -1)
			if !found {
				continue
			}
			if root := staged.StagedDeletes; root != nil {
				if _, deleted := root.Lookup(row.Row, row.Version); deleted {
					continue
				}
			}
			if f.Deferrable && event.Old.Row == 0 {
				if err := enlistForeignKeyEvent(h, auth, *job, event, false); err != nil {
					return err
				}
				continue
			}
			any, all := table.ForeignKeyNullState(job.Comparisons, row.Values)
			// UPDATE eligibility precedes queueing. INSERT still owns a check
			// event for NULL-exempt keys; FULL partial NULL must reach its check.
			if event.Old.Row != 0 && (all || any && !f.Full) {
				continue
			}
			if err := captureRows(); err != nil {
				return err
			}
			// Only an actual committed predecessor can suppress an unchanged-key
			// check. A prior own transition in this command is not the committed
			// base either, even when Previous still names that base.
			if !any && row.Base != 0 && event.Old.Born != 0 {
				previous, ok := children.Previous(row.Row, event.Old.Version)
				if !ok {
					return fmt.Errorf("stuntgres: missing foreign-key update predecessor")
				}
				if previous.Born != 0 {
					unchanged := true
					for _, comparison := range job.Comparisons {
						equal, err := comparison.Comparison.EqualChildren(h.Context(), previous.Values[comparison.Child], row.Values[comparison.Child], input)
						if err != nil {
							return err
						}
						if !equal {
							unchanged = false
							break
						}
					}
					if unchanged {
						continue
					}
				}
			}
			if f.Deferrable {
				if err := enlistForeignKeyEvent(h, auth, *job, event, false); err != nil {
					return err
				}
				continue
			}
			if any {
				if f.Full && !all {
					return table.ForeignKeyDiagnostic(h.Context(), table.ForeignKeyDiagnosticInput{
						View:                 childAuth.Access(),
						Env:                  childAuth,
						Child:                job.Child,
						Parent:               job.Parent,
						ForeignKeyConstraint: f,
						Values:               row.Values,
						ParentSide:           false,
						Partial:              true,
						Output:               output,
					})
				}
				continue
			}
			if err := checkForeignKeyChild(h, childAuth, job, parentRef, &parentRows, row); err != nil {
				return err
			}
		}
		for _, event := range slot.Transitions {
			if event.Command != slot.Command || event.Checked || event.Relation != parentRef.Address || event.Old.Row == 0 {
				continue
			}
			actionSlot := 0
			if event.Next.Row != 0 || event.Moved {
				actionSlot = 1
			}
			actionOID := f.OID
			if event.Moved && job.partition != nil {
				root, ok := f.PartitionParent(view, job.Child)
				if !ok {
					return ids.ErrCatalogReplaced
				}
				actionOID = root.OID
			}
			if !event.TriggerFires(actionOID, actionSlot) {
				continue
			}
			null := false
			for _, comparison := range job.Comparisons {
				if event.Old.Values[comparison.Parent].IsNull() {
					null = true
					break
				}
			}
			if null {
				continue
			}
			if event.Next.Row != 0 && ForeignKeyActionSameKey(job.Comparisons, event.Old.Values, event.Next.Values) {
				continue
			}
			action := f.DeleteAction
			if event.Next.Row != 0 || event.Moved {
				action = f.UpdateAction
			}
			if f.Deferrable && action == parser.ForeignKeyNoAction {
				if err := enlistForeignKeyEvent(h, auth, *job, event, true); err != nil {
					return err
				}
				continue
			}
			if job.partition != nil {
				// The cascade has already run once over the referencing
				// hierarchy; NO ACTION is the remaining supported parent check.
				if action == parser.ForeignKeyNoAction {
					if err := checkPartitionForeignKeyParent(h, auth.ActingAs(event.Owner), job, parentRef, event); err != nil {
						return err
					}
				}
				continue
			}
			if err := captureRows(); err != nil {
				return err
			}
			if err := checkForeignKeyParent(h, parentAuth, job, parentRef, &parentRows, children, event.Old, action == parser.ForeignKeyNoAction); err != nil {
				return err
			}
		}
	}
	return h.Context().Err()
}

// Admission (mode, final version, NULL and unchanged key) precedes invocation.
func checkForeignKeyChild(
	h FinishHost,
	auth Authority,
	job *ForeignKeyJob,
	parentRef ids.ObjectRef,
	parents *table.ForeignKeyRows,
	row storage.RowVersion,
) error {
	h.EnterForeignKeyTrigger()
	defer h.LeaveForeignKeyTrigger()
	var found bool
	var err error
	if job.partition == nil {
		found, err = foreignKeyParentExists(h, parentRef, *job, parents, row.Values, true)
	} else {
		view := auth.Access().Catalog
		for i := range job.partition.leaves {
			physical := &job.partition.leaves[i]
			ref := view.Domain().Ref(view.Epoch(), physical.Parent.Address())
			rows, captureErr := h.ForeignKeyRows(ref, physical.Index.Address())
			if captureErr != nil {
				return captureErr
			}
			found, err = foreignKeyParentExists(h, ref, *physical, &rows, row.Values, true)
			if found || err != nil {
				break
			}
		}
	}
	if err != nil {
		return err
	}
	if !found {
		_, output := h.Environments()
		return table.ForeignKeyDiagnostic(h.Context(), table.ForeignKeyDiagnosticInput{
			View:                 auth.Access(),
			Env:                  auth,
			Child:                job.Child,
			Parent:               job.Parent,
			ForeignKeyConstraint: job.Definition,
			Values:               row.Values,
			ParentSide:           false,
			Partial:              false,
			Output:               output,
		})
	}
	return nil
}

// Other actions already ran their actual callback in applyForeignKeyAction. Their
// later validation must not invent an additional invocation.
func checkForeignKeyParent(
	h FinishHost,
	auth Authority,
	job *ForeignKeyJob,
	parentRef ids.ObjectRef,
	parents *table.ForeignKeyRows,
	children table.ForeignKeyRows,
	old storage.RowVersion,
	invoke bool,
) error {
	if invoke {
		h.EnterForeignKeyTrigger()
		defer h.LeaveForeignKeyTrigger()
	}
	input, output := h.Environments()
	return children.Each(func(child storage.RowVersion) (bool, error) {
		match, err := table.ForeignKeyRowsMatch(h.Context(), job.Comparisons, child.Values, old.Values, input)
		if err != nil || !match {
			return false, err
		}
		found, err := foreignKeyParentChildCovered(h, parentRef, *job, parents, child.Values, old.Values)
		if err != nil || found {
			return false, err
		}
		return false, table.ForeignKeyDiagnostic(h.Context(), table.ForeignKeyDiagnosticInput{
			View:                 auth.Access(),
			Env:                  auth,
			Child:                job.Child,
			Parent:               job.Parent,
			ForeignKeyConstraint: job.Definition,
			Values:               old.Values,
			ParentSide:           true,
			Partial:              false,
			Output:               output,
		})
	})
}

func foreignKeyParentChildCovered(
	h FinishHost,
	ref ids.ObjectRef,
	job ForeignKeyJob,
	rows *table.ForeignKeyRows,
	child []sqltype.Value,
	oldParent []sqltype.Value,
) (bool, error) {
	if !job.Definition.Period {
		return foreignKeyParentExists(h, ref, job, rows, child, false)
	}
	input, _ := h.Environments()
	if err := table.PrepareForeignKeyChild(h.Context(), job.Comparisons, child, job.ChildKey, input); err != nil {
		return false, err
	}
	periodIdx, periodCmp, ok := table.TemporalForeignKeyPeriodComparison(job.Comparisons)
	if !ok {
		return false, fmt.Errorf("stuntgres: missing temporal foreign-key period comparison")
	}
	needed, err := periodCmp.Comparison.PeriodPlan().Intersect(h.Context(), child[periodCmp.Child], oldParent[periodCmp.Parent], input)
	if err != nil {
		return false, err
	}
	job.ChildKey[periodIdx] = needed
	return temporalForeignKeyParentCovered(h, ref, job, rows, job.ChildKey, false)
}

func temporalForeignKeyParentCovered(
	h FinishHost,
	ref ids.ObjectRef,
	job ForeignKeyJob,
	rows *table.ForeignKeyRows,
	preparedKey []sqltype.Value,
	lockParent bool,
) (bool, error) {
	input, _ := h.Environments()
	periodIdx, _, ok := table.TemporalForeignKeyPeriodComparison(job.Comparisons)
	if !ok {
		return false, fmt.Errorf("stuntgres: missing temporal foreign-key period comparison")
	}
	targetPeriod := preparedKey[periodIdx]
	for {
		matches, err := table.CollectTemporalForeignKeyParents(h.Context(), job.Index, job.Comparisons, *rows, preparedKey, input)
		if err != nil || len(matches) == 0 {
			return false, err
		}
		if !lockParent {
			return table.TemporalForeignKeyCovered(h.Context(), job.Comparisons, targetPeriod, matches, input)
		}
		hadCommitted := false
		for _, m := range matches {
			if m.Row.Born == 0 {
				continue
			}
			hadCommitted = true
			if err := h.GrantForeignKey(ref, m.Row, lock.ForKeyShare, rows.Storage); err != nil {
				return false, err
			}
		}
		if !hadCommitted {
			return table.TemporalForeignKeyCovered(h.Context(), job.Comparisons, targetPeriod, matches, input)
		}
		if err := h.RefreshForeignKeyRows(ref, rows); err != nil {
			return false, err
		}
		verified := make([]table.TemporalForeignKeyParent, 0, len(matches))
		stale := false
		for _, m := range matches {
			if m.Row.Born == 0 {
				verified = append(verified, m)
				continue
			}
			if m.Locator.Position < 0 || m.Locator.Position >= len(rows.Committed) {
				stale = true
				break
			}
			parent := rows.Headers.Apply(rows.Committed[m.Locator.Position])
			if parent.Row != m.Locator.Row || parent.Version != m.Locator.Version || !rows.CommittedLive(parent) {
				stale = true
				break
			}
			if err := h.PhysicalRowLock(ref, parent, lock.ForKeyShare); err != nil {
				return false, err
			}
			stillMatches := true
			for i, comparison := range job.Comparisons {
				v := parent.Values[comparison.Parent]
				if v.IsNull() {
					stillMatches = false
					break
				}
				order, err := comparison.Comparison.ComparePrepared(h.Context(), v, preparedKey[i], input)
				if err != nil {
					return false, err
				}
				if order != 0 {
					stillMatches = false
					break
				}
			}
			if !stillMatches {
				stale = true
				break
			}
			verified = append(verified, table.TemporalForeignKeyParent{Row: parent, Locator: m.Locator})
		}
		if stale {
			continue
		}
		return table.TemporalForeignKeyCovered(h.Context(), job.Comparisons, targetPeriod, verified, input)
	}
}

// foreignKeyParentExists probes rows' FK index for child's parent key. With
// lockParent it takes a key-share grant on an uncommitted-by-us match and
// rechecks the exact version the index named, retrying on the current index.
func foreignKeyParentExists(
	h FinishHost,
	ref ids.ObjectRef,
	job ForeignKeyJob,
	rows *table.ForeignKeyRows,
	child []sqltype.Value,
	lockParent bool,
) (bool, error) {
	input, _ := h.Environments()
	if err := table.PrepareForeignKeyChild(h.Context(), job.Comparisons, child, job.ChildKey, input); err != nil {
		return false, err
	}
	if job.Definition.Period {
		return temporalForeignKeyParentCovered(h, ref, job, rows, job.ChildKey, lockParent)
	}
	for {
		matching, locator, err := table.FindForeignKeyParent(h.Context(), job.Index, job.Comparisons, *rows, job.ChildKey, input)
		if err != nil || matching.Row == 0 {
			return false, err
		}
		if !lockParent || matching.Born == 0 {
			return true, nil
		}
		if err := h.GrantForeignKey(ref, matching, lock.ForKeyShare, rows.Storage); err != nil {
			return false, err
		}
		if err := h.RefreshForeignKeyRows(ref, rows); err != nil {
			return false, err
		}
		// The borrowed index entry is an exact physical-version locator. Waiting
		// may end this version; retry the current index, never scan the relation.
		if locator.Position >= 0 && locator.Position < len(rows.Committed) {
			parent := rows.Headers.Apply(rows.Committed[locator.Position])
			if parent.Row == locator.Row && parent.Version == locator.Version && rows.CommittedLive(parent) {
				if err := h.PhysicalRowLock(ref, parent, lock.ForKeyShare); err != nil {
					return false, err
				}
				return table.ForeignKeyRowsMatch(h.Context(), job.Comparisons, child, parent.Values, input)
			}
		}
	}
}
