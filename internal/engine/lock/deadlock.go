package lock

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
)

// All scratch below belongs to one blocked acquisition under manager metadata.
// Authoritative ownership remains in entries/tickets; proposals never mutate it.
type deadlockEdge struct {
	from, to      int
	request       *relationRequest
	blocker       *Ticket
	before, after int // soft edge reversal: request before its queued blocker
}
type deadlockQueue struct {
	entry    *relationEntry
	requests []*relationRequest
	ids      []int
	order    []int
	emitted  []bool
}
type deadlockConstraint struct{ before, after, from, to int }

type deadlockCycleKind uint8

const (
	deadlockNoCycle deadlockCycleKind = iota
	deadlockSoftCycle
	deadlockHardCycle
	deadlockEndpointCycle
)

// Old endpoint cycles are independent of the checking request. Limit the
// speculative work spent on them while the manager mutex is held.
const deadlockOptionalWorkLimit = 4096

type deadlockSearch struct {
	checking     *relationRequest
	root         int
	nodes        map[Participant]int
	queues       []deadlockQueue
	positions    []int
	edges        [][]deadlockEdge
	incoming     [][]int // reverse adjacency, built lazily for hard endpoint cycles
	reachesRoot  []bool
	incomingSet  bool
	visited      []bool
	parent       []deadlockEdge
	cycle        []deadlockEdge
	constraints  []deadlockConstraint
	frames       [][]deadlockEdge
	optionalWork int
}

func (m *Manager) detectDeadlock(checking *relationRequest, notify **relationRequest) {
	for {
		m.normalizeDeadlockWaits(notify)
		if checking.terminal || !m.detectDeadlockSnapshot(checking, notify) {
			return
		}
	}
}

// Reuse settle's canonical error arbitration and grant/journal ownership. Any
// removed request (including a grant) invalidates a snapshot's dependencies.
func (m *Manager) normalizeDeadlockWaits(notify **relationRequest) bool {
	changed := false
	for ref, entry := range m.entries {
		count := len(entry.pending)
		for _, r := range entry.pending {
			if !r.terminal && !m.validRequest(r) {
				terminalRequest(r, ids.ErrCatalogReplaced, notify)
			}
		}
		m.settle(entry, notify)
		m.retire(ref, entry)
		changed = changed || len(entry.pending) != count
	}
	return changed
}

// Return true only when normalization invalidated the decision and live graph
// reconstruction is required. Hypothetical search never mutates real queues.
func (m *Manager) detectDeadlockSnapshot(checking *relationRequest, notify **relationRequest) bool {
	requestCount := 0
	s := deadlockSearch{
		checking: checking, nodes: make(map[Participant]int), optionalWork: deadlockOptionalWorkLimit,
	}
	node := func(ticket *Ticket) {
		participant := ticket.participant()
		if _, ok := s.nodes[participant]; !ok {
			s.nodes[participant] = len(s.nodes)
		}
	}
	for _, entry := range m.entries {
		if len(entry.pending) == 0 {
			continue
		}
		q := deadlockQueue{entry: entry}
		for _, r := range entry.pending {
			if r.terminal || !m.validRequest(r) {
				continue
			}
			q.requests = append(q.requests, r)
			node(r.ticket)
			q.ids = append(q.ids, requestCount)
			requestCount++
		}
		// Live queues only contain exact registered tickets. Holders without waits
		// still need nodes, but have no outgoing dependencies.
		for ticket := range entry.holders {
			if m.valid(ticket) {
				node(ticket)
			}
		}
		s.queues = append(s.queues, q)
	}
	n := len(s.nodes)
	s.root = s.nodes[checking.ticket.participant()]
	s.positions = make([]int, requestCount)
	s.edges = make([][]deadlockEdge, n)
	s.visited = make([]bool, n)
	s.parent = make([]deadlockEdge, n)
	for _, q := range s.queues {
		for position, id := range q.ids {
			s.positions[id] = position
		}
	}
	s.buildEdges()
	kind := s.checkingCycle()
	if kind == deadlockNoCycle {
		return false
	}
	// Enqueue can repair queues but cannot select a victim while the check
	// is still armed. Keep a diagnostic witness only in the real queue order.
	witness := s.cycle
	canAbort := checking.deadlockAt.IsZero()
	if canAbort && kind == deadlockSoftCycle {
		witness = append([]deadlockEdge(nil), witness...)
	}
	if kind == deadlockSoftCycle && s.resolve(0, false) {
		// Contexts/deadlines advance while metadata is held; callbacks are not
		// required to win arbitration. Never install a proposal from stale waits.
		if m.normalizeDeadlockWaits(notify) {
			return true
		}
		for _, q := range s.queues {
			for i, original := range q.order {
				q.entry.pending[i] = q.requests[original]
			}
		}
		for _, q := range s.queues {
			m.settle(q.entry, notify)
		}
		return false
	}
	if !canAbort {
		return false
	}
	diagnostic := &sqlstate.Error{
		Severity:            "ERROR",
		SeverityUnlocalized: "ERROR",
		Code:                "40P01",
		Message:             "deadlock detected",
		Hint:                "See server log for query details.",
	}
	var detail strings.Builder
	for i, edge := range witness {
		if i != 0 {
			detail.WriteByte('\n')
		}
		r, blocker := edge.request, edge.blocker
		if r.ref.Kind == AdvisoryBigintResource || r.ref.Kind == AdvisoryPairResource {
			fmt.Fprintf(
				&detail,
				"Session %d waits for %s on advisory lock [%d,%d,%d]; blocked by session %d.",
				r.ticket.session.ID(),
				deadlockMode(r.mode),
				r.ref.High,
				r.ref.Low,
				r.ref.Kind,
				blocker.session.ID(),
			)
			continue
		}
		if r.ref.Kind == RoleSettingResource {
			fmt.Fprintf(
				&detail,
				"Transaction %d (session %d, epoch %d) waits for a role settings writer (database %d, role %d)",
				r.ticket.ref.ID(),
				r.ticket.session.ID(),
				r.ref.Epoch,
				r.ref.Address.ObjectID,
				r.ref.High,
			)
		} else if r.ref.Kind == defaultACLResource {
			fmt.Fprintf(
				&detail,
				"Transaction %d (session %d, epoch %d) waits for a default ACL writer (creator %d, namespace %d, class %d)",
				r.ticket.ref.ID(),
				r.ticket.session.ID(),
				r.ref.Epoch,
				r.ref.DefaultCreator(),
				r.ref.Address.ObjectID,
				r.ref.DefaultClass,
			)
		} else if r.ref.Kind == CatalogACLResource {
			fmt.Fprintf(
				&detail,
				"Transaction %d (session %d, epoch %d) waits for a catalog ACL writer (class %d, object %d)",
				r.ticket.ref.ID(),
				r.ticket.session.ID(),
				r.ref.Epoch,
				r.ref.Address.ClassID,
				r.ref.Address.ObjectID,
			)
		} else if r.ref.completion != nil {
			fmt.Fprintf(
				&detail,
				"Transaction %d (session %d, epoch %d) waits for transaction completion",
				r.ticket.ref.ID(),
				r.ticket.ref.Session().ID(),
				r.ticket.ref.Epoch(),
			)
		} else if r.ref.Name != (ids.NameKey{}) {
			fmt.Fprintf(
				&detail,
				"Transaction %d (session %d, epoch %d) waits for %s on catalog name %q (class %d, namespace %d)",
				r.ticket.ref.ID(),
				r.ticket.ref.Session().ID(),
				r.ticket.ref.Epoch(),
				deadlockMode(r.mode),
				r.ref.Name.Name,
				r.ref.Name.ClassID,
				r.ref.Name.Namespace.ObjectID,
			)
			if r.ref.Name.ClassID == ids.ProcedureClassID || r.ref.Name.ClassID == ids.OperatorClassID {
				fmt.Fprintf(&detail, " signature %q", r.ref.Name.Signature)
			}
		} else {
			kind := "relation"
			if r.ref.Address.ClassID == ids.TypeClassID {
				kind = "type"
			} else if r.ref.Address.ClassID == ids.NamespaceClassID {
				kind = "namespace"
			} else if r.ref.Address.ClassID == ids.RoleClassID {
				kind = "role"
			} else if r.ref.Address.ClassID == ids.ProcedureClassID {
				kind = "procedure"
			}
			fmt.Fprintf(
				&detail,
				"Transaction %d (session %d, epoch %d) waits for %s on %s %d (class %d, sub-ID %d, epoch %d)",
				r.ticket.ref.ID(),
				r.ticket.ref.Session().ID(),
				r.ticket.ref.Epoch(),
				deadlockMode(r.mode),
				kind,
				r.ref.Address.ObjectID,
				r.ref.Address.ClassID,
				r.ref.Address.SubID,
				r.ref.Epoch,
			)
			if r.ref.Row != 0 {
				fmt.Fprintf(&detail, " row %d", r.ref.Row)
			}
			if r.ref.key != nil {
				detail.WriteString(" unique key")
			}
			if r.ref.RoleTuple {
				detail.WriteString(" tuple claim")
			}
		}
		fmt.Fprintf(&detail, "; blocked by transaction %d (session %d, epoch %d).", blocker.ref.ID(), blocker.ref.Session().ID(), blocker.ref.Epoch())
	}
	diagnostic.Detail = detail.String()
	// Formatting is also diagnostic work during which interruption can become
	// effective. Normalize immediately before publishing the victim decision.
	if m.normalizeDeadlockWaits(notify) {
		return true
	}
	// A later queue observation can interrupt this victim after its sweep check.
	// Arbitrate at the exact terminal boundary, just as settle does before grant.
	if err := checking.timeoutWaitError(time.Now()); err != nil {
		terminalRequest(checking, err, notify)
		m.settle(checking.entry, notify)
		m.retire(checking.ref, checking.entry)
		return true
	}
	// Finish alone discards writes and releases held locks. Only the selected
	// exact pending contribution is removed here; survivors cannot see its effects.
	terminalRequest(checking, diagnostic, notify)
	if checking.statisticsCounts && checking.err == diagnostic {
		atomic.AddInt64(&checking.ticket.deadlocks, 1)
	}
	m.settle(checking.entry, notify)
	m.retire(checking.ref, checking.entry)
	return false
}

// Stable topological sorting keeps arrival order unless a cycle constraint
// requires a move. Every proposal is rebuilt from the original live snapshot.
func (s *deadlockSearch) propose() bool {
	for qi := range s.queues {
		q := &s.queues[qi]
		if q.order == nil {
			q.order = make([]int, len(q.ids))
			q.emitted = make([]bool, len(q.ids))
		}
		clear(q.emitted)
		for output := range q.order {
			chosen := -1
			for candidate, id := range q.ids {
				if q.emitted[candidate] {
					continue
				}
				ready := true
				for _, c := range s.constraints {
					if c.after == id {
						for predecessor, other := range q.ids {
							if other == c.before && !q.emitted[predecessor] {
								ready = false
								break
							}
						}
					}
					if !ready {
						break
					}
				}
				if ready {
					chosen = candidate
					break
				}
			}
			if chosen < 0 {
				return false
			}
			q.emitted[chosen] = true
			q.order[output] = chosen
			s.positions[q.ids[chosen]] = output
		}
	}
	return true
}

func (s *deadlockSearch) buildEdges() {
	s.incomingSet = false
	for i := range s.edges {
		s.edges[i] = s.edges[i][:0]
	}
	for _, q := range s.queues {
		for index, r := range q.requests {
			from := s.nodes[r.ticket.participant()]
			participantHeld := false
			for ticket, held := range q.entry.holders {
				to, live := s.nodes[ticket.participant()]
				if sameLockSession(ticket, r.ticket) {
					participantHeld = participantHeld || held.Mode != 0
				} else if live && Conflicts(r.mode, held.Mode) {
					s.edges[from] = append(s.edges[from], deadlockEdge{from: from, to: to, request: r, blocker: ticket, before: -1, after: -1})
				}
			}
			if r.ref.completion != nil || r.ref.Row != 0 && r.mode == ForNoKeyUpdate ||
				participantHeld && (r.ref.Kind == AdvisoryBigintResource || r.ref.Kind == AdvisoryPairResource) {
				continue
			}
			for earlier, blocker := range q.requests {
				if !Conflicts(r.mode, blocker.mode) || s.positions[q.ids[earlier]] >= s.positions[q.ids[index]] || sameLockSession(blocker.ticket, r.ticket) {
					continue
				}
				// A conflicting existing hold makes this dependency hard already.
				hard := false
				for holder, held := range q.entry.holders {
					if Conflicts(r.mode, held.Mode) && sameLockSession(holder, blocker.ticket) {
						hard = true
						break
					}
				}
				if hard {
					continue
				}
				s.edges[from] = append(
					s.edges[from],
					deadlockEdge{from: from, to: s.nodes[blocker.ticket.participant()], request: r, blocker: blocker.ticket, before: q.ids[index], after: q.ids[earlier]},
				)
			}
		}
	}
}

func (s *deadlockSearch) checkingCycle() deadlockCycleKind {
	if !s.findCycleFrom(s.root, s.checking, false) {
		return deadlockNoCycle
	}
	// Holder edges do not change between proposals. Prove the exact
	// request has no hard-only cycle before exploring soft alternatives.
	if !s.hasSoftEdge() || s.findCycleFrom(s.root, s.checking, true) {
		return deadlockHardCycle
	}
	return deadlockSoftCycle
}

func (s *deadlockSearch) hasSoftEdge() bool {
	for _, edge := range s.cycle {
		if edge.before >= 0 {
			return true
		}
	}
	return false
}

func (s *deadlockSearch) proposedCycle() deadlockCycleKind {
	s.buildEdges()
	if s.findCycleFrom(s.root, s.checking, false) {
		return deadlockSoftCycle
	}
	// Any cycle introduced by this permutation depends on a waiter that
	// originally arrived later. Never accept a newly introduced cycle.
	for _, edges := range s.edges {
		for _, edge := range edges {
			if edge.before >= 0 && edge.before < edge.after && s.findCycleThrough(edge) {
				return deadlockSoftCycle
			}
		}
	}
	// Try to repair older soft cycles at reversal endpoints too, but an
	// unrepairable sibling wait cannot veto a safe order for the checker.
	for _, c := range s.constraints {
		if s.findSoftCycleFrom(c.from) || s.findSoftCycleFrom(c.to) {
			return deadlockEndpointCycle
		}
	}
	return deadlockNoCycle
}

func (s *deadlockSearch) takeOptionalWork(cost int) bool {
	if cost > s.optionalWork {
		s.optionalWork = 0
		return false
	}
	s.optionalWork -= cost
	return true
}

func (s *deadlockSearch) findSoftCycleFrom(root int) bool {
	if !s.takeOptionalWork(max(1, len(s.edges))) || !s.findCycleFrom(root, nil, false) {
		return false
	}
	if s.hasSoftEdge() {
		return true
	}
	// A hard cycle is not a veto, but it may share an endpoint with another
	// soft cycle. Prune with reachability, then require a simple path that
	// returns to this endpoint without repeating any other participant.
	if !s.incomingSet {
		if s.incoming == nil {
			s.incoming = make([][]int, len(s.edges))
			s.reachesRoot = make([]bool, len(s.edges))
		}
		for i := range s.incoming {
			s.incoming[i] = s.incoming[i][:0]
		}
		for from, edges := range s.edges {
			for _, edge := range edges {
				s.incoming[edge.to] = append(s.incoming[edge.to], from)
			}
		}
		s.incomingSet = true
	}
	clear(s.visited)
	clear(s.reachesRoot)
	s.markOutgoing(root)
	s.markIncoming(root)
	for from, edges := range s.edges {
		if !s.visited[from] {
			continue
		}
		for _, edge := range edges {
			if edge.before >= 0 && s.reachesRoot[edge.to] {
				clear(s.visited)
				return s.visitSoft(root, root, false)
			}
		}
	}
	return false
}

func (s *deadlockSearch) markOutgoing(node int) {
	s.visited[node] = true
	for _, edge := range s.edges[node] {
		if !s.visited[edge.to] {
			s.markOutgoing(edge.to)
		}
	}
}

func (s *deadlockSearch) markIncoming(node int) {
	s.reachesRoot[node] = true
	for _, from := range s.incoming[node] {
		if !s.reachesRoot[from] {
			s.markIncoming(from)
		}
	}
}

func (s *deadlockSearch) findCycleThrough(edge deadlockEdge) bool {
	clear(s.visited)
	s.visited[edge.from] = true
	s.parent[edge.to] = edge
	return s.visit(edge.to, edge.from, nil, false)
}

func (s *deadlockSearch) findCycleFrom(root int, checking *relationRequest, hardOnly bool) bool {
	clear(s.visited)
	return s.visit(root, root, checking, hardOnly)
}

func (s *deadlockSearch) visit(node, root int, checking *relationRequest, hardOnly bool) bool {
	s.visited[node] = true
	for _, edge := range s.edges[node] {
		if hardOnly && edge.before >= 0 || node == root && checking != nil && edge.request != checking {
			continue
		}
		if edge.to == root {
			s.recordCycle(edge, root)
			return true
		}
		if !s.visited[edge.to] {
			s.parent[edge.to] = edge
			if s.visit(edge.to, root, checking, hardOnly) {
				return true
			}
		}
	}
	return false
}

func (s *deadlockSearch) visitSoft(node, root int, usedSoft bool) bool {
	s.visited[node] = true
	for _, edge := range s.edges[node] {
		if !s.takeOptionalWork(1) {
			break
		}
		if !s.reachesRoot[edge.to] {
			continue
		}
		soft := usedSoft || edge.before >= 0
		if edge.to == root {
			if soft {
				s.recordCycle(edge, root)
				return true
			}
		} else if !s.visited[edge.to] {
			s.parent[edge.to] = edge
			if s.visitSoft(edge.to, root, soft) {
				return true
			}
		}
	}
	// A different path to this node may include a soft edge or leave a
	// previously occupied participant available for the return path.
	s.visited[node] = false
	return false
}

func (s *deadlockSearch) recordCycle(edge deadlockEdge, root int) {
	s.cycle = append(s.cycle[:0], edge)
	for node := edge.from; node != root; node = s.parent[node].from {
		s.cycle = append(s.cycle, s.parent[node])
	}
}

func (s *deadlockSearch) resolve(depth int, optional bool) bool {
	// A frame retains only this cycle's soft alternatives while children reuse
	// DFS/sort scratch. Frame backing arrays are reused across sibling proposals.
	if depth == len(s.frames) {
		s.frames = append(s.frames, nil)
	}
	candidates := s.frames[depth][:0]
	for _, edge := range s.cycle {
		if edge.before >= 0 {
			candidates = append(candidates, edge)
		}
	}
	s.frames[depth] = candidates
	for _, edge := range candidates {
		if optional && !s.takeOptionalWork(max(1, len(s.positions))) {
			return false
		}
		duplicate := false
		for _, c := range s.constraints {
			if c.before == edge.before && c.after == edge.after {
				duplicate = true
				break
			}
		}
		if duplicate {
			continue
		}
		s.constraints = append(s.constraints, deadlockConstraint{edge.before, edge.after, edge.from, edge.to})
		if s.propose() {
			kind := s.proposedCycle()
			if kind == deadlockNoCycle || s.resolve(depth+1, optional || kind == deadlockEndpointCycle) {
				return true
			}
			if kind == deadlockEndpointCycle {
				// The attempted extra repair failed. Rebuild the known
				// safe order from the constraints this frame still owns.
				s.propose()
				return true
			}
		}
		s.constraints = s.constraints[:len(s.constraints)-1]
	}
	return false
}
func deadlockMode(mode Mode) string {
	switch mode {
	case AccessShare:
		return "AccessShareLock"
	case RowExclusive:
		return "RowExclusiveLock"
	case AccessExclusive:
		return "AccessExclusiveLock"
	case ShareUpdateExclusive:
		return "ShareUpdateExclusiveLock"
	case ShareRowExclusive:
		return "ShareRowExclusiveLock"
	case UniqueClaim:
		return "UniqueKey"
	case ForUpdate:
		return "Update"
	case ForNoKeyUpdate:
		return "NoKeyUpdate"
	case ForKeyShare:
		return "KeyShare"
	case ForShare:
		return "Share"
	case RowShare:
		return "RowShareLock"
	case Share:
		return "ShareLock"
	case Exclusive:
		return "ExclusiveLock"
	case AdvisoryShare:
		return "ShareLock"
	case AdvisoryExclusive:
		return "ExclusiveLock"
	case TypeExclusive:
		return "ExclusiveLock"
	}
	panic("invalid deadlock request mode")
}
