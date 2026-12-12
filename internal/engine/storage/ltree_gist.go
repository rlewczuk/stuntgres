package storage

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// LtreeArrayGiSTBinding captures one authenticated gist__ltree_ops key column
// and its effective signature width for an immutable IndexRoot.
type LtreeArrayGiSTBinding struct {
	Ordinal int // Position in IndexDefinition.Keys.
	Slot    int // Plain parent column slot, or -1 for an expression key.
	Usage   sqltype.Usage
	Input   *sqltype.Descriptor
	Class   sqltype.IndexClass
	Siglen  int
}

// LtreeArrayGiSTColumn holds immutable signatures parallel to IndexRoot.Entries.
// A nil entry denotes a whole SQL NULL key; a non-nil slice has length Binding.Siglen.
type LtreeArrayGiSTColumn struct {
	Binding    LtreeArrayGiSTBinding
	Signatures [][]byte
}

// LtreeArrayGiSTRoot is the logical signature sidecar attached to IndexRoot
// for GiST indexes with one or more authenticated gist__ltree_ops keys.
type LtreeArrayGiSTRoot struct {
	Columns    []LtreeArrayGiSTColumn
	Storage    *Relation
	Generation uint64
	Prefix     int
	Ends       *DeletionRoot
}

func remapVacuumLtreeArrayGiST(ctx context.Context, root *IndexRoot, old []RowVersion, c VacuumCandidate, store *Relation, generation uint64) (*IndexRoot, error) {
	sidecar := *root.LtreeArrayGiST
	if sidecar.Prefix < 0 || sidecar.Prefix > len(old) {
		return nil, fmt.Errorf("stuntgres: invalid vacuum ltree array GiST prefix")
	}
	for _, col := range sidecar.Columns {
		if len(col.Signatures) != len(root.Entries) {
			return nil, fmt.Errorf("stuntgres: invalid vacuum ltree array GiST membership")
		}
	}
	next := *root
	sidecar.Storage, sidecar.Generation, sidecar.Ends = store, generation, c.Ends
	next.LtreeArrayGiST = &sidecar
	if c.Positions == nil {
		return &next, ctx.Err()
	}
	sidecar.Prefix = 0
	for _, position := range c.Positions[:root.LtreeArrayGiST.Prefix] {
		if position >= 0 {
			sidecar.Prefix++
		}
	}
	next.Entries = make([]IndexEntry, 0, len(root.Entries))
	cols := make([]LtreeArrayGiSTColumn, len(sidecar.Columns))
	for cIdx, col := range sidecar.Columns {
		cols[cIdx] = LtreeArrayGiSTColumn{
			Binding:    col.Binding,
			Signatures: make([][]byte, 0, len(root.Entries)),
		}
	}
	for i, entry := range root.Entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if entry.Position < 0 || entry.Position >= len(old) || old[entry.Position].Row != entry.Row || old[entry.Position].Version != entry.Version {
			return nil, fmt.Errorf("stuntgres: invalid vacuum ltree array GiST position")
		}
		position := c.Positions[entry.Position]
		if position < 0 {
			continue
		}
		entry.Position = position
		next.Entries = append(next.Entries, entry)
		for cIdx, col := range root.LtreeArrayGiST.Columns {
			cols[cIdx].Signatures = append(cols[cIdx].Signatures, col.Signatures[i])
		}
	}
	sidecar.Columns = cols
	if root.Membership != nil {
		next.Membership = make(map[ids.RowID]ids.VersionID, len(next.Entries))
		next.MembershipVersions = nil
		for _, entry := range next.Entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			next.SetMember(entry.Row, entry.Version)
		}
	}
	return &next, ctx.Err()
}
