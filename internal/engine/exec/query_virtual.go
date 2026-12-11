package exec

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

// Retention is an execution demand, independent of row-lock admission.
func QueryHasIdentityReads(root plan.Node) bool {
	found := false
	plan.VisitExecutableQuery(root, func(plan.Node) {}, func(expr expr.Expr) {
		if lexicalHasIdentityReads(expr) {
			found = true
		}
	})
	return found
}

func BoundHasIdentityReads(bound expr.Expr) bool {
	found := lexicalHasIdentityReads(bound)
	plan.WalkExpression(bound, func(node expr.Expr) {
		if query, ok := node.(plan.SubqueryExpr); !found && ok && !query.CTEEdge {
			found = QueryHasIdentityReads(query.QueryPlan.Root)
		}
	})
	return found
}

func lexicalHasIdentityReads(bound expr.Expr) bool {
	found := false
	plan.WalkExpression(bound, func(node expr.Expr) {
		if column, ok := node.(plan.ColumnExpr); ok && column.Virtual != nil && column.QueryOccurrence != 0 {
			found = true
		}
		if tableoid, ok := node.(plan.SystemAttributeExpr); ok && tableoid.QueryOccurrence != 0 {
			found = true
		}
		if row, ok := node.(plan.RowExpr); ok && row.WholeRowExtras {
			found = true
		}
	})
	return found
}

// Identity belongs to this frame, including when it is captured as Outer. The
// backing buffers are producer-owned and reused only when advancing this frame.
func (c *Context) BindQueryRow(source *Source, index int) {
	c.Row = source.Row(index)
	c.BindQueryIdentity(source, index)
}

func (c *Context) BindQueryIdentity(source *Source, index int) {
	c.setQueryPresence(source, index)
	if c.Query == nil || !c.Query.IdentityReads {
		return
	}
	c.QueryRow.RawXmax = c.Query.Source.Identity.RawXmax
	if locks := c.Query.Source.Locks; locks != nil && locks.RawXmax != nil {
		c.QueryRow.RawXmax = locks.RawXmax
	}
	c.QueryRow.ProjectedVersions = ProjectedQueryVersions(source, index)
	if c.QueryRow.source != source {
		c.QueryRow.Occurrences = AppendQueryOccurrences(c.QueryRow.Occurrences[:0], source)
		c.QueryRow.source = source
	}
	SetQueryLineage(source, index)
	c.QueryRow.Provenance = AppendQueryProvenance(c.QueryRow.Provenance[:0], source, index)
}

func (c *Context) queryOperandAbsent(local int) (bool, error) {
	if c.Query == nil || c.Query.Source == nil || local < 0 || len(c.QueryRow.Occurrences) != len(c.QueryRow.Provenance) {
		return false, fmt.Errorf("stuntgres: invalid virtual query identity")
	}
	bundle := c.Query.Source
	if bundle.Sources != nil {
		if local >= len(bundle.Sources) || bundle.Sources[local] == nil {
			return false, fmt.Errorf("stuntgres: invalid virtual query source")
		}
	} else if local != 0 {
		return false, fmt.Errorf("stuntgres: invalid virtual query source")
	}
	source := QuerySourceAt(bundle, local)
	for source.Input != nil {
		source = source.Input
	}
	_, index, err := source.queryMember(c.QueryRow.Occurrences, c.QueryRow.Provenance)
	return index == AbsentQueryIndex, err
}

func (c *Context) queryOperandSource(local int) (*Source, int, error) {
	if c.Query == nil || c.Query.Source == nil || local < 0 || len(c.QueryRow.Occurrences) != len(c.QueryRow.Provenance) {
		return nil, 0, fmt.Errorf("stuntgres: invalid virtual query identity")
	}
	bundle := c.Query.Source
	if bundle.Sources != nil && (local >= len(bundle.Sources) || bundle.Sources[local] == nil) || bundle.Sources == nil && local != 0 {
		return nil, 0, fmt.Errorf("stuntgres: invalid virtual query source")
	}
	source := QuerySourceAt(bundle, local)
	for source.Input != nil {
		source = source.Input
	}
	physical, index, err := source.queryMember(c.QueryRow.Occurrences, c.QueryRow.Provenance)
	if err != nil {
		return nil, 0, err
	}
	if index != AbsentQueryIndex && bundle.Locks != nil && physical >= 0 && physical < len(bundle.Locks.Leaves) {
		source = bundle.Locks.Leaves[physical].Source
	}
	return source, index, nil
}

// FillWholeRowExtras reads only members missing from a checked row's frozen
// scalar layout. The occurrence and its row index come from the owning query
// frame, never from another scan, name resolution or a live catalog lookup.
func (c *Context) FillWholeRowExtras(frame uint32, occurrence int, shape *sqltype.Descriptor, values []sqltype.Value) error {
	row, err := returningRowContext(c, 1, frame)
	if err != nil {
		return err
	}
	if row.Query == nil || row.Query.Source == nil || occurrence < 1 {
		return ids.ErrCatalogReplaced
	}
	bundle := row.Query.Source
	if bundle.Sources == nil && occurrence != 1 || bundle.Sources != nil && occurrence > len(bundle.Sources) {
		return ids.ErrCatalogReplaced
	}
	logical := QuerySourceAt(bundle, occurrence-1)
	if logical == nil {
		return ids.ErrCatalogReplaced
	}
	for logical.Input != nil {
		logical = logical.Input
	}
	read := row.Catalog
	if logical.View != nil {
		read = logical.View.Catalog()
	}
	if read.State() == nil || logical.Ref.Domain() != read.Domain() || logical.Ref.Epoch != read.Epoch() {
		return ids.ErrCatalogReplaced
	}
	relation, ok := read.Relation(logical.Ref.Address)
	if !ok || relation.RowType != shape.ID() {
		return ids.ErrCatalogReplaced
	}
	physical, index := logical, 0
	var tuple []sqltype.Value
	if lineage := logical.Lineage; lineage != nil {
		index = lineage.CurrentIndex
		tuple = lineage.recheckRow
		if tuple == nil && index >= 0 && index < logical.Count() {
			tuple = wholeRowCapturedTuple(logical, index)
		}
	} else {
		physical, index, err = row.queryOperandSource(occurrence - 1)
		if err != nil {
			return err
		}
		if physical == nil || index < 0 || index >= physical.Count() {
			return ids.ErrCatalogReplaced
		}
		if row.QueryRow.CurrentRows != nil {
			if physical.Identity.Occurrence < 0 || physical.Identity.Occurrence >= len(row.QueryRow.CurrentRows) {
				return ids.ErrCatalogReplaced
			}
			tuple = row.QueryRow.CurrentRows[physical.Identity.Occurrence]
		} else if len(row.QueryRow.ProjectedVersions) != 0 {
			for slot, identity := range row.QueryRow.Occurrences {
				if identity == physical.Identity.Occurrence && slot < len(row.QueryRow.ProjectedVersions) {
					tuple = row.QueryRow.ProjectedVersions[slot].Values
					break
				}
			}
			if logical == physical && logical.Inheritance.Segments != nil && tuple != nil {
				segment, _ := logical.inheritanceSegment(index)
				tuple = segment.MapValues(tuple)
			}
			if tuple == nil {
				return ids.ErrCatalogReplaced
			}
		} else {
			tuple = wholeRowCapturedTuple(physical, index)
		}
		if logical != physical && logical.Inheritance.Segments != nil && tuple != nil {
			for i := range logical.Inheritance.Segments {
				segment := &logical.Inheritance.Segments[i]
				if segment.Prefix == physical {
					tuple = segment.MapValues(tuple)
					break
				}
			}
		}
	}
	if len(tuple) != len(relation.Attributes) || len(values) != shape.CompositeLen() || len(values) != len(tuple) {
		return ids.ErrCatalogReplaced
	}
	for i, value := range values {
		if value.Type() != nil {
			continue
		}
		member := shape.CompositeMember(i)
		if relation.Attributes[i] != member.Attribute || relation.Columns[i].Usage != member.Usage {
			return ids.ErrCatalogReplaced
		}
		value = tuple[i]
		if generated, ok := relation.ColumnMeta.Generations[member.Attribute]; ok && generated.Kind == catalog.GenerationVirtual {
			local := *row
			local.Context, local.Scope, local.Frame, local.Row = c.Context, 1, 1, tuple
			local.Physical.Table = physical.PhysicalRef(index)
			SelectVirtualGenerationRecipe(&local, relation, generated)
			value, err = generated.Planned.Eval(&local)
			if err != nil {
				return err
			}
		}
		if !value.ValidResult(member.Usage) {
			return ids.ErrCatalogReplaced
		}
		values[i] = value
	}
	return nil
}

func wholeRowCapturedTuple(source *Source, index int) []sqltype.Value {
	switch source.Kind {
	case sourceHeap:
		return source.VersionAt(source.RawIndex(index)).Values
	case SourceInheritance:
		segment, child := source.inheritanceSegment(index)
		return segment.MapValues(wholeRowCapturedTuple(segment.Prefix, child))
	default:
		return source.Row(index)
	}
}

// A logical hierarchy source has alternative physical members. Absence is the
// absence of every member, not the first sibling or the visible tuple's cells.
func (source *Source) queryMember(occurrences, provenance []int) (int, int, error) {
	found, physical := false, source.Identity.Occurrence
	for i, occurrence := range occurrences {
		member := occurrence == source.Identity.Occurrence
		if source.Identity.Occurrences != nil {
			member = false
			for _, candidate := range source.Identity.Occurrences {
				if occurrence == candidate {
					member = true
					break
				}
			}
		}
		if !member {
			continue
		}
		found, physical = true, occurrence
		if provenance[i] != AbsentQueryIndex {
			return occurrence, provenance[i], nil
		}
	}
	if found {
		return physical, AbsentQueryIndex, nil
	}
	return 0, 0, fmt.Errorf("stuntgres: missing virtual query occurrence")
}
