package dml

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/parser"
)

// ForeignKeyReach is the FK jobs that the staged rows and deletions reach in
// view, and the relation lock mode of each job's child and parent. Without a
// foreign key touching a staged relation it returns no jobs and no modes.
// The jobs are in catalog order; the caller sorts them.
func ForeignKeyReach(
	view catalog.Read,
	rows map[ids.ObjectAddress][]storage.RowVersion,
	deletes map[ids.ObjectAddress]*visibility.PrivateDeletes,
) ([]ForeignKeyJob, map[ids.ObjectRef]lock.Mode, error) {
	relevant := false
	for _, child := range catalog.OfKind[*catalog.Relation](view.Descriptors()) {
		for _, f := range child.Constraints.ForeignKeys {
			if f.NotEnforced || isPartitionForeignKeyDeclaration(child, f) {
				continue
			}
			if len(rows[child.Address()]) != 0 || deletes[child.Address()] != nil || len(rows[f.Target]) != 0 || deletes[f.Target] != nil {
				relevant = true
				break
			}
		}
		if relevant {
			break
		}
	}
	if !relevant {
		return nil, nil, nil
	}
	// Reachability is by actual transition direction, not an executable global
	// registry. Only the existing catalog is consulted while capturing authority.
	directions := make(map[ids.ObjectAddress]uint8)
	for a, staged := range rows {
		if len(staged) != 0 {
			directions[a] |= 2
		}
	}
	for a, root := range deletes {
		if root != nil {
			directions[a] |= 1
		}
	}
	again := true
	for again {
		again = false
		for _, child := range catalog.OfKind[*catalog.Relation](view.Descriptors()) {
			for _, f := range child.Constraints.ForeignKeys {
				if f.NotEnforced || isPartitionForeignKeyDeclaration(child, f) {
					continue
				}
				parentDirections := directions[f.Target]
				if child.Partition != nil {
					if parentDirections&1 != 0 && f.DeleteAction == parser.ForeignKeyCascade {
						for _, leaf := range child.Partition.Children {
							if directions[leaf]&1 == 0 {
								directions[leaf] |= 1
								again = true
							}
						}
					}
					continue
				}
				if f.ParentOID != 0 {
					continue
				}
				next := directions[child.Address()]
				if parentDirections&1 != 0 && f.DeleteAction >= parser.ForeignKeyCascade {
					if f.DeleteAction == parser.ForeignKeyCascade {
						next |= 1
					} else {
						next |= 2
					}
				}
				if parentDirections&2 != 0 && f.UpdateAction >= parser.ForeignKeyCascade {
					next |= 2
				}
				if next != directions[child.Address()] {
					directions[child.Address()] = next
					again = true
				}
			}
		}
	}
	var jobs []ForeignKeyJob
	modes := make(map[ids.ObjectRef]lock.Mode)
	for _, child := range catalog.OfKind[*catalog.Relation](view.Descriptors()) {
		for _, f := range child.Constraints.ForeignKeys {
			if f.NotEnforced || isPartitionForeignKeyDeclaration(child, f) {
				continue
			}
			if directions[child.Address()] == 0 && directions[f.Target] == 0 {
				continue
			}
			if f.ParentOID != 0 && child.Partition == nil && directions[child.Address()]&2 == 0 {
				continue
			}
			parent, pok := view.Relation(f.Target)
			index, iok := view.Relation(f.Index)
			if !pok || !iok {
				return nil, nil, ids.ErrCatalogReplaced
			}
			job := ForeignKeyJob{Child: child, Parent: parent, Index: index, Definition: f}
			d := directions[f.Target]
			writable := foreignKeyWrites(f, d)
			if f.ParentOID != 0 {
				if err := partitionForeignKeyProjection(view, &job, modes, writable); err != nil {
					return nil, nil, err
				}
			}
			jobs = append(jobs, job)
			mode := lock.RowShare
			if writable {
				mode = lock.RowExclusive
			}
			lockForeignKeyRelation(view, modes, child.Address(), mode)
			lockForeignKeyRelation(view, modes, parent.Address(), lock.RowShare)
		}
	}
	return jobs, modes, nil
}
