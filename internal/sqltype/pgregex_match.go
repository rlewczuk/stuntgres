package sqltype

import (
	"context"
	"unicode/utf8"
)

func (m *PGRegexMatcher) Match(ctx context.Context, source string, wantCaptures bool) (PGRegexMatch, error) {
	demand := pgRegexBoolean
	if wantCaptures {
		demand = pgRegexCaptures
	}
	return m.MatchFrom(ctx, source, 0, demand)
}

type pgRegexDemand uint8

const (
	pgRegexBoolean pgRegexDemand = iota
	pgRegexWhole
	pgRegexCaptures
)

// MatchFrom searches the original source, retaining preceding assertion context.
func (m *PGRegexMatcher) MatchFrom(ctx context.Context, source string, start int, demand pgRegexDemand) (PGRegexMatch, error) {
	if start < 0 || start > len(source) || start < len(source) && !utf8.RuneStart(source[start]) {
		return PGRegexMatch{Whole: PGRegexSpan{-1, -1}}, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return PGRegexMatch{}, err
	}
	m.matchWork = pgRegexWork{ctx: ctx}
	m.budget.work = &m.matchWork
	defer func() { m.budget.work = nil; m.matchWork.ctx = nil }()
	if demand != pgRegexBoolean || m.backrefs {
		result, err := m.PGRegexProgram.matchPGRegexTagged(m, &m.matchWork, source, start, demand)
		if demand == pgRegexBoolean {
			result.Whole, result.Captures = PGRegexSpan{-1, -1}, nil
		}
		return result, err
	}
	yes, err := m.PGRegexProgram.matchPGRegexStates(m, &m.matchWork, source, start)
	return PGRegexMatch{Matched: yes, Whole: PGRegexSpan{-1, -1}}, err
}
func (p *PGRegexProgram) assertion(op pgRegexOp, source string, pos int) bool {
	if op == pgRegexAbsoluteBegin {
		return pos == 0
	}
	if op == pgRegexAbsoluteEnd {
		return pos == len(source)
	}
	if op == pgRegexBegin {
		return pos == 0 || p.newlineAnchor && source[pos-1] == '\n'
	}
	if op == pgRegexEnd {
		return pos == len(source) || p.newlineAnchor && source[pos] == '\n'
	}
	left, right := false, false
	if pos > 0 {
		r, _ := utf8.DecodeLastRuneInString(source[:pos])
		left = p.classMember(r, pgRegexWordClass)
	}
	if pos < len(source) {
		r, _ := utf8.DecodeRuneInString(source[pos:])
		right = p.classMember(r, pgRegexWordClass)
	}
	switch op {
	case pgRegexWordBegin:
		return !left && right
	case pgRegexWordEnd:
		return left && !right
	case pgRegexWordBoundary:
		return left != right
	case pgRegexNotWordBoundary:
		return left == right
	}
	return false
}
func (p *PGRegexProgram) nextGeneration(m *PGRegexMatcher, w *pgRegexWork) error {
	m.generation++
	if m.generation == 0 {
		for i := range m.seen {
			if err := w.step(); err != nil {
				return err
			}
			m.seen[i] = 0
		}
		m.generation = 1
	}
	return nil
}
func (p *PGRegexProgram) closurePGRegex(m *PGRegexMatcher, w *pgRegexWork, source string, pos, pc int, list *[]int) error {
	m.stack = m.stack[:0]
	m.stack = append(m.stack, pc)
	for len(m.stack) > 0 {
		if err := w.step(); err != nil {
			return err
		}
		pc = m.stack[len(m.stack)-1]
		m.stack = m.stack[:len(m.stack)-1]
		if m.seen[pc] == m.generation {
			continue
		}
		m.seen[pc] = m.generation
		i := p.code[pc]
		switch i.op {
		case pgRegexSplit:
			m.stack = append(m.stack, i.x, i.y)
		case pgRegexTag, pgRegexReset, pgRegexProgressBegin, pgRegexProgressEnd:
			m.stack = append(m.stack, i.x)
		case pgRegexLook:
			yes, err := p.evaluateLook(m, w, source, i, pos)
			if err != nil {
				return err
			}
			if yes {
				m.stack = append(m.stack, i.x)
			}
		case pgRegexBegin, pgRegexEnd, pgRegexAbsoluteBegin, pgRegexAbsoluteEnd, pgRegexWordBegin, pgRegexWordEnd, pgRegexWordBoundary, pgRegexNotWordBoundary:
			if p.assertion(i.op, source, pos) {
				m.stack = append(m.stack, i.x)
			}
		default:
			*list = append(*list, pc)
		}
	}
	return nil
}
func (p *PGRegexProgram) booleanStateSizes() (states, stack int) {
	n := len(p.code)
	return n, 2*n + 1
}

// This is the fresh bool matcher's up-front memory demand, independent of
// source length. A straight-line program has no further allocating opcode.
func (p *PGRegexProgram) freshBooleanScratchFits() bool {
	n, stack := p.booleanStateSizes()
	states := pgRegexGrowCapacity(0, n)
	scratch := (2*states+pgRegexGrowCapacity(0, stack))*pgRegexIntBytes + states*4 // seen: uint32
	return !p.backrefs && scratch <= p.limit-p.compiledBytes
}

func (p *PGRegexProgram) matchPGRegexStates(m *PGRegexMatcher, w *pgRegexWork, source string, start int) (bool, error) {
	var err error
	n, stack := p.booleanStateSizes()
	m.current, err = pgRegexGrow(&m.budget, m.current, n)
	if err != nil {
		return false, err
	}
	m.next, err = pgRegexGrow(&m.budget, m.next, n)
	if err != nil {
		return false, err
	}
	m.stack, err = pgRegexGrow(&m.budget, m.stack, stack)
	if err != nil {
		return false, err
	}
	m.seen, err = pgRegexGrow(&m.budget, m.seen, n)
	if err != nil {
		return false, err
	}
	m.seen = m.seen[:n]
	m.current = m.current[:0]
	m.next = m.next[:0]
	if err = p.nextGeneration(m, w); err != nil {
		return false, err
	}
	for pos := start; ; {
		if err = w.step(); err != nil {
			return false, err
		}
		if err = p.closurePGRegex(m, w, source, pos, p.start, &m.current); err != nil {
			return false, err
		}
		for _, pc := range m.current {
			if err = w.step(); err != nil {
				return false, err
			}
			if p.code[pc].op == pgRegexAccept {
				return true, w.ctx.Err()
			}
		}
		if pos == len(source) {
			return false, w.ctx.Err()
		}
		r, width := utf8.DecodeRuneInString(source[pos:])
		nextpos := pos + width
		m.next = m.next[:0]
		if err = p.nextGeneration(m, w); err != nil {
			return false, err
		}
		for _, pc := range m.current {
			if err = w.step(); err != nil {
				return false, err
			}
			i := p.code[pc]
			yes, e := p.matchCharacter(w, i, r)
			if e != nil {
				return false, e
			}
			if yes {
				if err = p.closurePGRegex(m, w, source, nextpos, i.x, &m.next); err != nil {
					return false, err
				}
			}
		}
		m.current, m.next = m.next, m.current
		pos = nextpos
	}
}

// Tagged records retain complete preference histories and capture bounds.
// No pc/position-only merge is valid here: a future backreference can make
// an otherwise lower-ranked capture the only feasible accepting path. The
// open-addressed visited set therefore keys every tag, including open tags.
func pgRegexStateHash(w *pgRegexWork, record []int) (uint64, error) {
	h := uint64(1469598103934665603)
	for _, v := range record {
		if err := w.step(); err != nil {
			return 0, err
		}
		h ^= uint64(v)
		h *= 1099511628211
		h ^= h >> 32
	}
	return h, nil
}
func (p *PGRegexProgram) taggedTable(m *PGRegexMatcher, w *pgRegexWork, stride int) error {
	old := m.table
	count := len(m.tagged) / stride
	if len(old) > 0 && count*2 < len(old) {
		return nil
	}
	n := max(16, len(old)*2)
	if n > m.budget.limit/pgRegexIntBytes {
		return pgRegexRuntimeError()
	}
	if err := m.budget.reserve(n * pgRegexIntBytes); err != nil {
		return err
	}
	table := make([]int, n)
	for id := range count {
		record := m.tagged[id*stride : (id+1)*stride]
		hash, err := pgRegexStateHash(w, record)
		if err != nil {
			m.budget.used -= n * pgRegexIntBytes
			return err
		}
		slot := int(hash & uint64(n-1))
		for table[slot] != 0 {
			if err := w.step(); err != nil {
				m.budget.used -= n * pgRegexIntBytes
				return err
			}
			slot = (slot + 1) & (n - 1)
		}
		table[slot] = id + 1
	}
	m.budget.used -= cap(old) * pgRegexIntBytes
	m.table = table
	return nil
}
func (p *PGRegexProgram) taggedInsert(m *PGRegexMatcher, w *pgRegexWork, record []int) error {
	stride := len(record)
	if err := p.taggedTable(m, w, stride); err != nil {
		return err
	}
	hash, err := pgRegexStateHash(w, record)
	if err != nil {
		return err
	}
	slot := int(hash & uint64(len(m.table)-1))
	for m.table[slot] != 0 {
		if err := w.step(); err != nil {
			return err
		}
		id := m.table[slot] - 1
		same := true
		for k, v := range record {
			if err := w.step(); err != nil {
				return err
			}
			if m.tagged[id*stride+k] != v {
				same = false
				break
			}
		}
		if same {
			return nil
		}
		slot = (slot + 1) & (len(m.table) - 1)
	}
	next, err := pgRegexGrow(&m.budget, m.tagged, len(m.tagged)+stride)
	if err != nil {
		return err
	}
	m.tagged = next
	id := len(m.tagged) / stride
	for _, v := range record {
		if err := w.step(); err != nil {
			return err
		}
		m.tagged = append(m.tagged, v)
	}
	m.table[slot] = id + 1
	return nil
}
func (p *PGRegexProgram) betterPGRegex(m *PGRegexMatcher, w *pgRegexWork, a, b []int) (bool, error) {
	if a[2] != b[2] {
		if p.preference < 0 {
			return a[2] < b[2], nil
		}
		return a[2] > b[2], nil
	}
	base := 3 + 2*p.captures + 2*len(p.preferences) + p.progress
	for rank, pref := range p.preferences {
		if err := w.step(); err != nil {
			return false, err
		}
		comparison, err := p.comparePGRegexHistory(m, w, a[base+rank], b[base+rank], pref)
		if err != nil {
			return false, err
		}
		if comparison != 0 {
			return comparison > 0, nil
		}
	}
	for k := 0; k < p.captures; k++ {
		at := 3 + 2*k
		if a[at] != b[at] {
			return a[at] >= 0 && (b[at] < 0 || a[at] < b[at]), nil
		}
		if a[at+1] != b[at+1] {
			return a[at+1] > b[at+1], nil
		}
	}
	return false, nil
}
func (p *PGRegexProgram) matchPGRegexTagged(m *PGRegexMatcher, w *pgRegexWork, source string, start int, demand pgRegexDemand) (PGRegexMatch, error) {
	wantCaptures := demand == pgRegexCaptures
	captureBase := 3
	rankBase := captureBase + 2*p.captures
	progressBase := rankBase + 2*len(p.preferences)
	historyBase := progressBase + p.progress
	stride := historyBase + len(p.preferences)
	var err error
	m.current, err = pgRegexGrow(&m.budget, m.current, stride)
	if err != nil {
		return PGRegexMatch{}, err
	}
	m.current = m.current[:stride]
	for search := start; ; {
		for k := range m.current {
			if err = w.step(); err != nil {
				return PGRegexMatch{}, err
			}
			m.current[k] = -1
		}
		for k := historyBase; k < stride; k++ {
			m.current[k] = 0
		}
		m.histories = m.histories[:0]
		for k := range m.historyTable {
			if err = w.step(); err != nil {
				return PGRegexMatch{}, err
			}
			m.historyTable[k] = 0
		}
		for k := range m.table {
			if err = w.step(); err != nil {
				return PGRegexMatch{}, err
			}
			m.table[k] = 0
		}
		m.current[0], m.current[1], m.current[2] = p.start, search, 0
		m.tagged = m.tagged[:0]
		if err = p.taggedInsert(m, w, m.current); err != nil {
			return PGRegexMatch{}, err
		}
		best := -1
		for id := 0; id < len(m.tagged)/stride; id++ {
			if err = w.step(); err != nil {
				return PGRegexMatch{}, err
			}
			offset := id * stride
			for k := range m.current {
				if err = w.step(); err != nil {
					return PGRegexMatch{}, err
				}
				m.current[k] = m.tagged[offset+k]
			}
			pc, pos := m.current[0], m.current[1]
			i := p.code[pc]
			if i.op == pgRegexAccept {
				if demand == pgRegexBoolean {
					return PGRegexMatch{Matched: true, Whole: PGRegexSpan{-1, -1}}, w.ctx.Err()
				}
				if best < 0 {
					best = id
				} else {
					better, e := p.betterPGRegex(m, w, m.current, m.tagged[best*stride:(best+1)*stride])
					if e != nil {
						return PGRegexMatch{}, e
					}
					if better {
						best = id
					}
				}
				continue
			}
			nextpos, nextchar, yes := pos, m.current[2], true
			switch i.op {
			case pgRegexSplit:
				m.current[0] = i.y
				if err = p.taggedInsert(m, w, m.current); err != nil {
					return PGRegexMatch{}, err
				}
			case pgRegexTag:
				at := captureBase + int(i.value)
				m.current[at] = pos
				if int(i.value) >= 2*p.captures {
					m.current[at] = nextchar
				}
				if i.value%2 == 0 {
					m.current[at+1] = -1
				} else if wantCaptures && int(i.value) >= 2*p.captures {
					rank := (int(i.value) - 2*p.captures - 1) / 2
					history, e := p.appendPGRegexHistory(m, w, m.current[historyBase+rank], m.current[at]-m.current[at-1])
					if e != nil {
						return PGRegexMatch{}, e
					}
					m.current[historyBase+rank] = history
				}
			case pgRegexReset:
				for k := i.captureLo; k < i.captureHi; k++ {
					if err = w.step(); err != nil {
						return PGRegexMatch{}, err
					}
					m.current[captureBase+2*k], m.current[captureBase+2*k+1] = -1, -1
				}
				for k := i.lo; k < i.hi; k++ {
					if err = w.step(); err != nil {
						return PGRegexMatch{}, err
					}
					m.current[rankBase+2*k], m.current[rankBase+2*k+1] = -1, -1
				}
			case pgRegexProgressBegin:
				m.current[progressBase+int(i.value)] = nextchar
			case pgRegexProgressEnd:
				began := m.current[progressBase+int(i.value)]
				if began == nextchar {
					if i.hi != 0 || m.current[rankBase+2*i.lo] != nextchar {
						yes = false
					} else {
						i.x = i.y
					}
				}
			case pgRegexBegin, pgRegexEnd, pgRegexAbsoluteBegin, pgRegexAbsoluteEnd, pgRegexWordBegin, pgRegexWordEnd, pgRegexWordBoundary, pgRegexNotWordBoundary:
				yes = p.assertion(i.op, source, pos)
			case pgRegexLook:
				yes, err = p.evaluateLook(m, w, source, i, pos)
				if err != nil {
					return PGRegexMatch{}, err
				}
			case pgRegexBackref:
				at := captureBase + 2*(int(i.value)-1)
				var consumed int
				yes, nextpos, consumed, err = p.matchBackreference(w, source, m.current[at], m.current[at+1], pos)
				if err != nil {
					return PGRegexMatch{}, err
				}
				nextchar += consumed
			default:
				if pos == len(source) {
					yes = false
				} else {
					r, width := utf8.DecodeRuneInString(source[pos:])
					nextpos += width
					nextchar++
					yes, err = p.matchCharacter(w, i, r)
					if err != nil {
						return PGRegexMatch{}, err
					}
				}
			}
			if yes {
				m.current[0], m.current[1], m.current[2] = i.x, nextpos, nextchar
				if err = p.taggedInsert(m, w, m.current); err != nil {
					return PGRegexMatch{}, err
				}
			}
		}
		if err = w.ctx.Err(); err != nil {
			return PGRegexMatch{}, err
		}
		if best >= 0 {
			record := m.tagged[best*stride : (best+1)*stride]
			result := PGRegexMatch{Matched: true, Whole: PGRegexSpan{search, record[1]}}
			if wantCaptures && p.captures > 0 {
				m.spans, err = pgRegexGrow(&m.budget, m.spans, p.captures)
				if err != nil {
					return PGRegexMatch{}, err
				}
				m.spans = m.spans[:p.captures]
				for k := range m.spans {
					if err = w.step(); err != nil {
						return PGRegexMatch{}, err
					}
					m.spans[k] = PGRegexSpan{record[captureBase+2*k], record[captureBase+2*k+1]}
				}
				result.Captures = m.spans
			}
			return result, w.ctx.Err()
		}
		if search == len(source) {
			return PGRegexMatch{Whole: PGRegexSpan{-1, -1}}, w.ctx.Err()
		}
		_, width := utf8.DecodeRuneInString(source[search:])
		search += width
	}
}
