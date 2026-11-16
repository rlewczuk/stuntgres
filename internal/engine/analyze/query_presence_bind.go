package analyze

import (
	"fmt"
	"stuntgres/internal/engine/plan"
)

// Slots belong to one bound query frame. Only namespace occurrences which may
// be null-extended get a slot; ordinary queries and proven-present rows do not.
func (level *QueryScopeState) WholeRowPresence(q *QueryQualifier, frame uint32) (int, error) {
	if !q.NullExtended {
		return 0, nil
	}
	slot := queryPresenceSlot(q.SourceRoot)
	if slot == nil {
		return 0, fmt.Errorf("stuntgres: missing whole-row source occurrence")
	}
	if *slot == 0 {
		if level.presenceFrames == nil {
			level.presenceFrames = make(map[uint32]int)
		}
		level.presenceFrames[frame]++
		*slot = level.presenceFrames[frame]
	}
	return *slot, nil
}

func queryPresenceSlot(root plan.Node) *int {
unwrap:
	for {
		switch n := root.(type) {
		case *plan.ProjectNode:
			root = n.Child
		case *plan.SortNode:
			root = n.Child
		case *plan.LimitNode:
			root = n.Child
		case *plan.FilterNode:
			root = n.Child
		default:
			break unwrap
		}
	}
	switch n := root.(type) {
	case *plan.SourceNode:
		return &n.PresenceSlot
	case *plan.NamedRelationScanNode:
		return &n.PresenceSlot
	case *plan.ValuesNode:
		return &n.PresenceSlot
	case *plan.DerivedNode:
		return &n.PresenceSlot
	case *plan.WorktableScanNode:
		return &n.PresenceSlot
	case *plan.JoinNode:
		return &n.PresenceSlot
	case *plan.FunctionFromNode:
		return &n.PresenceSlot
	default:
		return nil
	}
}
