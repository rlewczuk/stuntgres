package exec

import (
	"context"
	"fmt"
	"slices"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// View rowmarks share the existing arbitration and expanded physical occurrence
// manifest. Outer joins settle local input marks at source demand, before match
// filtering. The admitted top-level StatementScope.querySources stays unchanged.
type LockContext struct {
	Leaves  []QueryLockLeaf
	RawXmax map[ids.VersionID]uint32 // Immutable publication; frames retain prior maps.
	// Identity-only physical manifests retain transparent lineage for cursors,
	// tableoid and virtual reads without rowmark version caches or tuple locks.
	// Ordinary initialized contexts remain semantic (the zero value).
	IdentityOnly bool
}

func (c *LockContext) RowMarked() bool {
	return c != nil && !c.IdentityOnly
}

type QueryLockLeaf struct {
	Leaf    Leaf
	Source  *Source
	Mark    plan.RowMark
	Changed bool
	Absent  bool
}

// Mixed hierarchy members are alternatives for one logical source. Register
// their actual captures before lazy opening, never an additional aggregate
// target. Local-only hierarchies keep their existing physical locator path.
func CaptureQueryLockLeaves(locks *LockContext, leaf Leaf, source *Source, mark plan.RowMark) {
	mixed := false
	for _, segment := range source.Inheritance.Segments {
		mixed = mixed || segment.Prefix.Foreign != nil
	}
	if mixed {
		source.Identity.Occurrences = make([]int, len(source.Inheritance.Segments))
		for i := range source.Inheritance.Segments {
			segment := &source.Inheritance.Segments[i]
			prefix := segment.Prefix
			prefix.Authority, prefix.Host, prefix.Locks = source.Authority, source.Host, locks
			prefix.Identity.Occurrence = len(locks.Leaves)
			source.Identity.Occurrences[i] = prefix.Identity.Occurrence
			locks.Leaves = append(locks.Leaves, QueryLockLeaf{Leaf: segment.Leaf, Source: prefix, Mark: mark})
		}
		return
	}
	source.Identity.Occurrence = len(locks.Leaves)
	locks.Leaves = append(locks.Leaves, QueryLockLeaf{Leaf: leaf, Source: source, Mark: mark})
}

type QueryLockLineage struct {
	Root             plan.Node
	Inputs, Stage    *Source
	Selection        []int
	orderValues      []sqltype.Value
	CacheWidth       int
	cacheOccurrences []int
	CurrentOrder     []sqltype.Value
	CurrentIndex     int
	recheckRow       []sqltype.Value // Borrowed logical tuple of the current EPQ candidate.
	state            *State
}

func QuerySourceAt(bundle *Source, occurrence int) *Source {
	if bundle.Sources != nil {
		return bundle.Sources[occurrence]
	}
	return bundle
}

func QueryLockRecheckWidth(node plan.Node, inputs *Source) int {
	switch n := node.(type) {
	case *plan.FunctionFromNode:
		return len(n.Schema())
	case *plan.SetProjectNode:
		return 0 // Legal nonphysical inherited paths need no substitution scratch.
	case *plan.LimitNode:
		return QueryLockRecheckWidth(n.Child, inputs)
	case *plan.AggregateNode, *plan.WindowNode, *plan.DistinctNode, *plan.DistinctOnNode, *plan.SetNode, *plan.RecursiveUnionNode, *plan.WorktableScanNode:
		return 0 // Its input marks/provenance have already been consumed.
	case *plan.EvaluationNode:
		return QueryLockRecheckWidth(n.Child, inputs)
	case *plan.DerivedNode:
		if n.CTE != nil {
			return 0
		}
		return QueryLockRecheckWidth(n.Query.Root, inputs)
	case *plan.SourceNode:
		return queryLockSourceWidth(QuerySourceAt(inputs, n.Occurrence))
	case *plan.SingletonNode, *plan.ValuesNode, *plan.NamedRelationScanNode:
		return 0
	case *plan.RowLockNode:
		return QueryLockRecheckWidth(n.Child, inputs)
	case *plan.ProjectNode:
		if n.FrozenValues {
			return 0
		}
		return len(n.Schema()) + QueryLockRecheckWidth(n.Child, inputs)
	case *plan.JoinNode:
		return len(n.Schema()) + QueryLockRecheckWidth(n.Left, inputs) + QueryLockRecheckWidth(n.Right, inputs)
	case *plan.FilterNode:
		return QueryLockRecheckWidth(n.Child, inputs)
	case *plan.SortNode:
		return QueryLockRecheckWidth(n.Child, inputs)
	}
	panic("invalid marked view recheck tree")
}

func queryLockSourceWidth(source *Source) int {
	if source.Input != nil {
		return len(source.Layout) + queryLockSourceWidth(source.Input)
	}
	if source.Lineage != nil {
		return QueryLockRecheckWidth(source.Lineage.Root, source.Lineage.Inputs)
	}
	if source.Inheritance.Segments != nil && source.Identity.Occurrences != nil {
		return source.Flat.Width
	}
	return 0
}

func RecheckLockedSource(source *Source, rows [][]sqltype.Value, evaluation *Context, scratch []sqltype.Value, offset *int) ([]sqltype.Value, bool, error) {
	if source.Lineage != nil && source.Lineage.CurrentIndex == AbsentQueryIndex {
		return nil, true, nil
	}
	if source.Input != nil {
		row, ok, err := RecheckLockedSource(source.Input, rows, evaluation, scratch, offset)
		if err != nil || !ok {
			return nil, ok, err
		}
		frame := scratch[*offset : *offset+len(source.Layout)]
		*offset += len(frame)
		for i, slot := range source.Layout {
			if slot >= 0 {
				frame[i] = row[slot]
			}
		}
		return frame, true, nil
	}
	if source.Lineage != nil {
		if !changedQueryLockSource(source.Lineage.Stage, evaluation.LiveHost().QueryLocks()) {
			return source.Row(source.Lineage.CurrentIndex), true, nil
		}
		child := *evaluation
		lineage := source.Lineage
		if lineage.state != nil {
			child.Frame = lineage.state.Frame
			if child.Frame == 0 {
				child.Frame = 1
			}
			child.Outer, child.Query = lineage.state.Outer, lineage.state
			child.Parameters, child.Input, child.Output = lineage.state.Parameters, lineage.state.Input, lineage.state.Output
		}
		child.OrderValues = lineage.CurrentOrder
		frozenIndex := lineage.CurrentIndex
		if lineage.Selection != nil {
			frozenIndex = lineage.Selection[frozenIndex]
		}
		frozen := lineage.Stage.Row(frozenIndex)
		child.BindQueryIdentity(lineage.Stage, frozenIndex)
		var row []sqltype.Value
		var ok bool
		var err error
		if project, isProject := lineage.Root.(*plan.ProjectNode); isProject && !source.Barrier && !project.FrozenValues {
			row, ok, err = recheckLockedProjection(project, lineage.Inputs, rows, &child, scratch, offset, frozen, true)
		} else {
			row, ok, err = RecheckLockedQuery(lineage.Root, lineage.Inputs, rows, &child, scratch, offset, frozen)
		}
		if ok && err == nil {
			lineage.recheckRow = row
		}
		return row, ok, err
	}
	occurrence := source.Identity.Occurrence
	if source.Inheritance.Segments != nil && source.Identity.Occurrences != nil {
		var index int
		var err error
		occurrence, index, err = source.queryMember(evaluation.QueryRow.Occurrences, evaluation.QueryRow.Provenance)
		if err != nil {
			return nil, false, err
		}
		if index == AbsentQueryIndex {
			return nil, true, nil
		}
	}
	row := rows[occurrence]
	if source.Inheritance.Segments != nil && source.Identity.Occurrences != nil && row != nil {
		for i, member := range source.Identity.Occurrences {
			if member == occurrence {
				mapped := source.Inheritance.Segments[i].MapValues(row)
				frame := scratch[*offset : *offset+source.Flat.Width]
				*offset += len(frame)
				copy(frame, mapped)
				row = frame
				break
			}
		}
	}
	if source.RowSecurity.Program != nil && row != nil {
		pass, _, err := EvaluateRowSecurity(source.RowSecurity.Program, evaluation, row)
		if err != nil || !pass {
			return nil, false, err
		}
	}
	return row, true, nil
}

func RecheckLockedQuery(
	node plan.Node,
	inputs *Source,
	rows [][]sqltype.Value,
	evaluation *Context,
	scratch []sqltype.Value,
	offset *int,
	frozen []sqltype.Value,
) ([]sqltype.Value, bool, error) {
	if absentLockedQuery(node, inputs, evaluation.LiveHost().QueryLocks()) {
		return nil, true, nil
	}
	switch n := node.(type) {
	case *plan.DerivedNode:
		if n.CTE != nil {
			return frozen, true, nil
		}
		if evaluation.Query == nil || evaluation.Query.derived[n] == nil {
			return nil, false, fmt.Errorf("stuntgres: missing derived rowmark lineage")
		}
		return RecheckLockedSource(evaluation.Query.derived[n], rows, evaluation, scratch, offset)
	case *plan.ValuesNode, *plan.NamedRelationScanNode:
		return frozen, true, nil
	case *plan.FunctionFromNode:
		// PostgreSQL 18.6 keeps the function-scan tuple a row was produced
		// with; the recheck refreshes only locked rows and requalifies.
		return frozen, true, nil
	case *plan.DistinctNode, *plan.DistinctOnNode, *plan.SetNode, *plan.RecursiveUnionNode, *plan.WorktableScanNode:
		return frozen, true, nil // Its source marks were settled during materialization.
	case *plan.LimitNode:
		return RecheckLockedQuery(n.Child, inputs, rows, evaluation, scratch, offset, frozen)
	case *plan.EvaluationNode:
		row, ok, err := RecheckLockedQuery(n.Child, inputs, rows, evaluation, scratch, offset, frozen)
		if err != nil || !ok {
			return nil, ok, err
		}
		evaluation.Row = row
		for i, expr := range n.Expressions {
			value, err := expr.Eval(evaluation)
			if err != nil {
				return nil, false, err
			}
			evaluation.OrderValues[n.Base+i] = value
		}
		return row, true, nil
	case *plan.SourceNode:
		return RecheckLockedSource(QuerySourceAt(inputs, n.Occurrence), rows, evaluation, scratch, offset)
	case *plan.SingletonNode:
		return nil, true, nil
	case *plan.RowLockNode:
		return RecheckLockedQuery(n.Child, inputs, rows, evaluation, scratch, offset, frozen)
	case *plan.SortNode:
		row, ok, err := RecheckLockedQuery(n.Child, inputs, rows, evaluation, scratch, offset, frozen)
		if err != nil || !ok {
			return nil, ok, err
		}
		if err := RefreshLockedOrder(n, row, evaluation); err != nil {
			return nil, false, err
		}
		return row, true, nil
	case *plan.FilterNode:
		row, ok, err := RecheckLockedQuery(n.Child, inputs, rows, evaluation, scratch, offset, frozen)
		if err != nil || !ok {
			return nil, ok, err
		}
		evaluation.Row = row
		matches, err := NewQualification(n.Predicate).Matches(evaluation)
		return row, matches, err
	case *plan.ProjectNode:
		if n.FrozenValues {
			return frozen, true, nil
		}
		return recheckLockedProjection(n, inputs, rows, evaluation, scratch, offset, frozen, false)
	case *plan.JoinNode:
		left, ok, err := RecheckLockedQuery(n.Left, inputs, rows, evaluation, scratch, offset, frozen[:n.LeftWidth])
		if err != nil || !ok {
			return nil, ok, err
		}
		right, ok, err := RecheckLockedQuery(n.Right, inputs, rows, evaluation, scratch, offset, frozen[n.LeftWidth:n.LeftWidth+n.RightWidth])
		if err != nil || !ok {
			return nil, ok, err
		}
		frame := scratch[*offset : *offset+len(n.Schema())]
		*offset += len(frame)
		leftAbsent := absentLockedQuery(n.Left, inputs, evaluation.LiveHost().QueryLocks())
		rightAbsent := absentLockedQuery(n.Right, inputs, evaluation.LiveHost().QueryLocks())
		if leftAbsent && n.Kind != parser.JoinRight && n.Kind != parser.JoinFull || rightAbsent && n.Kind != parser.JoinLeft && n.Kind != parser.JoinFull {
			return nil, false, nil
		}
		if leftAbsent {
			for i := range n.LeftWidth {
				frame[i] = sqltype.Null(n.Schema()[i].Usage.Type)
			}
		} else {
			copy(frame, left)
		}
		if rightAbsent {
			for i := n.LeftWidth; i < n.LeftWidth+n.RightWidth; i++ {
				frame[i] = sqltype.Null(n.Schema()[i].Usage.Type)
			}
		} else {
			copy(frame[n.LeftWidth:], right)
		}
		evaluation.Row = frame
		if !leftAbsent && !rightAbsent {
			matches, err := NewQualification(n.Predicate).Matches(evaluation)
			if err != nil || !matches {
				return nil, matches, err
			}
		}
		for i, expr := range n.Merges {
			value, err := expr.Eval(evaluation)
			if err != nil {
				return nil, false, err
			}
			frame[n.LeftWidth+n.RightWidth+i] = value
		}
		return frame, true, nil
	}
	return nil, false, fmt.Errorf("stuntgres: invalid marked view recheck tree")
}

// Arbitrate the qualified physical input before projection or aggregation
// consumes its provenance. Scalar view layers defer local marks to their nearest
// owning frontier; their producers settle foreign marks before projecting.
func ArbitrateViewQuery(ctx context.Context, state *State, node plan.Node, child Stage) (Stage, error) {
	locks := state.Source.Locks
	due := make([]plan.RowMark, len(locks.Leaves))
	for _, mark := range child.Pending {
		for _, occurrence := range mark.Occurrences {
			due[occurrence] = plan.MergeQueryRowMark(due[occurrence], mark.Mark)
		}
	}
	for i, mark := range due {
		if mark.Mode != 0 {
			due[i] = plan.MergeQueryRowMark(mark, locks.Leaves[i].Mark)
		}
	}
	occurrences := AppendQueryOccurrences(nil, child.Source)
	provenance := make([]int, 0, len(occurrences))
	versions := make([]storage.RowVersion, 0, len(occurrences))
	currentRows := make([][]sqltype.Value, len(locks.Leaves))
	scratch := make([]sqltype.Value, QueryLockRecheckWidth(node, state.Source))
	evaluation := state.Evaluation(nil)
	evaluation.Context = nil
	joined := child.Source.Kind == SourceMaterialized
	source := child.Source
	if !joined {
		source = &Source{
			Anonymous: [][]sqltype.Value{},
			Kind:      SourceMaterialized,
			Identity: SourceIdentity{
				Occurrences: occurrences,
			},
			Authority: state.Source.Authority,
			Host:      state.Source.Host,
		}
		source.Presence.Slots, source.Presence.Count = child.Source.Presence.Slots, child.Source.Presence.Count
		source.Presence.Constant = child.Source.Presence.Constant
	}
	source.Identity.Occurrences = occurrences
	out := ProducingStage(&child, child.Columns)
	out.Source, out.Expressions, out.Evaluation = source, child.Expressions, child.Evaluation
	out.Pending = nil
	out.Produce = func(ctx context.Context, out *Stage) (bool, error) {
		defer func() { evaluation.Context = nil }()
		host := state.Source.LiveHost()
		if host == nil {
			return false, fmt.Errorf("stuntgres: missing row locking scope")
		}
		for {
			i, present, err := child.NextOccurrence(ctx)
			if err != nil || !present {
				return present, err
			}
			evaluation.setContext(ctx)
			index := child.Index(i)
			SetQueryLineage(child.Source, index)
			provenance = AppendQueryProvenance(provenance[:0], child.Source, index)
			evaluation.QueryRow.Occurrences, evaluation.QueryRow.Provenance = occurrences, provenance
			versions = AppendQueryVersions(versions[:0], child.Source, index, locks)
			// Load the frozen frame before mapping latest physical values. A
			// nonidentity inheritance segment reuses its capture-owned scratch;
			// loading it afterward would overwrite currentRows with old values.
			row := child.Source.Row(index)
			live, changed := true, false
			for j, occurrence := range occurrences {
				entry := locks.Leaves[occurrence]
				visible := provenance[j]
				locks.Leaves[occurrence].Absent = visible == AbsentQueryIndex
				if visible == AbsentQueryIndex {
					currentRows[occurrence] = nil
					locks.Leaves[occurrence].Changed = false
					continue
				}
				mark := due[occurrence]
				if foreign := entry.Source.Foreign; foreign != nil {
					current, present, updated, err := foreign.refetchRow(ctx, entry.Source, visible, mark, false)
					if err != nil {
						return false, err
					}
					// A nested frontier may already carry this exact owned
					// replacement. Keep multiplicities, but do not reevaluate
					// its volatile projection a second time.
					if len(current) != 0 && len(versions[j].Values) != 0 && &current[0] == &versions[j].Values[0] {
						updated = false
					}
					versions[j].Values = current
					currentRows[occurrence] = current
					locks.Leaves[occurrence].Changed = updated
					changed = changed || updated
					live = live && present
					if !live {
						break
					}
					continue
				}
				locator := entry.Source.PhysicalRow(visible, entry.Leaf, versions[j])
				if mark.Mode == 0 {
					currentRows[occurrence] = locator.Values(versions[j])
					locks.Leaves[occurrence].Changed = false
					continue
				}
				candidate := locator.Version
				acquired, err := host.AcquireQueryRow(locator.Leaf, candidate, mark)
				if err != nil {
					return false, err
				}
				if !acquired {
					live = false
					break
				}
				current, present, err := host.LatestQueryRow(locator.Leaf, candidate, locator.Hint, mark)
				if err != nil {
					return false, err
				}
				if locks.RawXmax != nil && present {
					raw, err := host.CaptureTupleXmax(locator.Leaf.Ref, []storage.RowVersion{current})
					if err != nil {
						return false, err
					}
					publishLockedXmax(locks, current.Version, raw[0])
					evaluation.QueryRow.RawXmax = locks.RawXmax
				}
				live = live && present
				changed = changed || current.Version != candidate.Version
				currentRows[occurrence] = locator.Values(current)
				versions[j] = current
				locks.Leaves[occurrence].Changed = current.Version != candidate.Version
			}
			if !live {
				continue
			}
			evaluation.setQueryPresence(child.Source, index)
			if changed {
				// Only an actual EPQ event refreshes unmarked REFERENCE
				// siblings. COPY retains its original captured tuple.
				for j, occurrence := range occurrences {
					entry := &locks.Leaves[occurrence]
					foreign := entry.Source.Foreign
					visible := provenance[j]
					if foreign == nil || visible == AbsentQueryIndex {
						continue
					}
					if foreign.captured[visible].request.RowMark.Type == catalog.ForeignRowMarkReference {
						current, present, _, err := foreign.refetchRow(ctx, entry.Source, visible, plan.RowMark{}, true)
						if err != nil {
							return false, err
						}
						if !present {
							entry.Absent, entry.Changed = true, true
							currentRows[occurrence] = nil
							continue
						}
						currentRows[occurrence] = current
						entry.Changed = true
					}
					pass, err := foreign.recheckRow(ctx, entry.Source, visible, currentRows[occurrence])
					if err != nil {
						return false, err
					}
					if !pass {
						live = false
						break
					}
				}
				if !live {
					continue
				}
				evaluation.OrderValues = child.OrderRow(i)
				offset := 0
				previousRows, previousVersions := evaluation.QueryRow.CurrentRows, evaluation.QueryRow.CurrentVersions
				evaluation.QueryRow.CurrentRows, evaluation.QueryRow.CurrentVersions = currentRows, versions
				replacement, ok, err := RecheckLockedQuery(node, state.Source, currentRows, &evaluation, scratch, &offset, row)
				evaluation.QueryRow.CurrentRows, evaluation.QueryRow.CurrentVersions = previousRows, previousVersions
				if err != nil {
					return false, err
				}
				if !ok {
					continue
				}
				row = replacement
			}
			if joined {
				if changed {
					copy(child.Source.Row(index), row)
				}
				width := len(occurrences)
				if width > 0 {
					if missing := (index+1)*width - len(source.Identity.Versions); missing > 0 {
						if source.Identity.VersionValid == nil {
							source.Identity.VersionValid = make([]bool, len(source.Identity.Versions)/width)
							for i := range source.Identity.VersionValid {
								source.Identity.VersionValid[i] = true
							}
						}
						source.Identity.VersionValid = append(source.Identity.VersionValid, make([]bool, index+1-len(source.Identity.VersionValid))...)
						source.Identity.Versions = append(source.Identity.Versions, make([]storage.RowVersion, missing)...)
					}
					copy(source.Identity.Versions[index*width:(index+1)*width], versions)
					if source.Identity.VersionValid != nil {
						source.Identity.VersionValid[index] = true
					}
				}
				out.Selection = append(out.Selection, index)
			} else {
				mapped := false
				if child.Source.Inheritance.Segments != nil {
					segment, _ := child.Source.inheritanceSegment(index)
					mapped = segment.Layout != nil
				}
				if changed || mapped || child.Source.Input != nil {
					row = append([]sqltype.Value(nil), row...)
				}
				out.Selection = append(out.Selection, len(source.Anonymous))
				source.Anonymous = append(source.Anonymous, row)
				if source.Presence.Count != 0 && len(source.Presence.Constant) == 0 {
					source.Presence.flat = append(source.Presence.flat, child.Source.PresenceRow(index)...)
				}
				source.Identity.Provenance = append(source.Identity.Provenance, provenance...)
				source.Identity.Versions = append(source.Identity.Versions, versions...)
				source.Flat.Count++
			}
			out.CacheWidth, out.OrderValues = child.CacheWidth, child.OrderValues
			if child.CacheWidth != 0 {
				out.CacheOccurrences = append(out.CacheOccurrences, child.orderOccurrence(i))
			}
			return true, ctx.Err()
		}
	}
	return out, nil
}

func QueryHasPhysicalInput(node plan.Node) bool {
	if node == nil {
		return false
	}
	if _, ok := node.(*plan.SourceNode); ok {
		return true
	}
	left, right := plan.QueryInputs(node)
	return QueryHasPhysicalInput(left) || QueryHasPhysicalInput(right)
}

// AbsentQueryIndex is an absent physical occurrence, never a real NULL-valued row.
const AbsentQueryIndex = -1

// Input adapters translate row identity exactly as they translate row cells.
func (source *Source) InputIndex(index int) int {
	if index != AbsentQueryIndex && source.Window.Indices != nil {
		return source.Window.Indices[index]
	}
	return index
}

func queryOccurrenceWidth(source *Source) int {
	if source.Input != nil {
		return queryOccurrenceWidth(source.Input)
	}
	if source.Lineage != nil {
		return queryOccurrenceWidth(source.Lineage.Stage)
	}
	if source.Kind == SourceSingleton {
		return 0
	}
	if source.Kind == SourceMaterialized || source.Identity.Occurrences != nil {
		return len(source.Identity.Occurrences)
	}
	return 1
}

func AppendQueryOccurrences(dst []int, source *Source) []int {
	if source.Input != nil {
		return AppendQueryOccurrences(dst, source.Input)
	}
	if source.Lineage != nil {
		return AppendQueryOccurrences(dst, source.Lineage.Stage)
	}
	if source.Kind == SourceSingleton {
		return dst
	}
	if source.Kind == SourceMaterialized || source.Identity.Occurrences != nil {
		return append(dst, source.Identity.Occurrences...)
	}
	return append(dst, source.Identity.Occurrence)
}

func AppendQueryProvenance(dst []int, source *Source, index int) []int {
	if index == AbsentQueryIndex {
		SetQueryLineage(source, index)
		for range queryOccurrenceWidth(source) {
			dst = append(dst, AbsentQueryIndex)
		}
		return dst
	}
	if source.Input != nil {
		return AppendQueryProvenance(dst, source.Input, source.InputIndex(index))
	}
	if source.Lineage != nil {
		lineage := source.Lineage
		lineage.CurrentIndex = index
		if lineage.CacheWidth != 0 {
			occurrence := index
			if lineage.cacheOccurrences != nil {
				occurrence = lineage.cacheOccurrences[index]
			}
			lineage.CurrentOrder = lineage.orderValues[occurrence*lineage.CacheWidth : (occurrence+1)*lineage.CacheWidth]
		}
		if source.Lineage.Selection != nil {
			index = source.Lineage.Selection[index]
		}
		return AppendQueryProvenance(dst, source.Lineage.Stage, index)
	}
	if source.Kind == SourceSingleton {
		return dst
	}
	if source.Kind == SourceMaterialized {
		width := len(source.Identity.Occurrences)
		return append(dst, source.Identity.Provenance[index*width:(index+1)*width]...)
	}
	return append(dst, index)
}

func openRowLockNode(ctx context.Context, state *State, n *plan.RowLockNode) (Stage, error) {
	if state.Source.LiveHost() == nil {
		return Stage{}, fmt.Errorf("stuntgres: missing row locking scope")
	}
	previous := state.Locking
	state.Locking = true
	child, err := OpenNode(ctx, state, n.Child)
	state.Locking = previous
	if err != nil {
		return Stage{}, err
	}
	if !QueryHasPhysicalInput(n.Child) {
		return child, nil
	}
	if state.Source.Locks != nil {
		child.Pending = AppendPendingRowMarks(child.Pending, n.Marks, state.Source)
	}
	return child, nil
}

func IsPGSequencesRelation(relation *catalog.Relation) bool {
	return relation.RelationKind == catalog.CatalogRelation && relation.Address().ObjectID == 12048
}

// IsDataTypePrivilegesRelation identifies the expanded datatype-usage view.
func IsDataTypePrivilegesRelation(relation *catalog.Relation) bool {
	return relation.RelationKind == catalog.CatalogRelation && relation.Address().ObjectID == 16201
}

// PrivilegeQueryRowMark preserves datatype-view UPDATE admission even though
// there is no physical tuple to lock. pg_sequences keeps its existing rule.
func PrivilegeQueryRowMark(relation *catalog.Relation, mark plan.RowMark) plan.RowMark {
	if IsPGSequencesRelation(relation) {
		return plan.RowMark{}
	}
	return mark
}

// SQL marks remain intact for binding, admission and clause diagnostics.
// Expanded metadata views have no represented physical tuple to mark.
// pg_sequences' admitted-row helper locks remain a separate obligation.
func EffectiveQueryRowMark(relation *catalog.Relation, mark plan.RowMark) plan.RowMark {
	if IsPGSequencesRelation(relation) || IsDataTypePrivilegesRelation(relation) {
		return plan.RowMark{}
	}
	return mark
}

// Resolve the physical expansion once at each existing demand frontier. The
// candidate loop only consults this immutable manifest.
func AppendPendingRowMarks(dst []queryPendingMark, marks []plan.RowMark, inputs *Source) []queryPendingMark {
	for i, mark := range marks {
		if mark.Mode == 0 {
			continue
		}
		source := QuerySourceAt(inputs, i)
		occurrences := AppendQueryOccurrences(nil, source)
		// Expansion must apply the same effective decision as source capture:
		// a stored/derived/join boundary must not resurrect an SQL-only mark.
		physical := occurrences[:0]
		for _, occurrence := range occurrences {
			if EffectiveQueryRowMark(inputs.Locks.Leaves[occurrence].Leaf.Relation, mark).Mode != 0 {
				physical = append(physical, occurrence)
			}
		}
		occurrences = physical
		if len(occurrences) != 0 {
			dst = append(dst, queryPendingMark{Occurrences: occurrences, Mark: mark})
		}
	}
	return dst
}

// recheckLockedProjection re-projects a replacement row. Outputs of a flattened
// subquery stay with the enclosing recheck, whose qualification may reject the
// row before it reads them.
func recheckLockedProjection(
	n *plan.ProjectNode,
	inputs *Source,
	rows [][]sqltype.Value,
	evaluation *Context,
	scratch []sqltype.Value,
	offset *int,
	frozen []sqltype.Value,
	flattened bool,
) ([]sqltype.Value, bool, error) {
	row, ok, err := RecheckLockedQuery(n.Child, inputs, rows, evaluation, scratch, offset, frozen)
	if err != nil || !ok {
		return nil, ok, err
	}
	frame := scratch[*offset : *offset+len(n.Schema())]
	*offset += len(frame)
	evaluation.Row = row
	var input deferredInput
	if flattened && evaluation.Query != nil {
		stage := Stage{Expressions: n.Expressions, Evaluation: *evaluation}
		if deferred := newDeferredProjection(evaluation.Query, false, n, n, &stage, nil); deferred != nil {
			input = deferred.admit(&Source{Kind: SourceMaterialized}, slices.Clone(row)) // Recheck scratch is reused.
		}
	}
	for i, expr := range n.Expressions {
		if value, ok := input.cell(i); ok {
			frame[i] = value
			continue
		}
		value, err := expr.Eval(evaluation)
		if err != nil {
			return nil, false, err
		}
		frame[i] = value
	}
	return frame, true, nil
}
