package dml

import (
	"context"
	"errors"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/sqltype"
)

// BindUniqueWrite returns the active command's unique write binding of ref,
// reusing a current cached one or building it against the private catalog and
// capturing its authority. It locks briefly and never waits; the caller
// holds nothing.
func BindUniqueWrite(h Host, ref ids.ObjectRef) (*index.UniqueWriteBinding, error) {
	return bindUniqueWrite(h, ref, nil)
}

// bindUniqueWrite resolves ref's active binding: an explicit binding when it
// still matches the parent and catalog, else the cached binding, else a fresh
// binding inheriting consumed programs from the replaced one. The resolved
// binding is stored in the per-address cache.
func bindUniqueWrite(h Host, ref ids.ObjectRef, binding *index.UniqueWriteBinding) (*index.UniqueWriteBinding, error) {
	c := h.Command()
retry:
	parent, view, err := h.UniqueParent(ref)
	if err != nil {
		return nil, err
	}
	if binding != nil && binding.Ref == ref && binding.Parent == parent && binding.Catalog == view.State() {
		storeUniqueBinding(c, ref, binding)
		return binding, nil
	}
	if b := c.IndexBindings[ref.Address]; b != nil && b.Ref == ref && b.Parent == parent && b.Catalog == view.State() {
		return b, nil
	}
	old := binding
	if old == nil || old.Ref != ref {
		old = c.IndexBindings[ref.Address]
	}
	if overlay := c.WriteOverlay(); overlay != nil && old != nil && old.Ref == ref {
		overlay.Overlays = nil
	}
	b, err := index.BuildUniqueWriteBinding(ref, parent, view)
	if err != nil {
		return nil, err
	}
	if err := b.InheritConsumedPrograms(old); err != nil {
		return nil, err
	}
	if b.Checked {
		stale, err := h.BindingAuthority(b, view)
		if err != nil {
			return nil, err
		}
		if stale {
			goto retry
		}
	}
	storeUniqueBinding(c, ref, b)
	return b, nil
}

// storeUniqueBinding keeps the per-address cache synced to the active binding
// of ref so later probes, index validation and stage windows observe it.
func storeUniqueBinding(c *Command, ref ids.ObjectRef, binding *index.UniqueWriteBinding) {
	if binding == nil || binding.Ref != ref {
		return
	}
	if c.IndexBindings == nil {
		c.IndexBindings = make(map[ids.ObjectAddress]*index.UniqueWriteBinding)
	}
	c.IndexBindings[ref.Address] = binding
}

// bindingEvaluation is the evaluation context of b's key programs: the
// statement's context and environments over b's catalog.
func bindingEvaluation(ctx context.Context, h Host, b *index.UniqueWriteBinding) exec.Context {
	input, output := h.Environments()
	evaluation := exec.Context{
		EvalStatement: exec.EvalStatement{Context: ctx, Host: h, Input: input, Output: output, Catalog: h.CatalogRead(b.Catalog)},
		EvalFrame:     exec.EvalFrame{Scope: 1, Frame: 1},
	}
	if b.TypeName != nil {
		evaluation.Input.TypeDiagnosticName = b.TypeName
	}
	return evaluation
}

// ClaimUniqueRow claims the unique keys row holds on ref's exact-equality
// indexes, before the row is updated or deleted. It waits for conflicting
// claims; the caller holds nothing.
func ClaimUniqueRow(ctx context.Context, h Host, ref ids.ObjectRef, row storage.RowVersion) error {
	binding, err := BindUniqueWrite(h, ref)
	if err != nil {
		return err
	}
	evaluation := bindingEvaluation(ctx, h, binding)
	purpose := index.ProbeRuntime
	if binding.Checked {
		purpose = index.ProbeTracked
	}
	for i := range binding.Keys {
		bound := &binding.Keys[i]
		idx := bound.Index
		if idx.SQLIndex.IsWithoutOverlaps() {
			continue
		}
		if idx.SQLIndex.IsExclusion() {
			c := index.ExclusionDefinition(binding.Parent, idx)
			if c == nil {
				return ids.ErrCatalogReplaced
			}
			if c.Deferrable || !idx.SQLIndex.ExactEqualityClaims() {
				continue
			}
		}
		if c := index.UniqueDefinition(binding.Parent, idx); c != nil && c.Deferrable {
			continue
		}
		member, key, err := ExistingUniqueOutput(h, bound, row, &evaluation, purpose)
		if err != nil {
			return err
		}
		if !member {
			continue
		}
		if !idx.SQLIndex.NullsNotDistinct && index.UniqueHasNull(key) {
			continue
		}
		indexRef := ref
		indexRef.Address = idx.Address()
		if err := h.ClaimUniqueKey(indexRef, bound, key); err != nil {
			return err
		}
	}
	return nil
}

// uniqueConflict is a probe's first conflict; a zero Index means none. One
// real provider probe supplies ordinary violations, omission visibility and
// exact conflict-update identity without scanning committed table payloads.
// Row is the conflicting row's head when the probe asked for heads; Position
// is its index position, or -1 for the statement's own row.
type uniqueConflict struct {
	Parent, Index *catalog.Relation
	Key           []sqltype.Value
	Existing      []sqltype.Value
	Auth          access.View
	Catalog       catalog.Read
	Schema        string
	Row           storage.RowVersion
	Committed     bool
	Position      int
}

// Diagnostic is the conflict's unique or exclusion violation error, with the
// key detail the actor may see.
func (c *uniqueConflict) Diagnostic(h Host, ref ids.ObjectRef) error {
	allowed, err := index.UniqueKeyDetailAllowed(c.Auth, h.DisclosureEnv(c.Auth), ref, c.Index.SQLIndex.Keys)
	if err != nil {
		return err
	}
	_, output := h.Environments()
	if c.Index.SQLIndex.HasExclusion() {
		return index.ExclusionDiagnostic(h.Context(), c.Parent, c.Index, c.Key, c.Existing, c.Schema, output, allowed, false, c.Catalog)
	}
	return index.UniqueDiagnostic(h.Context(), c.Parent, c.Index, c.Key, c.Schema, output, allowed, false, c.Catalog)
}

// CheckUniqueRow probes candidate against ref's unique and exclusion indexes
// and returns the violation error of the first conflict. excluded are the
// predecessors candidate replaces; prefix is the batch staged before it.
// It may wait; the caller holds nothing.
func CheckUniqueRow(
	ctx context.Context,
	h Host,
	ref ids.ObjectRef,
	candidate *index.WriteCandidate,
	excluded []storage.RowVersion,
	prefix index.WriteBatch,
) error {
	_, err := checkUniqueRowWithBinding(ctx, h, ref, candidate, excluded, prefix, nil)
	return err
}

// checkUniqueRowWithBinding is CheckUniqueRow with an explicit active binding,
// returning the binding used or resolved so its owner can keep it.
func checkUniqueRowWithBinding(
	ctx context.Context,
	h Host,
	ref ids.ObjectRef,
	candidate *index.WriteCandidate,
	excluded []storage.RowVersion,
	prefix index.WriteBatch,
	binding *index.UniqueWriteBinding,
) (*index.UniqueWriteBinding, error) {
	if excluded == nil && h.Command().InsertConflict == nil {
		if err := h.StageInsertAttempt(ref, candidate); err != nil {
			return binding, err
		}
	}
	conflict, binding, err := probeUniqueRowWithBinding(ctx, h, ref, candidate, excluded, prefix, nil, index.ProbeRuntime, binding)
	if err != nil {
		return binding, err
	}
	if conflict.Index != nil {
		return binding, conflict.Diagnostic(h, ref)
	}
	return binding, nil
}

// snapshotStable reports whether the statement's isolation keeps one
// snapshot (REPEATABLE READ or SERIALIZABLE).
func snapshotStable(h Host) bool {
	stable, _ := h.Snapshot()
	return stable
}

// ProbeUniqueRow finds candidate's first conflict on ref: in the committed
// index roots, the statement's own and staged rows (through the write overlay
// when the command has one) and prefix. With action it probes only the ON
// CONFLICT arbiters and reports the conflicting row's head. It claims keys and
// may wait; the caller holds nothing.
func ProbeUniqueRow(
	ctx context.Context,
	h Host,
	ref ids.ObjectRef,
	candidate *index.WriteCandidate,
	excluded []storage.RowVersion,
	prefix index.WriteBatch,
	action *InsertConflictState,
	purpose index.ProbePurpose,
) (uniqueConflict, error) {
	conflict, _, err := probeUniqueRowWithBinding(ctx, h, ref, candidate, excluded, prefix, action, purpose, nil)
	return conflict, err
}

// probeUniqueRowWithBinding is ProbeUniqueRow with an explicit active binding,
// returning the binding used or resolved (also on errors after it is known).
func probeUniqueRowWithBinding(
	ctx context.Context,
	h Host,
	ref ids.ObjectRef,
	candidate *index.WriteCandidate,
	excluded []storage.RowVersion,
	prefix index.WriteBatch,
	action *InsertConflictState,
	purpose index.ProbePurpose,
	binding *index.UniqueWriteBinding,
) (uniqueConflict, *index.UniqueWriteBinding, error) {
	row := candidate.Values
	c := h.Command()
retry:
	next, err := bindUniqueWrite(h, ref, binding)
	if err != nil {
		return uniqueConflict{}, binding, err
	}
	binding = next
	if purpose == index.ProbeRuntime && binding.Checked {
		purpose = index.ProbeTracked
	}
	parent := binding.Parent
	if len(row) != len(parent.Columns) {
		return uniqueConflict{}, binding, errors.New("stuntgres: invalid staged row width")
	}
	if purpose != index.ProbeRevalidation {
		var matErr error
		if excluded == nil {
			matErr = table.MaterializeInsertDatums(ctx, parent, row)
		} else {
			matErr = table.MaterializeDatums(ctx, parent, row)
		}
		if matErr != nil {
			return uniqueConflict{}, binding, matErr
		}
	}
	evaluation := bindingEvaluation(ctx, h, binding)

	if action != nil && action.Catalog != binding.Catalog {
		if err := action.ReselectArbiters(&evaluation, evaluation.Catalog); err != nil {
			return uniqueConflict{}, binding, err
		}
	}
	length := len(binding.Keys)
	if action == nil && binding.Insertion != nil {
		length = len(binding.Insertion)
	}
	for i := 0; i < length; i++ {
		var bound *index.UniqueBoundKey
		if action == nil && binding.Insertion != nil {
			insertion := &binding.Insertion[i]
			if insertion.Unique == nil {
				if purpose == index.ProbeRevalidation {
					if output, exists := candidate.Indexes[insertion.Index.Address()]; !exists || !index.OutputMatches(output, insertion.Index) {
						return uniqueConflict{}, binding, ids.ErrCatalogReplaced
					}
				} else if err := candidate.MaterializeInsertion(insertion, &evaluation); err != nil {
					return uniqueConflict{}, binding, err
				}
				continue
			}
			bound = insertion.Unique
		} else {
			bound = &binding.Keys[i]
		}
		idx := bound.Index
		_, deferredUnique, _, _ := index.IndexConstraintTiming(binding.Parent, idx)
		if idx.SQLIndex.HasExclusion() || deferredUnique {
			if conflict, err := probeExclusionRow(ctx, h, ref, binding, bound, candidate, excluded, action, purpose); err != nil || conflict.Index != nil {
				return conflict, binding, err
			}
			continue
		}
		if action != nil {
			arbiter, arbiterErr := action.Arbitrates(idx, evaluation.Catalog)
			if arbiterErr != nil {
				return uniqueConflict{}, binding, arbiterErr
			}
			if !arbiter {
				continue
			}
		}
		member, key, err := candidate.UniqueOutput(bound, &evaluation, action != nil, purpose)
		if err != nil {
			return uniqueConflict{}, binding, err
		}
		if !member {
			continue
		}
		if !idx.SQLIndex.NullsNotDistinct && index.UniqueHasNull(key) {
			continue
		}
		indexRef := ref
		indexRef.Address = idx.Address()
		if err := h.ClaimUniqueKey(indexRef, bound, key); err != nil {
			return uniqueConflict{}, binding, err
		}
		heads := action != nil && (action.Update != nil || snapshotStable(h) || idx.SQLIndex.HasRuntimeDomainKeyConversion())
		probe, err := h.CaptureUniqueProbe(ref, binding, idx, heads)
		if err != nil {
			return uniqueConflict{}, binding, err
		}
		if probe.Stale {
			delete(c.IndexBindings, ref.Address)
			goto retry
		}
		parent, idx = probe.Parent, probe.Index
		current, root, versions := probe.Catalog, probe.Root, probe.Versions
		if check := c.InsertConflict; check != nil {
			targetBinding, bindingErr := check.TargetBinding(probe.Catalog)
			if bindingErr != nil {
				return uniqueConflict{}, binding, bindingErr
			}
			if err := h.CheckWriteBinding(probe.Authority, targetBinding); err != nil {
				return uniqueConflict{}, binding, err
			}
		}
		if root == nil {
			return uniqueConflict{}, binding, errors.New("stuntgres: ready unique index root is missing")
		}
		outcome := uniqueConflict{Parent: parent, Index: idx, Key: key, Auth: probe.Authority, Catalog: current, Schema: probe.Schema}
		lo, err := index.UniqueRootStart(ctx, &bound.Ordering, root.Entries, key)
		if err != nil {
			return uniqueConflict{}, binding, err
		}
		for at := lo; at < len(root.Entries); at++ {
			entry := root.Entries[at]
			cmp, err := bound.Ordering.CompareKeys(ctx, entry, storage.IndexEntry{Keys: key})
			if err != nil {
				return uniqueConflict{}, binding, err
			}
			if cmp != 0 {
				break
			}
			private := h.PrivateRows(ref.Address)
			if index.UniqueRowExcluded(entry.Row, entry.Version, excluded) ||
				index.UniqueRowDeleted(probe.Headers.Apply(storage.RowVersion{Row: entry.Row, Version: entry.Version}), private.OwnDeletes, private.StagedDeletes) {
				continue
			}
			target := probe.Headers.Apply(storage.RowVersion{Row: entry.Row, Version: entry.Version})
			replaced := false
			if overlay := c.WriteOverlay(); overlay != nil {
				_, replaced = overlay.AffectedSlot(target)
				if !replaced {
					_, replaced = insertOwnRow(h, ref, target)
				}
			} else {
				for _, own := range private.Own {
					if own.Replaces(target) {
						replaced = true
						break
					}
				}
				if !replaced {
					for _, own := range private.Staged {
						if own.Replaces(target) {
							replaced = true
							break
						}
					}
				}
			}
			if !replaced {
				if heads {
					head, err := index.ConflictEntryVersion(versions, entry)
					if err != nil {
						return uniqueConflict{}, binding, err
					}
					if purpose != index.ProbeRevalidation && idx.SQLIndex.HasRuntimeDomainKeyConversion() {
						if err := bound.FillKeys(head.Values, bound.Scratch, &evaluation); err != nil {
							return uniqueConflict{}, binding, err
						}
					}
					outcome.Position = entry.Position
					head = probe.Headers.Apply(head)
					outcome.Row = head
					outcome.Committed = head.Born != 0 || head.ForcedFrozen
				}
				return outcome, binding, nil
			}
		}
		if c.WriteOverlay() != nil {
			own, found, err := probeInsertWriteOverlay(h, ref, bound, &evaluation, key, excluded, purpose, probe.Headers)
			if err != nil {
				return uniqueConflict{}, binding, err
			}
			if found {
				if purpose != index.ProbeRevalidation && action != nil && idx.SQLIndex.HasRuntimeDomainKeyConversion() {
					if err := bound.FillKeys(own.Values, bound.Scratch, &evaluation); err != nil {
						return uniqueConflict{}, binding, err
					}
				}
				outcome.Row, outcome.Position = probe.Headers.Apply(own), -1
				outcome.Committed = outcome.Row.ForcedFrozen
				return outcome, binding, nil
			}
		} else {
			private := h.PrivateRows(ref.Address)
			for overlayIndex, overlay := range [2][]storage.RowVersion{private.Staged, private.Own} {
				for _, own := range overlay {
					own = probe.Headers.Apply(own)
					fresh := h.PrivateRows(ref.Address)
					if overlayIndex == 1 {
						replaced := false
						for _, staged := range fresh.Staged {
							if staged.Replaces(probe.Headers.Apply(own)) {
								replaced = true
								break
							}
						}
						if replaced {
							continue
						}
					}
					if index.UniqueRowExcluded(own.Row, own.Version, excluded) || index.UniqueRowDeleted(own, fresh.OwnDeletes, fresh.StagedDeletes) {
						continue
					}
					equal, err := matchesExistingUnique(h, bound, own, &evaluation, key, purpose)
					if err != nil {
						return uniqueConflict{}, binding, err
					}
					if equal {
						if purpose != index.ProbeRevalidation && action != nil && idx.SQLIndex.HasRuntimeDomainKeyConversion() {
							if err := bound.FillKeys(own.Values, bound.Scratch, &evaluation); err != nil {
								return uniqueConflict{}, binding, err
							}
						}
						outcome.Row = own
						outcome.Committed = own.ForcedFrozen
						outcome.Position = -1
						return outcome, binding, nil
					}
				}
			}
		}
		for i := range prefix.Values {
			accepted := prefix.Candidate(i)
			equal, err := accepted.MatchesUnique(bound, &evaluation, key)
			if err != nil {
				return uniqueConflict{}, binding, err
			}
			if equal {
				return outcome, binding, nil
			}
		}
	}
	return uniqueConflict{}, binding, nil
}

// UniqueKeyChanged reports whether next changes any unique key column of old.
func UniqueKeyChanged(h Host, ref ids.ObjectRef, old, next []sqltype.Value) (bool, error) {
	binding, err := BindUniqueWrite(h, ref)
	if err != nil {
		return false, err
	}
	for _, slot := range binding.KeySlots {
		if !sqltype.SameDatum(old[slot], next[slot]) {
			return true, nil
		}
	}
	return false, nil
}
