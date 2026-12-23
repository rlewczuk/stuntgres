package exec

import (
	"errors"
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func (c *Context) EvalSystemAttribute(n plan.SystemAttributeExpr) (sqltype.Value, error) {
	if err := EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	name := catalog.SystemAttributeName(n.SubID)
	_, typeID := catalog.SystemAttribute(name)
	if name == "" || n.Usage.Type == nil || n.Usage.Type.ID() != typeID {
		return sqltype.Value{}, fmt.Errorf("stuntgres: invalid system attribute identity")
	}
	if n.Scope == 0 && n.Frame == 0 && n.QueryOccurrence == 0 {
		if n.SubID != -6 || c.Scope != 1 || c.Frame != 1 || n.Owner.Address.ObjectID == 0 {
			return sqltype.Value{}, fmt.Errorf("stuntgres: invalid generated tableoid frame")
		}
		owner := n.Owner
		if c.Physical.Table != (ids.ObjectRef{}) {
			owner = c.Physical.Table
		}
		return sqltype.OIDValue(n.Usage.Type, uint32(owner.Address.ObjectID))
	}
	if n.Scope != 1 ||
		n.Frame == 0 ||
		n.QueryOccurrence < 0 ||
		n.Owner.Address.ClassID != ids.RelationClassID ||
		n.Owner.Address.ObjectID == 0 ||
		n.Owner.Address.SubID != 0 ||
		n.Owner.Domain() == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: invalid system attribute coordinates")
	}
	for c != nil && (c.Scope != n.Scope || c.Frame != n.Frame) {
		c = c.Outer
	}
	if c == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing system attribute frame")
	}
	ref, version := c.Physical.Table, c.Physical.Version
	foreignTID, tidBlock, tidOffset := c.Physical.ForeignTID, c.Physical.TIDBlock, c.Physical.TIDOffset
	var rawXmax uint32
	rawValid := false
	computed := false // The row has no heap version, so nothing deleted it.
	if n.QueryOccurrence == 0 {
		rawXmax, rawValid = c.Physical.Xmax, c.Physical.XmaxValid
		if n.Old {
			rawXmax, rawValid = c.OldPhysical.Xmax, c.OldPhysical.XmaxValid
		}
	}
	if n.QueryOccurrence != 0 {
		foreignTID = false
		absent, err := c.queryOperandAbsent(n.QueryOccurrence - 1)
		if err != nil {
			return sqltype.Value{}, err
		}
		if absent {
			return sqltype.Null(n.Usage.Type), nil
		}
		source, index, err := c.queryOperandSource(n.QueryOccurrence - 1)
		if err != nil {
			return sqltype.Value{}, err
		}
		if source == nil || index < 0 || index >= source.Count() {
			return sqltype.Value{}, fmt.Errorf("stuntgres: invalid system attribute row")
		}
		ref = source.PhysicalRef(index)
		if row, ok := source.computedVersion(index); ok {
			version, computed = row, true
		} else if n.SubID != -6 {
			version = source.VersionAt(source.RawIndex(index))
			projected := c.QueryRow.CurrentVersions
			if projected == nil {
				projected = c.QueryRow.ProjectedVersions
			}
			if projected != nil {
				found := false
				for i, occurrence := range c.QueryRow.Occurrences {
					if occurrence == source.Identity.Occurrence && i < len(projected) {
						version, found = projected[i], true
						break
					}
				}
				if !found {
					return sqltype.Value{}, fmt.Errorf("stuntgres: missing system attribute recheck version")
				}
			}
		}
	} else {
		if n.Absent || n.Merge && mergeReturningAbsent(c, n.Side) {
			return sqltype.Null(n.Usage.Type), nil
		}
		if n.Old {
			ref, version = c.OldPhysical.Table, c.OldPhysical.Version
			foreignTID, tidBlock, tidOffset = c.OldPhysical.ForeignTID, c.OldPhysical.TIDBlock, c.OldPhysical.TIDOffset
		}
	}
	if ref.Address.ClassID != ids.RelationClassID || ref.Address.ObjectID == 0 || ref.Domain() != n.Owner.Domain() {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing system attribute physical identity")
	}
	if n.SubID == -1 && foreignTID {
		return sqltype.TIDValue(n.Usage.Type, tidBlock, tidOffset)
	}
	if n.SubID == -1 && computed && version.Version == 0 {
		return sqltype.Value{}, sqlstate.New("0A000", `system column "ctid" of a scanned foreign table row is not supported`)
	}
	if n.SubID != -6 && !computed && version.Version == 0 {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing system attribute physical version")
	}
	switch n.SubID {
	case -6:
		return sqltype.OIDValue(n.Usage.Type, uint32(ref.Address.ObjectID))
	case -1:
		block, offset, err := storage.LogicalTID(version.Version)
		if err != nil {
			return sqltype.Value{}, err
		}
		return sqltype.TIDValue(n.Usage.Type, block, offset)
	case -2:
		return sqltype.XIDValue(n.Usage.Type, version.HeapXmin())
	case -4:
		if computed {
			return sqltype.XIDValue(n.Usage.Type, 0)
		}
		if n.QueryOccurrence != 0 {
			rawXmax, rawValid = c.QueryRow.RawXmax[version.Version]
		}
		if n.QueryOccurrence == 0 && !rawValid {
			rawXmax, rawValid = c.PhysicalRawXmax[version.Version]
		}
		if rawValid {
			return sqltype.XIDValue(n.Usage.Type, rawXmax)
		}
		return sqltype.XIDValue(n.Usage.Type, version.HeapXmax())
	}
	return sqltype.Value{}, fmt.Errorf("stuntgres: unsupported system attribute")
}

// Generation recipes own their original references, independently of an outer
// query or definer view. Selecting that provenance never changes the invoker.
func SelectVirtualGenerationRecipe(c *Context, owner *catalog.Relation, definition catalog.ColumnGeneration) {
	c.RoutineRecipe, c.RoutineGraft = true, false
	c.RoutineChecks = nil
	c.RoutineReferences = definition.Dependencies
	c.RoutineConsumer = owner
}

// Frozen projections do not freeze the queried logical relation's recipe.
// Physical child identity belongs to tableoid/provenance, not recipe selection.
// Rechecks borrow the complete latest logical tuple without rereading a source
// whose inheritance mapping scratch may still hold that same tuple.
func (c *Context) ColumnCapturedGeneration(e plan.ColumnExpr, source *Source, index int, current []sqltype.Value) (expr.Expr, []sqltype.Value, error) {
	data := source.View.Load()
	if data == nil {
		return nil, nil, fmt.Errorf("stuntgres: virtual source snapshot is released")
	}
	logical, ok := data.Catalog.Relation(source.Ref.Address)
	if !ok {
		return nil, nil, fmt.Errorf("stuntgres: missing virtual source descriptor")
	}
	definition, ok := logical.ColumnMeta.Generations[e.Origin.Address.SubID]
	if !ok || definition.Kind != catalog.GenerationVirtual || definition.Planned == nil {
		return nil, nil, fmt.Errorf("stuntgres: missing captured virtual generation")
	}
	SelectVirtualGenerationRecipe(c, logical, definition)
	if current != nil {
		if len(current) != len(logical.Columns) {
			return nil, nil, fmt.Errorf("stuntgres: invalid virtual recheck tuple")
		}
		return definition.Planned, current, nil
	}
	return definition.Planned, source.Row(index), nil
}

func (c *Context) EvalGrouping(e plan.GroupingExpr) (sqltype.Value, error) {
	if err := EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	frame := e.Frame
	if frame == 0 {
		frame = 1
	}
	for c != nil && (c.Scope != 1 || c.Frame != frame) {
		c = c.Outer
	}
	if c == nil || e.Slot < 0 || e.Slot >= len(c.Row) {
		return sqltype.Value{}, fmt.Errorf("stuntgres: invalid grouping frame")
	}
	occurrence, err := c.Row[e.Slot].Integer()
	if err != nil {
		return sqltype.Value{}, err
	}
	if occurrence < 0 || occurrence >= int64(len(e.Masks)) {
		return sqltype.Value{}, fmt.Errorf("stuntgres: invalid grouping occurrence")
	}
	return sqltype.Integer(e.Usage.Type, int64(e.Masks[occurrence]))
}

func (row QueryPhysicalRow) Deletion() visibility.DeleteCandidate {
	return visibility.DeleteCandidate{
		Ref:         row.Leaf.Ref,
		Storage:     row.Leaf.Storage,
		Row:         row.Version.Row,
		Version:     row.Version.Version,
		Base:        row.Version.Base,
		Ordinal:     row.Hint,
		Own:         row.Version.Born == 0 && !row.Version.ForcedFrozen,
		RepairStamp: row.Version.RepairStamp,
	}
}

func (c *Context) EvalMergeAction(e plan.MergeActionExpr) (sqltype.Value, error) {
	owner, err := returningRowContext(c, e.Scope, e.Frame)
	if err != nil {
		return sqltype.Value{}, err
	}
	if !owner.Merge.Returning {
		return sqltype.Value{}, errors.New("stuntgres: MERGE output action is missing")
	}
	var text string
	switch owner.Merge.Action {
	case parser.MergeInsertAction:
		text = "INSERT"
	case parser.MergeUpdateAction:
		text = "UPDATE"
	case parser.MergeDeleteAction:
		text = "DELETE"
	default:
		return sqltype.Value{}, errors.New("stuntgres: invalid MERGE output action")
	}
	return sqltype.String(e.Usage.Type, text), nil
}

func mergeReturningAbsent(c *Context, side plan.MergeReturningSide) bool {
	return side == plan.MergeOldSide && c.Merge.Action == parser.MergeInsertAction || side == plan.MergeNewSide && c.Merge.Action == parser.MergeDeleteAction
}

func (c *Context) EvalCachedOrder(e plan.CachedOrderExpr) (sqltype.Value, error) {
	if err := EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	if e.Slot < 0 || e.Slot >= len(c.OrderValues) {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing ordering output")
	}
	return c.OrderValues[e.Slot], nil
}

func returningRowContext(c *Context, scope, frame uint32) (*Context, error) {
	if err := EvaluationContext(c); err != nil {
		return nil, err
	}
	for parent := c; parent != nil; parent = parent.Outer {
		if parent.Scope == scope && parent.Frame == frame {
			return parent, nil
		}
	}
	return nil, fmt.Errorf("stuntgres: RETURNING row frame is missing")
}

func (c *Context) EvalReturningColumn(e plan.ReturningColumnExpr) (sqltype.Value, error) {
	parent, err := returningRowContext(c, e.Scope, e.Frame)
	if err != nil {
		return sqltype.Value{}, err
	}
	if e.Merge && mergeReturningAbsent(parent, e.Side) {
		return sqltype.Null(e.Usage.Type), nil
	}
	if e.Absent || !e.Merge && e.Old && parent.OldRow == nil {
		return sqltype.Null(e.Usage.Type), nil
	}
	value := expr.Expr(e.ColumnExpr)
	if e.Value != nil {
		value = e.Value
	}
	if !e.Old {
		return value.Eval(c)
	}
	old := *parent
	old.Context, old.Row = c.Context, parent.OldRow
	return value.Eval(&old)
}

func (c *Context) EvalReturningWholeRow(e plan.ReturningWholeRowExpr) (sqltype.Value, error) {
	parent, err := returningRowContext(c, e.Scope, e.Frame)
	if err != nil {
		return sqltype.Value{}, err
	}
	if e.Merge && mergeReturningAbsent(parent, e.Side) || !e.Merge && e.Old && parent.OldRow == nil {
		return sqltype.Null(e.Usage.Type), nil
	}
	fields := make([]sqltype.Value, len(e.Members))
	for i, member := range e.Members {
		fields[i], err = member.Eval(c)
		if err != nil {
			return sqltype.Value{}, err
		}
	}
	return sqltype.OwnedCompositeValue(e.Usage.Type, fields)
}

func (c *Context) subqueryArray(e plan.SubqueryExpr, state *State, stage *Stage) (sqltype.Value, error) {
	p := e.Array.Plan
	if len(stage.Schema()) != 1 {
		return sqltype.Value{}, fmt.Errorf("stuntgres: invalid array subquery width")
	}
	aggregate, err := p.Init(c.Context)
	if err != nil {
		return sqltype.Value{}, err
	}
	if err := sampleCheckpoint(c.Context); err != nil {
		return sqltype.Value{}, err
	}
	var row [1]sqltype.Value
	for {
		present, err := stage.Next(c.Context, row[:])
		if err != nil {
			return sqltype.Value{}, err
		}
		if !present {
			value, err := p.Finalize(c.Context, aggregate)
			if err != nil {
				return sqltype.Value{}, err
			}
			if value.IsNull() {
				// Zero accumulated rows: PostgreSQL constructs an empty array of
				// the element type. A NULL element row is {NULL}, not empty.
				value, err = sqltype.OwnedArrayValue(e.Usage.Type, nil, nil)
				if err != nil {
					return sqltype.Value{}, err
				}
			}
			return value, sampleCheckpoint(c.Context)
		}
		if err := p.Advance(c.Context, aggregate, row[:], c); err != nil {
			return sqltype.Value{}, err
		}
		if err := sampleCheckpoint(c.Context); err != nil {
			return sqltype.Value{}, err
		}
	}
}

func (c *Context) subqueryJSONArray(e plan.SubqueryExpr, state *State, stage *Stage) (sqltype.Value, error) {
	p := e.JSONArray
	aggregate, err := p.Plan.Init(c.Context, c.FunctionJSONOutput())
	if err != nil {
		return sqltype.Value{}, err
	}
	if err := sampleCheckpoint(c.Context); err != nil {
		return sqltype.Value{}, err
	}
	var row [1]sqltype.Value
	for {
		present, err := stage.Next(c.Context, row[:])
		if err != nil {
			return sqltype.Value{}, err
		}
		if !present {
			value, err := p.Plan.Finalize(c.Context, aggregate)
			if err != nil {
				return sqltype.Value{}, err
			}
			return value, sampleCheckpoint(c.Context)
		}
		inner := state.Evaluation(c.Context)
		inner.Frame = e.QueryPlan.Root.(*plan.ProjectNode).Frame
		inner.Row = row[:]
		value, err := p.Input.Eval(&inner)
		if err != nil {
			return sqltype.Value{}, err
		}
		if err := sampleCheckpoint(c.Context); err != nil {
			return sqltype.Value{}, err
		}
		if err = p.Plan.Advance(c.Context, aggregate, value); err != nil {
			return sqltype.Value{}, err
		}
		if err := sampleCheckpoint(c.Context); err != nil {
			return sqltype.Value{}, err
		}
	}
}

// Entries are immutable once published by Execute under Engine.mu. A candidate
// borrows the old group and copies only when a successful fold changes it.
type FoldOrigin struct {
	Expansion  expr.FoldSourceOccurrence
	Site       uint32
	Owner      ids.ObjectRef
	Attribute  int32
	Definition ids.OID
	Revision   ids.DefinitionRevision
}

type FoldInput struct {
	Usage       sqltype.Usage
	Value       sqltype.Value
	UnknownNull bool
	// Selected-operator providers contribute usage and recursively visited
	// inputs, not a literal datum. The zero FoldInput is an omitted child.
	provider bool
}

type FoldConstant struct {
	Offset     int
	Occurrence uint32
	Source     expr.FoldSourceOccurrence
	Origin     FoldOrigin
	Frame      uint32
	Provider   string
	Callable   expr.RoutineReference
	Operator   ids.ObjectRef
	Coercion   sqltype.CoercionPlan
	Inputs     []FoldInput
	Result     sqltype.Usage
	Value      sqltype.Value
}

type FoldDependency struct {
	Ref        ids.ObjectRef
	Descriptor catalog.Descriptor
	Stamp      ids.DefinitionRevision
}

type FoldCaptureCandidate struct {
	Dependencies        []FoldDependency
	DependenciesPrivate bool
	// Publish is an opaque engine-owned, operation-local validation token.
	Publish any
	Entries []FoldConstant
	Private bool
	Sealed  bool
	Fixed   bool // Accepted portal planning may borrow, never recompute a different generation.

	// Operation-local; accepted definitions retain only entries and dependencies.
	index foldEntryIndex
}

func (c *Context) EvalUpdateOutput(e plan.UpdateOutputExpr) (sqltype.Value, error) {
	if e.Index >= len(c.Update.Outputs) || !c.Update.OutputsReady {
		return sqltype.Value{}, fmt.Errorf("stuntgres: UPDATE output outside its assignment group")
	}
	return c.Update.Outputs[e.Index], nil
}

func (c *Context) EvalWindow(e *plan.WindowExpr) (sqltype.Value, error) {
	if err := EvaluationContext(c); err != nil {
		return sqltype.Value{}, err
	}
	if e.Slot < 0 || e.Slot >= len(c.Row) {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing window output")
	}
	return c.Row[e.Slot], nil
}
