package spq

import (
	"bytes"
	"testing"
)

// Each call gets private storage, including spare capacity, to witness both
// nonmutation and independent output ownership even when no escaping is needed.
func escapeInput(t *testing.T, input []byte, call func([]byte) []byte) []byte {
	t.Helper()
	var from []byte
	if input != nil {
		from = make([]byte, len(input), len(input)+16)
		copy(from, input)
	}
	before := bytes.Clone(from[:cap(from)])
	got := call(from)
	if !bytes.Equal(from[:cap(from)], before) {
		t.Fatalf("input mutated: got %x, want %x", from[:cap(from)], before)
	}
	result := bytes.Clone(got)
	for i := range from[:cap(from)] {
		from[:cap(from)][i] ^= 0xff
	}
	if !bytes.Equal(got, result) {
		t.Fatalf("output aliases input: got %x, want %x", got, result)
	}
	return got
}

func TestSPQEscapeString(t *testing.T) {
	if ErrIncompleteMultibyte.Error() != "incomplete multibyte character" {
		t.Fatalf("incomplete sentinel text = %q", ErrIncompleteMultibyte.Error())
	}
	if ErrInvalidMultibyte.Error() != "invalid multibyte character" {
		t.Fatalf("invalid sentinel text = %q", ErrInvalidMultibyte.Error())
	}
	cases := []struct {
		name       string
		encoding   int
		from, want []byte
		err        error
	}{
		{"nil", 6, nil, nil, nil},
		{"empty", 6, []byte{}, []byte{}, nil},
		{"nul", 6, []byte{0x61, 0, 0xff}, []byte{0x61}, nil},
		{"utf8", 6, []byte{0xc2, 0xa2, 0xef, 0xbf, 0xbd}, []byte{0xc2, 0xa2, 0xef, 0xbf, 0xbd}, nil},
		{"invalid-quote", 6, []byte{0xff, 0x27}, []byte{0xc0, 0x20, 0x27, 0x27}, ErrInvalidMultibyte},
		{"short-three", 6, []byte{0xe2, 0x82}, []byte{0xc0, 0x20, 0xc0, 0x20}, ErrIncompleteMultibyte},
		{"short-before-quote", 6, []byte{0xe2, 0x27}, []byte{0xc0, 0x20, 0x27, 0x27}, ErrIncompleteMultibyte},
		{"first-error", 6, []byte{0xff, 0xe2}, []byte{0xc0, 0x20, 0xc0, 0x20}, ErrInvalidMultibyte},
		{"latin1", 8, []byte{0xff}, []byte{0xff}, nil},
		{"euc-invalid", 1, []byte{0xa1, 0x20}, []byte{0x8d, 0x20, 0x20}, ErrInvalidMultibyte},
		{"sjis-trail", 35, []byte{0x81, 0x5c}, []byte{0x81, 0x5c}, nil},
		{"short-four", 6, []byte{0xf0, 0x9f, 0x92}, []byte{0xc0, 0x20, 0xc0, 0x20, 0xc0, 0x20}, ErrIncompleteMultibyte},
		{"full-four", 6, []byte{0xf0, 0x9f, 0x92, 0xa9}, []byte{0xf0, 0x9f, 0x92, 0xa9}, nil},
	}
	for _, tc := range cases {
		for _, standard := range []bool{true, false} {
			t.Run(tc.name+map[bool]string{true: "/standard", false: "/nonstandard"}[standard], func(t *testing.T) {
				got := escapeInput(t, tc.from, func(from []byte) []byte {
					out, err := EscapeString(tc.encoding, standard, from)
					if err != tc.err {
						t.Fatalf("error = %v, want sentinel %v", err, tc.err)
					}
					return out
				})
				if !bytes.Equal(got, tc.want) {
					t.Fatalf("got %x, want %x", got, tc.want)
				}
			})
		}
	}
	for _, tc := range []struct {
		standard bool
		want     string
	}{
		{true, "a''b\\c"}, {false, "a''b\\\\c"},
	} {
		got := escapeInput(t, []byte("a'b\\c"), func(from []byte) []byte {
			out, err := EscapeString(6, tc.standard, from)
			if err != nil {
				t.Fatal(err)
			}
			return out
		})
		if !bytes.Equal(got, []byte(tc.want)) {
			t.Fatalf("got %x, want %x", got, tc.want)
		}
	}
	t.Run("multibyte-no-copy", func(t *testing.T) {
		from := []byte{0xc2, 0xa2, 0xef, 0xbf, 0xbd}
		before := bytes.Clone(from)
		var width int
		var err error
		allocs := testing.AllocsPerRun(100, func() { width, err = mbCheck(6, from) })
		if width != 2 || err != nil {
			t.Fatalf("mbCheck = %d, %v", width, err)
		}
		if allocs != 0 {
			t.Fatalf("mbCheck allocated %g times, want zero", allocs)
		}
		if !bytes.Equal(from, before) {
			t.Fatalf("mbCheck mutated input: %x, want %x", from, before)
		}
	})
}

func TestSPQEscapeLiteral(t *testing.T)    { testEscapeQuoted(t, true) }
func TestSPQEscapeIdentifier(t *testing.T) { testEscapeQuoted(t, false) }

func testEscapeQuoted(t *testing.T, literal bool) {
	t.Helper()
	cases := []struct {
		name                      string
		encoding                  int
		from, literal, identifier []byte
		err                       error
	}{
		{"ascii", 6, []byte("abc"), []byte("'abc'"), []byte("\"abc\""), nil},
		{"quote", 6, []byte("a'b"), []byte("'a''b'"), []byte("\"a'b\""), nil},
		{"double-quote", 6, []byte("a\"b"), []byte("'a\"b'"), []byte("\"a\"\"b\""), nil},
		{"slash", 6, []byte("a\\b"), []byte(" E'a\\\\b'"), []byte("\"a\\b\""), nil},
		{"nil", 6, nil, []byte("''"), []byte("\"\""), nil},
		{"empty", 6, []byte{}, []byte("''"), []byte("\"\""), nil},
		{"nul", 6, []byte{0x61, 0, 0xff}, []byte("'a'"), []byte("\"a\""), nil},
		{"invalid", 6, []byte{0xff}, nil, nil, ErrInvalidMultibyte},
		{"initial-short", 6, []byte{0xe2, 0x82}, nil, nil, ErrIncompleteMultibyte},
		{"later-short-invalid", 6, []byte{0xc2, 0xa2, 0xe2, 0x82}, nil, nil, ErrInvalidMultibyte},
		{"ascii-initial-short", 6, []byte{0x61, 0xe2, 0x82}, nil, nil, ErrIncompleteMultibyte},
		{"later-invalid", 6, []byte{0xc2, 0xa2, 0xff}, nil, nil, ErrInvalidMultibyte},
		{"utf8", 6, []byte{0xc2, 0xa2, 0xef, 0xbf, 0xbd}, []byte{0x27, 0xc2, 0xa2, 0xef, 0xbf, 0xbd, 0x27}, []byte{0x22, 0xc2, 0xa2, 0xef, 0xbf, 0xbd, 0x22}, nil},
		{"sjis-trail", 35, []byte{0x81, 0x5c}, []byte{0x27, 0x81, 0x5c, 0x27}, []byte{0x22, 0x81, 0x5c, 0x22}, nil},
		{"big5-single-trail", 36, []byte{0x81, 0x27}, []byte{0x27, 0x81, 0x27, 0x27}, []byte{0x22, 0x81, 0x27, 0x22}, nil},
		{"big5-double-trail", 36, []byte{0x81, 0x22}, []byte{0x27, 0x81, 0x22, 0x27}, []byte{0x22, 0x81, 0x22, 0x22}, nil},
		{"sjis-real-slash", 35, []byte{0x81, 0x5c, 0x5c}, []byte{0x20, 0x45, 0x27, 0x81, 0x5c, 0x5c, 0x5c, 0x27}, []byte{0x22, 0x81, 0x5c, 0x5c, 0x22}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := tc.identifier
			if literal {
				want = tc.literal
			}
			got := escapeInput(t, tc.from, func(from []byte) []byte {
				var out []byte
				var err error
				if literal {
					out, err = EscapeLiteral(tc.encoding, from)
				} else {
					out, err = EscapeIdentifier(tc.encoding, from)
				}
				if err != tc.err {
					t.Fatalf("error = %v, want sentinel %v", err, tc.err)
				}
				if err != nil && out != nil {
					t.Fatalf("error output = %x, want nil", out)
				}
				return out
			})
			if !bytes.Equal(got, want) {
				t.Fatalf("got %x, want %x", got, want)
			}
		})
	}
}

func TestSPQEscapeBytea(t *testing.T) {
	cases := []struct {
		name                                                           string
		from                                                           []byte
		hexStandard, hexNonstandard, escapeStandard, escapeNonstandard string
	}{
		{"nil", nil, `\x`, `\\x`, "", ""},
		{"empty", []byte{}, `\x`, `\\x`, "", ""},
		{"combined", []byte{0, 0x27, 0x5c, 0xff}, `\x00275cff`, `\\x00275cff`, `\000''\\\377`, `\\000''\\\\\\377`},
		{"zero", []byte{0}, `\x00`, `\\x00`, `\000`, `\\000`},
		{"high", []byte{0xff}, `\xff`, `\\xff`, `\377`, `\\377`},
		{"quote", []byte{0x27}, `\x27`, `\\x27`, `''`, `''`},
		{"slash", []byte{0x5c}, `\x5c`, `\\x5c`, `\\`, `\\\\`},
		{"printable-boundaries", []byte{0x20, 0x7e}, `\x207e`, `\\x207e`, " ~", " ~"},
		{"nonprintable-boundaries", []byte{0x1f, 0x7f}, `\x1f7f`, `\\x1f7f`, `\037\177`, `\\037\\177`},
	}
	for _, tc := range cases {
		for _, mode := range []struct {
			name          string
			standard, hex bool
			want          string
		}{
			{"hex-standard", true, true, tc.hexStandard},
			{"hex-nonstandard", false, true, tc.hexNonstandard},
			{"escape-standard", true, false, tc.escapeStandard},
			{"escape-nonstandard", false, false, tc.escapeNonstandard},
		} {
			t.Run(tc.name+"/"+mode.name, func(t *testing.T) {
				got := escapeInput(t, tc.from, func(from []byte) []byte { return EscapeBytea(mode.standard, mode.hex, from) })
				if !bytes.Equal(got, []byte(mode.want)) {
					t.Fatalf("got %x, want %x", got, mode.want)
				}
			})
		}
	}
}

func TestSPQUnescapeBytea(t *testing.T) {
	cases := []struct {
		name       string
		from, want []byte
	}{
		{"nil", nil, nil}, {"empty", []byte{}, []byte{}},
		{"mixed-hex", []byte(`\xDeAdBEEF`), []byte{0xde, 0xad, 0xbe, 0xef}},
		{"lower-hex", []byte(`\xdeadbeef`), []byte{0xde, 0xad, 0xbe, 0xef}},
		{"odd", []byte(`\x123`), []byte{0x12}},
		{"invalid-first", []byte(`\xg123`), []byte{0x12}},
		{"invalid-second", []byte(`\x1g23`), []byte{0x23}},
		{"space-second", []byte(`\x1 23`), []byte{0x23}},
		{"invalid-tail", []byte(`\xg`), []byte{}},
		{"single-nibble", []byte(`\x1`), []byte{}},
		{"decoded-zero", []byte(`\x410042`), []byte{0x41, 0, 0x42}},
		{"raw-nul", []byte{0x41, 0, 0x42}, []byte{0x41}},
		{"hex-nul", []byte{'\\', 'x', '4', '1', 0, '4', '2'}, []byte{0x41}},
		{"uppercase-prefix", []byte(`\X41`), []byte("X41")},
		{"slashes", []byte(`\\`), []byte{0x5c}},
		{"octal-zero", []byte(`\000`), []byte{0}},
		{"octal-max", []byte(`\377`), []byte{0xff}},
		{"octal-ascii", []byte(`\101`), []byte{0x41}},
		{"unknown-escape", []byte(`\q`), []byte("q")},
		{"octal-overflow", []byte(`\400`), []byte("400")},
		{"octal-invalid-third", []byte(`\378`), []byte("378")},
		{"octal-short", []byte(`\12`), []byte("12")},
		{"final-slash", []byte(`\`), []byte{}},
		{"ascii-final-slash", []byte(`a\`), []byte("a")},
		{"quotes-not-collapsed", []byte(`''`), []byte{0x27, 0x27}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := escapeInput(t, tc.from, UnescapeBytea)
			if tc.from == nil && got != nil {
				t.Fatalf("nil input output = %x, want nil", got)
			}
			if !bytes.Equal(got, tc.want) {
				t.Fatalf("got %x, want %x", got, tc.want)
			}
		})
	}
	for _, tc := range []struct {
		name    string
		hex     bool
		from    []byte
		escaped string
		decoded []byte
	}{
		{"hex-roundtrip", true, []byte{0, 0x27, 0x5c, 0xff, 0x41}, `\x00275cff41`, []byte{0, 0x27, 0x5c, 0xff, 0x41}},
		{"escape-roundtrip", false, []byte{0, 0x5c, 0xff, 0x41}, `\000\\\377A`, []byte{0, 0x5c, 0xff, 0x41}},
		{"quote-layer-limitation", false, []byte{0x27}, `''`, []byte{0x27, 0x27}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			escaped := escapeInput(t, tc.from, func(from []byte) []byte { return EscapeBytea(true, tc.hex, from) })
			if !bytes.Equal(escaped, []byte(tc.escaped)) {
				t.Fatalf("escaped %x, want %x", escaped, tc.escaped)
			}
			decoded := escapeInput(t, escaped, UnescapeBytea)
			if !bytes.Equal(decoded, tc.decoded) {
				t.Fatalf("decoded %x, want %x", decoded, tc.decoded)
			}
		})
	}
}
