package dml

import (
	"context"
	"sort"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// PostgresForeignWrite is built once from the finalized physical expression
// and row layout. None of its facts depend on a proposed or returned row.
type PostgresForeignWrite struct {
	Spec            catalog.PostgresFDWModifySpec
	ScanSlots       []int
	generationSlots []int
	needsLocalFrame bool
}

const (
	postgresScan uint8 = 1 << iota
	postgresReturn
	postgresAssigned
	postgresWrite
)

func PlanPostgresForeignWrite(b *analyze.Binding, operation catalog.ForeignModifyOperation) PostgresForeignWrite {
	facts, returnCTID, needsLocalFrame := collectPostgresWriteDemand(b, operation)
	return finalizePostgresForeignWrite(b.Relation, b.Ref, b, operation, facts, returnCTID, needsLocalFrame)
}

// PlanPostgresForeignChildWrite projects parent demand facts onto an inherited
// foreign descendant with its own column layout, triggers and generated columns.
func PlanPostgresForeignChildWrite(b *analyze.Binding, childRef ids.ObjectRef, child *catalog.Relation, layout []int, operation catalog.ForeignModifyOperation) PostgresForeignWrite {
	parentFacts, returnCTID, needsLocalFrame := collectPostgresWriteDemand(b, operation)
	childFacts := make([]uint8, len(child.Attributes))
	for parentSlot, demand := range parentFacts {
		childSlot := parentSlot
		if layout != nil {
			childSlot = layout[parentSlot]
		}
		if childSlot >= 0 && childSlot < len(childFacts) {
			childFacts[childSlot] |= demand
		}
	}
	return finalizePostgresForeignWrite(child, childRef, b, operation, childFacts, returnCTID, needsLocalFrame)
}

func collectPostgresWriteDemand(b *analyze.Binding, operation catalog.ForeignModifyOperation) ([]uint8, bool, bool) {
	d := b.Relation
	facts := make([]uint8, len(d.Attributes))
	uses := postgresWriteDemand{target: b.Ref, relation: d, operation: operation, facts: facts}
	if b.Update != nil {
		uses.walk(b.Update.Predicate, postgresScan)
		for i, slot := range b.Targets {
			facts[slot] |= postgresAssigned | postgresWrite
			uses.walk(b.Update.Assignments[i], postgresScan)
			if len(b.Update.ArrayTargets) != 0 && b.Update.ArrayTargets[i] != nil {
				uses.add(slot, postgresScan)
				for path := b.Update.ArrayTargets[i]; path != nil; path = path.Next {
					for _, subscript := range path.Node.Subscripts {
						uses.walk(subscript.Lower, postgresScan)
						uses.walk(subscript.Upper, postgresScan)
					}
				}
			}
		}
	} else if operation == catalog.ForeignDelete {
		uses.walk(b.Predicate, postgresScan)
	}
	if b.Returning != nil {
		uses.old = postgresReturn
		if operation == catalog.ForeignUpdate {
			uses.old |= postgresScan
		} else if operation == catalog.ForeignInsert {
			uses.old = 0
		}
		for _, expression := range b.Returning.Expressions {
			uses.walk(expression, postgresReturn)
		}
	}
	if b.ViewWrite != nil {
		for _, group := range view.ViewWriteOf(b.ViewWrite).Checks() {
			for _, predicate := range group.Predicates {
				uses.walk(predicate, postgresReturn)
			}
		}
	}
	return facts, uses.returnCTID, uses.needsLocalFrame
}

func finalizePostgresForeignWrite(d *catalog.Relation, ref ids.ObjectRef, b *analyze.Binding, operation catalog.ForeignModifyOperation, facts []uint8, returnCTID, needsLocalFrame bool) PostgresForeignWrite {
	uses := postgresWriteDemand{target: ref, relation: d, operation: operation, facts: facts, returnCTID: returnCTID, needsLocalFrame: needsLocalFrame}
	out := PostgresForeignWrite{Spec: catalog.PostgresFDWModifySpec{
		Operation:    operation,
		DoNothing:    b.Insert.Conflict != nil,
		HasReturning: b.Returning != nil,
		ReturnCTID:   returnCTID,
	}}
	event := stored.TriggerInsert
	switch operation {
	case catalog.ForeignUpdate:
		event = stored.TriggerUpdate
	case catalog.ForeignDelete:
		event = stored.TriggerDelete
	}
	before := HasRowTriggers(d, event, stored.TriggerBefore)
	after := HasRowTriggers(d, event, stored.TriggerAfter)
	out.Spec.RowByRow = before || after || out.Spec.HasReturning
	if b.ViewWrite != nil && len(view.ViewWriteOf(b.ViewWrite).Checks()) != 0 {
		out.Spec.RowByRow = true
	}
	if operation == catalog.ForeignUpdate {
		// Only an explicit SET attribute can select a dependent generated
		// attribute. BEFORE ROW UPDATE invalidates that dependency shortcut.
		hasStored := false
		for _, generation := range d.ColumnMeta.Generations {
			hasStored = hasStored || generation.Kind == catalog.GenerationStored
		}
		if hasStored {
			out.generationSlots = make([]int, 0, len(d.ColumnMeta.Generations))
			for slot, attribute := range d.Attributes {
				generation, ok := d.ColumnMeta.Generations[attribute]
				if !ok {
					continue
				}
				selected := before || facts[slot]&postgresAssigned != 0
				if !selected {
					uses.generationInputs(generation, func(dependency int) {
						selected = selected || facts[dependency]&postgresAssigned != 0
					})
				}
				if !selected {
					continue
				}
				facts[slot] |= postgresWrite
				if generation.Kind == catalog.GenerationStored {
					out.generationSlots = append(out.generationSlots, slot)
					uses.generationInputs(generation, func(dependency int) {
						if facts[dependency]&postgresAssigned == 0 {
							uses.add(dependency, postgresScan)
						}
					})
				}
			}
		}
	}
	out.ScanSlots = []int{} // nil means all columns in a generic request.
	for slot, attribute := range d.Attributes {
		if attribute <= 0 {
			continue
		}
		column := catalog.PostgresFDWModifyColumn{Attribute: attribute, Slot: slot}
		if operation == catalog.ForeignInsert || operation == catalog.ForeignUpdate && (before || facts[slot]&postgresWrite != 0) {
			write := column
			_, write.Default = d.ColumnMeta.Generations[attribute]
			out.Spec.WriteColumns = append(out.Spec.WriteColumns, write)
		}
		virtual := d.ColumnMeta.Generations[attribute].Kind == catalog.GenerationVirtual
		if !virtual && (after || facts[slot]&postgresReturn != 0) {
			out.Spec.ReturnColumns = append(out.Spec.ReturnColumns, column)
		}
		if !virtual && operation != catalog.ForeignInsert && (before || operation == catalog.ForeignUpdate && after || facts[slot]&postgresScan != 0) {
			out.ScanSlots = append(out.ScanSlots, slot)
		}
	}
	out.needsLocalFrame = len(out.Spec.ReturnColumns) == 0 && (after || uses.needsLocalFrame)
	return out
}

// ConstantFalsePredicate reports whether a mutation WHERE predicate is proven
// false or NULL at planning time, so no target rows can ever qualify.
func ConstantFalsePredicate(e expr.Expr) bool {
	if e == nil {
		return false
	}
	switch n := e.(type) {
	case plan.LiteralExpr:
		if n.Value.IsNull() {
			return true
		}
		v, err := n.Value.Boolean()
		return err == nil && !v
	case plan.CoercionExpr:
		if n.Usage.Type != nil && n.Usage.Type.ID() == sqltype.Bool && n.Child != nil {
			if lit, ok := n.Child.(plan.LiteralExpr); ok && lit.Value.IsNull() {
				return true
			}
		}
		return false
	case plan.LogicalExpr:
		switch n.Op {
		case parser.LogicalAnd:
			return ConstantFalsePredicate(n.Left) || ConstantFalsePredicate(n.Right)
		case parser.LogicalOr:
			return ConstantFalsePredicate(n.Left) && ConstantFalsePredicate(n.Right)
		case parser.LogicalNot:
			if lit, ok := n.Left.(plan.LiteralExpr); ok {
				if lit.Value.IsNull() {
					return true
				}
				v, err := lit.Value.Boolean()
				return err == nil && v
			}
		}
	}
	return false
}

func foreignMutationPredicate(b *analyze.Binding, operation catalog.ForeignModifyOperation) expr.Expr {
	if operation == catalog.ForeignUpdate && b.Update != nil {
		return b.Update.Predicate
	}
	if operation == catalog.ForeignDelete {
		return b.Predicate
	}
	return nil
}

// ForeignMutationPruned reports whether a stock foreign UPDATE or DELETE has a
// planner-proven empty target and should not execute any remote command.
func ForeignMutationPruned(b *analyze.Binding, operation catalog.ForeignModifyOperation) bool {
	if (operation != catalog.ForeignUpdate && operation != catalog.ForeignDelete) || b.CurrentOf != "" {
		return false
	}
	return ConstantFalsePredicate(foreignMutationPredicate(b, operation))
}

// PlanPostgresDirectModify is the effect-free eligibility check shared by
// execution and EXPLAIN for direct stock UPDATE and DELETE without a scan.
func PlanPostgresDirectModify(ctx context.Context, b *analyze.Binding, hasInherited, hasRLS bool, spec *catalog.PostgresFDWModifySpec, input exec.ForeignPlanningInput) *catalog.PostgresFDWDirectModify {
	d := b.Relation
	if (spec.Operation != catalog.ForeignUpdate && spec.Operation != catalog.ForeignDelete) ||
		b.CurrentOf != "" || b.ViewWrite != nil || b.Returning != nil || len(b.QuerySources) != 0 ||
		b.SystemAttributeRead || b.WholeRowRead || b.Ref.Address.ObjectID == 0 ||
		b.Ref.Address != d.Address() || len(d.Columns) != len(d.Attributes) ||
		d.Security.RLSEnabled || hasRLS || hasInherited || spec.RowByRow {
		return nil
	}
	predicateExpr := foreignMutationPredicate(b, spec.Operation)
	if ConstantFalsePredicate(predicateExpr) {
		return nil
	}
	if spec.Operation == catalog.ForeignUpdate {
		u := b.Update
		if u == nil || u.From != nil || u.SourceWidth != 0 ||
			len(d.ColumnMeta.Generations) != 0 || needsTransition(d, stored.TriggerUpdate) ||
			len(u.ArrayTargets) != 0 || len(u.Groups) != 0 || u.OutputWidth != 0 ||
			len(b.Targets) == 0 || len(u.Assignments) != len(b.Targets) || len(spec.WriteColumns) != len(b.Targets) {
			return nil
		}
		for _, origin := range u.DefaultOrigins {
			if origin.Requested {
				return nil
			}
		}
	} else {
		if b.Delete.Using != nil || b.Delete.SourceWidth != 0 ||
			len(spec.WriteColumns) != 0 || needsTransition(d, stored.TriggerDelete) {
			return nil
		}
	}
	input.Frame = 1
	remaining := catalog.PostgresFDWParameterLimit
	translate := func(expression expr.Expr) (catalog.ForeignQueryExpression, bool) {
		return exec.TranslateForeignUpdateExpression(ctx, input, b.Ref, d, expression, &remaining)
	}
	var out catalog.PostgresFDWDirectModify
	if predicateExpr != nil {
		predicate, ok := translate(predicateExpr)
		if !ok || predicate.Type.TypeOID != uint32(sqltype.Bool) {
			return nil
		}
		out.Predicate = &predicate
	}
	if spec.Operation == catalog.ForeignUpdate {
		u := b.Update
		out.Assignments = make([]catalog.ForeignQueryExpression, len(b.Targets))
		for i, slot := range b.Targets {
			// Distinct bound SET targets may be written in a different order from
			// the finalized physical write layout.
			index := sort.Search(len(spec.WriteColumns), func(j int) bool { return spec.WriteColumns[j].Slot >= slot })
			if index == len(spec.WriteColumns) || spec.WriteColumns[index].Slot != slot ||
				spec.WriteColumns[index].Default || out.Assignments[index].Kind != "" || slot < 0 || slot >= len(d.Columns) {
				return nil
			}
			assignment, ok := translate(u.Assignments[i])
			destination := d.Columns[slot].Usage
			if !ok || u.Assignments[i].ResultUsage().Type != destination.Type || assignment.Type.TypeModifier != destination.Typmod {
				return nil
			}
			out.Assignments[index] = assignment
		}
	}
	return &out
}

func planPostgresDirectModify(ctx context.Context, b *analyze.Binding, command *Command, spec *catalog.PostgresFDWModifySpec, input exec.ForeignPlanningInput) *catalog.PostgresFDWDirectModify {
	hasInherited := len(command.InheritedTargets) != 0
	hasRLS := command.RLS.Old != nil || command.RLS.New != nil || command.RLS.TargetDenied
	return PlanPostgresDirectModify(ctx, b, hasInherited, hasRLS, spec, input)
}

func setForeignPhysicalTID(ctx context.Context, physical *exec.PhysicalIdentity, token string) error {
	if token == "" {
		physical.ForeignTID = false
		physical.TIDBlock, physical.TIDOffset = 0, 0
		return nil
	}
	block, offset, err := sqltype.ParseTID(ctx, token)
	if err != nil {
		return err
	}
	physical.TIDBlock, physical.TIDOffset, physical.ForeignTID = block, offset, true
	return nil
}

// A generated expression with no remote inputs still evaluates in a typed
// local frame. This is not an endpoint tuple and plain counts need no frame.
func (p *PostgresForeignWrite) localResultFrame(d *catalog.Relation) []sqltype.Value {
	if p == nil || !p.needsLocalFrame {
		return nil
	}
	row := make([]sqltype.Value, len(d.Columns))
	for i, column := range d.Columns {
		row[i] = sqltype.Null(column.Usage.Type)
	}
	return row
}

type postgresWriteDemand struct {
	target          ids.ObjectRef
	relation        *catalog.Relation
	operation       catalog.ForeignModifyOperation
	facts           []uint8
	old             uint8
	ctes            map[*plan.CTEDefinition]uint8
	returnCTID      bool
	needsLocalFrame bool
}

func (d postgresWriteDemand) generationInputs(generation catalog.ColumnGeneration, visit func(int)) {
	for _, dependency := range generation.Dependencies {
		if dependency.Address.SubID > 0 && stored.SameViewRelation(dependency, d.target) {
			if slot := d.relation.IndexForAttribute(dependency.Address.SubID); slot >= 0 {
				visit(slot)
			}
		}
	}
}

func (d *postgresWriteDemand) add(slot int, demand uint8) {
	if generation := d.relation.ColumnMeta.Generations[d.relation.Attributes[slot]]; generation.Kind == catalog.GenerationVirtual {
		// VIRTUAL is a local recipe, never an endpoint result cell.
		d.needsLocalFrame = d.needsLocalFrame || demand&postgresReturn != 0
		d.generationInputs(generation, func(input int) { d.facts[input] |= demand })
		return
	}
	d.facts[slot] |= demand
}

func (d *postgresWriteDemand) walk(expression expr.Expr, demand uint8) {
	if expression == nil || demand == 0 {
		return
	}
	switch e := expression.(type) {
	case plan.ReturningColumnExpr:
		if e.Absent {
			return
		}
		if e.Old {
			demand = d.old
		}
	case plan.ReturningWholeRowExpr:
		if e.Old && d.old == 0 {
			return
		}
	case plan.RowExpr:
		if e.ReturningNull {
			return
		}
		for i, field := range e.Fields {
			if e.FieldProjection == nil || e.FieldProjection[i].Slot >= 0 {
				d.walk(field, demand)
			}
		}
		return
	case plan.ColumnExpr:
		// A source occurrence can share the same relation OID. Its own
		// inner frame, or suffix slot in the DML frame, is not a target read.
		if e.Scope == 1 && e.Frame == 1 && e.Slot >= 0 && e.Slot < len(d.facts) &&
			stored.SameViewRelation(e.Origin, d.target) && e.Origin.Address.SubID == d.relation.Attributes[e.Slot] {
			d.add(e.Slot, demand)
		}
		return
	case plan.SystemAttributeExpr:
		if e.Absent || e.QueryOccurrence != 0 || e.Scope != 1 || e.Frame != 1 || !stored.SameViewRelation(e.Owner, d.target) {
			return
		}
		if e.SubID == -1 {
			if e.Old && d.operation == catalog.ForeignUpdate {
				// UPDATE OLD ctid is supplied by the target scan identity, not RETURNING ctid.
				return
			}
			effective := demand
			if e.Old {
				effective = d.old
			}
			if effective&postgresReturn != 0 {
				d.returnCTID = true
			}
		}
		return
	case plan.SubqueryExpr:
		if e.QueryPlan != nil && !e.CTEEdge {
			d.query(e.QueryPlan.Root, demand)
		}
	}
	plan.ExpressionChildren(expression, func(child expr.Expr) { d.walk(child, demand) })
}

func (d *postgresWriteDemand) query(node plan.Node, demand uint8) {
	if node == nil {
		return
	}
	// Like VisitExecutableQuery, but this walk can prune absent OLD/NEW
	// expressions before descending into their (possibly lowered) subqueries.
	plan.QueryExpressions(node, func(expression expr.Expr) { d.walk(expression, demand) })
	if derived, ok := node.(*plan.DerivedNode); ok && derived.Query == nil && derived.CTE != nil && derived.CTE.Query != nil {
		cte := derived.CTE
		unseen := demand &^ d.ctes[cte]
		if unseen != 0 {
			if d.ctes == nil {
				d.ctes = make(map[*plan.CTEDefinition]uint8)
			}
			d.ctes[cte] |= unseen
			d.query(cte.Query.Root, unseen)
		}
	}
	left, right := plan.QueryInputs(node)
	d.query(left, demand)
	d.query(right, demand)
}
