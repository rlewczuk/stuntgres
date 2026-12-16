package sqltype

import "unicode/utf8"

// Assertion evaluation uses one checked heap continuation stack. No nesting
// level calls the Go evaluator recursively; parent and child scratch coexist.
type pgRegexLookState struct{ pc, pos int }
type pgRegexLookFrame struct {
	base, scan, end, continuation, pos int
	negative, behind                   bool
}

func (p *PGRegexProgram) pushLook(m *PGRegexMatcher, w *pgRegexWork, source string, i pgRegexInst, pos int) error {
	f := pgRegexLookFrame{
		base:         len(m.lookScratch),
		scan:         len(m.lookScratch),
		end:          pos,
		pos:          pos,
		continuation: i.x,
		negative:     i.value == '!' || i.value == '!'+256,
		behind:       i.value >= 256,
	}
	if err := pgRegexPush(&m.budget, &m.lookFrames, f); err != nil {
		return err
	}
	if !f.behind {
		return pgRegexPush(&m.budget, &m.lookScratch, pgRegexLookState{i.y, pos})
	}
	for at := 0; ; {
		if err := w.step(); err != nil {
			return err
		}
		if err := pgRegexPush(&m.budget, &m.lookScratch, pgRegexLookState{i.y, at}); err != nil {
			return err
		}
		if at == pos {
			break
		}
		_, width := utf8.DecodeRuneInString(source[at:pos])
		at += width
	}
	return nil
}
func (p *PGRegexProgram) lookInsert(m *PGRegexMatcher, w *pgRegexWork, f pgRegexLookFrame, state pgRegexLookState) error {
	for at := f.base; at < len(m.lookScratch); at++ {
		if err := w.step(); err != nil {
			return err
		}
		if m.lookScratch[at] == state {
			return nil
		}
	}
	return pgRegexPush(&m.budget, &m.lookScratch, state)
}
func (p *PGRegexProgram) evaluateLook(m *PGRegexMatcher, w *pgRegexWork, source string, i pgRegexInst, pos int) (bool, error) {
	m.lookScratch = m.lookScratch[:0]
	m.lookFrames = m.lookFrames[:0]
	if err := p.pushLook(m, w, source, i, pos); err != nil {
		return false, err
	}
	for len(m.lookFrames) > 0 {
		if err := w.step(); err != nil {
			return false, err
		}
		top := len(m.lookFrames) - 1
		f := m.lookFrames[top]
		finished, matched := f.scan == len(m.lookScratch), false
		if !finished {
			state := m.lookScratch[f.scan]
			m.lookFrames[top].scan++
			inst := p.code[state.pc]
			if inst.op == pgRegexAccept {
				matched = !f.behind || state.pos == f.end
				finished = matched
			} else if inst.op == pgRegexLook {
				// Save the consuming parent's next PC in the child continuation.
				if err := p.pushLook(m, w, source, inst, state.pos); err != nil {
					return false, err
				}
				continue
			} else {
				nextpos, yes := state.pos, true
				switch inst.op {
				case pgRegexSplit:
					if err := p.lookInsert(m, w, f, pgRegexLookState{inst.y, state.pos}); err != nil {
						return false, err
					}
				case pgRegexTag, pgRegexReset, pgRegexProgressBegin, pgRegexProgressEnd:
				case pgRegexBegin, pgRegexEnd, pgRegexAbsoluteBegin, pgRegexAbsoluteEnd, pgRegexWordBegin, pgRegexWordEnd, pgRegexWordBoundary, pgRegexNotWordBoundary:
					yes = p.assertion(inst.op, source, state.pos)
				default:
					if state.pos == len(source) || f.behind && state.pos == f.end {
						yes = false
					} else {
						r, n := utf8.DecodeRuneInString(source[state.pos:])
						nextpos += n
						var err error
						yes, err = p.matchCharacter(w, inst, r)
						if err != nil {
							return false, err
						}
					}
				}
				if yes {
					if err := p.lookInsert(m, w, f, pgRegexLookState{inst.x, nextpos}); err != nil {
						return false, err
					}
				}
			}
		}
		if !finished {
			continue
		}
		result := matched != f.negative
		m.lookScratch = m.lookScratch[:f.base]
		m.lookFrames = m.lookFrames[:top]
		if top == 0 {
			return result, w.ctx.Err()
		}
		if result {
			parent := m.lookFrames[top-1]
			if err := p.lookInsert(m, w, parent, pgRegexLookState{f.continuation, f.pos}); err != nil {
				return false, err
			}
		}
	}
	return false, w.ctx.Err()
}
