package fts

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"

	"stuntgres/internal/sqlstate"
)

// tsvectorRecvMaxPositions mirrors MAXNUMPOS; tsvectorRecvMaxWordBytes mirrors
// MAXSTRLEN, PostgreSQL's receive bound (one byte above the text parser's
// maxWordBytes), and maxStringOffset mirrors MAXSTRPOS.
const (
	tsvectorRecvMaxPositions = 256
	tsvectorRecvMaxWordBytes = 2047
)

func vectorBinaryShort() error {
	return sqlstate.New("08P01", "insufficient data left in message")
}

// ParseVectorBinary reads PostgreSQL's tsvector receive layout: int32 lexeme
// count, then per lexeme the null-terminated word, uint16 position count and
// packed weight<<14|position words. It reports how many bytes the value used so
// the framing owner can reject trailing bytes. decode converts each lexeme from
// the client encoding; the conversion's result, not the wire bytes, is stored.
func ParseVectorBinary(ctx context.Context, p []byte, decode func(string) (string, error)) (*Vector, int, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if len(p) < 4 {
		return nil, 0, vectorBinaryShort()
	}
	count := int32(binary.BigEndian.Uint32(p))
	if count < 0 || int(count) > maxStringOffset {
		return nil, 0, sqlstate.New("XX000", "invalid size of tsvector")
	}
	// Every entry needs at least its terminator and position count, so a short
	// message cannot carry more; do not trust the declared count for allocation.
	capacity := int(count)
	if room := (len(p) - 4) / 3; capacity > room {
		capacity = room
	}
	entries := make([]lexeme, 0, capacity)
	at, total := 4, 0
	for i := int32(0); i < count; i++ {
		if i&255 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, 0, err
			}
		}
		end := bytes.IndexByte(p[at:], 0)
		if end < 0 {
			return nil, 0, sqlstate.New("08P01", "invalid string in message")
		}
		word, err := decode(string(p[at : at+end]))
		if err != nil {
			return nil, 0, err
		}
		at += end + 1
		if at+2 > len(p) {
			return nil, 0, vectorBinaryShort()
		}
		npos := int(binary.BigEndian.Uint16(p[at:]))
		at += 2
		// PostgreSQL reads the word and position count before these checks.
		if len(word) == 0 {
			return nil, 0, sqlstate.New("XX000", "invalid tsvector: empty lexeme")
		}
		if len(word) > tsvectorRecvMaxWordBytes {
			return nil, 0, sqlstate.New("XX000", "invalid tsvector: lexeme too long")
		}
		if total > maxStringOffset {
			return nil, 0, sqlstate.New("XX000", "invalid tsvector: maximum total lexeme length exceeded")
		}
		if npos > tsvectorRecvMaxPositions {
			return nil, 0, sqlstate.New("XX000", "unexpected number of tsvector positions")
		}
		positions := make([]position, npos)
		for j := range positions {
			if at+2 > len(p) {
				return nil, 0, vectorBinaryShort()
			}
			bits := binary.BigEndian.Uint16(p[at:])
			at += 2
			number := bits & 0x3fff
			if j > 0 && number <= positions[j-1].number {
				return nil, 0, sqlstate.New("XX000", "position information is misordered")
			}
			positions[j] = position{number: number, weight: byte(bits >> 14)}
		}
		total += len(word)
		if npos > 0 {
			// PostgreSQL stores positions after the lexeme: short-align the
			// running total, then the count and packed position words.
			total = (total + 1) &^ 1
			total += 2 + 2*npos
		}
		entries = append(entries, lexeme{word: word, positions: positions})
	}
	if total > maxStringOffset {
		return nil, 0, sqlstate.New("XX000", "invalid tsvector: maximum total lexeme length exceeded")
	}
	vector, err := canonicalVector(ctx, entries)
	if err != nil {
		return nil, 0, err
	}
	return vector, at, nil
}

// AppendBinary writes PostgreSQL's tsvector send layout into caller-owned
// scratch. encode converts each lexeme to the client encoding and may reuse dst;
// the terminator is appended after the converted bytes, as pq_sendtext does.
func (v *Vector) AppendBinary(ctx context.Context, dst []byte, encode func([]byte, string) ([]byte, error)) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return dst, err
	}
	if !v.Valid() {
		return dst, fmt.Errorf("invalid tsvector")
	}
	start := len(dst)
	dst = binary.BigEndian.AppendUint32(dst, uint32(len(v.lexemes)))
	for i := range v.lexemes {
		if i&255 == 0 {
			if err := ctx.Err(); err != nil {
				return dst[:start], err
			}
		}
		entry := &v.lexemes[i]
		next, err := encode(dst, entry.word)
		if err != nil {
			return dst[:start], err
		}
		dst = append(next, 0)
		dst = binary.BigEndian.AppendUint16(dst, uint16(len(entry.positions)))
		for _, p := range entry.positions {
			dst = binary.BigEndian.AppendUint16(dst, uint16(p.weight)<<14|p.number)
		}
	}
	return dst, nil
}
