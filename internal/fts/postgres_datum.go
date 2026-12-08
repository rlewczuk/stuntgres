package fts

import (
	"context"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"math"
)

// postgresDatumWriter writes the released linux/amd64 datum body (the calling
// type owner supplies the four-byte varlena header). A nil destination measures
// exactly the same traversal; no semantic parsing, output or evaluation occurs.
type postgresDatumWriter struct {
	ctx context.Context
	dst []byte
	at  int
}

func (w *postgresDatumWriter) reserve(n int) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if n < 0 || n > math.MaxInt32-w.at {
		return 0, fmt.Errorf("PostgreSQL text-search datum too large")
	}
	at := w.at
	w.at += n
	if w.dst != nil {
		if w.at > len(w.dst) {
			return 0, fmt.Errorf("PostgreSQL text-search datum destination too short")
		}
		clear(w.dst[at:w.at])
	}
	return at, nil
}
func (w *postgresDatumWriter) word(n int, bits uint64) error {
	at, err := w.reserve(n)
	if err != nil {
		return err
	}
	if w.dst != nil {
		for i := range n {
			w.dst[at+i] = byte(bits)
			bits >>= 8
		}
	}
	return nil
}
func (w *postgresDatumWriter) text(s string) error {
	for i := 0; i < len(s); i += 1024 {
		end := min(i+1024, len(s))
		at, err := w.reserve(end - i)
		if err != nil {
			return err
		}
		if w.dst != nil {
			copy(w.dst[at:], s[i:end])
		}
	}
	return nil
}

// WritePostgresDatum fills caller-owned storage, or measures when dst is nil.
// Vector's immutable semantic arena is never exposed or modified.
func (v *Vector) WritePostgresDatum(ctx context.Context, dst []byte) (int, error) {
	if !v.Valid() {
		return 0, fmt.Errorf("invalid PostgreSQL tsvector datum")
	}
	w := postgresDatumWriter{ctx: ctx, dst: dst}
	if err := w.word(4, uint64(len(v.lexemes))); err != nil {
		return 0, err
	}
	entries, err := w.reserve(4 * len(v.lexemes))
	if err != nil {
		return 0, err
	}
	base := w.at
	for i, lexeme := range v.lexemes {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		offset := w.at - base
		if len(lexeme.word) > 2047 || offset > 1048575 {
			return 0, fmt.Errorf("invalid PostgreSQL tsvector word layout")
		}
		entry := uint32(offset)<<12 | uint32(len(lexeme.word))<<1
		if len(lexeme.positions) != 0 {
			entry |= 1
		}
		if dst != nil {
			binary.LittleEndian.PutUint32(dst[entries+4*i:], entry)
		}
		if err := w.text(lexeme.word); err != nil {
			return 0, err
		}
		if len(lexeme.positions) != 0 {
			if _, err := w.reserve((-(w.at - base)) & 1); err != nil {
				return 0, err
			}
			if err := w.word(2, uint64(len(lexeme.positions))); err != nil {
				return 0, err
			}
			for _, position := range lexeme.positions {
				if err := w.word(2, uint64(position.number)|uint64(position.weight)<<14); err != nil {
					return 0, err
				}
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return w.at, nil
}

// WritePostgresDatum preserves every operand occurrence and association. The
// released array is reverse postfix (root, right, left); operand strings remain
// in original parse order. Legacy CRC deliberately uses the historic table in
// the high-byte direction, not the traditional CRC used by ltree.
func (q *Query) WritePostgresDatum(ctx context.Context, dst []byte) (int, error) {
	if !q.Valid() {
		return 0, fmt.Errorf("invalid PostgreSQL tsquery datum")
	}
	w := postgresDatumWriter{ctx: ctx, dst: dst}
	if err := w.word(4, uint64(len(q.nodes))); err != nil {
		return 0, err
	}
	distance := 0
	for _, node := range q.nodes {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if node.op == 'v' {
			distance += len(node.word) + 1
		}
	}
	for i := len(q.nodes) - 1; i >= 0; i-- {
		node := q.nodes[i]
		if node.op == 'v' {
			distance -= len(node.word) + 1
			if len(node.word) >= 2047 || distance >= 1048575 {
				return 0, fmt.Errorf("invalid PostgreSQL tsquery operand layout")
			}
			if err := w.word(1, 1); err != nil {
				return 0, err
			}
			if err := w.word(1, uint64(node.mask)); err != nil {
				return 0, err
			}
			prefix := uint64(0)
			if node.prefix {
				prefix = 1
			}
			if err := w.word(1, prefix); err != nil {
				return 0, err
			}
			if err := w.word(1, 0); err != nil {
				return 0, err
			}
			crc := uint32(0xffffffff)
			for j := range len(node.word) {
				crc = crc32.IEEETable[byte(crc>>24)^node.word[j]] ^ crc<<8
			}
			if err := w.word(4, uint64(^crc)); err != nil {
				return 0, err
			}
			if err := w.word(4, uint64(len(node.word))|uint64(distance)<<12); err != nil {
				return 0, err
			}
		} else {
			operator := byte(0)
			switch node.op {
			case '!':
				operator = 1
			case '&':
				operator = 2
			case '|':
				operator = 3
			case '<':
				operator = 4
			}
			if operator == 0 {
				return 0, fmt.Errorf("invalid PostgreSQL tsquery operator")
			}
			if err := w.word(1, 2); err != nil {
				return 0, err
			}
			if err := w.word(1, uint64(operator)); err != nil {
				return 0, err
			}
			if err := w.word(2, uint64(node.distance)); err != nil {
				return 0, err
			}
			left := i - node.left
			if node.op == '!' {
				left = 1
			}
			if err := w.word(4, uint64(left)); err != nil {
				return 0, err
			}
			if err := w.word(4, 0); err != nil {
				return 0, err
			}
		}
	}
	for _, node := range q.nodes {
		if node.op != 'v' {
			continue
		}
		if err := w.text(node.word); err != nil {
			return 0, err
		}
		if err := w.word(1, 0); err != nil {
			return 0, err
		}
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return w.at, nil
}
