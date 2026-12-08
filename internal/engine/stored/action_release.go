package stored

import (
	"fmt"

	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func (a RuleAction) releaseQuery() *sqltype.NodeTreePayload {
	if a.binding.ReleaseTree != nil {
		return a.binding.ReleaseTree
	}
	// A mutation's executable input is not the analyzed command.
	if _, selectAction := a.syntax.(*parser.Select); selectAction && a.binding.Query != nil {
		return a.binding.Query.ReleaseTree
	}
	return nil
}

func releaseActionList(actions []RuleAction) (*sqltype.NodeTreePayload, error) {
	roots := make([]*sqltype.NodeTreePayload, len(actions))
	for i, action := range actions {
		roots[i] = action.releaseQuery()
		if roots[i] == nil {
			return nil, fmt.Errorf("stuntgres: missing analyzed action Query %d", i+1)
		}
	}
	return sqltype.NewNodeTreeList(roots...)
}

// SealRuleNodeTree retains the analyzed command list before installing a rule.
// For DO NOTHING, nothing is the command frozen from the rule's pseudo namespace.
func SealRuleNodeTree(parts *RuleParts, nothing *sqltype.NodeTreePayload) error {
	if parts.Condition != nil && plan.ExpressionNodeTree(parts.Condition) == nil {
		return fmt.Errorf("stuntgres: missing analyzed rule qualification")
	}
	var root *sqltype.NodeTreePayload
	var err error
	if len(parts.Actions) == 0 {
		if nothing == nil {
			return fmt.Errorf("stuntgres: missing analyzed DO NOTHING Query")
		}
		root, err = sqltype.NewNodeTreeList(nothing)
	} else {
		root, err = releaseActionList(parts.Actions)
	}
	if err != nil {
		return err
	}
	parts.ReleaseTree = root
	return nil
}

// NewStandardRoutineProgram installs the release body of a genuine checked
// declaration. BEGIN ATOMIC wraps the Query list in a one-element outer list;
// bare RETURN owns its Query directly, even for a one-command program.
func NewStandardRoutineProgram(actions []RuleAction, standardReturn bool) (*RoutineProgram, error) {
	var root *sqltype.NodeTreePayload
	if standardReturn {
		if len(actions) != 1 {
			return nil, fmt.Errorf("stuntgres: invalid checked RETURN action count")
		}
		statement, ok := actions[0].syntax.(*parser.Select)
		if !ok || !statement.RoutineReturn {
			return nil, fmt.Errorf("stuntgres: missing checked RETURN syntax")
		}
		root = actions[0].releaseQuery()
		if root == nil {
			return nil, fmt.Errorf("stuntgres: missing analyzed RETURN Query")
		}
	} else {
		inner, err := releaseActionList(actions)
		if err != nil {
			return nil, err
		}
		root, err = sqltype.NewNodeTreeList(inner)
		if err != nil {
			return nil, err
		}
	}
	p := NewRoutineProgram(actions)
	p.releaseTree, p.standardReturn = root, standardReturn
	return p, nil
}
