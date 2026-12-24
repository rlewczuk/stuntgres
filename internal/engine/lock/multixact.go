package lock

import (
	"errors"
	"fmt"
	"slices"

	"stuntgres/internal/engine/ids"

	"stuntgres/internal/sqlstate"
)

// The existing manager arbitrates by the admitted tuple resource. History also
// identifies the exact immutable version: successors copy the original raw xmax.
type MultiTuple struct {
	Resource
	Version ids.VersionID
}
type MultiMode uint8

const (
	MultiKeyShare MultiMode = iota
	MultiShare
	MultiNoKeyLock
	MultiUpdateLock
	MultiNoKeyAction
	MultiUpdateAction
)

func (m MultiMode) Name() string {
	switch m {
	case MultiKeyShare:
		return "keysh"
	case MultiShare:
		return "sh"
	case MultiNoKeyLock:
		return "fornokeyupd"
	case MultiUpdateLock:
		return "forupd"
	case MultiNoKeyAction:
		return "nokeyupd"
	case MultiUpdateAction:
		return "upd"
	}
	return ""
}
func (m MultiMode) updating() bool { return m >= MultiNoKeyAction }
func (m MultiMode) strength() uint8 {
	switch m {
	case MultiKeyShare:
		return 0
	case MultiShare:
		return 1
	case MultiNoKeyLock, MultiNoKeyAction:
		return 2
	default:
		return 3
	}
}
func MultiLockMode(mode Mode) (MultiMode, error) {
	switch mode {
	case ForKeyShare:
		return MultiKeyShare, nil
	case ForShare:
		return MultiShare, nil
	case ForNoKeyUpdate:
		return MultiNoKeyLock, nil
	case ForUpdate:
		return MultiUpdateLock, nil
	}
	return 0, errors.New("stuntgres: invalid physical row lock mode")
}

type MultiMember struct {
	XID   uint32
	Mode  MultiMode
	owner *Outcome
}
type multiRow struct {
	id               uint32
	members          []MultiMember
	inheritedID      uint32
	inheritedMembers []MultiMember // Original raw xmax, before the updating event.
	// Original updater-owned contributions, sampled before singleton promotion
	// replaces predecessor modes. Raw retained actions are not live provenance.
	inheritedOwnerModes uint8
	// An inherited singleton's tuple header is KEYSHR|LOCK_ONLY even when
	// its immutable original member has a stronger mode.
	inheritedSingleton bool
	// Rewinding a subaction can revoke its updater contribution while the
	// top-level owner later commits. Raw membership alone cannot revive it.
	updaterAborted          bool
	inheritedUpdaterAborted bool
	inheritedLockOnly       bool
	// creator is the updater that made this version as a successor. The version
	// can be private, in no heap, until the creator has ended.
	creator *Outcome
}
type MultiEvent struct {
	Tuple     MultiTuple
	Successor ids.VersionID
	Mode      MultiMode
}
type multiContribution struct {
	owner *Ticket
	tuple MultiTuple
}

func nextMultiID(id uint32) uint32 {
	id++
	if id == 0 {
		id = 1
	}
	return id
}
func sameMultiMembers(a, b []MultiMember) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].XID != b[i].XID || a[i].Mode != b[i].Mode {
			return false
		}
	}
	return true
}
func canonicalMultiMembers(members []MultiMember) {
	slices.SortFunc(members, func(a, b MultiMember) int {
		if a.XID < b.XID {
			return -1
		}
		if a.XID > b.XID {
			return 1
		}
		return int(a.Mode) - int(b.Mode)
	})
}
func (m *Manager) NextMultiXact(domain *ids.Domain) uint32 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if state := m.domains[domain]; state != nil {
		return state.multiNext
	}
	return 0
}
func (m *Manager) MultiXactMembers(domain *ids.Domain, owner *Ticket, id uint32) ([]MultiMember, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.domains[domain]
	if state == nil || owner != nil && (!m.valid(owner) || owner.persistent || owner.ref.Domain() != domain || owner.OwnershipEnded()) {
		return nil, ids.ErrCatalogReplaced
	}
	if id == 0 {
		return nil, sqlstate.New("22023", "invalid MultiXactId: 0")
	}
	if members, ok := state.multiHistory[id]; ok {
		if owner != nil {
			owner.multiCache = rememberMultiXact(owner.multiCache, id)
		}
		return slices.Clone(members), nil
	}
	message := "does no longer exist"
	if int32(id-state.multiNext) >= 0 {
		message = "has not been created yet"
	}
	return nil, sqlstate.New("XX000", fmt.Sprintf("MultiXactId %d %s -- apparent wraparound", id, message))
}
func (m *Manager) MultiAge(owner *Ticket, id uint32) (int32, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.valid(owner) || owner.persistent || owner.OwnershipEnded() {
		return 0, ids.ErrCatalogReplaced
	}
	return multiTransactionAge(m.domains[owner.ref.Domain()].multiNext, id), nil
}

func (m *Manager) retireMultiXactsLocked(domain *ids.Domain) {
	for ref := range m.rows {
		if ref.Domain() == domain {
			delete(m.rows, ref)
		}
	}
	clear(m.domains[domain].multiHistory)
	for _, owner := range m.owners {
		if owner.ref.Domain() == domain {
			clear(owner.multiContributions)
			owner.multiCache = nil
		}
	}
}

func (m *Manager) validMultiTuple(owner *Ticket, key MultiTuple) bool {
	return !owner.persistent &&
		validTupleResource(key.Resource) &&
		key.Version != 0 &&
		key.ObjectRef.Domain() == owner.ref.Domain() &&
		key.Epoch == owner.ref.Epoch()
}

// No Engine/owner mutex is held. The whole batch is prepared privately before
// publishing any history, cache, contribution or counter change under manager.mu.
func (m *Manager) PhysicalEvents(owner *Ticket, events []MultiEvent) error {
	if len(events) == 0 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.valid(owner) || owner.persistent || owner.OwnershipEnded() {
		return ErrOwnerEnded
	}
	xid := owner.AssignedPublicXID()
	if xid < 3 {
		return errors.New("stuntgres: physical event without actual transaction assignment")
	}
	if len(events) == 1 && events[0].Successor == 0 {
		event := events[0]
		key := event.Tuple
		entry := m.entries[key.Resource]
		old := m.multiRow(key)
		if m.validMultiTuple(owner, key) &&
			event.Mode <= MultiUpdateAction &&
			entry != nil &&
			entry.holders[owner].Mode&(ForKeyShare|ForShare|ForNoKeyUpdate|ForUpdate) != 0 {
			for _, member := range old.members {
				if member.owner != owner.outcome || member.XID != xid || owner.multiContributions[key]&(1<<member.Mode) == 0 {
					continue
				}
				mode := event.Mode
				if !old.inheritedSingleton && old.id == 0 && len(old.members) == 1 && mode == MultiNoKeyAction && member.Mode.strength() > mode.strength() {
					mode = MultiUpdateAction
				}
				if !old.inheritedSingleton && (member.Mode == mode || !mode.updating() && member.Mode.strength() >= mode.strength()) {
					if old.id != 0 {
						owner.multiCache = rememberMultiXact(owner.multiCache, old.id)
					}
					return nil
				}
			}
		}
	}
	rows := make(map[MultiTuple]multiRow, len(events)*2)
	contributions := make(map[multiContribution]uint8, len(events)*2)
	getContribution := func(t *Ticket, key MultiTuple) uint8 {
		c := multiContribution{t, key}
		if bits, ok := contributions[c]; ok {
			return bits
		}
		return t.multiContributions[key]
	}
	live := func(member MultiMember, key MultiTuple) bool {
		return member.owner != nil &&
			member.owner.ticket != nil &&
			member.owner.CompletionState() != ids.TxAborted &&
			getContribution(member.owner.ticket, key)&(1<<member.Mode) != 0
	}
	getRow := func(key MultiTuple) multiRow {
		if row, ok := rows[key]; ok {
			return row
		}
		return m.multiRow(key)
	}
	state := m.domains[owner.ref.Domain()]
	next := state.multiNext
	var records map[uint32][]MultiMember
	cache := owner.multiCache
	privateCache := false
	remember := func(id uint32) {
		if len(cache) != 0 && cache[0] == id {
			return
		}
		if !privateCache {
			cache = slices.Clone(cache)
			privateCache = true
		}
		cache = rememberMultiXact(cache, id)
	}
	intern := func(members []MultiMember) (uint32, error) {
		for _, id := range cache {
			cached := state.multiHistory[id]
			if cached == nil {
				cached = records[id]
			}
			if sameMultiMembers(cached, members) {
				remember(id)
				return id, nil
			}
		}
		if _, exists := state.multiHistory[next]; exists {
			return 0, errors.New("stuntgres: retained MultiXact identity collision")
		}
		if _, exists := records[next]; exists {
			return 0, errors.New("stuntgres: MultiXact identity exhausted")
		}
		id := next
		next = nextMultiID(next)
		if records == nil {
			records = make(map[uint32][]MultiMember)
		}
		records[id] = members
		remember(id)
		return id, nil
	}
	for _, event := range events {
		key := event.Tuple
		if !m.validMultiTuple(owner, key) || event.Mode > MultiUpdateAction || event.Successor != 0 && !event.Mode.updating() {
			return errors.New("stuntgres: invalid physical MultiXact event")
		}
		entry := m.entries[key.Resource]
		if entry == nil || entry.holders[owner].Mode&(ForKeyShare|ForShare|ForNoKeyUpdate|ForUpdate) == 0 {
			return errors.New("stuntgres: physical event lacks genuine row grant")
		}
		old := getRow(key)
		if old.id != 0 {
			remember(old.id)
		}
		mode := event.Mode
		if !old.inheritedSingleton &&
			old.id == 0 &&
			len(old.members) == 1 &&
			old.members[0].owner == owner.outcome &&
			old.members[0].XID == xid &&
			live(old.members[0], key) &&
			mode == MultiNoKeyAction &&
			old.members[0].Mode.strength() > mode.strength() {
			mode = MultiUpdateAction
		}
		if !mode.updating() {
			sufficient := false
			for _, member := range old.members {
				effectiveMode := member.Mode
				if old.inheritedSingleton {
					effectiveMode = MultiKeyShare
				}
				if member.owner == owner.outcome && member.XID == xid && live(member, key) && effectiveMode.strength() >= mode.strength() {
					sufficient = true
					break
				}
			}
			if sufficient {
				continue
			}
		}
		pair := MultiMember{xid, mode, owner.outcome}
		same := false
		for _, member := range old.members {
			if !old.inheritedSingleton && member.owner == owner.outcome && member.XID == xid && member.Mode == mode && live(member, key) {
				same = true
				break
			}
		}
		if !same {
			var inheritedOwnerModes uint8
			if mode.updating() {
				inheritedOwnerModes = getContribution(owner, key)
			}
			members := make([]MultiMember, 0, len(old.members)+1)
			for _, member := range old.members {
				if live(member, key) ||
					member.Mode.updating() && !old.inheritedSingleton && !old.updaterAborted && member.owner != nil && member.owner.CompletionState() == ids.TxCommitted {
					members = append(members, member)
				}
			}
			if old.id == 0 && len(members) == 1 && members[0].owner == owner.outcome {
				contributions[multiContribution{owner, key}] = 0
				members = members[:0]
			}
			members = append(members, pair)
			updating := 0
			for _, member := range members {
				if member.Mode.updating() {
					updating++
				}
			}
			if updating > 1 {
				return errors.New("stuntgres: multiple updating MultiXact members")
			}
			canonicalMultiMembers(members)
			row := multiRow{members: members, creator: old.creator}
			if mode.updating() {
				row.inheritedID, row.inheritedMembers = old.id, old.members
				row.inheritedOwnerModes = inheritedOwnerModes
				row.inheritedUpdaterAborted = old.updaterAborted
				row.inheritedLockOnly = old.inheritedSingleton
			}
			if len(members) > 1 {
				id, err := intern(members)
				if err != nil {
					return err
				}
				row.id = id
			}
			rows[key] = row
		}
		contribution := multiContribution{owner, key}
		contributions[contribution] = getContribution(owner, key) | (1 << pair.Mode)
		if event.Successor != 0 {
			successor := key
			successor.Version = event.Successor
			action := getRow(key)
			// Copy the ORIGINAL raw bag only while a genuine original locker
			// survives. Ended/aborted members stay in that immutable bag, but
			// cannot by themselves supply successor ownership or raw xmax.
			var inherited multiRow
			lockerRemains := false
			for _, member := range action.inheritedMembers {
				var running bool
				if member.owner == owner.outcome {
					running = action.inheritedOwnerModes&(1<<member.Mode) != 0 &&
						!owner.OwnershipEnded() && owner.CompletionState() != ids.TxAborted
				} else {
					running = live(member, key)
				}
				if running && (!member.Mode.updating() || action.inheritedLockOnly) {
					lockerRemains = true
					// A running member still has its ticket.
					c := multiContribution{member.owner.ticket, successor}
					contributions[c] = getContribution(c.owner, successor) | (1 << member.Mode)
				}
			}
			if lockerRemains {
				inherited = multiRow{id: action.inheritedID, members: action.inheritedMembers, updaterAborted: action.inheritedUpdaterAborted, creator: owner.outcome}
				inherited.inheritedSingleton = inherited.id == 0 && len(inherited.members) == 1
			}
			rows[successor] = inherited
		}
	}
	if len(records) != 0 && state.multiHistory == nil {
		state.multiHistory = make(map[uint32][]MultiMember)
	}
	for key, row := range rows {
		m.setMultiRow(owner, key, row)
	}
	for c, bits := range contributions {
		if c.owner.multiContributions == nil {
			c.owner.multiContributions = make(map[MultiTuple]uint8)
		}
		c.owner.multiContributions[c.tuple] = bits
	}
	for id, members := range records {
		state.multiHistory[id] = members
	}
	if privateCache {
		owner.multiCache = cache
	}
	state.multiNext = next
	return nil
}

// Restore contribution provenance independently of immutable retained records.
// Singleton current state can be restored without changing any allocated bag.
func (m *Manager) restoreMultiContributionsLocked(t *Ticket, held Checkpoint) {
	for tuple, bits := range t.multiContributions {
		saved := held[tuple.Resource]
		var granted Mode
		if entry := m.entries[tuple.Resource]; entry != nil {
			granted = entry.holders[t].Mode & saved.Mode
		}
		bits = 0
		for mode := MultiKeyShare; mode <= MultiUpdateAction; mode++ {
			required := ForKeyShare
			switch mode {
			case MultiShare:
				required = ForShare
			case MultiNoKeyLock, MultiNoKeyAction:
				required = ForNoKeyUpdate
			case MultiUpdateLock, MultiUpdateAction:
				required = ForUpdate
			}
			if saved.Multi[tuple.Version]&(1<<mode) != 0 && granted&required != 0 {
				bits |= 1 << mode
			}
		}
		if bits == 0 {
			delete(t.multiContributions, tuple)
		} else {
			t.multiContributions[tuple] = bits
		}
		row := m.multiRow(tuple)
		for _, member := range row.members {
			if member.owner == t.outcome && member.Mode.updating() {
				row.updaterAborted = bits&(1<<member.Mode) == 0
				m.setMultiRow(t, tuple, row)
				break
			}
		}
		if row.id != 0 {
			continue
		}
		members := make([]MultiMember, 0, len(row.members))
		for _, member := range row.members {
			if member.owner != t.outcome {
				members = append(members, member)
			}
		}
		for mode := MultiKeyShare; mode <= MultiUpdateAction; mode++ {
			if bits&(1<<mode) != 0 {
				members = append(members, MultiMember{t.AssignedPublicXID(), mode, t.outcome})
			}
		}
		canonicalMultiMembers(members)
		row.inheritedSingleton = saved.InheritedSingleton[tuple.Version]
		// A rollback removes effective contributions, not the physical raw
		// header left by the aborted action or lock. A restored prior grant
		// can still restore its singleton status.
		if len(members) != 0 {
			row.members = members
			m.setMultiRow(t, tuple, row)
		}
	}
}

func multiTransactionAge(next, xid uint32) int32 {
	if xid == 0 {
		return 2147483647
	}
	return int32(next - xid)
}
