package sqltype

// Histories keep operand partitions in first-to-last iteration order, while
// capture tags separately retain only the final iteration. Interning makes
// structurally equal histories equal visited-state keys without unsafe merges.
type pgRegexHistory struct{ previous, length, depth int }

func pgRegexHistoryHash(previous, length int) uint64 {
	h := uint64(previous) * 0x9e3779b97f4a7c15
	h ^= uint64(length) + 0x517cc1b727220a95 + (h << 6) + (h >> 2)
	return h ^ (h >> 32)
}
func (p *PGRegexProgram) growPGRegexHistoryTable(m *PGRegexMatcher, w *pgRegexWork) error {
	count := len(m.histories)
	old := m.historyTable
	if len(old) > 0 && count*2 < len(old) {
		return nil
	}
	size := max(16, len(old)*2)
	if size > m.budget.limit/pgRegexIntBytes {
		return pgRegexRuntimeError()
	}
	bytes := size * pgRegexIntBytes
	if err := m.budget.reserve(bytes); err != nil {
		return err
	}
	table := make([]int, size)
	for id := range count {
		if err := w.step(); err != nil {
			m.budget.used -= bytes
			return err
		}
		h := m.histories[id]
		slot := int(pgRegexHistoryHash(h.previous, h.length) & uint64(size-1))
		for table[slot] != 0 {
			if err := w.step(); err != nil {
				m.budget.used -= bytes
				return err
			}
			slot = (slot + 1) & (size - 1)
		}
		table[slot] = id + 1
	}
	m.budget.used -= cap(old) * pgRegexIntBytes
	m.historyTable = table
	return nil
}
func (p *PGRegexProgram) appendPGRegexHistory(m *PGRegexMatcher, w *pgRegexWork, previous, length int) (int, error) {
	if err := p.growPGRegexHistoryTable(m, w); err != nil {
		return 0, err
	}
	slot := int(pgRegexHistoryHash(previous, length) & uint64(len(m.historyTable)-1))
	for m.historyTable[slot] != 0 {
		if err := w.step(); err != nil {
			return 0, err
		}
		id := m.historyTable[slot]
		h := m.histories[id-1]
		if h.previous == previous && h.length == length {
			return id, nil
		}
		slot = (slot + 1) & (len(m.historyTable) - 1)
	}
	depth := 1
	if previous != 0 {
		depth += m.histories[previous-1].depth
	}
	id := len(m.histories) + 1
	if err := pgRegexPush(&m.budget, &m.histories, pgRegexHistory{previous: previous, length: length, depth: depth}); err != nil {
		return 0, err
	}
	m.historyTable[slot] = id
	return id, nil
}
func (p *PGRegexProgram) comparePGRegexHistory(m *PGRegexMatcher, w *pgRegexWork, a, b int, pref int8) (int, error) {
	if a == b {
		return 0, nil
	}
	na, nb := 0, 0
	if a != 0 {
		na = m.histories[a-1].depth
	}
	if b != 0 {
		nb = m.histories[b-1].depth
	}
	var err error
	m.historyLeft, err = pgRegexGrow(&m.budget, m.historyLeft, na)
	if err != nil {
		return 0, err
	}
	m.historyLeft = m.historyLeft[:na]
	m.historyRight, err = pgRegexGrow(&m.budget, m.historyRight, nb)
	if err != nil {
		return 0, err
	}
	m.historyRight = m.historyRight[:nb]
	for at := na - 1; at >= 0; at-- {
		if err = w.step(); err != nil {
			return 0, err
		}
		h := m.histories[a-1]
		m.historyLeft[at] = h.length
		a = h.previous
	}
	for at := nb - 1; at >= 0; at-- {
		if err = w.step(); err != nil {
			return 0, err
		}
		h := m.histories[b-1]
		m.historyRight[at] = h.length
		b = h.previous
	}
	for at := range min(na, nb) {
		if err = w.step(); err != nil {
			return 0, err
		}
		left, right := m.historyLeft[at], m.historyRight[at]
		if left != right {
			if pref > 0 && left > right || pref < 0 && left < right {
				return 1, nil
			}
			return -1, nil
		}
	}
	if na == nb {
		return 0, nil
	}
	// On an empty target a SHORTER operand admits zero iterations first;
	// a LONGER operand prefers a participating empty iteration over none.
	if pref > 0 && na > nb || pref < 0 && na < nb {
		return 1, nil
	}
	return -1, nil
}
