package storage

import (
	"context"
	"fmt"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/util"
)

// VacuumCandidate owns only fresh headers/end maps; payloads and old roots stay
// independently owned. Positions is present only for actual current compaction.
type VacuumCandidate struct {
	Versions                    []RowVersion
	Ends                        *DeletionRoot
	Retained                    *HeapPredecessor
	Discarded                   *HeapPredecessor
	Headers                     *HeapHeaderRoot
	Positions                   []int
	Live, Dead, Removed, Frozen int64
	Horizon                     uint64
}

func vacuumEnded(row RowVersion, ends *DeletionRoot, frontier ids.CommitSeq) bool {
	if row.HeapKilled {
		return true
	}
	if row.ForcedFrozen {
		return row.ForcedEnd != 0 && row.ForcedEnd <= frontier
	}
	if row.Born == 0 || row.Born > frontier || ends == nil {
		return false
	}
	end, ok := ends.Lookup(row.Row, row.Version)
	return ok && end.End != 0 && end.End <= frontier
}
func vacuumFreeze(row RowVersion, frontier ids.CommitSeq, cutoff uint64) bool {
	return !row.HeapKilled && row.Born != 0 && row.Born <= frontier && !row.Frozen && row.InsertFullXID >= 3 && row.InsertFullXID < cutoff
}

// VacuumProgress separates actual source fetching from batched completed work.
// Only an admitted source consumer supplies Fetched; copy/history passes do not.
type VacuumProgress struct {
	Fetched   func()
	Completed func(int, int64)
}

// Completed reports inspected prefixes, batched at logical block boundaries.
func InspectVacuum(
	ctx context.Context,
	rows []RowVersion,
	ends *DeletionRoot,
	frontier ids.CommitSeq,
	cutoff uint64,
	retire bool,
	progress VacuumProgress,
) (VacuumCandidate, error) {
	c := VacuumCandidate{Versions: rows, Ends: ends, Horizon: cutoff}
	for i, row := range rows {
		if err := ctx.Err(); err != nil {
			return VacuumCandidate{}, err
		}
		if progress.Fetched != nil {
			progress.Fetched()
		}
		dead := vacuumEnded(row, ends, frontier)
		if dead && retire {
			c.Removed++
		} else {
			if dead {
				c.Dead++
			} else if row.ForcedFrozen || row.Born != 0 && row.Born <= frontier {
				c.Live++
			}
			if vacuumFreeze(row, frontier, cutoff) {
				c.Frozen++
			} else if !row.Frozen {
				if row.InsertFullXID == 0 || row.Born == 0 {
					c.Horizon = 0
				} else if c.Horizon != 0 && row.InsertFullXID < c.Horizon {
					c.Horizon = row.InsertFullXID
				}
			}
		}
		if (i+1)%128 == 0 || i+1 == len(rows) {
			if progress.Completed != nil {
				progress.Completed(i+1, c.Removed)
			}
			if err := util.ExecutionCheckpoint(ctx, "vacuum.inspect"); err != nil {
				return VacuumCandidate{}, err
			}
		}
	}
	return c, ctx.Err()
}
func MaterializeVacuum(
	ctx context.Context,
	rows []RowVersion,
	ends *DeletionRoot,
	frontier ids.CommitSeq,
	cutoff uint64,
	c VacuumCandidate,
	progress func(int),
) (VacuumCandidate, error) {
	if c.Removed == 0 && c.Frozen == 0 {
		return c, ctx.Err()
	}
	c.Versions = make([]RowVersion, 0, len(rows)-int(c.Removed))
	if c.Removed > 0 {
		c.Positions = make([]int, len(rows))
		if ends != nil {
			c.Ends = ends.Clone()
		}
	}
	for i, row := range rows {
		if err := ctx.Err(); err != nil {
			return VacuumCandidate{}, err
		}
		if c.Removed > 0 && vacuumEnded(row, ends, frontier) {
			c.Positions[i] = -1
			c.Ends.Delete(row.Row, row.Version)
		} else {
			if c.Positions != nil {
				c.Positions[i] = len(c.Versions)
			}
			if vacuumFreeze(row, frontier, cutoff) {
				row.Frozen = true
			}
			c.Versions = append(c.Versions, row)
		}
		if progress != nil && ((i+1)%128 == 0 || i+1 == len(rows)) {
			progress(i + 1)
		}
	}
	return c, ctx.Err()
}

// inspectRetainedVacuum borrows immutable committed predecessor headers. The
// caller's existing conservative snapshot gate decides whether this complete
// captured prefix may retire; statistics capture never invokes retirement.
func inspectRetainedVacuum(ctx context.Context, root *HeapPredecessor, frontier ids.CommitSeq, retire bool) (*HeapPredecessor, int64, int64, error) {
	var count int64
	for prior := root; prior != nil; prior = prior.Next {
		if err := ctx.Err(); err != nil {
			return nil, 0, 0, err
		}
		if prior.End == 0 || prior.End > frontier || prior.Version.Born == 0 {
			return nil, 0, 0, fmt.Errorf("stuntgres: invalid committed heap predecessor")
		}
		var err error
		count, err = AddSize(count, 1)
		if err != nil {
			return nil, 0, 0, err
		}
	}
	if retire {
		return nil, 0, count, nil
	}
	return root, count, 0, nil
}

// RemapVacuumIndex never evaluates keys or predicates. Keys/bindings and index
// validity remain the original authority; only current item positions move.
func RemapVacuumIndex(ctx context.Context, root *IndexRoot, old []RowVersion, c VacuumCandidate, store *Relation, generation uint64) (*IndexRoot, error) {
	if root == nil {
		return nil, nil
	}
	if root.Brin != nil {
		return nil, fmt.Errorf("stuntgres: BRIN vacuum requires range reconstruction")
	}
	if root.Bloom != nil {
		return remapVacuumBloom(ctx, root, old, c, store, generation)
	}
	if root.LtreeArrayGiST != nil {
		return remapVacuumLtreeArrayGiST(ctx, root, old, c, store, generation)
	}
	if c.Positions == nil {
		rebind := root.Hash != nil && (root.Hash.Generation != generation || root.Hash.Ends != c.Ends || !SameVersionRoot(c.Versions, old))
		if !rebind {
			return root, ctx.Err()
		}
		next := *root
		h := *root.Hash
		h.Storage, h.Generation, h.Ends = store, generation, c.Ends
		next.Hash = &h
		return &next, ctx.Err()
	}
	position := func(row ids.RowID, version ids.VersionID, p int) (int, error) {
		if p < 0 || p >= len(old) || old[p].Row != row || old[p].Version != version {
			return 0, fmt.Errorf("stuntgres: invalid vacuum index position")
		}
		return c.Positions[p], nil
	}
	next := &IndexRoot{Construction: root.Construction}
	if root.Entries != nil {
		next.Entries = make([]IndexEntry, 0, len(root.Entries))
		for _, entry := range root.Entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			p, err := position(entry.Row, entry.Version, entry.Position)
			if err != nil {
				return nil, err
			}
			if p < 0 {
				continue
			}
			entry.Position = p
			next.Entries = append(next.Entries, entry)
		}
	}
	if root.Gin != nil {
		payload, err := TransportGin(ctx, root.Gin, func(p GinPosting) (GinPosting, bool, error) {
			next, err := position(p.Row, p.Version, p.Position)
			p.Position = next
			return p, next >= 0, err
		})
		if err != nil {
			return nil, err
		}
		next.Gin = payload
	}
	if root.Hash != nil {
		h := *root.Hash
		h.Buckets = make(map[uint64][]HashEntry, len(root.Hash.Buckets))
		if h.Prefix < 0 || h.Prefix > len(old) {
			return nil, fmt.Errorf("stuntgres: invalid vacuum hash prefix")
		}
		prefix := 0
		for _, p := range c.Positions[:h.Prefix] {
			if p >= 0 {
				prefix++
			}
		}
		h.Storage, h.Generation, h.Prefix, h.Ends = store, generation, prefix, c.Ends
		if root.Hash.RowEntries != nil {
			h.RowEntries = make(map[ids.RowID]*HashEntry, len(root.Hash.RowEntries))
			h.RowEntryVersions = nil
		}
		for key, bucket := range root.Hash.Buckets {
			entries := make([]HashEntry, 0, len(bucket))
			for _, entry := range bucket {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				p, err := position(entry.Row, entry.Version, entry.Position)
				if err != nil {
					return nil, err
				}
				if p < 0 {
					continue
				}
				entry.Position = p
				entries = append(entries, entry)
			}
			if len(entries) > 0 {
				h.Buckets[key] = entries
				if h.RowEntries != nil {
					for i := range entries {
						h.SetRowEntry(&entries[i])
					}
				}
			}
		}
		next.Hash = &h
	}
	if root.Membership != nil {
		next.Membership = make(map[ids.RowID]ids.VersionID, len(root.Membership))
		for _, row := range c.Versions {
			if root.IsMember(row.Row, row.Version) {
				next.SetMember(row.Row, row.Version)
			}
		}
	}
	if root.RowEntries != nil {
		next.RowEntries = make(map[ids.RowID]int, len(root.RowEntries))
		for i, entry := range next.Entries {
			if _, ok := root.RowEntry(entry.Row, entry.Version); ok {
				next.SetRowEntry(i)
			}
		}
	}
	return next, ctx.Err()
}
