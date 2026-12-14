package fts

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

func vectorBinaryHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func vectorBinaryIdentity(dst []byte, word string) ([]byte, error) { return append(dst, word...), nil }
func vectorBinaryIdentityDecode(word string) (string, error)       { return word, nil }

func TestVectorBinary(t *testing.T) {
	ctx := context.Background()
	repro := vectorBinaryHex(t, "00000003636174000001c003666174000002000200047261740000018005")

	v, consumed, err := ParseVectorBinary(ctx, repro, vectorBinaryIdentityDecode)
	if err != nil || consumed != len(repro) || v.String() != `'cat':3A 'fat':2,4 'rat':5B` {
		t.Fatalf("receive: vector=%v consumed=%d err=%v", v, consumed, err)
	}
	out, err := v.AppendBinary(ctx, nil, vectorBinaryIdentity)
	if err != nil || !bytes.Equal(out, repro) {
		t.Fatalf("send: %x err=%v, want %x", out, err, repro)
	}
	// Caller-owned scratch is preserved, and a nonempty prefix is not copied away.
	out, err = v.AppendBinary(ctx, []byte{7, 9}, vectorBinaryIdentity)
	if err != nil || !bytes.Equal(out, append([]byte{7, 9}, repro...)) {
		t.Fatalf("send with scratch: %x err=%v", out, err)
	}
	// A trailing byte is left for the framing owner, not consumed here.
	if _, consumed, err := ParseVectorBinary(ctx, append(append([]byte(nil), repro...), 0), vectorBinaryIdentityDecode); err != nil || consumed != len(repro) {
		t.Fatalf("trailing byte: consumed=%d err=%v", consumed, err)
	}

	// Canonicalization: sorted lexemes, duplicate lexemes merged, max weight kept.
	v, _, err = ParseVectorBinary(ctx, vectorBinaryHex(t, "00000002726174000000636174000000"), vectorBinaryIdentityDecode)
	if err != nil || v.String() != `'cat' 'rat'` {
		t.Fatalf("sort: vector=%v err=%v", v, err)
	}
	v, _, err = ParseVectorBinary(ctx, vectorBinaryHex(t, "0000000261000001000161000001c001"), vectorBinaryIdentityDecode)
	if err != nil || v.String() != `'a':1A` {
		t.Fatalf("duplicate merge: vector=%v err=%v", v, err)
	}

	// Receive does not apply the text parser's position-0 rule; 0x3fff is the
	// largest representable position.
	v, _, err = ParseVectorBinary(ctx, vectorBinaryHex(t, "000000016100000200003fff"), vectorBinaryIdentityDecode)
	if err != nil || v.String() != `'a':0,16383` {
		t.Fatalf("position bounds: vector=%v err=%v", v, err)
	}

	v, consumed, err = ParseVectorBinary(ctx, vectorBinaryHex(t, "00000000"), vectorBinaryIdentityDecode)
	if err != nil || consumed != 4 || !v.Valid() || v.String() != "" {
		t.Fatalf("empty vector: vector=%v consumed=%d err=%v", v, consumed, err)
	}
	if out, err := v.AppendBinary(ctx, nil, vectorBinaryIdentity); err != nil || !bytes.Equal(out, []byte{0, 0, 0, 0}) {
		t.Fatalf("empty send: %x err=%v", out, err)
	}

	// PostgreSQL's binary receive bound is MAXSTRLEN (2047 bytes), one more
	// than the text parser's maxWordBytes; a full-length lexeme is valid.
	maxWord := append(bytes.Repeat([]byte{'a'}, tsvectorRecvMaxWordBytes), 0)
	maxWordValue := binary.BigEndian.AppendUint32(nil, 1)
	maxWordValue = append(maxWordValue, maxWord...)
	maxWordValue = binary.BigEndian.AppendUint16(maxWordValue, 0)
	v, consumed, err = ParseVectorBinary(ctx, maxWordValue, vectorBinaryIdentityDecode)
	if err != nil || consumed != len(maxWordValue) {
		t.Fatalf("max word: consumed=%d err=%v", consumed, err)
	}

	// The receive limit counts PostgreSQL's stored datalen: each lexeme's bytes,
	// its even alignment when positioned, and the 2+2*npos position block. 512
	// full-length lexemes with one position each stay under the raw word bytes
	// but exceed MAXSTRPOS once padded and counted with positions; duplicates
	// are rejected at that raw size before canonicalization can merge them.
	limitWords := func(fill byte, distinct bool) []byte {
		value := binary.BigEndian.AppendUint32(nil, 512)
		for i := range 512 {
			word := bytes.Repeat([]byte{fill}, tsvectorRecvMaxWordBytes)
			if distinct {
				word[len(word)-2] = byte('A' + i/26)
				word[len(word)-1] = byte('a' + i%26)
			}
			value = append(value, word...)
			value = append(value, 0)
			value = binary.BigEndian.AppendUint16(value, 1)
			value = binary.BigEndian.AppendUint16(value, 1)
		}
		return value
	}
	positionedTotal := limitWords('d', true)
	duplicateTotal := limitWords('e', false)

	// Every receive diagnostic, in released check order and wording.
	longWord := append(bytes.Repeat([]byte{'a'}, tsvectorRecvMaxWordBytes+1), 0)
	tooLong := binary.BigEndian.AppendUint32(nil, 1)
	tooLong = append(tooLong, longWord...)
	tooLong = binary.BigEndian.AppendUint16(tooLong, 0)
	hugeTotal := binary.BigEndian.AppendUint32(nil, 513)
	word := append(bytes.Repeat([]byte{'b'}, maxWordBytes), 0)
	for range 513 {
		hugeTotal = append(hugeTotal, word...)
		hugeTotal = binary.BigEndian.AppendUint16(hugeTotal, 0)
	}
	for _, tc := range []struct {
		name, code, message string
		value               []byte
	}{
		{"short count", "08P01", "insufficient data left in message", vectorBinaryHex(t, "000000")},
		{"negative count", "XX000", "invalid size of tsvector", vectorBinaryHex(t, "ffffffff")},
		{"oversized count", "XX000", "invalid size of tsvector", vectorBinaryHex(t, "00100000")},
		{"unterminated word", "08P01", "invalid string in message", vectorBinaryHex(t, "0000000161")},
		{"short position count", "08P01", "insufficient data left in message", vectorBinaryHex(t, "00000001610000")},
		{"short position", "08P01", "insufficient data left in message", vectorBinaryHex(t, "000000016100000100")},
		{"empty lexeme", "XX000", "invalid tsvector: empty lexeme", vectorBinaryHex(t, "00000001000000")},
		{"lexeme too long", "XX000", "invalid tsvector: lexeme too long", tooLong},
		{"total length exceeded", "XX000", "invalid tsvector: maximum total lexeme length exceeded", hugeTotal},
		{"positioned total length exceeded", "XX000", "invalid tsvector: maximum total lexeme length exceeded", positionedTotal},
		{"duplicate total length exceeded", "XX000", "invalid tsvector: maximum total lexeme length exceeded", duplicateTotal},
		{"too many positions", "XX000", "unexpected number of tsvector positions", vectorBinaryHex(t, "0000000161000101")},
		{"misordered positions", "XX000", "position information is misordered", vectorBinaryHex(t, "000000016100000200020002")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ParseVectorBinary(ctx, tc.value, vectorBinaryIdentityDecode)
			codecError(t, err, tc.code, tc.message)
		})
	}

	// Conversion is delegated per lexeme in both directions; the callback's
	// result, not the raw wire bytes, is what the value and the output carry.
	v, _, err = ParseVectorBinary(ctx, repro, func(word string) (string, error) {
		return strings.ToUpper(word), nil
	})
	if err != nil || v.String() != `'CAT':3A 'FAT':2,4 'RAT':5B` {
		t.Fatalf("decode callback: vector=%v err=%v", v, err)
	}
	sentinel := errors.New("decode failed")
	if _, _, err := ParseVectorBinary(ctx, repro, func(string) (string, error) { return "", sentinel }); !errors.Is(err, sentinel) {
		t.Fatalf("decode callback error lost: %v", err)
	}
	out, err = v.AppendBinary(ctx, nil, func(dst []byte, word string) ([]byte, error) {
		return append(dst, strings.ToLower(word)...), nil
	})
	if err != nil || !bytes.Equal(out, repro) {
		t.Fatalf("encode callback: %x err=%v, want %x", out, err, repro)
	}
	if partial, err := v.AppendBinary(ctx, []byte{7, 9}, func([]byte, string) ([]byte, error) { return nil, sentinel }); !errors.Is(err, sentinel) || !bytes.Equal(partial, []byte{7, 9}) {
		t.Fatalf("encode callback error: %x %v", partial, err)
	}
}
