package core

import (
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/visibility"
)

// Caller holds the admitted owner's mutex, never a peer owner. Waiting releases
// Engine.mu and the implicit replacement fence; terminal session cancellation
// can therefore drain this operation and replacement can fence its candidate.
func (s *StatementScope) AcquireSerializableSnapshot() error {
	t, e := s.Owner, s.Engine()
	if t.SnapshotSet || t.Isolation != session.Serializable {
		return nil
	}
	for {
		e.Mu.Lock()
		node, ready, wait, err := s.captureSerializableSnapshotLocked()
		e.Mu.Unlock()
		if err != nil || !wait {
			return err
		}
		if s.ReplacementRead {
			e.ReplacementMu.RUnlock()
			s.ReplacementRead = false
		}
		select {
		case <-ready:
		case <-s.Op.Context().Done():
		}
		if s.implicit {
			e.ReplacementMu.RLock()
			s.ReplacementRead = true
		}
		e.Mu.Lock()
		safe, err := s.settleSerializableSnapshotLocked(node)
		e.Mu.Unlock()
		if err != nil || safe {
			return err
		}
	}
}

// captureSerializableSnapshotLocked publishes the operation, retains and
// enrolls the transaction snapshot and captures its serializable node. wait
// reports that a deferrable snapshot must wait on ready for a safe outcome;
// otherwise the snapshot is set.
func (s *StatementScope) captureSerializableSnapshotLocked() (*visibility.SerializableTx, <-chan struct{}, bool, error) {
	t, e := s.Owner, s.Engine()
	s.Op.Session.Mu.Lock()
	err := PublishOperationLocked(e, s.Op)
	if err == nil && (t.Ref != s.TxRef || t.Ref.Epoch() != e.Catalog.State.Epoch()) {
		err = ids.ErrCatalogReplaced
	}
	s.Op.Session.Mu.Unlock()
	if err != nil {
		return nil, nil, false, err
	}
	if err := e.retainTransactionSnapshotLocked(t); err != nil {
		return nil, nil, false, err
	}
	e.enrollSerializableLocked(t.Ref, t.Isolation)
	node := e.Visibility.CaptureSerializableLocked(t.Ref, t.ReadOnly, t.Deferrable)
	ready, wait := node.SafeSnapshotWait()
	if !wait {
		t.SnapshotSet = true
	}
	return node, ready, wait, nil
}

// settleSerializableSnapshotLocked takes the outcome of a safe-snapshot wait.
// A safe snapshot is set; an unsafe one is discarded for a fresh capture; a
// failed fence abandons the node and drops the snapshot.
func (s *StatementScope) settleSerializableSnapshotLocked(node *visibility.SerializableTx) (bool, error) {
	t, e := s.Owner, s.Engine()
	s.Op.Session.Mu.Lock()
	err := PublishOperationLocked(e, s.Op)
	live, safe := node.SafeSnapshotOutcome()
	if err == nil && (t.Ref != s.TxRef || t.Ref.Epoch() != e.Catalog.State.Epoch() || !live) {
		err = ids.ErrCatalogReplaced
	}
	s.Op.Session.Mu.Unlock()
	if err != nil {
		node.AbandonSafeSnapshotLocked()
		e.Visibility.DropSnapshotLocked(t.Ref)
		t.Roots = nil
		t.SequenceCatalog = nil
		ownerExtensionOf(t).largeObjectBase = nil
		t.CurrentSnapshot = nil
		t.Frontier = 0
		return false, err
	}
	if safe {
		t.SnapshotSet = true
		return true, nil
	}
	// Unsafe candidates have exposed neither rows nor analysis handles.
	// Discard their immutable roots and take a fresh authoritative snapshot.
	t.Roots = nil
	t.SequenceCatalog = nil
	ownerExtensionOf(t).largeObjectBase = nil
	t.CurrentSnapshot = nil
	t.Frontier = 0
	return false, nil
}
