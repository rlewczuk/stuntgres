package view

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/sequence"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// The requested relation remains the SQL/ACL namespace. This execution-owned
// recipe selects a physical destination or logical trigger endpoint separately.
type Write struct {
	Logical      analyze.Binding
	Layers       []WriteLayer
	BaseRelation *catalog.Relation
	Ref          ids.ObjectRef
	// Instead marks a logical view endpoint, never a physical write grant.
	Instead          bool
	TriggerEvent     stored.TriggerEvent
	outputs          []expr.Expr
	Predicates       []expr.Expr
	checks           []CheckGroup
	QueryOccurrences map[viewWriteOccurrence]int
}
type WriteLayer struct {
	Relation       *catalog.Relation
	Ref            ids.ObjectRef
	Targets        []int
	UpdateTargets  []int // Source columns set by ON CONFLICT DO UPDATE.
	Source         *catalog.Relation
	SourceRef      ids.ObjectRef
	MainOccurrence int
}
type CheckGroup struct {
	Relation   *catalog.Relation
	Predicates []expr.Expr
}

func viewWriteError(d *catalog.Relation, operation, reason string) error {
	verb, hint := "update", "updating"
	if operation == "insert" {
		verb, hint = "insert into", "inserting into"
	}
	if operation == "delete" {
		verb, hint = "delete from", "deleting from"
	}
	command := "UPDATE"
	if operation == "insert" {
		command = "INSERT"
	}
	if operation == "delete" {
		command = "DELETE"
	}
	return &sqlstate.Error{
		Severity:            "ERROR",
		SeverityUnlocalized: "ERROR",
		Code:                "55000",
		Message:             fmt.Sprintf("cannot %s view %q", verb, d.Name()),
		Detail:              reason,
		Hint: fmt.Sprintf(
			"To enable %s the view, provide an INSTEAD OF %s trigger or an unconditional ON %s DO INSTEAD rule.",
			hint,
			command,
			command,
		),
	}
}
func viewComputedWriteError(d *catalog.Relation, operation string, slot int) error {
	verb := "update"
	if operation == "insert" {
		verb = "insert into"
	}
	return &sqlstate.Error{
		Severity:            "ERROR",
		SeverityUnlocalized: "ERROR",
		Code:                "0A000",
		Message:             fmt.Sprintf("cannot %s column %q of view %q", verb, d.Columns[slot].Name, d.Name()),
		Detail:              "View columns that are not columns of their base relation are not updatable.",
	}
}

func StableViewSlot(source *catalog.Relation, leaf stored.ViewLeaf, frozen int) (int, error) {
	if frozen < 0 || frozen >= len(leaf.Attributes) {
		return 0, fmt.Errorf("stuntgres: invalid view write source slot")
	}
	for i, attr := range source.Attributes {
		if attr == leaf.Attributes[frozen] {
			return i, nil
		}
	}
	return 0, ids.ErrCatalogReplaced
}

const statDatabaseConflictsOID ids.OID = 12275

func BindViewWrite(
	owner *catalog.Owner,
	view catalog.Read,
	replica bool,
	restricted settings.RestrictedRelationKinds,
	b *analyze.Binding,
	stmt parser.Statement,
	consumed ...ids.ObjectRef,
) error {
	if b.Relation == nil {
		return nil
	}
	isVirtualConflicts := b.Relation.VirtualView &&
		b.Relation.Address() == (ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: statDatabaseConflictsOID})
	if b.Relation.RelationKind != catalog.ViewRelation && !isVirtualConflicts {
		return nil
	}
	operation := ""
	switch stmt.(type) {
	case *parser.Insert:
		operation = "insert"
	case *parser.Update:
		operation = "update"
	case *parser.Delete:
		operation = "delete"
	default:
		return nil
	}
	if isVirtualConflicts {
		return bindVirtualDatabaseConflictsWrite(owner, view, b, stmt, operation)
	}
	w := &Write{Logical: *b}
	w.Logical.ViewWrite = nil
	d, ref := b.Relation, b.Ref
	targets, updateTargets := append([]int(nil), b.Targets...), conflictUpdateTargets(b)
	seen := make(map[ids.ObjectRef]bool)
	// outputs start in the logical target's canonical mutation frame.
	outputs := make([]expr.Expr, len(d.Columns))
	for i, c := range d.Columns {
		outputs[i] = plan.ColumnExpr{Info: expr.Info{Usage: c.Usage, Property: expr.Properties{RowDependent: true}}, Origin: ref, Slot: i, Scope: 1, Frame: 1}
	}
	cascaded := false
	for d.RelationKind == catalog.ViewRelation {
		match := false
		for _, rule := range stored.RulesOf(d) {
			if rule.Mode().Fires(replica) && rule.Event() == stored.RuleEvent(stmt) && (len(consumed) == 0 || consumed[0] != ref) {
				match = true
				if rule.Instead() && rule.Condition() == nil {
					w.SetChecks(nil)
				}
			}
		}
		if match {
			if len(w.Layers) == 0 {
				return nil
			}
			break
		}
		if err := stored.AdmitView(d, restricted); err != nil {
			return err
		}
		event := stored.TriggerInsert
		if operation == "update" {
			event = stored.TriggerUpdate
		} else if operation == "delete" {
			event = stored.TriggerDelete
		}
		for _, trigger := range stored.TriggersOf(d) {
			p := trigger.Parts()
			if p.Timing == stored.TriggerInstead && p.Level == stored.TriggerRow && p.Events&event != 0 {
				w.Instead = true
				w.TriggerEvent = event
				break
			}
		}
		if w.Instead {
			// Stop before collecting this endpoint's own check option, but
			// retain checks already imposed by automatic outer layers.
			break
		}
		// Rule expansion leaves this view the rows that its conditional
		// INSTEAD rules do not take.
		if len(consumed) != 0 && consumed[0] == ref && slices.ContainsFunc(stored.RulesOf(d), func(r stored.Rule) bool {
			return r.Event() == stored.RuleEvent(stmt) && r.Mode().Fires(replica) && r.Instead() && r.Condition() != nil
		}) {
			return viewWriteError(d, operation, "Views with conditional DO INSTEAD rules are not automatically updatable.")
		}
		if seen[ref] {
			return sqlstate.New("42P17", fmt.Sprintf("infinite recursion detected in rules for relation %q", d.Name()))
		}
		seen[ref] = true
		layer, reason, err := resolveUpdatableLayer(view, d, func(sourceLeaf stored.ViewLeaf) error {
			source, ok := view.Relation(sourceLeaf.Ref.Address)
			if !ok {
				return ids.ErrCatalogReplaced
			}
			isPGDatabase := source.RelationKind == catalog.CatalogRelation &&
				source.Address() == (ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: ids.DatabaseClassID})
			if source.RelationKind != catalog.TableRelation && source.RelationKind != catalog.ViewRelation && source.RelationKind != catalog.ForeignRelation && !isPGDatabase {
				return viewWriteError(d, operation, "Views that do not select from a single table or view are not automatically updatable.")
			}
			return nil
		}, true)
		if err != nil {
			return err
		}
		if reason != "" {
			return viewWriteError(d, operation, reason)
		}
		writable := false
		for _, slot := range layer.Direct {
			if slot >= 0 {
				writable = true
				break
			}
		}
		if operation != "delete" && !writable {
			return viewWriteError(d, operation, "Views that have no updatable columns are not automatically updatable.")
		}
		mapped, mappedUpdate, err := layer.mapWriteTargets(b, targets, updateTargets, operation)
		if err != nil {
			return err
		}
		w.Layers = append(w.Layers, WriteLayer{
			Relation: d, Ref: ref, Targets: mapped, UpdateTargets: mappedUpdate,
			Source: layer.Source, SourceRef: layer.SourceRef, MainOccurrence: layer.Occurrence,
		})
		project, source, leaf, use, predicates := layer.Project, layer.Source, layer.Leaf, layer.SourceRef, layer.Predicate
		var lowerStored func(expr.Expr, bool) (expr.Expr, bool, error)
		lowerStored = func(bound expr.Expr, frozenLayout bool) (expr.Expr, bool, error) {
			return stored.RewriteViewExpression(view, bound, d, func(n expr.Expr) (expr.Expr, bool, error) {
				if q, ok := n.(functions.StringVariadic); ok && exec.FoldOriginOf(q).Owner == (ids.ObjectRef{}) {
					q = q.WithOrigin(exec.FoldOrigin{Owner: ref, Definition: stored.ViewOf(d).RuleOID(), Revision: stored.ViewOf(d).DefinitionRevision()})
					q.RoutineRecipeReference = d
					var args []expr.Expr
					// A changed leaf exits the shared mapper before its children.
					// Lower nested calls and columns through that same mapper first.
					for i, arg := range q.Args {
						next, did, err := lowerStored(arg, frozenLayout)
						if err != nil {
							return nil, false, err
						}
						if did {
							if args == nil {
								args = append([]expr.Expr(nil), q.Args...)
							}
							args[i] = next
						}
					}
					if args != nil {
						q.Args = args
					}
					return q, true, nil
				}
				if !frozenLayout {
					// withGeneration just borrowed the current physical recipe.
					// Its stable slots must not be translated through the view's
					// older frozen leaf layout a second time.
					return n, false, nil
				}
				c, ok := n.(plan.ColumnExpr)
				if !ok || !stored.SameViewRelation(c.Origin, leaf.Ref) || c.Frame != project.Frame {
					return n, false, nil
				}
				slot, err := StableViewSlot(source, leaf, c.Slot)
				if err != nil {
					return nil, false, err
				}
				c.Slot = slot
				c.Origin = use
				c.Origin.Address.SubID = source.Attributes[slot]
				c.Scope = 1
				c.Frame = 1
				// Main-source expressions now consume the physical destination row,
				// not a SELECT occurrence/window. Refresh virtual recipes against
				// its live attributes; independent subquery occurrences stay intact.
				c.Virtual = nil
				c.RowStart, c.RowWidth, c.QueryOccurrence = 0, 0, 0
				c = c.WithGeneration(source, slot, 0)
				c.RoutineRecipeReference = d
				if c.Virtual != nil {
					virtual, _, err := lowerStored(c.Virtual, false)
					if err != nil {
						return nil, false, err
					}
					c.Virtual = virtual
				}
				return c, true, nil
			})
		}
		expanded := make([]expr.Expr, len(project.Expressions))
		// Lower lazily: merely visiting unused expressions cannot run conversions.
		for i, expr := range project.Expressions {
			next, _, err := lowerStored(expr, true)
			if err != nil {
				return err
			}
			expanded[i] = next
		}
		replace := func(n expr.Expr) (expr.Expr, bool, error) {
			c, ok := n.(plan.ColumnExpr)
			if !ok || !stored.SameViewRelation(c.Origin, ref) || c.Frame > 1 {
				return n, false, nil
			}
			if c.Slot < 0 || c.Slot >= len(expanded) {
				return nil, false, ids.ErrCatalogReplaced
			}
			return expanded[c.Slot], true, nil
		}
		for i, expr := range outputs {
			next, _, err := stored.RewriteViewExpression(view, expr, nil, replace)
			if err != nil {
				return err
			}
			outputs[i] = next
		}
		for i, expr := range w.Predicates {
			next, _, err := stored.RewriteViewExpression(view, expr, nil, replace)
			if err != nil {
				return err
			}
			w.Predicates[i] = next
		}
		for i := range w.checks {
			for j, expr := range w.checks[i].Predicates {
				next, _, err := stored.RewriteViewExpression(view, expr, nil, replace)
				if err != nil {
					return err
				}
				w.checks[i].Predicates[j] = next
			}
		}
		cascaded = cascaded || stored.ViewOf(d).CheckOption() == stored.CheckCascaded
		var checked []expr.Expr
		for _, expr := range predicates {
			next, _, err := lowerStored(expr, true)
			if err != nil {
				return err
			}
			w.Predicates = append(w.Predicates, next)
			if operation != "delete" && (cascaded || stored.ViewOf(d).CheckOption() != stored.CheckNone) {
				checked = append(checked, next)
			}
		}
		if len(checked) != 0 {
			w.AddCheckGroup(CheckGroup{Relation: d, Predicates: checked})
		}
		targets, updateTargets = mapped, mappedUpdate
		d = source
		ref = use
	}
	for _, rule := range stored.RulesOf(d) {
		if rule.Mode().Fires(replica) &&
			rule.Event() == stored.RuleEvent(stmt) &&
			rule.Instead() &&
			rule.Condition() == nil &&
			(len(consumed) == 0 || consumed[0] != ref) {
			w.SetChecks(nil)
			break
		}
	}
	w.BaseRelation, w.Ref, w.outputs = d, ref, outputs
	b.ViewWrite = ViewWriteSlotOf(w)
	b.Targets = targets
	return lowerViewWrite(owner, view, b, updateTargets, stmt)
}

func bindVirtualDatabaseConflictsWrite(
	owner *catalog.Owner,
	view catalog.Read,
	b *analyze.Binding,
	stmt parser.Statement,
	operation string,
) error {
	d, ref := b.Relation, b.Ref
	pgDatabaseAddr := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: ids.DatabaseClassID}
	pgDatabase, ok := view.Relation(pgDatabaseAddr)
	if !ok {
		return ids.ErrCatalogReplaced
	}
	pgDatabaseRef := owner.Domain.Ref(view.Epoch(), pgDatabaseAddr)
	direct := [...]int{0, 1, -1, -1, -1, -1, -1, -1}
	layer := updatableLayer{Relation: d, Source: pgDatabase, Direct: direct[:]}
	mapped, mappedUpdate, err := layer.mapWriteTargets(b, b.Targets, conflictUpdateTargets(b), operation)
	if err != nil {
		return err
	}
	outputs := make([]expr.Expr, len(d.Columns))
	for i := range 2 {
		col := pgDatabase.Columns[direct[i]]
		outputs[i] = plan.ColumnExpr{
			Info:   expr.Info{Usage: col.Usage, Property: expr.Properties{RowDependent: true}},
			Origin: pgDatabaseRef,
			Slot:   direct[i],
			Scope:  1,
			Frame:  1,
		}
	}
	w := &Write{
		Logical: *b,
		Layers: []WriteLayer{{
			Relation:       d,
			Ref:            ref,
			Targets:        mapped,
			UpdateTargets:  mappedUpdate,
			Source:         pgDatabase,
			SourceRef:      pgDatabaseRef,
			MainOccurrence: 0,
		}},
		BaseRelation: pgDatabase,
		Ref:          pgDatabaseRef,
		outputs:      outputs,
	}
	w.Logical.ViewWrite = nil
	b.ViewWrite = ViewWriteSlotOf(w)
	b.Targets = mapped
	return lowerViewWrite(owner, view, b, mappedUpdate, stmt)
}

// lowerViewWrite moves every expression and column number of the write from
// the logical row to the physical one. updateTargets are the physical columns
// that ON CONFLICT DO UPDATE sets.
func lowerViewWrite(owner *catalog.Owner, view catalog.Read, b *analyze.Binding, updateTargets []int, stmt parser.Statement) error {
	w := ViewWriteOf(b.ViewWrite)
	logicalWidth, physicalWidth := len(w.Logical.Relation.Columns), len(w.BaseRelation.Columns)
	// The mutation frame is the target row, followed by the proposed row of ON
	// CONFLICT DO UPDATE or by the columns of UPDATE FROM and DELETE USING.
	conflictUpdate := b.Insert.Conflict != nil && b.Insert.Conflict.Update != nil
	graft := func(root plan.Node, mapper func(expr.Expr) (expr.Expr, bool, error)) (plan.Node, error) {
		return w.GraftQuery(b, view, root, mapper)
	}
	lowerMapped := func(bound expr.Expr) (expr.Expr, bool, error) {
		return stored.RewriteViewExpression(view, bound, nil, func(n expr.Expr) (expr.Expr, bool, error) {
			switch n.(type) {
			case plan.SubqueryExpr:
				b.SubqueryDemand = true
			case plan.ExtensionPathsExpr:
				// This binding flag owns nonquery catalog/role capture in
				// executeBoundCommandAndUnlock; Binder.Consumer.CatalogSnapshot is
				// analysis-only and is not a field of binding.
				b.Prepared.RegclassConcat = true
			case functions.Binary:
				node := n.(functions.Binary)
				if !node.Plan.Immutable() {
					demand := true
					for _, arg := range node.Args {
						if exec.RandomLiteralNull(arg) {
							demand = false
							break
						}
					}
					b.VisibilitySnapshot = b.VisibilitySnapshot || demand
				}
			case expr.SnapshotDemander:
				_, catalogText, visibility := n.(expr.SnapshotDemander).SnapshotDemand(exec.RandomLiteralNull)
				b.Prepared.RegclassConcat = b.Prepared.RegclassConcat || catalogText
				b.VisibilitySnapshot = b.VisibilitySnapshot || visibility
			}
			old, absent := false, false
			var c plan.ColumnExpr
			switch x := n.(type) {
			case plan.ColumnExpr:
				c = x
			case plan.ReturningColumnExpr:
				c = x.ColumnExpr
				old, absent = x.Old, x.Absent
			default:
				return n, false, nil
			}
			// An inference element has no frame: it reads only the target row.
			main := c.Frame == 1 || c.Frame == 0 && c.Scope == 0
			if main && stored.SameViewRelation(c.Origin, w.Logical.Ref) && (c.Slot < logicalWidth || conflictUpdate) {
				slot, start := c.Slot, 0
				if slot >= logicalWidth {
					slot, start = slot-logicalWidth, physicalWidth
				}
				if slot < 0 || slot >= len(w.outputs) {
					return nil, false, ids.ErrCatalogReplaced
				}
				output := w.outputs[slot]
				if output == nil {
					op := "query"
					switch stmt.(type) {
					case *parser.Insert:
						op = "INSERT"
					case *parser.Update:
						op = "UPDATE"
					case *parser.Delete:
						op = "DELETE"
					}
					return nil, false, sqlstate.New("0A000", fmt.Sprintf("referencing computed column %q in %s on view %q is unsupported", w.Logical.Relation.Columns[slot].Name, op, w.Logical.Relation.Name()))
				}
				output, _, err := stored.RewriteViewExpression(view, output, nil, func(child expr.Expr) (expr.Expr, bool, error) {
					column, ok := child.(plan.ColumnExpr)
					if !ok || !stored.SameViewRelation(column.Origin, w.Ref) || column.Frame != 1 {
						return child, false, nil
					}
					column.Scope = c.Scope
					column.Frame = c.Frame
					return shiftColumn(column, start), true, nil
				}, graft)
				if old || absent {
					return plan.ReturningColumnExpr{ColumnExpr: c, Old: old, Absent: absent, Value: output}, true, err
				}
				return output, true, err
			}
			if c.Frame == 1 && c.Slot >= logicalWidth {
				return shiftColumn(c, physicalWidth-logicalWidth), true, nil
			}
			return n, false, nil
		}, graft)
	}
	lower := func(expr expr.Expr) (expr.Expr, error) {
		next, _, err := lowerMapped(expr)
		return next, err
	}
	// Every bound in a mixed field/array path uses the physical write frame.
	// Preserve unchanged plans and copy only the ancestry of a lowered bound.
	var lowerTarget func(*plan.ArrayAssignmentTarget) (*plan.ArrayAssignmentTarget, error)
	lowerTarget = func(target *plan.ArrayAssignmentTarget) (*plan.ArrayAssignmentTarget, error) {
		if target == nil {
			return nil, nil
		}
		node, changed, err := plan.MapSubscript(target.Node, lowerMapped)
		if err != nil {
			return nil, err
		}
		next, err := lowerTarget(target.Next)
		if err != nil {
			return nil, err
		}
		if !changed && next == target.Next {
			return target, nil
		}
		copy := *target
		copy.Node, copy.Next = node, next
		return &copy, nil
	}
	var err error
	if _, inserting := stmt.(*parser.Insert); !inserting {
		predicates := make([]expr.Expr, len(w.Predicates))
		for i, x := range w.Predicates {
			predicates[i], _, err = stored.RewriteViewExpression(view, x, nil, func(n expr.Expr) (expr.Expr, bool, error) { return n, false, nil }, graft)
			if err != nil {
				return err
			}
		}
		w.Predicates = predicates
	}
	for i := range w.checks {
		for j, x := range w.checks[i].Predicates {
			w.checks[i].Predicates[j], _, err = stored.RewriteViewExpression(view, x, nil, func(n expr.Expr) (expr.Expr, bool, error) { return n, false, nil }, graft)
			if err != nil {
				return err
			}
		}
	}
	lowerUpdate := func(update *analyze.UpdateBinding) (*analyze.UpdateBinding, error) {
		u := *update
		u.Assignments = append([]expr.Expr(nil), u.Assignments...)
		for i, x := range u.Assignments {
			u.Assignments[i], err = lower(x)
			if err != nil {
				return nil, err
			}
		}
		if len(u.ArrayTargets) != 0 {
			var replacements []*plan.ArrayAssignmentTarget
			for i, target := range u.ArrayTargets {
				next, failure := lowerTarget(target)
				if failure != nil {
					return nil, failure
				}
				if next != target {
					if replacements == nil {
						replacements = append([]*plan.ArrayAssignmentTarget(nil), u.ArrayTargets...)
					}
					replacements[i] = next
				}
			}
			if replacements != nil {
				u.ArrayTargets = replacements
			}
		}
		u.Predicate, err = lower(u.Predicate)
		return &u, err
	}
	if b.Update != nil {
		b.Update, err = lowerUpdate(b.Update)
		if err != nil {
			return err
		}
		b.Update.Predicate = ViewWritePredicate(w.Predicates, b.Update.Predicate)
	} else if _, ok := stmt.(*parser.Delete); ok {
		b.Predicate, err = lower(b.Predicate)
		if err != nil {
			return err
		}
		b.Predicate = ViewWritePredicate(w.Predicates, b.Predicate)
	}
	// Column numbers that later owners read, such as a rule action's demand on
	// the row it replaces, name columns of the new target. The view's own
	// qualification is no read of the statement: it asks neither for SELECT
	// rights nor for SELECT policies.
	b.UsedColumns, err = w.physicalReads(view, b.UsedColumns)
	if err != nil {
		return err
	}
	if b.Returning != nil {
		r := *b.Returning
		r.Reads, err = w.physicalReads(view, r.Reads)
		if err != nil {
			return err
		}
		r.Expressions = append([]expr.Expr(nil), r.Expressions...)
		for i, x := range r.Expressions {
			r.Expressions[i], err = lower(x)
			if err != nil {
				return err
			}
		}
		b.Returning = &r
	}
	if b.Insert.Conflict != nil {
		conflict := *b.Insert.Conflict
		conflict.Targets = b.Targets
		if conflict.Returning != nil {
			conflict.Returning = b.Returning
		}
		conflict.Reads, err = w.physicalReads(view, conflict.Reads)
		if err != nil {
			return err
		}
		conflict.ActionReads, err = w.physicalReads(view, conflict.ActionReads)
		if err != nil {
			return err
		}
		conflict.Keys = append([]analyze.ConflictKey(nil), conflict.Keys...)
		for i, key := range conflict.Keys {
			if key.Attribute != 0 {
				slot := -1
				for j, attr := range w.Logical.Relation.Attributes {
					if attr == key.Attribute {
						slot = j
						break
					}
				}
				if slot < 0 {
					return ids.ErrCatalogReplaced
				}
				output, ok := stored.ViewDirectColumn(w.outputs[slot])
				if ok {
					conflict.Keys[i].Attribute = w.BaseRelation.Attributes[output.Slot]
					continue
				}
				// A computed view column infers an index on its expression.
				conflict.Keys[i].Attribute, conflict.Keys[i].Expression = 0, w.outputs[slot]
			} else if key.Expression != nil {
				conflict.Keys[i].Expression, err = lower(key.Expression)
				if err != nil {
					return err
				}
			}
		}
		conflict.Predicate, err = lower(conflict.Predicate)
		if err != nil {
			return err
		}
		if conflictUpdate {
			// The view's qualification does not filter the row in conflict:
			// PostgreSQL updates a row that the view does not show.
			conflict.Update, err = lowerUpdate(conflict.Update)
			if err != nil {
				return err
			}
			conflict.UpdateTargets, conflict.Width = updateTargets, physicalWidth
			if err := viewUpdateTargetError(w.BaseRelation, updateTargets); err != nil {
				return err
			}
		}
		conflict.Sources = b.QuerySources
		b.Insert.Conflict = &conflict
	}
	if insert, ok := stmt.(*parser.Insert); ok {
		return lowerViewInsert(owner, view, b, insert)
	}
	if _, ok := stmt.(*parser.Update); ok {
		return viewUpdateTargetError(w.BaseRelation, b.Targets)
	}
	return nil
}

// physicalReads returns the columns of the write's target that the logical
// columns in reads read.
func (w *Write) physicalReads(view catalog.Read, reads []int) ([]int, error) {
	if len(reads) == 0 {
		return reads, nil
	}
	physical := make([]int, 0, len(reads))
	record := func(n expr.Expr) (expr.Expr, bool, error) {
		c, ok := n.(plan.ColumnExpr)
		if ok && c.Frame == 1 && stored.SameViewRelation(c.Origin, w.Ref) && !slices.Contains(physical, c.Slot) {
			physical = append(physical, c.Slot)
		}
		return n, false, nil
	}
	for _, slot := range reads {
		if slot < 0 || slot >= len(w.outputs) {
			return nil, ids.ErrCatalogReplaced
		}
		if _, _, err := stored.RewriteViewExpression(view, w.outputs[slot], nil, record); err != nil {
			return nil, err
		}
	}
	return physical, nil
}

// conflictUpdateTargets returns the columns that ON CONFLICT DO UPDATE sets.
func conflictUpdateTargets(b *analyze.Binding) []int {
	if b.Insert.Conflict == nil {
		return nil
	}
	return b.Insert.Conflict.UpdateTargets
}

// shiftColumn moves a column of the mutation frame, with the row window that
// its virtual recipe reads, by offset slots.
func shiftColumn(c plan.ColumnExpr, offset int) plan.ColumnExpr {
	c.Slot += offset
	if c.Virtual != nil {
		c.RowStart += offset
	}
	return c
}

// viewUpdateTargetError rejects setting a base column that accepts only its own
// DEFAULT. A DEFAULT through the view is the view column's, so it fails too.
func viewUpdateTargetError(base *catalog.Relation, targets []int) error {
	for _, slot := range targets {
		name, attr := base.Columns[slot].Name, base.Attributes[slot]
		if _, generated := base.ColumnMeta.Generations[attr]; generated {
			return analyze.GenerationWriteError(name, true)
		}
		if identity, ok := base.ColumnMeta.Identities[attr]; ok && identity.Mode == parser.IdentityAlways {
			d := sequence.IdentityInsertError(name).(*sqlstate.Error)
			d.Message = fmt.Sprintf("column %q can only be updated to DEFAULT", name)
			d.Hint = ""
			return d
		}
	}
	return nil
}

// Required view quals precede user work, innermost first, including after a row
// wait. SQL UNKNOWN is rejected by the existing updateMatches TRUE-only rule.
func ViewWritePredicate(predicates []expr.Expr, user expr.Expr) expr.Expr {
	if len(predicates) == 0 {
		return user
	}
	return plan.ViewQualificationExpr{Info: expr.InfoOf(predicates[0]), Predicates: predicates, User: user}
}
