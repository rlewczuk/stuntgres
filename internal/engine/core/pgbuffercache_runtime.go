package core

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqltype"
)

// Only detached scalar occupancy leaves Engine.Mu. Iteration synthesizes unused
// slots lazily, with no retained scope, catalog root, engine or source lease.
type logicalBufferSnapshot struct {
	capacity     int64
	rows         map[int64]logicalBufferRow
	occupiedOnly bool
	occupiedIDs  []int64
	width        int
	memberTypes  []*sqltype.Descriptor
	nulls        []sqltype.Value
	falseBool    sqltype.Value
	slab         []sqltype.Value
	slabPos      int
}

const logicalBufferSlabRows = 256

func (s *logicalBufferSnapshot) init(shape *sqltype.Descriptor) {
	s.width = shape.CompositeLen()
	s.memberTypes = make([]*sqltype.Descriptor, s.width)
	s.nulls = make([]sqltype.Value, s.width)
	for i := range s.width {
		t := shape.CompositeMember(i).Usage.Type
		s.memberTypes[i] = t
		s.nulls[i] = sqltype.Null(t)
	}
	if s.width > 6 {
		s.falseBool = sqltype.Boolean(s.memberTypes[6], false)
	}
}

func (s *logicalBufferSnapshot) allocFields(remaining int64) []sqltype.Value {
	if s.slabPos+s.width > len(s.slab) {
		chunk := int(min(remaining, logicalBufferSlabRows))
		if chunk < 1 {
			chunk = 1
		}
		s.slab = make([]sqltype.Value, chunk*s.width)
		s.slabPos = 0
	}
	fields := s.slab[s.slabPos : s.slabPos+s.width : s.slabPos+s.width]
	s.slabPos += s.width
	return fields
}

func (r contribRuntime) PgBuffercache(result *sqltype.Descriptor) (expr.SourceCursor, error) {
	return r.pgBuffercache(result, false)
}

func (r contribRuntime) PgBuffercacheOccupied(result *sqltype.Descriptor) (expr.SourceCursor, error) {
	return r.pgBuffercache(result, true)
}

func (r contribRuntime) pgBuffercache(result *sqltype.Descriptor, occupiedOnly bool) (expr.SourceCursor, error) {
	host := r.Host
	if err := host.Active(); err != nil {
		return expr.SourceCursor{}, err
	}
	e := host.scope().Engine()
	e.Mu.Lock()
	snapshot, err := e.snapshotLogicalBuffersLocked()
	e.Mu.Unlock()
	if err != nil {
		return expr.SourceCursor{}, err
	}
	snapshot.occupiedOnly = occupiedOnly
	if occupiedOnly && len(snapshot.rows) > 0 {
		snapshot.occupiedIDs = slices.Sorted(maps.Keys(snapshot.rows))
	}
	snapshot.init(result)
	return expr.NewSourceCursor(expr.SourceCursor{Type: result, State: &snapshot, Advance: nextLogicalBuffer}), nil
}

// Unlike private publication, an observation needs a genuine live cache owner.
// Never fabricate empty rows or a private cache for an unattached runtime.
func (e *Engine) snapshotLogicalBuffersLocked() (logicalBufferSnapshot, error) {
	if err := e.registeredLogicalBufferOwnerLocked(); err != nil {
		return logicalBufferSnapshot{}, err
	}
	e.reconcileLogicalBuffersLocked()
	capacity, rows := e.logicalBuffersLocked().snapshot()
	return logicalBufferSnapshot{capacity: capacity, rows: rows}, nil
}
func (e *Engine) registeredLogicalBufferOwnerLocked() error {
	cluster := e.Cluster
	if cluster == nil || e.Mu != &cluster.Mu || e.RoleStore != &cluster.Roles {
		return fmt.Errorf("stuntgres: pg_buffercache requires a registered database runtime")
	}
	database, ok := e.Catalog.Current().Database(e.Catalog.DatabaseAddress())
	if !ok || cluster.Targets[database.Name()] != e {
		return fmt.Errorf("stuntgres: pg_buffercache requires a registered database runtime")
	}
	return nil
}
func nextLogicalBuffer(ctx context.Context, cursor *expr.SourceCursor) (sqltype.Value, bool, error) {
	if err := ctx.Err(); err != nil {
		return sqltype.Value{}, false, err
	}
	snapshot := cursor.State.(*logicalBufferSnapshot)
	var id, remaining int64
	if snapshot.occupiedOnly {
		if cursor.Position >= len(snapshot.occupiedIDs) {
			return sqltype.Value{}, false, nil
		}
		id = snapshot.occupiedIDs[cursor.Position]
		remaining = int64(len(snapshot.occupiedIDs) - cursor.Position)
	} else {
		id = int64(cursor.Position) + 1
		if id > snapshot.capacity {
			return sqltype.Value{}, false, nil
		}
		remaining = snapshot.capacity - id + 1
	}
	cursor.Position++
	shape := cursor.Type
	fields := snapshot.allocFields(remaining)
	copy(fields, snapshot.nulls)
	var err error
	fields[0], err = sqltype.Integer(snapshot.memberTypes[0], id)
	if err != nil {
		return sqltype.Value{}, false, err
	}
	if row, occupied := snapshot.rows[id]; occupied {
		identities := [...]uint32{uint32(row.node), uint32(row.space), uint32(row.database)}
		for i, value := range identities {
			fields[i+1], err = sqltype.OIDValue(snapshot.memberTypes[i+1], value)
			if err != nil {
				return sqltype.Value{}, false, err
			}
		}
		for _, i := range [...]int{4, 5, 7, 8} {
			if i == len(fields) {
				continue
			}
			value := int64(0)
			if i == 4 {
				value = int64(row.fork)
			}
			if i == 5 {
				value = row.block
			}
			if i == 7 {
				value = row.usage
			}
			if i == 8 {
				value = row.pins
			}
			fields[i], err = sqltype.Integer(snapshot.memberTypes[i], value)
			if err != nil {
				return sqltype.Value{}, false, err
			}
		}
		fields[6] = snapshot.falseBool
	}
	value, err := sqltype.OwnedCompositeValue(shape, fields)
	return value, err == nil, err
}
