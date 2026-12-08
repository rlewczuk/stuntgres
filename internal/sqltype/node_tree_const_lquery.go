package sqltype

import (
	"fmt"
	"hash/crc32"
)

// The pinned C-locale ltree constructor hashes ASCII-lowercased label bytes
// using PostgreSQL's traditional CRC32, not a text output or casefolded datum.
func releaseLabelCRC(s string) uint32 {
	crc := uint32(0xffffffff)
	for i := range len(s) {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		crc = crc32.IEEETable[byte(crc)^c] ^ (crc >> 8)
	}
	return ^crc
}
func releaseLabelFlags(flags byte) byte { return (flags&1)<<2 | flags&2 | (flags&4)>>2 }

func (w *releaseDatumWriter) lqueryDatum(v Value) error {
	if v.installed.lquery == nil {
		return fmt.Errorf("invalid PostgreSQL lquery Const")
	}
	p := v.installed.lquery
	origin := w.at - 4
	firstgood, global := 0, uint64(0)
	prefix := true
	for _, level := range p.levels {
		if level.negated {
			global = 1
		}
		if prefix && !level.wildcard && !level.negated && !level.counted && level.end-level.first == 1 && p.alternatives[level.first].flags == 0 {
			firstgood++
		} else {
			prefix = false
		}
	}
	if err := w.word(2, uint64(len(p.levels))); err != nil {
		return err
	}
	if err := w.word(2, uint64(firstgood)); err != nil {
		return err
	}
	if err := w.word(2, global); err != nil {
		return err
	}
	if err := w.align(origin, 8); err != nil {
		return err
	}
	for _, level := range p.levels {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		start := w.at
		size, flags := 16, uint64(0)
		for _, variant := range p.alternatives[level.first:level.end] {
			size += 8 + ((variant.end - variant.start + 7) &^ 7)
			flags |= uint64(releaseLabelFlags(variant.flags))
		}
		if level.negated {
			flags |= 0x10
		}
		if level.counted && !level.wildcard {
			flags |= 0x20
		}
		if size > 65535 {
			return fmt.Errorf("invalid PostgreSQL lquery level width")
		}
		if err := w.word(2, uint64(size)); err != nil {
			return err
		}
		if err := w.word(2, flags); err != nil {
			return err
		}
		if err := w.word(2, uint64(level.end-level.first)); err != nil {
			return err
		}
		low, high := 0, 0
		if level.counted || level.wildcard {
			low, high = level.low, level.high
		}
		if err := w.word(2, uint64(low)); err != nil {
			return err
		}
		if err := w.word(2, uint64(high)); err != nil {
			return err
		}
		if err := w.align(start, 8); err != nil {
			return err
		}
		for _, variant := range p.alternatives[level.first:level.end] {
			text := p.text[variant.start:variant.end]
			if err := w.word(4, uint64(releaseLabelCRC(text))); err != nil {
				return err
			}
			if err := w.word(2, uint64(len(text))); err != nil {
				return err
			}
			if err := w.word(1, uint64(releaseLabelFlags(variant.flags))); err != nil {
				return err
			}
			if err := w.text(text); err != nil {
				return err
			}
			if _, err := w.reserve(8 + ((len(text) + 7) &^ 7) - 7 - len(text)); err != nil {
				return err
			}
		}
		if w.at-start != size {
			return fmt.Errorf("PostgreSQL lquery level size changed")
		}
	}
	return nil
}
func (w *releaseDatumWriter) ltxtqueryDatum(v Value) error {
	if v.installed.ltxtquery == nil {
		return fmt.Errorf("invalid PostgreSQL ltxtquery Const")
	}
	p := v.installed.ltxtquery
	if err := w.word(4, uint64(len(p.nodes))); err != nil {
		return err
	}
	// The released array is reverse postfix: an operator precedes its operands
	// and left is the forward distance to the left one. Operand strings keep
	// their parse order.
	distance := 0
	offsets := make([]int, len(p.nodes))
	for i, node := range p.nodes {
		if node.op == 0 {
			offsets[i] = distance
			distance += node.end - node.start + 1
		}
	}
	for i := len(p.nodes) - 1; i >= 0; i-- {
		node := p.nodes[i]
		if err := w.ctx.Err(); err != nil {
			return err
		}
		typ, left, val := uint64(2), int64(0), uint32(0)
		length, offset, flags := 0, 0, byte(0)
		if node.op == 0 {
			text := p.text[node.start:node.end]
			val, length, offset, flags = releaseLabelCRC(text), len(text), offsets[i], releaseLabelFlags(node.flags)
		} else {
			typ, val, left = 3, uint32(node.op), int64(i-node.left)
			if node.op == '!' {
				left = 1
			}
		}
		if length > 255 || offset > 65535 || left < 0 || left > 32767 {
			return fmt.Errorf("invalid PostgreSQL ltxtquery operand layout")
		}
		if err := w.word(2, typ); err != nil {
			return err
		}
		if err := w.word(2, uint64(left)); err != nil {
			return err
		}
		if err := w.word(4, uint64(val)); err != nil {
			return err
		}
		if err := w.word(1, uint64(flags)); err != nil {
			return err
		}
		if err := w.word(1, uint64(length)); err != nil {
			return err
		}
		if err := w.word(2, uint64(offset)); err != nil {
			return err
		}
	}
	for _, node := range p.nodes {
		if node.op != 0 {
			continue
		}
		if err := w.text(p.text[node.start:node.end]); err != nil {
			return err
		}
		if err := w.word(1, 0); err != nil {
			return err
		}
	}
	return nil
}
