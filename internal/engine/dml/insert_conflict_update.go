package dml

import (
	"errors"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/sqltype"
)

// Each proposal is already projected and constrained. Only arbitration is
// restarted after a row wait; defaults, the source and SET are never replayed.
func admitInsertConflictUpdate(h Host, ref ids.ObjectRef, candidate *index.WriteCandidate, proposalEvaluation *exec.Context) error {
	command := h.Command()
	c := command.InsertConflict
	journal := h.UniqueJournal()
	journal.BeginDelta()
	defer journal.EndDelta()
	// Borrow the producer's one captured query state and canonical parameters.
	// Action columns are an independent target/excluded frame, not source rows.
	evaluation := *proposalEvaluation
	evaluation.Scope, evaluation.Frame = 1, 1
	evaluation.OldRow = nil
	namedProposal := candidate.Values
	physicalCandidate := *candidate
	namedRef := ref
	leafRef := ref
	state := command.PartitionInsert
	partitioned := state != nil
	var destination *catalog.Relation
	var group *partition.InsertGroup
	var leafLayout []int
	if partitioned {
		destination = state.Destination
		if destination == nil {
			return ids.ErrCatalogReplaced
		}
		leafRef = partitionLeafRef(namedRef, destination)
		leafLayout = partitionTargetToLeafLayout(state, destination)
		physicalCandidate.Values = partitionPhysicalRow(state, destination, namedProposal)
		group = state.Groups[destination.Address()]
	}
	var accepted []storage.RowVersion
	if command.InsertReturning != nil && returningHasPhysicalHeaders(command.InsertReturning.Binding.Returning) {
		accepted = make([]storage.RowVersion, 1)
	}
	for {
		if err := evaluation.Context.Err(); err != nil {
			return err
		}
		var binding *index.UniqueWriteBinding
		if group != nil {
			binding = group.Unique
		} else {
			var err error
			binding, err = BindUniqueWrite(h, leafRef)
			if err != nil {
				return err
			}
		}
		hit, next, err := probeUniqueRowWithBinding(evaluation.Context, h, leafRef, &physicalCandidate, nil, index.WriteBatch{}, c, index.ProbeRuntime, binding)
		if next != nil {
			binding = next
		}
		if group != nil && binding != nil {
			group.Unique = binding
		}
		if err != nil {
			return err
		}
		if hit.Index == nil {
			other, next, err := probeUniqueRowWithBinding(evaluation.Context, h, leafRef, &physicalCandidate, nil, index.WriteBatch{}, nil, index.ProbeRuntime, binding)
			if next != nil {
				binding = next
			}
			if group != nil && binding != nil {
				group.Unique = binding
			}
			if err != nil {
				return err
			}
			if c.Catalog != binding.Catalog {
				journal.RestoreDelta()
				discardExclusion(h, &physicalCandidate)
				continue
			}
			if other.Index != nil {
				return other.Diagnostic(h, leafRef)
			}
			if command.ViewWrite != nil {
				var b analyze.Binding
				if partitioned {
					b, err = c.TargetBinding(h.CatalogRead(c.Catalog))
					if err != nil {
						return err
					}
				} else {
					b = BindingForConflict(namedRef, command.ViewWrite.BaseRelation, c)
				}
				b.ViewWrite = view.ViewWriteSlotOf(command.ViewWrite)
				b.Targets = c.Targets
				if err := CheckViewRow(h, &b, namedProposal, &evaluation); err != nil {
					return err
				}
			}
			if command.InsertReturning != nil {
				_, retry, physical, err := AppendAcceptedInsert(h, leafRef, &physicalCandidate)
				if err != nil {
					return err
				}
				if retry {
					journal.RestoreDelta()
					discardExclusion(h, &physicalCandidate)
					continue
				}
				evaluation.Physical.Table, evaluation.Physical.Version = leafRef, physical
			} else {
				var batch index.WriteBatch
				batch.Append(physicalCandidate)
				if err := ApplyValidated(evaluation.Context, h, leafRef, batch); err != nil {
					return err
				}
			}
			staged := h.PrivateRows(leafRef.Address).Staged
			c.MarkAffected(staged[len(staged)-1], len(staged)-1)
			if partitioned && leafRef != namedRef && needsTransition(c.Target, stored.TriggerInsert) {
				b, err := c.TargetBinding(h.CatalogRead(c.Catalog))
				if err != nil {
					return err
				}
				if err := captureTransition(h, b, stored.TriggerInsert, nil, namedProposal); err != nil {
					return err
				}
			}
			return projectInsertReturning(h, namedProposal, nil, &evaluation)
		}
		// A speculative key must never be held while queuing for the selected row.
		// Restore only this candidate's newly granted keys, preserving prior claims.
		journal.RestoreDelta()
		discardExclusion(h, &physicalCandidate)
		mode := lock.ForNoKeyUpdate
		for _, target := range c.UpdateTargets {
			slot := target
			if leafLayout != nil {
				slot = leafLayout[slot]
			}
			for _, key := range binding.KeySlots {
				if slot == key {
					mode = lock.ForUpdate
				}
			}
		}
		if err := h.AcquireUpdateRow(leafRef, hit.Row, mode, TupleWait{Operation: TupleLock}); err != nil {
			return err
		}
		latest, err := h.LatestConflictUpdateRow(conflictRowRequest(leafRef, hit, mode, TupleLock))
		old, parent, schema, live := latest.Version, latest.Parent, latest.Schema, latest.Live
		hint := latest.Hint
		if err != nil {
			return err
		}
		if !live {
			continue
		}
		// Reacquire row -> key, and demand the same physical identity under both.
		checked, next, err := probeUniqueRowWithBinding(evaluation.Context, h, leafRef, &physicalCandidate, nil, index.WriteBatch{}, c, index.ProbeRuntime, binding)
		if next != nil {
			binding = next
		}
		if group != nil && binding != nil {
			group.Unique = binding
		}
		if err != nil {
			return err
		}
		if checked.Index == nil || checked.Row.Row != old.Row || checked.Row.Version != old.Version {
			journal.RestoreDelta()
			discardExclusion(h, &physicalCandidate)
			continue
		}
		if _, duplicate := c.AffectedSlot(old); duplicate || c.OwnCommand(old) {
			return ConflictUpdateCardinalityError()
		}
		prologueDone := false
	retryConflictUpdate:
		for {
			if prologueDone {
				latest, err := h.LatestConflictUpdateRow(conflictRowRequest(leafRef, checked, mode, TupleUpdate))
				if err != nil {
					return err
				}
				if !latest.Live {
					return nil
				}
				if c.OwnCommand(latest.Version) {
					return triggeredChangeError("updated")
				}
				old, parent, schema = latest.Version, latest.Parent, latest.Schema
				hint = latest.Hint
			}
			if err := h.PhysicalRowLock(leafRef, old, mode); err != nil {
				return err
			}
			namedOld := old.Values
			if partitioned {
				namedOld = partitionNamedRow(state, destination, old.Values)
			}
			if c.Frame == nil {
				c.Frame = make([]sqltype.Value, 2*c.Width)
			}
			copy(c.Frame, namedOld)
			copy(c.Frame[c.Width:], namedProposal)
			evaluation.Row = c.Frame
			evaluation.Physical.Table, evaluation.Physical.Version = leafRef, old
			evaluation.Physical.XmaxValid, evaluation.OldPhysical.XmaxValid = false, false
			matches, err := exec.UpdateMatches(&evaluation, c.Update.Predicate)
			if err != nil {
				return err
			}
			if !matches {
				if !prologueDone {
					journal.RestoreDelta()
				}
				discardExclusion(h, &physicalCandidate)
				return nil
			}
			row, err := EvaluateUpdateAssignments(&evaluation, c.Update, c.UpdateTargets, namedOld)
			if err != nil {
				return err
			}
			var namedBinding analyze.Binding
			if partitioned {
				namedBinding, err = c.TargetBinding(h.CatalogRead(c.Catalog))
				if err != nil {
					return err
				}
			} else {
				namedBinding = BindingForConflict(namedRef, parent, c)
			}
			namedBinding.Targets = c.UpdateTargets
			leafBinding := namedBinding
			if partitioned {
				leafBinding = analyze.Binding{Ref: leafRef, Relation: parent, Targets: c.UpdateTargets}
			}
			physicalNew := row
			if partitioned {
				physicalNew = partitionPhysicalRow(state, destination, row)
			}
			if !prologueDone {
				if parent.HasTriggers() {
					targets := updateTargetAttributes(h, leafRef, parent, c.UpdateTargets, leafLayout)
					before, failure := before(h, parent, BeforeRow{Relation: leafRef, Event: BeforeUpdate, Old: old.Values, New: physicalNew, Targets: targets})
					if failure != nil {
						return failure
					}
					if !before.Proceed {
						journal.RestoreDelta()
						discardExclusion(h, &physicalCandidate)
						return nil
					}
					physicalNew = before.Row
					if partitioned {
						row = partitionNamedRow(state, destination, physicalNew)
					} else {
						row = physicalNew
					}
				}
				prologueDone = true
			}
			if partitioned {
				if segment := state.Layouts[destination.Address()]; segment == nil || segment.Layout == nil {
					state.NamedRow = physicalNew
				} else {
					state.NamedRow = partitionNamedRow(state, destination, physicalNew)
				}
				if err := validatePhysicalInsertRow(h, leafBinding, &namedBinding, schema, physicalNew, &evaluation); err != nil {
					return err
				}
				row = partitionNamedRow(state, destination, physicalNew)
				state.NamedRow = row
				if err := validateConflictUpdatePartition(h, row, &evaluation); err != nil {
					return err
				}
			} else {
				if err := validatePhysicalInsertRow(h, leafBinding, &namedBinding, schema, physicalNew, &evaluation); err != nil {
					return err
				}
				row = physicalNew
			}
			keyChanged, err := UniqueKeyChanged(h, leafRef, old.Values, physicalNew)
			if err != nil {
				return err
			}
			if keyChanged && mode != lock.ForUpdate {
				if err := h.AcquireUpdateRow(leafRef, old, lock.ForUpdate, TupleWait{Operation: TupleUpdate}); err != nil {
					return err
				}
				request := conflictRowRequest(leafRef, checked, lock.ForUpdate, TupleUpdate)
				request.WaitVersion = old.Version
				latest, err := h.LatestConflictUpdateRow(request)
				current, live := latest.Version, latest.Live
				if err != nil {
					return err
				}
				if !live {
					return nil
				}
				if current.Version != old.Version {
					continue retryConflictUpdate
				}
				hint = latest.Hint
			}
			if err := ClaimUniqueRow(evaluation.Context, h, leafRef, old); err != nil {
				return err
			}
			old.PendingKeyChange = old.PendingKeyChange || keyChanged
			actionMode := lock.MultiNoKeyAction
			if keyChanged {
				actionMode = lock.MultiUpdateAction
			}
			replacement := index.WriteCandidate{Values: physicalNew}
			binding, err = checkUniqueRowWithBinding(evaluation.Context, h, leafRef, &replacement, []storage.RowVersion{old}, index.WriteBatch{}, binding)
			if group != nil && binding != nil {
				group.Unique = binding
			}
			if err != nil {
				return err
			}
			namedBinding.ViewWrite = view.ViewWriteSlotOf(command.ViewWrite)
			if err := CheckViewRow(h, &namedBinding, row, &evaluation); err != nil {
				return err
			}
			var batch index.WriteBatch
			batch.ActionMode = actionMode
			batch.PredecessorHint, batch.PredecessorHintKnown = hint, hint >= 0
			batch.Append(replacement)
			batch.Accepted = accepted
			// An earlier command of the same statement can have staged the row.
			lane := ReplaceConflict
			slot, staged := h.PrivateUniqueKeys().StagedSlot(leafRef.Address, h.PrivateRows(leafRef.Address), old)
			if staged {
				lane = ReplaceMerge
			}
			if _, err := ReplaceRows(evaluation.Context, h, leafRef, []storage.RowVersion{old}, batch, lane); err != nil {
				if errors.Is(err, ErrTupleRecheck) {
					discardExclusion(h, &replacement)
					continue retryConflictUpdate
				}
				return err
			}
			if accepted != nil {
				evaluation.Physical.Table, evaluation.Physical.Version = leafRef, accepted[0]
				evaluation.OldPhysical.Table, evaluation.OldPhysical.Version = leafRef, old
				if accepted[0].PrivateHistory != nil {
					evaluation.OldPhysical.Version = accepted[0].PrivateHistory.Version
				}
				evaluation.OldPhysical.Version.DeleteFullXID = h.Ticket().AssignedFullXID()
			}
			rows := h.PrivateRows(leafRef.Address).Staged
			if !staged {
				slot = len(rows) - 1
			}
			c.MarkAffected(rows[slot], slot)
			c.AffectedVersions[writeIdentity(old)] = slot
			if partitioned && leafRef != namedRef && needsTransition(c.Target, stored.TriggerUpdate) {
				if err := captureTransition(h, namedBinding, stored.TriggerUpdate, namedOld, row); err != nil {
					return err
				}
			}
			return projectInsertReturning(h, row, namedOld, &evaluation)
		}
	}
}

// conflictRowRequest is the conflict update request of a unique conflict.
func conflictRowRequest(ref ids.ObjectRef, c uniqueConflict, mode lock.Mode, operation TupleOperation) ConflictUpdateRowRequest {
	return ConflictUpdateRowRequest{
		RowLookup: RowLookup{
			Ref:       ref,
			Row:       c.Row.Row,
			Physical:  c.Row.Version,
			Own:       !c.Committed,
			Hint:      c.Position,
			GrantMode: mode,
			WaitOp:    operation,
		},
		Parent: c.Parent,
	}
}

// PreflightConflictUpdate preflights the ON CONFLICT DO UPDATE action of the
// private conflict state.
func PreflightConflictUpdate(c *InsertConflictState, evaluation *exec.Context) error {
	if c.Update == nil {
		return nil
	}
	action, err := PreflightUpdateWithPlanning(evaluation, c.Update, true)
	if err != nil {
		return err
	}
	c.Update = action
	return nil
}
