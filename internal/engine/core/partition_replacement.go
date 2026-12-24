package core

import (
	"context"
	"maps"

	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/storage"
)

// Run only inside the isolated admitted repair statement, after scalar/provider
// remint and before index transport. It moves the rows in relations, the
// caller's private map, and then installs a copy of that map in the stage.
// Published target/TEMP roots are never touched.
func (stage *Engine) repairRemappedHashPartitions(
	ctx context.Context,
	evaluation *exec.Context,
	auth AuthorizationView,
	relations map[ids.ObjectAddress]*storage.Relation,
	snapshot *index.Snapshot,
) (map[ids.ObjectAddress]bool, error) {
	repair, err := partition.RepairRemappedHash(ctx, evaluation, auth.View, auth, relations, snapshot)
	if err != nil {
		return nil, err
	}
	for address := range repair.Dirty {
		original := relations[address]
		if original == nil {
			return nil, ids.ErrCatalogReplaced
		}
		next := *original
		next.Versions = make([]storage.RowVersion, 0, len(original.Versions)-len(repair.Removed[address])+len(repair.Incoming[address]))
		for i, version := range original.Versions {
			if !repair.Removed[address][i] {
				next.Versions = append(next.Versions, version)
			}
		}
		next.Versions = append(next.Versions, repair.Incoming[address]...)
		next.Generation++
		relations[address] = &next
	}
	if len(repair.Dirty) != 0 {
		stage.Mu.Lock()
		stage.Storage.ReplaceRelationsLocked(maps.Clone(relations))
		stage.Mu.Unlock()
	}
	return repair.Dirty, ctx.Err()
}
