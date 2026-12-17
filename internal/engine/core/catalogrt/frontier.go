package catalogrt

import (
	"context"
	"fmt"
	"slices"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

// FrontierKey identifies one immutable (catalog, role) authority pair.
// Published states and role records are never mutated, so pointer equality
// identifies equal authority.
type FrontierKey struct {
	State *catalog.State
	Roles *access.RoleRecord
}

// PeerState pins one registered database's catalog state for pg_shdepend.
// Slices of PeerState are sorted ascending by Database.
type PeerState struct {
	Database ids.OID
	State    *catalog.State
}

type frontierEntry struct {
	cell  *index.CatalogCell
	peers []PeerState
	stats []*storage.RelationMetadata
}

// Frontier memoizes captured catalog cells for one FrontierKey.
// Engine.Mu guards every map access on Frontier.
type Frontier struct {
	key   FrontierKey
	cells map[ids.OID]frontierEntry
}

// NewFrontier constructs an empty Frontier bound to k.
func NewFrontier(k FrontierKey) *Frontier {
	return &Frontier{
		key:   k,
		cells: make(map[ids.OID]frontierEntry),
	}
}

// Key returns the immutable (State, Roles) authority pair of f.
func (f *Frontier) Key() FrontierKey {
	if f == nil {
		return FrontierKey{}
	}
	return f.key
}

// CatalogIndexMemoSlot marks *Frontier as a session journal catalog index memo.
func (*Frontier) CatalogIndexMemoSlot() {}

// CellLocked returns the memoized cell for oid when its extra key (peers for
// pg_shdepend or statistics metadata pointers for pg_statistic_ext_data) still
// matches; nil otherwise. Caller holds Engine.Mu.
func (f *Frontier) CellLocked(oid ids.OID, peers []PeerState, stats []*storage.RelationMetadata) *index.CatalogCell {
	if f == nil {
		return nil
	}
	entry, ok := f.cells[oid]
	if !ok || entry.cell == nil {
		return nil
	}
	if !slices.Equal(entry.peers, peers) || !slices.Equal(entry.stats, stats) {
		return nil
	}
	return entry.cell
}

// StoreLocked records cell under its source OID together with copies of its
// extra key slices. Caller holds Engine.Mu.
func (f *Frontier) StoreLocked(cell *index.CatalogCell, peers []PeerState, stats []*storage.RelationMetadata) {
	if f == nil || cell == nil || cell.Source == nil {
		return
	}
	f.cells[cell.Source.Address().ObjectID] = frontierEntry{
		cell:  cell,
		peers: slices.Clone(peers),
		stats: slices.Clone(stats),
	}
}

// CaptureRows is the sole constructor of a catalog exec.Source, including
// error paths.
func CaptureRows(in pgcatalog.Input, produce pgcatalog.Producer) (*exec.Source, error) {
	rows, err := produce(in)
	if err != nil {
		return nil, err
	}
	if err := in.Context.Err(); err != nil {
		return nil, err
	}
	// Anonymous nil denotes a physical source requiring a visibility view.
	// A catalog producer's empty result is still an owned anonymous rowset.
	if rows == nil {
		rows = [][]sqltype.Value{}
	}
	return &exec.Source{Kind: exec.SourceAnonymous, Ref: in.Ref, Anonymous: rows}, nil
}

// ClassKeyKeep probes cell's declared pg_class index indexOID for prefix
// off-lock and returns a pg_class.oid membership Keep so the live pg_class
// producer still supplies fresh runtime metrics, ACLs and visibility.
// A prefix containing NULL yields an empty membership Keep.
// Caller must NOT hold Engine.Mu.
func ClassKeyKeep(
	ctx context.Context,
	cell *index.CatalogCell,
	indexOID ids.OID,
	prefix []sqltype.Value,
) (pgcatalog.Keep, error) {
	if err := ctx.Err(); err != nil {
		return pgcatalog.Keep{}, err
	}
	if cell == nil {
		return pgcatalog.Keep{}, fmt.Errorf("stuntgres: nil pg_class catalog cell")
	}
	for _, v := range prefix {
		if v.IsNull() {
			return pgcatalog.Keep{
				Column: 0,
				Test:   func(sqltype.Value) bool { return false },
			}, nil
		}
	}
	root, err := cell.Root(ctx, indexOID)
	if err != nil {
		return pgcatalog.Keep{}, err
	}
	positions, err := root.Lookup(ctx, prefix)
	if err != nil {
		return pgcatalog.Keep{}, err
	}
	oids := make([]uint32, 0, len(positions))
	for _, pos := range positions {
		if pos < 0 || pos >= len(cell.Rows) || len(cell.Rows[pos]) == 0 {
			return pgcatalog.Keep{}, fmt.Errorf("stuntgres: pg_class catalog root position out of range")
		}
		v := cell.Rows[pos][0]
		if v.IsNull() {
			continue
		}
		id, err := v.OID()
		if err != nil {
			return pgcatalog.Keep{}, err
		}
		oids = append(oids, id)
	}
	if len(oids) > 1 {
		slices.Sort(oids)
		oids = slices.Compact(oids)
	}
	switch len(oids) {
	case 0:
		return pgcatalog.Keep{Column: 0, Test: func(sqltype.Value) bool { return false }}, nil
	case 1:
		target := oids[0]
		return pgcatalog.Keep{
			Column: 0,
			Test: func(v sqltype.Value) bool {
				if v.IsNull() {
					return false
				}
				id, err := v.OID()
				return err != nil || id == target
			},
		}, nil
	default:
		return pgcatalog.Keep{
			Column: 0,
			Test: func(v sqltype.Value) bool {
				if v.IsNull() {
					return false
				}
				id, err := v.OID()
				if err != nil {
					return true
				}
				_, ok := slices.BinarySearch(oids, id)
				return ok
			},
		}, nil
	}
}
