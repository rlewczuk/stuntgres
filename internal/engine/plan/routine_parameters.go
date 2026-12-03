package plan

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/expr"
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
		slices.EqualFunc(n.ArgNames, o.ArgNames, func(a, b parser.Identifier) bool { return a.Text == b.Text })
}
