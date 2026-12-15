package sqltype

import (
	"context"
	"fmt"
	"hash/crc32"
)

func ltreeLabelCRC32(label string) uint32 {
	crc := uint32(0xffffffff)
	for i := range len(label) {
		crc = crc32.IEEETable[byte(crc)^label[i]] ^ (crc >> 8)
	}
	return ^crc
}

func ltreeSigBit(label string, siglen int) uint32 {
	return ltreeLabelCRC32(label) % uint32(siglen*8)
}

func ltreeSigHasBit(sig []byte, bit uint32) bool {
	return sig[bit>>3]&(1<<(bit&7)) != 0
}

// AddLtreeArraySignature unions all label hashes of a prevalidated non-NULL
// ltree[] datum into dst (length 1..2024). Whole SQL NULL is a no-op; callers
// represent whole NULL with a nil signature slice.
func AddLtreeArraySignature(ctx context.Context, dst []byte, value Value, expected *Descriptor) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(dst) < 1 || len(dst) > 2024 {
		return fmt.Errorf("invalid ltree array signature length")
	}
	if expected == nil || !expected.Concrete() || !expected.IsArray() || !expected.Element().IsLtree() {
		return fmt.Errorf("invalid ltree array signature descriptor")
	}
	if value.typ == nil || value.typ.BaseType() != expected {
		return fmt.Errorf("foreign ltree array signature type")
	}
	if value.null {
		return nil
	}
	if value.arrayPayload() == nil {
		return fmt.Errorf("missing ltree array payload")
	}
	siglen := len(dst)
	elem := expected.Element()
	for i, entry := range value.arrayPayload().elements {
		if i&63 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if entry.typ != elem || entry.null || !entry.validLtree() {
			return fmt.Errorf("invalid ltree array element payload")
		}
		path := entry.ltreePayload()
		for j, span := range path.labels {
			if j&63 == 0 {
				if err := ctx.Err(); err != nil {
					return err
				}
			}
			bit := ltreeSigBit(path.text[span.start:span.end], siglen)
			dst[bit>>3] |= 1 << (bit & 7)
		}
	}
	return ctx.Err()
}

type ltreeLqueryClause struct {
	bits []uint32 // At least one bit must be set in the signature.
}

type ltreeLqueryProbe struct {
	clauses []ltreeLqueryClause
}

func compileLtreeLqueryProbe(ctx context.Context, q *lqueryPayload, siglen int) (ltreeLqueryProbe, error) {
	var probe ltreeLqueryProbe
	for _, level := range q.levels {
		if err := ctx.Err(); err != nil {
			return ltreeLqueryProbe{}, err
		}
		if level.wildcard || level.negated || level.low <= 0 {
			continue
		}
		alts := q.alternatives[level.first:level.end]
		if len(alts) == 0 {
			continue
		}
		exact := true
		for _, alt := range alts {
			if alt.flags != 0 {
				exact = false
				break
			}
		}
		if !exact {
			continue
		}
		bits := make([]uint32, len(alts))
		for i, alt := range alts {
			bits[i] = ltreeSigBit(q.text[alt.start:alt.end], siglen)
		}
		probe.clauses = append(probe.clauses, ltreeLqueryClause{bits: bits})
	}
	return probe, nil
}

func (p ltreeLqueryProbe) matches(sig []byte) bool {
	for _, clause := range p.clauses {
		hit := false
		for _, bit := range clause.bits {
			if ltreeSigHasBit(sig, bit) {
				hit = true
				break
			}
		}
		if !hit {
			return false
		}
	}
	return true
}

type ltreeTxtProbeNode struct {
	op          byte // '&', '|', '!', or 0 (leaf)
	left, right int
	hasBit      bool
	bit         uint32
}

// LtreeArrayProbe is a compiled, conservative signature predicate for one
// gist__ltree_ops search strategy (10..17) and fixed siglen.
type LtreeArrayProbe struct {
	siglen   int
	strategy int16
	empty    bool
	allBits  []uint32            // Strategies 10/11 (ltree)
	queries  []ltreeLqueryProbe  // Strategies 12/13 (1 entry) or 16/17 (OR of entries)
	txtNodes []ltreeTxtProbeNode // Strategies 14/15 (ltxtquery)
	scratch  []bool              // Reusable postfix evaluation scratch
}

// CompileLtreeArrayProbe compiles a conservative signature probe. It returns
// ok=false when the RHS cannot be safely probed (e.g., NULL, invalid query
// array shape, or mismatched payload), signaling an exact heap fallback.
func CompileLtreeArrayProbe(ctx context.Context, strategy int16, rhs Value, siglen int) (LtreeArrayProbe, bool, error) {
	if err := ctx.Err(); err != nil {
		return LtreeArrayProbe{}, false, err
	}
	if siglen < 1 || siglen > 2024 || rhs.typ == nil || rhs.null {
		return LtreeArrayProbe{}, false, nil
	}
	probe := LtreeArrayProbe{siglen: siglen, strategy: strategy}
	switch strategy {
	case 10, 11:
		if !rhs.typ.BaseType().IsLtree() || !rhs.validLtree() {
			return LtreeArrayProbe{}, false, nil
		}
		path := rhs.ltreePayload()
		if len(path.labels) != 0 {
			probe.allBits = make([]uint32, len(path.labels))
			for i, span := range path.labels {
				if i&63 == 0 {
					if err := ctx.Err(); err != nil {
						return LtreeArrayProbe{}, false, err
					}
				}
				probe.allBits[i] = ltreeSigBit(path.text[span.start:span.end], siglen)
			}
		}
		return probe, true, nil
	case 12, 13:
		if !rhs.typ.BaseType().IsLquery() || !rhs.validLquery() {
			return LtreeArrayProbe{}, false, nil
		}
		qp, err := compileLtreeLqueryProbe(ctx, rhs.lqueryPayload(), siglen)
		if err != nil {
			return LtreeArrayProbe{}, false, err
		}
		probe.queries = []ltreeLqueryProbe{qp}
		return probe, true, nil
	case 14, 15:
		if !rhs.typ.BaseType().IsLtxtquery() || !rhs.validLtxtquery() {
			return LtreeArrayProbe{}, false, nil
		}
		tq := rhs.ltxtqueryPayload()
		probe.txtNodes = make([]ltreeTxtProbeNode, len(tq.nodes))
		for i, n := range tq.nodes {
			if i&63 == 0 {
				if err := ctx.Err(); err != nil {
					return LtreeArrayProbe{}, false, err
				}
			}
			tn := ltreeTxtProbeNode{op: n.op, left: n.left, right: n.right}
			if n.op == 0 && n.flags == 0 {
				tn.hasBit = true
				tn.bit = ltreeSigBit(tq.text[n.start:n.end], siglen)
			}
			probe.txtNodes[i] = tn
		}
		probe.scratch = make([]bool, len(tq.nodes))
		return probe, true, nil
	case 16, 17:
		base := rhs.typ.BaseType()
		if !base.Concrete() || !base.IsArray() || !base.Element().IsLquery() || rhs.arrayPayload() == nil {
			return LtreeArrayProbe{}, false, nil
		}
		if rhs.ArrayRank() > 1 {
			return LtreeArrayProbe{}, false, nil
		}
		elem := base.Element()
		for i, entry := range rhs.arrayPayload().elements {
			if i&63 == 0 {
				if err := ctx.Err(); err != nil {
					return LtreeArrayProbe{}, false, err
				}
			}
			if entry.typ != elem || entry.null || !entry.validLquery() {
				return LtreeArrayProbe{}, false, nil
			}
		}
		if len(rhs.arrayPayload().elements) == 0 {
			probe.empty = true
			return probe, true, nil
		}
		probe.queries = make([]ltreeLqueryProbe, len(rhs.arrayPayload().elements))
		for i, entry := range rhs.arrayPayload().elements {
			qp, err := compileLtreeLqueryProbe(ctx, entry.lqueryPayload(), siglen)
			if err != nil {
				return LtreeArrayProbe{}, false, err
			}
			probe.queries[i] = qp
		}
		return probe, true, nil
	default:
		return LtreeArrayProbe{}, false, nil
	}
}

// Matches reports whether a row's signature may satisfy the compiled predicate.
// A nil signature represents a whole SQL NULL key and never matches strict
// gist__ltree_ops strategies.
func (p *LtreeArrayProbe) Matches(sig []byte) bool {
	if len(sig) != p.siglen || p.empty {
		return false
	}
	switch p.strategy {
	case 10, 11:
		for _, bit := range p.allBits {
			if !ltreeSigHasBit(sig, bit) {
				return false
			}
		}
		return true
	case 12, 13, 16, 17:
		for _, qp := range p.queries {
			if qp.matches(sig) {
				return true
			}
		}
		return false
	case 14, 15:
		if len(p.txtNodes) == 0 {
			return true
		}
		for i, n := range p.txtNodes {
			switch n.op {
			case '!':
				// Conservative monotone upper bound: NOT subtrees are always possible.
				p.scratch[i] = true
			case '&':
				p.scratch[i] = p.scratch[n.left] && p.scratch[n.right]
			case '|':
				p.scratch[i] = p.scratch[n.left] || p.scratch[n.right]
			default:
				if n.hasBit {
					p.scratch[i] = ltreeSigHasBit(sig, n.bit)
				} else {
					p.scratch[i] = true
				}
			}
		}
		return p.scratch[len(p.txtNodes)-1]
	default:
		return true
	}
}
