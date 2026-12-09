// Package trgm owns the packed UTF8/C pg_trgm alphabet and key extraction.
package trgm

// Extraction is adapted from PostgreSQL REL_18_6, contrib/pg_trgm/trgm_op.c.
//
// Portions Copyright (c) 1996-2025, PostgreSQL Global Development Group
// Portions Copyright (c) 1994, The Regents of the University of California
//
// Permission to use, copy, modify, and distribute this software and its
// documentation for any purpose, without fee, and without a written agreement
// is hereby granted, provided that the above copyright notice and this
// paragraph and the following two paragraphs appear in all copies.
//
// IN NO EVENT SHALL THE UNIVERSITY OF CALIFORNIA BE LIABLE TO ANY PARTY FOR
// DIRECT, INDIRECT, SPECIAL, INCIDENTAL, OR CONSEQUENTIAL DAMAGES, INCLUDING
// LOST PROFITS, ARISING OUT OF THE USE OF THIS SOFTWARE AND ITS
// DOCUMENTATION, EVEN IF THE UNIVERSITY OF CALIFORNIA HAS BEEN ADVISED OF THE
// POSSIBILITY OF SUCH DAMAGE.
//
// THE UNIVERSITY OF CALIFORNIA SPECIFICALLY DISCLAIMS ANY WARRANTIES,
// INCLUDING, BUT NOT LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY
// AND FITNESS FOR A PARTICULAR PURPOSE. THE SOFTWARE PROVIDED HEREUNDER IS
// ON AN "AS IS" BASIS, AND THE UNIVERSITY OF CALIFORNIA HAS NO OBLIGATIONS TO
// PROVIDE MAINTENANCE, SUPPORT, UPDATES, ENHANCEMENTS, OR MODIFICATIONS.

import (
	"context"
	"slices"
)

const (
	Left uint8 = 1 << iota
	Right
)

func word(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

func push(rolling uint32, c byte) uint32 {
	if c >= 'A' && c <= 'Z' {
		c += 'a' - 'A'
	}
	return (rolling<<8 | uint32(c)) & 0xffffff
}

// Positional retains occurrences in source order. Bounds, when demanded, mark
// full-word edges; arbitrary extents must never acquire new padding.
func Positional(ctx context.Context, text string, strict bool) ([]uint32, []uint8, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	var keys []uint32
	var bounds []uint8
	for i := 0; i < len(text); {
		if i&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
		}
		if !word(text[i]) {
			i++
			continue
		}
		if keys == nil {
			// A separating byte pays for each extra trigram after the first word.
			keys = make([]uint32, 0, len(text)+1)
			if strict {
				bounds = make([]uint8, 0, len(text)+1)
			}
		}
		start := len(keys)
		rolling := uint32(' ')<<8 | uint32(' ')
		for i < len(text) && word(text[i]) {
			if i&1023 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, nil, err
				}
			}
			rolling = push(rolling, text[i])
			keys = append(keys, rolling)
			if strict {
				bounds = append(bounds, 0)
			}
			i++
		}
		keys = append(keys, push(rolling, ' '))
		if strict {
			bounds = append(bounds, Right)
			bounds[start] |= Left
		}
	}
	return keys, bounds, nil
}

// Distinct returns owned, sorted, distinct keys, most-significant byte first.
func Distinct(ctx context.Context, text string) ([]uint32, error) {
	keys, _, err := Positional(ctx, text, false)
	if err != nil {
		return nil, err
	}
	return SortDistinct(keys), nil
}

// SortDistinct sorts and compacts the caller's key slice in place.
func SortDistinct(keys []uint32) []uint32 {
	slices.Sort(keys)
	return slices.Compact(keys)
}

// LiteralRun accumulates unpadded keys. The zero state denotes an unknown word
// boundary, so no key crosses a wildcard or another unknown character.
type LiteralRun struct {
	rolling uint32
	length  uint8
}

func (r *LiteralRun) Append(keys []uint32, c rune) []uint32 {
	if c < 0 || c >= 128 || !word(byte(c)) {
		*r = LiteralRun{}
		return keys
	}
	r.rolling = push(r.rolling, byte(c))
	if r.length < 2 {
		r.length++
		return keys
	}
	return append(keys, r.rolling)
}
