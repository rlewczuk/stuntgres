package core

import (
	"slices"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/parser"
)

// Table closure and its privilege checks finish before any owned-sequence AX.
// Capture under metadata authority, wait without it, then revalidate exactly.
func (s *StatementScope) acquireTruncateSequences(stmt *parser.Truncate) error {
	e := s.Engine()
	e.Mu.Lock()
	auth, err := e.StatementAuthorizationLocked(s.Op, stmt)
	if err == nil {
		for a, descriptor := range auth.Catalog.Descriptors() {
			d, ok := descriptor.(*catalog.Relation)
			if !ok || !dml.TruncateOwnsSequence(d, s.truncateOrZero().Selected) {
				continue
			}
			s.truncate().Sequences = append(s.truncateOrZero().Sequences, dml.TruncateSequence{
				Ref:      e.Catalog.Domain.Ref(s.TxRef.Epoch(), a),
				Relation: d, Generator: e.SequenceGeneratorLocked(s, a), Committed: e.Storage.Sequences[a],
			})
		}
	}
	e.Mu.Unlock()
	if err != nil {
		return err
	}
	slices.SortFunc(s.truncateOrZero().Sequences, func(a, b dml.TruncateSequence) int { return ids.CompareObjectID(a.Ref.Address, b.Ref.Address) })
	for _, observed := range s.truncateOrZero().Sequences {
		if err = s.AcquireSequence(observed.Ref, lock.AccessExclusive, true); err != nil {
			return err
		}
		e.Mu.Lock()
		auth, err = e.StatementAuthorizationLocked(s.Op, stmt)
		if err == nil {
			if auth.Catalog.Get(observed.Ref.Address) != observed.Relation ||
				e.SequenceGeneratorLocked(s, observed.Ref.Address) != observed.Generator ||
				observed.Generator == nil ||
				e.Storage.Sequences[observed.Ref.Address] != observed.Committed {
				err = ids.ErrCatalogReplaced
			} else {
				err = auth.Check(access.Requirement{Object: observed.Ref, OwnerOnly: true})
			}
		}
		e.Mu.Unlock()
		if err != nil {
			return err
		}
	}
	return nil
}

// Caller holds Engine.mu. Stage fresh bindings with the same catalog candidate
// as table/index roots. Rollback discards these bindings, not counter mutations
// made on the original generator before reset.
func (s *StatementScope) stageTruncateSequences(auth AuthorizationView, stage *CatalogStage) (map[ids.ObjectAddress]*storage.SequenceGenerator, error) {
	e := s.Engine()
	var observed map[ids.ObjectAddress]*storage.SequenceGenerator
	if len(s.truncateOrZero().Sequences) != 0 {
		observed = make(map[ids.ObjectAddress]*storage.SequenceGenerator, len(s.truncateOrZero().Sequences))
	}
	for _, sequence := range s.truncateOrZero().Sequences {
		a := sequence.Ref.Address
		if auth.Catalog.Get(a) != sequence.Relation || e.SequenceGeneratorLocked(s, a) != sequence.Generator || e.Storage.Sequences[a] != sequence.Committed {
			return nil, ids.ErrCatalogReplaced
		}
		if err := auth.Check(access.Requirement{Object: sequence.Ref, OwnerOnly: true}); err != nil {
			return nil, err
		}
		observed[a] = sequence.Committed
	}
	// Host publication need not honor SQL locks. Do not silently omit an owned
	// sequence added between closure capture and staging, even for an empty set.
	for a, descriptor := range auth.Catalog.Descriptors() {
		if d, ok := descriptor.(*catalog.Relation); ok && dml.TruncateOwnsSequence(d, s.truncateOrZero().Selected) {
			if _, captured := observed[a]; !captured {
				return nil, catalog.Conflict{}
			}
		}
	}
	if len(s.truncateOrZero().Sequences) != 0 {
		stage.SequenceState().ResetGenerators(len(s.truncateOrZero().Sequences))
	}
	for _, sequence := range s.truncateOrZero().Sequences {
		rev, err := e.Catalog.RevisionLocked()
		if err != nil {
			return nil, err
		}
		d := *sequence.Relation
		d.ObjectRevision, d.SequencePlanStamp = rev, rev
		d.StorageLocator, err = e.Catalog.AllocateOIDLocked()
		if err != nil {
			return nil, err
		}
		if err = stage.Replace(&d); err != nil {
			return nil, err
		}
		stage.Sequence.SetGenerator(d.Address(), &storage.SequenceGenerator{Last: d.Sequence.Start, Generation: rev})
	}
	session := s.Op.Session
	for _, sequence := range s.truncateOrZero().Sequences {
		a := sequence.Ref.Address
		// Reset itself discards the initiating backend's old unused tail,
		// even if it rolls back without another function demand. Its local
		// source event also survives rollback, without changing observation
		// validity/value, the last-demanded sequence, or a peer's analysis.
		PayloadOf(session).Sequences.DemandLocked(a).MarkSourceEventLocked(stage.Get(a).(*catalog.Relation).SequencePlanStamp)
	}
	s.CatalogAuthority = auth.CatalogAuthorityLocked(ids.ObjectRef{}, nil)
	return observed, nil
}
