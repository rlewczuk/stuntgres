package core

import (
	"context"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/typedef"
)

// A detached label change owns the label and permanent projections. It does
// not own the original session's TEMP objects or their next generations.
func detachPreparedEnumTemp(c *session.Journal) (*session.Journal, []ids.ObjectAddress) {
	if c == nil {
		return c, nil
	}
	j := typedef.EnumJournalOf(c.Enum)
	if j == nil || len(j.Temporary) == 0 {
		return c, nil
	}
	next := c.Clone()
	var relations []ids.ObjectAddress
	roots := index.JournalIndexesOrZero(c).UniqueRoots
	for address, projection := range j.Temporary {
		if projection.IndexRoot != nil && projection.IndexRoot == roots[address] {
			index.JournalOf(next.Indexes).Forget(address)
		}
		descriptor := projection.Descriptor
		if descriptor == nil || c.Descriptors[address] != descriptor {
			continue
		}
		next.OmitDetachedDescriptor(address)
		if relation, ok := descriptor.(*catalog.Relation); ok {
			relations = append(relations, address)
			if relation.SQLIndex != nil {
				parent := relation.SQLIndex.Parent
				if d := c.Descriptors[parent]; d == nil || d == j.Temporary[parent].Descriptor {
					relations = append(relations, parent)
				}
			}
		}
	}
	typedef.EnumWritable(next).Temporary = nil
	return next, relations
}

func hasPreparedEnumTransport(c *session.Journal) bool {
	if c == nil {
		return false
	}
	j := typedef.EnumJournalOf(c.Enum)
	return j != nil && j.LabelChanged
}

func (r *publishRun) releasePreparedEnumTempLocks() {
	for _, contribution := range r.enumTempLocks {
		r.e.Locks.ReleaseRelation(contribution)
	}
}

// Completion owns only brief grants on live consumers of its derived catalog
// writes. Rebuild after every unlocked grant pass: a blocking DROP may just
// have removed the very consumer that caused the wait.
func (r *publishRun) prepareEnumTempTransport() error {
	e, op := r.e, r.op
	ticket := r.phase.Entry.Ticket
	hasGrant := func(address ids.ObjectAddress) bool { return r.enumTempLocks[address] != nil }
	for {
		e.Mu.Lock()
		prepared, err := e.capturePreparedEnumTempLocked(op.Context(), r.sourceCatalog, r.ref.Epoch(), hasGrant)
		r.enumTempBase, r.enumTempFrontier = e.Catalog.State, e.Visibility.CommitSeq()
		e.Mu.Unlock()
		if err != nil {
			return err
		}
		if len(prepared.missing) == 0 {
			r.c = prepared.journal
			r.nextCatalog, err = e.validatePrivateCatalog(op.Context(), r.c, prepared.view)
			return err
		}
		if r.enumTempLocks == nil {
			r.enumTempLocks = make(map[ids.ObjectAddress]*lock.RelationContribution, len(prepared.missing))
		}
		policy := lock.Policy{TimeoutSlot: &op.LockWait, Timeout: op.LockTimeout, StatementDeadline: op.StatementDeadline, Source: op.SourceContext}
		contributions := make([]lock.RelationContribution, len(prepared.missing))
		for i, address := range prepared.missing {
			ref := r.ref.Domain().Ref(r.ref.Epoch(), address)
			// PREPARE can still be releasing an ordinary reservation on
			// this ticket. Completion must keep its own contribution.
			contribution := &contributions[i]
			request, err := e.Locks.StartAcquireRelation(op.Context(), ticket, lock.Resource{ObjectRef: ref}, lock.ShareUpdateExclusive, policy, contribution)
			if request != nil {
				err = request.Wait()
			}
			if err != nil {
				return err
			}
			r.enumTempLocks[address] = contribution
		}
	}
}

type preparedEnumTempCapture struct {
	journal *session.Journal
	view    catalog.Read
	missing []ids.ObjectAddress
}

// Engine.Mu is held. Fence the durable journal before deriving live TEMP
// projections; only a grant-covered attempt may capture their predecessors.
func (e *Engine) capturePreparedEnumTempLocked(ctx context.Context, c *session.Journal, epoch ids.CatalogEpoch, hasGrant func(ids.ObjectAddress) bool) (preparedEnumTempCapture, error) {
	base, err := e.fencePrivateCatalogLocked(c, epoch)
	if err != nil {
		return preparedEnumTempCapture{}, err
	}
	for range base.TemporaryNamespaces() {
		stage := e.BeginCatalogStage(base)
		defer e.DiscardCatalogStage(stage)
		if err = e.reownStagedTypeGenerationsLocked(ctx, stage, true); err != nil {
			return preparedEnumTempCapture{}, err
		}
		if missing := stage.MissingTypeGenerationConsumers(hasGrant); len(missing) != 0 {
			return preparedEnumTempCapture{missing: missing}, nil
		}
		for range stage.Descriptors() {
			next := c.Clone()
			if err = e.captureCatalogStageLocked(stage, next, base.State(), nil); err != nil {
				return preparedEnumTempCapture{}, err
			}
			e.stageCatalogChangesLocked(stage, next)
			return preparedEnumTempCapture{journal: next, view: e.PrivateCatalogLocked(next)}, nil
		}
		break
	}
	return preparedEnumTempCapture{journal: c, view: base}, nil
}
