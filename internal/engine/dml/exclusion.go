package dml

import (
	"context"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqlstate"
)

func publishExclusionCandidate(
	ctx context.Context,
	h Host,
	ref ids.ObjectRef,
	binding *index.UniqueWriteBinding,
	bound *index.UniqueBoundKey,
	proposal *index.WriteCandidate,
	excluded []storage.RowVersion,
	precheck bool,
	purpose index.ProbePurpose,
) (storage.RowVersion, error) {
	evaluation := bindingEvaluation(ctx, h, binding)
	_, deferrable, _, found := index.IndexConstraintTiming(binding.Parent, bound.Index)
	if !found {
		return storage.RowVersion{}, ids.ErrCatalogReplaced
	}
	member, keys, err := proposal.UniqueOutput(bound, &evaluation, precheck, purpose)
	if err != nil {
		return storage.RowVersion{}, err
	}
	if member && bound.Index.SQLIndex.IsWithoutOverlaps() {
		if err := index.ValidateWithoutOverlapsEntry(binding.Parent, bound.Index, keys); err != nil {
			return storage.RowVersion{}, err
		}
	}
	member = member && (bound.Index.SQLIndex.NullsNotDistinct || !index.UniqueHasNull(keys))
	if member && (purpose == index.ProbeRuntime && !bound.Index.SQLIndex.HasRuntimeDomainConversion() || bound.Index.SQLIndex.Method == catalog.HashMethod) {
		keys = slices.Clone(keys)
	}
	if purpose == index.ProbeRevalidation && proposal.Exclusion == nil {
		return storage.RowVersion{}, ids.ErrCatalogReplaced
	}
	row, err := h.PublishExclusion(
		ref,
		binding.Catalog,
		*proposal,
		index.ExclusionEdit{Index: bound.Index.Address(), Keys: keys, Member: member, Admitted: deferrable, Precheck: precheck, Excluded: excluded},
	)
	if err != nil {
		return storage.RowVersion{}, err
	}
	proposal.RecordExclusion(row, precheck)
	return row, nil
}

// discardExclusion drops c's reserved exclusion identity and its projected
// entries, when it has one.
func discardExclusion(h Host, c *index.WriteCandidate) {
	if version := c.TakeExclusion(); version != 0 {
		h.DiscardExclusion(version)
	}
}

// ProbeExclusion compares candidate's own published exclusion entry on
// bound's index with every other visible entry, waiting for an undecided
// owner; recheck is a deferred recheck (SET CONSTRAINTS or commit). It also
// reports whether a deferred conflict is possible. The caller holds nothing.
func ProbeExclusion(
	ctx context.Context,
	h Host,
	ref ids.ObjectRef,
	binding *index.UniqueWriteBinding,
	bound *index.UniqueBoundKey,
	candidate storage.RowVersion,
	recheck bool,
	purpose index.ProbePurpose,
) (uniqueConflict, bool, error) {
	idx := bound.Index
	for {
		scan, err := h.CaptureExclusionScan(ref, binding, idx)
		if err != nil {
			return uniqueConflict{}, false, err
		}
		ticket := h.Ticket()
		current, found := index.OwnExclusionEntry(&scan, ticket, idx.Address(), candidate)
		if !found {
			return uniqueConflict{}, false, nil
		}
		input, output := h.Environments()
		evaluation := exec.Context{
			EvalStatement: exec.EvalStatement{Context: ctx, Input: input, Output: output, Host: h, Catalog: scan.Catalog},
			EvalFrame:     exec.EvalFrame{Scope: 1, Frame: 1},
		}
		if binding.TypeName != nil {
			evaluation.Input.TypeDiagnosticName = binding.TypeName
		}
		visit, err := index.VisitExclusion(h, &evaluation, &scan, ticket, ref.Address, bound, current, purpose)
		if err != nil {
			return uniqueConflict{}, false, err
		}
		if !h.ExclusionScanCurrent(scan, idx.Address()) {
			continue
		}
		deferred, err := index.ExclusionDeferred(binding.Parent, idx, recheck)
		if err != nil {
			return uniqueConflict{}, false, err
		}
		if deferred {
			return uniqueConflict{}, visit.Potential, nil
		}
		if visit.Wait != nil {
			if err := h.WaitTransaction(visit.Wait, lock.CompletionTransaction); err != nil {
				return uniqueConflict{}, false, err
			}
			continue
		}
		if !visit.Hit {
			return uniqueConflict{}, visit.Potential, nil
		}
		return uniqueConflict{
			Parent:    binding.Parent,
			Index:     idx,
			Key:       visit.Key,
			Existing:  visit.Existing,
			Auth:      scan.Authority,
			Catalog:   scan.Catalog,
			Schema:    scan.Schema,
			Row:       visit.Row,
			Committed: visit.Committed,
		}, visit.Potential, nil
	}
}

func probeExclusionRow(
	ctx context.Context,
	h Host,
	ref ids.ObjectRef,
	binding *index.UniqueWriteBinding,
	bound *index.UniqueBoundKey,
	proposal *index.WriteCandidate,
	excluded []storage.RowVersion,
	action *InsertConflictState,
	purpose index.ProbePurpose,
) (uniqueConflict, error) {
	idx := bound.Index
	if action != nil {
		arbiter, err := action.Arbitrates(idx, h.CatalogRead(binding.Catalog))
		if err != nil {
			return uniqueConflict{}, err
		}
		if !arbiter {
			return uniqueConflict{}, nil
		}
	}
	candidate, err := publishExclusionCandidate(ctx, h, ref, binding, bound, proposal, excluded, action != nil, purpose)
	if err != nil {
		return uniqueConflict{}, err
	}
	oid, deferrable, initiallyDeferred, found := index.IndexConstraintTiming(binding.Parent, idx)
	if !found {
		return uniqueConflict{}, ids.ErrCatalogReplaced
	}
	if action != nil && deferrable {
		schema := binding.Catalog.Get(binding.Parent.Namespace()).Name()
		return uniqueConflict{}, &sqlstate.Error{
			Severity:            "ERROR",
			SeverityUnlocalized: "ERROR",
			Code:                "55000",
			Message:             "ON CONFLICT does not support deferrable unique constraints/exclusion constraints as arbiters",
			Schema:              schema,
			Table:               binding.Parent.Name(),
			Constraint:          idx.Name(),
		}
	}
	if !deferrable {
		// Existing exact-key grants serialize nondeferrable equal admissions.
		keys := h.OwnExclusionKeys(idx.Address(), candidate.Version)
		if keys == nil {
			return uniqueConflict{}, nil
		}
		indexRef := ref
		indexRef.Address = idx.Address()
		if idx.SQLIndex.ExactEqualityClaims() {
			if err := h.ClaimUniqueKey(indexRef, bound, keys); err != nil {
				return uniqueConflict{}, err
			}
		}
		h.AdmitExclusion(idx.Address(), candidate.Version)
	}
	conflict, potential, err := ProbeExclusion(ctx, h, ref, binding, bound, candidate, false, purpose)
	if err != nil {
		return uniqueConflict{}, err
	}
	if conflict.Index != nil {
		return conflict, nil
	}
	if deferrable && potential {
		if err := h.AdmitDeferredEvent(oid, deferrable, initiallyDeferred); err != nil {
			return uniqueConflict{}, err
		}
		event := index.ConstraintEvent{
			Parent:     ref,
			Index:      ref.Domain().Ref(ref.Epoch, idx.Address()),
			Constraint: oid,
			Row:        candidate.Row,
			Version:    candidate.Version,
		}
		var events []index.ConstraintEvent
		if scope := h.IndexScope(false); scope != nil {
			events = scope.ConstraintModes.Events
		}
		if !slices.Contains(events, event) {
			h.IndexScope(true).AppendConstraintEvent(event)
			if actions := h.ForeignKeyActions(false); actions != nil && actions.Settling {
				actions.ExclusionAdded = true
			}
		}
	}
	return uniqueConflict{}, nil
}
