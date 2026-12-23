package dml

import (
	"context"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

func MutationPhysicalRow(source *exec.Source, index int, b analyze.Binding) exec.QueryPhysicalRow {
	version := source.ReadSequentialVersion(index)
	return source.PhysicalRow(index, exec.Leaf{Ref: b.Ref, Relation: b.Relation, Storage: b.Storage}, version)
}

// openTargetScan opens the target scan as work of its producer role.
func openTargetScan(ctx context.Context, source *exec.Source, predicate expr.Expr, evaluation *exec.Context, actual *exec.DMLMeasurement) (exec.TargetScan, error) {
	actual.StartWork()
	defer actual.EndWork()
	scan, err := exec.OpenTargetScan(ctx, source, predicate, evaluation)
	actual.UseIndex(scan.Index())
	return scan, err
}

type MutationRowIdentity struct {
	Ref     ids.ObjectRef
	Row     ids.RowID
	Version ids.VersionID
}

// positionedMutationRow is the row WHERE CURRENT OF names; without
// CURRENT OF it is the zero identity.
func positionedMutationRow(h Host, b analyze.Binding, roles *exec.DMLObservation) (MutationRowIdentity, error) {
	if b.CurrentOf == "" {
		return MutationRowIdentity{}, nil
	}
	locator := roles.Role(exec.DMLCursorLocator)
	locator.BeginLoop()
	locator.StartWork()
	positioned, err := h.PositionedRow(b)
	locator.EndWork()
	if err != nil {
		return MutationRowIdentity{}, err
	}
	locator.Emit()
	return positioned, nil
}

func mutationPositionMatches(positioned MutationRowIdentity, physical exec.QueryPhysicalRow, source *exec.Source) bool {
	if positioned.Ref != physical.Leaf.Ref || positioned.Row != physical.Version.Row {
		return false
	}
	headers := source.Heap.Headers
	if physical.Segment != nil {
		headers = physical.Segment.Prefix.Heap.Headers
	}
	version := positioned.Version
	for version != physical.Version.Version {
		next := headers.Header(version).Successor
		if next <= version {
			return false
		}
		version = next
	}
	return true
}

func ScatterMutationRow(physical exec.QueryPhysicalRow, old storage.RowVersion, named []sqltype.Value, targets []int) []sqltype.Value {
	if physical.Segment == nil || physical.Segment.Layout == nil {
		return named
	}
	row := append([]sqltype.Value(nil), old.Values...)
	for _, slot := range targets {
		row[physical.Segment.Layout[slot]] = named[slot]
	}
	return row
}

// beforeMutationUpdate preserves lexical targets independently of hook changes.
// Mapped named rows are projected from the finalized physical tuple after generation.
func beforeMutationUpdate(h Host, b analyze.Binding, physical exec.QueryPhysicalRow, old storage.RowVersion, named, row []sqltype.Value) (BeforeResult, error) {
	relation := physical.Leaf.Relation
	if !relation.HasTriggers() {
		return BeforeResult{Row: row, Proceed: true}, nil
	}
	var layout []int
	if physical.Segment != nil {
		layout = physical.Segment.Layout
	}
	targets := updateTargetAttributes(h, physical.Leaf.Ref, relation, b.Targets, layout)
	result, err := before(h, relation, BeforeRow{Relation: physical.Leaf.Ref, Event: BeforeUpdate, Old: old.Values, New: row, Targets: targets})
	if err != nil || !result.Proceed {
		return result, err
	}
	if physical.Segment == nil || physical.Segment.Layout == nil {
		copy(named, result.Row)
		// Preserve the named/physical alias through final generation. Returning
		// the hook's separate tuple here would leave named RETURNING with NULL g.
		result.Row = named
	}
	return result, nil
}
