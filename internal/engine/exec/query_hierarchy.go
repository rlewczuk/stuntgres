package exec

import (
	"context"

	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

// Mixed hierarchies retain their admitted physical captures. Heap prefixes keep
// their visibility pins; foreign prefixes open the real handler on demand.
func openForeignHierarchy(ctx context.Context, state *State, source *Source, node *plan.SourceNode) (Stage, error) {
	source.Kind, source.Flat.Width = SourceMaterialized, len(node.Schema())
	resetOutput := func(out *Stage) {
		source.resetFlat()
		source.Identity.PhysicalRefs = source.Identity.PhysicalRefs[:0]
		source.Identity.Provenance, source.Identity.Versions = source.Identity.Provenance[:0], source.Identity.Versions[:0]
		source.Identity.VersionValid = nil
		out.Selection, out.Done = out.Selection[:0], false
	}
	out := Stage{Source: source, Columns: node.Schema(), Selection: []int{}}
	resetOutput(&out)
	var child Stage
	var childScan RelationScan
	var row []sqltype.Value
	position, opened := 0, false
	closeChild := func() error {
		if !opened {
			return nil
		}
		opened = false
		return child.Close()
	}
	out.Finish = closeChild
	out.Reset = func(ctx context.Context, out *Stage) (bool, error) {
		if err := closeChild(); err != nil {
			return false, err
		}
		position = 0
		resetOutput(out)
		return true, ctx.Err()
	}
	out.Produce = func(ctx context.Context, out *Stage) (bool, error) {
		for position < len(source.Inheritance.Segments) {
			segment := &source.Inheritance.Segments[position]
			if !opened {
				if segment.Prefix.Foreign != nil {
					var err error
					childNode := &plan.SourceNode{QuerySchema: segment.Leaf.Relation.Columns, Ref: segment.Leaf.Ref, RangeName: segment.Leaf.Relation.Name()}
					child, err = openForeignStage(ctx, state, segment.Prefix, childNode, segment.Leaf.Relation.Columns)
					if err != nil {
						return false, err
					}
				} else {
					out.readSegment(position)
					child = Stage{Source: segment.Prefix, Columns: segment.Leaf.Relation.Columns}
					if source.LiveHost() != nil {
						childScan = RelationScan{source: segment.Prefix}
						childScan.admission = source
						child.scan = &childScan
					}
				}
				width := len(segment.Leaf.Relation.Columns)
				if cap(row) < width {
					row = make([]sqltype.Value, width)
				} else {
					row = row[:width]
				}
				opened = true
			}
			ordinal, present, err := child.NextOccurrence(ctx)
			if err != nil {
				return false, err
			}
			if !present {
				if err := closeChild(); err != nil {
					return false, err
				}
				position++
				continue
			}
			if _, err := child.ProjectOrdinal(ctx, ordinal, row); err != nil {
				return false, err
			}
			index := child.Index(ordinal)
			source.Flat.Values = appendFlat(source.Flat.Values, segment.MapValues(row)...)
			source.Identity.PhysicalRefs = append(source.Identity.PhysicalRefs, segment.Leaf.Ref)
			for i := range source.Identity.Occurrences {
				visible := AbsentQueryIndex
				if i == position {
					visible = index
				}
				source.Identity.Provenance = append(source.Identity.Provenance, visible)
				if source.Locks.RowMarked() {
					if i == position {
						source.Identity.Versions = AppendQueryVersions(source.Identity.Versions, segment.Prefix, index, source.Locks)
					} else {
						source.Identity.Versions = append(source.Identity.Versions, storage.RowVersion{})
					}
				}
			}
			out.Selection = append(out.Selection, source.Flat.Count)
			source.Flat.Count++
			return true, ctx.Err()
		}
		return false, ctx.Err()
	}
	if source.RowSecurity.Program != nil {
		return openRowSecurityStage(ctx, state, out), nil
	}
	return out, nil
}
