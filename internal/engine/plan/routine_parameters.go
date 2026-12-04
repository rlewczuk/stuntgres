package plan

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// RoutineInput maps one declared input slot to a child or a contiguous expanded
// variadic tail. Children remain in written order, followed by hidden defaults.
type RoutineInput struct {
	Start, Count int
	Expanded     bool
}

// RoutineDefaultCaptures stores only hidden formals for which an inserted
// coercion needs executable captures beyond the declaration manifest.
type RoutineDefaultCaptures struct {
	head *routineDefaultCapture
}

type routineDefaultCapture struct {
	next         *routineDefaultCapture
	dependencies []catalog.ExpressionDependency
	slot         int
}

// Add adds one formal's independently selected executable captures. It never
// borrows the collector's backing or changes a previously published projection.
func (p *RoutineDefaultCaptures) Add(slot int, declared, selected []catalog.ExpressionDependency) {
	var dependencies []catalog.ExpressionDependency
	for _, dep := range selected {
		if dep.Ref.Address.ClassID != ids.ProcedureClassID || slices.Contains(declared, dep) || slices.Contains(dependencies, dep) {
			continue
		}
		if dependencies == nil {
			dependencies = make([]catalog.ExpressionDependency, len(declared), len(declared)+1)
			copy(dependencies, declared)
		}
		dependencies = append(dependencies, dep)
	}
	if dependencies != nil {
		p.head = &routineDefaultCapture{p.head, dependencies, slot}
	}
}

// DefaultDependencies returns the immutable execution manifest for a validated
// hidden formal. Unaugmented slots continue to borrow the declaration manifest.
func (n SQLRoutineExpr) DefaultDependencies(slot int) []catalog.ExpressionDependency {
	if captured := n.DefaultCaptures.find(slot); captured != nil {
		return captured.dependencies
	}
	return n.Procedure.SQLDefaults.Dependencies()
}

func (p RoutineDefaultCaptures) find(slot int) *routineDefaultCapture {
	for capture := p.head; capture != nil; capture = capture.next {
		if capture.slot == slot {
			return capture
		}
	}
	return nil
}

func (p RoutineDefaultCaptures) equal(other RoutineDefaultCaptures) bool {
	if p == other {
		return true
	}
	n := 0
	for slot := p.head; slot != nil; slot = slot.next {
		match := other.find(slot.slot)
		if match == nil || !slices.Equal(slot.dependencies, match.dependencies) {
			return false
		}
		n++
	}
	for slot := other.head; slot != nil; slot = slot.next {
		n--
	}
	return n == 0
}

// RemapReferences reowns capture references alongside their lexical child
// references. Descriptor revisions are still paired with the old carriers
// until the separate stored descriptor-retagging pass.
func (p RoutineDefaultCaptures) RemapReferences(ref func(ids.ObjectRef) ids.ObjectRef) RoutineDefaultCaptures {
	return RoutineDefaultCaptures{head: p.head.remapReferences(ref)}
}

func (p *routineDefaultCapture) remapReferences(ref func(ids.ObjectRef) ids.ObjectRef) *routineDefaultCapture {
	if p == nil {
		return nil
	}
	next := p.next.remapReferences(ref)
	var dependencies []catalog.ExpressionDependency
	for i, old := range p.dependencies {
		if mapped := ref(old.Ref); mapped != old.Ref {
			if dependencies == nil {
				dependencies = slices.Clone(p.dependencies)
			}
			dependencies[i].Ref = mapped
		}
	}
	if next == p.next && dependencies == nil {
		return p
	}
	if dependencies == nil {
		dependencies = p.dependencies
	}
	return &routineDefaultCapture{next, dependencies, p.slot}
}

// AssembleArguments closes a selected call shape once, before publication.
// Execution and stored refresh validate this projection rather than rebuilding
// it or falling back to declaration order.
func (n SQLRoutineExpr) AssembleArguments() (SQLRoutineExpr, error) {
	n.ChildSlots = make([]int, len(n.Args))
	for i := range n.ChildSlots {
		n.ChildSlots[i] = -1
	}
	for slot, source := range n.InputMap {
		if source.Start < 0 || source.Count < 1 || source.Start > len(n.Args)-source.Count {
			return SQLRoutineExpr{}, fmt.Errorf("invalid SQL routine input source")
		}
		for i := source.Start; i < source.Start+source.Count; i++ {
			if n.ChildSlots[i] != -1 {
				return SQLRoutineExpr{}, fmt.Errorf("duplicate SQL routine child consumption")
			}
			n.ChildSlots[i] = slot
		}
	}
	if err := n.ValidateArguments(n.Args); err != nil {
		return SQLRoutineExpr{}, err
	}
	return n, nil
}

func (n SQLRoutineExpr) ValidateArguments(children []expr.Expr) error {
	definition := n.Procedure.RoutineDefinition()
	if definition == nil ||
		n.WrittenCount < 0 ||
		n.WrittenCount > len(children) ||
		len(n.InputMap) != len(definition.Inputs) ||
		len(n.ArgNames) != 0 && len(n.ArgNames) != n.WrittenCount {
		return fmt.Errorf("invalid SQL routine input assembly")
	}
	if !n.Signature.ValidFor(definition) {
		return fmt.Errorf("invalid SQL routine invocation signature")
	}
	if len(n.ChildSlots) != len(children) {
		return fmt.Errorf("invalid SQL routine child projection")
	}
	for slot, source := range n.InputMap {
		if source.Start < 0 || source.Count < 1 || source.Start > len(children)-source.Count || !source.Expanded && source.Count != 1 {
			return fmt.Errorf("invalid SQL routine input source")
		}
		usage := n.Signature.Inputs[slot]
		if source.Expanded {
			if slot != len(n.InputMap)-1 || !usage.Type.IsArray() || source.Start+source.Count > n.WrittenCount || n.Variadic {
				return fmt.Errorf("invalid SQL routine variadic source")
			}
			if len(definition.InputFormals) != len(n.InputMap) ||
				definition.Formals[definition.InputFormals[slot]].Mode != "v" {
				return fmt.Errorf("invalid SQL routine variadic formal")
			}
			usage = usage.Type.Element().Usage()
		} else if source.Start >= n.WrittenCount {
			if n.Procedure.SQLDefaults == nil {
				return fmt.Errorf("missing SQL routine default payload")
			}
			if _, ok := n.Procedure.SQLDefaults.Default(slot); !ok {
				return fmt.Errorf("missing SQL routine default source")
			}
		}
		for index := source.Start; index < source.Start+source.Count; index++ {
			if n.ChildSlots[index] != slot {
				return fmt.Errorf("duplicate SQL routine child consumption")
			}
			child := children[index]
			if child == nil {
				return fmt.Errorf("invalid SQL routine argument usage")
			}
			actual := child.ResultUsage()
			expected := usage
			if usage.Collation.ID != 0 && actual.Collation.ID != 0 && actual.Collation.Valid() {
				expected.Collation = actual.Collation
			}
			// A fixed BIT cast or column owns its width. The unmodified SQL
			// formal selects the type, but does not resize the written operand.
			if actual.Typmod != expected.Typmod && expected.Typmod == -1 &&
				actual.Type == expected.Type && expected.Type.ID() == sqltype.Bit &&
				index < n.WrittenCount && !source.Expanded &&
				definition.Kind == proc.SQLBody && definition.Invocation == proc.OrdinaryInvocation &&
				!definition.Procedure && !definition.ReturnsSet && actual.Valid() {
				expected.Typmod = actual.Typmod
			}
			if actual != expected {
				return fmt.Errorf("invalid SQL routine argument usage")
			}
		}
	}
	for capture := n.DefaultCaptures.head; capture != nil; capture = capture.next {
		slot := capture.slot
		if slot < 0 || slot >= len(n.InputMap) || n.InputMap[slot].Start < n.WrittenCount ||
			capture.next != nil && (RoutineDefaultCaptures{head: capture.next}).find(slot) != nil {
			return fmt.Errorf("invalid SQL routine default capture slot")
		}
	}
	for child := range children {
		if n.ChildSlots[child] < 0 || n.ChildSlots[child] >= len(n.InputMap) {
			return fmt.Errorf("invalid SQL routine child slot")
		}
		source := n.InputMap[n.ChildSlots[child]]
		if child < source.Start || child >= source.Start+source.Count {
			return fmt.Errorf("inconsistent SQL routine child slot")
		}
	}
	return nil
}

func (n SQLRoutineExpr) SourceAllowed() (bool, bool) {
	return true, n.Procedure.RoutineDefinition().ReturnsSet
}

func (n SQLRoutineExpr) SameSourceOccurrence(other expr.Expr) bool {
	o, ok := other.(SQLRoutineExpr)
	return ok && n.Ref == o.Ref && n.Procedure.RoutineDefinition() == o.Procedure.RoutineDefinition() && n.Usage == o.Usage && n.SameArguments(o)
}

func (n SQLRoutineExpr) OpenSource(ctx expr.Context) (expr.SourceCursor, error) {
	if n.Procedure.RoutineDefinition().ReturnsSet {
		runtime, err := nodeRuntimeOf(ctx)
		if err != nil {
			return expr.SourceCursor{}, err
		}
		return runtime.OpenSQLRoutine(n)
	}
	value, err := n.Eval(ctx)
	if err != nil {
		return expr.SourceCursor{}, err
	}
	return expr.ScalarSource(value), nil
}

func (n SQLRoutineExpr) ScalarSourceOutName() string {
	return n.Procedure.RoutineDefinition().OutputName()
}

func (n SQLRoutineExpr) SameArguments(o SQLRoutineExpr) bool {
	return n.Signature.Equal(o.Signature) &&
		n.WrittenCount == o.WrittenCount &&
		n.Variadic == o.Variadic &&
		slices.Equal(n.InputMap, o.InputMap) &&
		slices.Equal(n.ChildSlots, o.ChildSlots) &&
		n.DefaultCaptures.equal(o.DefaultCaptures) &&
		slices.EqualFunc(n.ArgNames, o.ArgNames, func(a, b parser.Identifier) bool { return a.Text == b.Text })
}
