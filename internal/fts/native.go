package fts

import (
	"context"
	"fmt"
	"strings"
)

func nativeLayoutError() error { return fmt.Errorf("stuntgres: unsafe PostgreSQL native datum layout") }

// ReadNativeVector reads the REL_18_6 amd64 TSVector payload after the varlena
// header. It preserves physical lexeme and position order without canonicalizing.
func ReadNativeVector(ctx context.Context, p string) (*Vector, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(p) < 4 {
		return nil, nativeLayoutError()
	}
	count := int(int32(nativeLE32(p)))
	if count < 0 || count > (len(p)-4)/4 {
		return nil, nativeLayoutError()
	}
	data := p[4+count*4:]
	words := make([]lexeme, count)
	for i := range words {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		word := nativeLE32(p[4+i*4:])
		length, at := int(word>>1&0x7ff), int(word>>12)
		if at > len(data) || length > len(data)-at {
			return nil, nativeLayoutError()
		}
		words[i].word = data[at : at+length]
		if word&1 == 0 {
			continue
		}
		pos := (at + length + 1) &^ 1
		if pos > len(data)-2 {
			return nil, nativeLayoutError()
		}
		n := int(nativeLE16(data[pos:]))
		pos += 2
		if n > (len(data)-pos)/2 {
			return nil, nativeLayoutError()
		}
		positions := make([]position, n)
		for j := range positions {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			bits := nativeLE16(data[pos+j*2:])
			positions[j] = position{number: bits & 0x3fff, weight: byte(bits >> 14)}
		}
		words[i].positions = positions
	}
	return renderVector(ctx, words)
}

func nativeLE16(p string) uint16 { return uint16(p[0]) | uint16(p[1])<<8 }
func nativeLE32(p string) uint32 { return uint32(nativeLE16(p)) | uint32(nativeLE16(p[2:]))<<16 }

// ReadNativeQuery mirrors tsqueryout's sequential prefix traversal, which reads
// right then left subtrees and ignores qoperator.left and operand CRC.
func ReadNativeQuery(ctx context.Context, p string) (*Query, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(p) < 4 {
		return nil, nativeLayoutError()
	}
	count := int(int32(nativeLE32(p)))
	if count < 0 || count > (len(p)-4)/12 {
		return nil, nativeLayoutError()
	}
	if count == 0 {
		return &Query{root: -1}, nil
	}
	data := p[4+count*12:]
	nodes := make([]queryNode, 0, count)
	at := 0
	var decode func() (int, error)
	decode = func() (int, error) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if at >= count {
			return 0, nativeLayoutError()
		}
		pos := 4 + at*12
		at++
		n := queryNode{op: 'v'}
		switch p[pos] {
		case 1:
			word := nativeLE32(p[pos+8:])
			offset := int(word >> 12)
			if offset >= len(data) {
				return 0, nativeLayoutError()
			}
			length := strings.IndexByte(data[offset:], 0)
			if length < 0 {
				return 0, nativeLayoutError()
			}
			n.word, n.mask, n.prefix = data[offset:offset+length], p[pos+1], p[pos+2] != 0
		case 2:
			switch p[pos+1] {
			case 1:
				n.op = '!'
			case 2:
				n.op = '&'
			case 3:
				n.op = '|'
			case 4:
				n.op = '<'
			default:
				return 0, nativeLayoutError()
			}
			n.distance = nativeLE16(p[pos+2:])
			var err error
			n.right, err = decode()
			if err != nil {
				return 0, err
			}
			if n.op != '!' {
				n.left, err = decode()
				if err != nil {
					return 0, err
				}
			}
		default:
			return 0, nativeLayoutError()
		}
		nodes = append(nodes, n)
		return len(nodes) - 1, nil
	}
	root, err := decode()
	if err != nil {
		return nil, err
	}
	if at != count {
		return nil, nativeLayoutError()
	}
	q := &Query{nodes: nodes, root: root}
	q.text, err = q.render(ctx, false)
	return q, err
}
