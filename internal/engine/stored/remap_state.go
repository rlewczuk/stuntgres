package stored

import (
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

// remapOperationState is the private per-operation state of a ViewQueryRemapper:
// memoized roots and payloads, provenance from frozen presentations and the
// operation-local maps. Fresh clears the memo maps and depth while preserving
// the policy and the remaining state.
type remapOperationState struct {
	queries             map[*plan.ProjectNode]plan.Node
	queryDepth          int // Only the outermost failure discards the operation memo.
	ctes                map[*plan.CTEDefinition]*plan.CTEDefinition
	pendingConsts       map[*sqltype.NodeTreePayload]logicalConst
	releaseMemo         map[*sqltype.NodeTreePayload]*sqltype.NodeTreePayload
	varAttributes       map[*sqltype.NodeTreePayload][2]int32
	unreadLayout        unreadViewLayout    // Private pre-retag authority for original copied slots.
	retiredRoutineReads routineRetiredReads // Retired whole-row reads during checked action remapping.
	routineRows         bool                // Live synthesized members of a checked action.
	referencesOnly      bool
	routineFormals      int // Private provenance from a frozen routine presentation.
	addressMapper       func(ids.ObjectAddress) ids.ObjectAddress
	refreshDependency   dependencyRefresh // Exact stamps only for explicit transform refresh.
}
