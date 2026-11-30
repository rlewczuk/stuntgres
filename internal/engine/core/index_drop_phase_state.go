package core

import "stuntgres/internal/engine/catalog"

// retireConcurrentDropSnapshotLocked ends the installed phase's read frontier.
// The owner mutex and Engine.Mu are held. The lock ticket and event journal
// survive so the next phase can acquire a snapshot without re-admission.
func (e *Engine) retireConcurrentDropSnapshotLocked(s *StatementScope) {
	t := s.Owner
	if t.ExportedSnapshots {
		e.expireSnapshotsLocked(s.TxRef)
		// ResetPhaseLocked normally preserves the export advertisement. These
		// exports end with the phase even though the virtual owner lives on.
		if entry, ok := e.Visibility.Entries[s.TxRef]; ok {
			entry.ExportXmin, entry.ExportFullXmin = 0, 0
			e.Visibility.Entries[s.TxRef] = entry
		}
		t.ExportedSnapshots = false
	}
	e.Visibility.ResetPhaseLocked(s.TxRef)
	t.SnapshotSet = false
	t.CurrentSnapshot, t.Frontier = nil, 0
	t.Roots, t.SequenceCatalog = nil, nil
	ownerExtensionOf(t).largeObjectBase = nil
	s.View.Release()
	s.View = nil
	s.partitionsSlot.ReleaseValidationView()
	s.snap = snapshotState{exportRootDemand: s.snap.exportRootDemand, targetAdmission: s.snap.targetAdmission}
	s.largeObjectRead, s.largeObjectOpening = catalog.Read{}, catalog.Read{}
}
