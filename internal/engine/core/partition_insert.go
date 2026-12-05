package core

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/publication"
)

func (s *StatementScope) capturePartitionInsertLocked(auth AuthorizationView, target *catalog.Relation) error {
	e := s.Engine()
	if !catalog.HierarchyRelation(target) {
		return nil
	}
	read := partition.CaptureCatalog(auth.Catalog, s.PartitionRelations, s.PendingDetachSnapshot())
	target = read.MustRelation(target.Address())
	state, err := partition.CaptureInsertLocked(read, auth.View, auth, target, func() error {
		if s.Output.RegTS != nil {
			return nil
		}
		return e.CaptureCommentSnapshotLocked(s)
	}, func(leaf *catalog.Relation) error {
		if s.rlsCommand != nil {
			if err := publication.CheckReplicaIdentity(read, leaf, publicationActions(s.rlsCommand.syntax)); err != nil {
				return err
			}
		}
		if err := e.CaptureCheckCommentSnapshotLocked(s, leaf); err != nil {
			return err
		}
		return e.CaptureCheckVisibilitySnapshotLocked(s, leaf)
	})
	if err != nil {
		return err
	}
	s.PartitionInsert = state
	return nil
}
