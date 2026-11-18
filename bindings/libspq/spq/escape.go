package spq

import (
	"bytes"
	"errors"
	"unsafe"

	"stuntgres/internal/sqltype/pgencoding18"
)

var ErrIncompleteMultibyte = errors.New("incomplete multibyte character")
var ErrInvalidMultibyte = errors.New("invalid multibyte character")

func mbCheck(encoding int, rest []byte) (n int, err error) {
	// Callers supply nonempty rest. The temporary view is only read by the
	// synchronous kernels; neither it nor the kernels mutate or retain rest.
	view := unsafe.String(unsafe.SliceData(rest), len(rest))
	n = pgencoding18.Length(encoding, view)
	if n > len(rest) {
		return n, ErrIncompleteMultibyte
	}
	if pgencoding18.Verify(encoding, view[:n]) == -1 {
		return n, ErrInvalidMultibyte
	}
	return n, nil
}

func escapeText(s []byte) []byte {
	if i := bytes.IndexByte(s, 0); i >= 0 {
		return s[:i]
	}
	return s
}

// EscapeString escapes SQL string content, returning output even on encoding errors.
func EscapeString(encoding int, stdStrings bool, from []byte) (to []byte, err error) {
	from = escapeText(from)
	to = make([]byte, 0, len(from)*2)
	for i := 0; i < len(from); {
		c := from[i]
		if c >= 0x80 {
			n, problem := mbCheck(encoding, from[i:])
			if problem != nil {
				marker := byte(0x8d)
				if encoding == 6 {
					marker = 0xc0
				}
				to = append(to, marker, 0x20)
				if err == nil {
					err = problem
				}
				i++
			} else {
				to = append(to, from[i:i+n]...)
				i += n
			}
			continue
		}
		if c == '\'' || c == '\\' && !stdStrings {
			to = append(to, c)
		}
		to = append(to, c)
		i++
	}
	return to, err
}

// EscapeLiteral returns a quoted SQL literal, including an E prefix when needed.
func EscapeLiteral(encoding int, s []byte) ([]byte, error) {
	return escapeQuoted(encoding, s, '\'', true)
}

// EscapeIdentifier returns a double-quoted SQL identifier.
func EscapeIdentifier(encoding int, s []byte) ([]byte, error) {
	return escapeQuoted(encoding, s, '"', false)
}

func escapeQuoted(encoding int, s []byte, quote byte, literal bool) ([]byte, error) {
	s = escapeText(s)
	extra := 0
	backslash := false
	seenMultibyte := false
	for i := 0; i < len(s); {
		c := s[i]
		if c >= 0x80 {
			n, err := mbCheck(encoding, s[i:])
			if err != nil {
				if seenMultibyte {
					err = ErrInvalidMultibyte
				}
				return nil, err
			}
			seenMultibyte = true
			i += n
			continue
		}
		if c == quote || literal && c == '\\' {
			extra++
		}
		if literal && c == '\\' {
			backslash = true
		}
		i++
	}
	size := len(s) + extra + 2
	if backslash {
		size += 2
	}
	to := make([]byte, 0, size)
	if backslash {
		to = append(to, ' ', 'E')
	}
	to = append(to, quote)
	for i := 0; i < len(s); {
		c := s[i]
		if c >= 0x80 {
			// The validated input stays unchanged; this temporary read-only
			// view is consumed synchronously by Length and never retained.
			view := unsafe.String(unsafe.SliceData(s[i:]), len(s)-i)
			n := pgencoding18.Length(encoding, view)
			to = append(to, s[i:i+n]...)
			i += n
			continue
		}
		if c == quote || literal && c == '\\' {
			to = append(to, c)
		}
		to = append(to, c)
		i++
	}
	return append(to, quote), nil
}

// EscapeBytea encodes every input byte for the selected SQL string layer.
func EscapeBytea(stdStrings, hex bool, from []byte) []byte {
	if hex {
		const digits = "0123456789abcdef"
		prefix := 2
		if !stdStrings {
			prefix++
		}
		to := make([]byte, 0, prefix+2*len(from))
		if !stdStrings {
			to = append(to, '\\')
		}
		to = append(to, '\\', 'x')
		for _, c := range from {
			to = append(to, digits[c>>4], digits[c&15])
		}
		return to
	}
	width := 4
	if !stdStrings {
		width = 5
	}
	to := make([]byte, 0, len(from)*width)
	for _, c := range from {
		switch {
		case c < 0x20 || c > 0x7e:
			if !stdStrings {
				to = append(to, '\\')
			}
			to = append(to, '\\', '0'+(c>>6), '0'+((c>>3)&7), '0'+(c&7))
		case c == '\'':
			to = append(to, c, c)
		case c == '\\':
			to = append(to, c, c)
			if !stdStrings {
				to = append(to, c, c)
			}
		default:
			to = append(to, c)
		}
	}
	return to
}

func escapeHexDigit(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

// UnescapeBytea permissively decodes hex or legacy bytea text, stopping at NUL.
func UnescapeBytea(text []byte) []byte {
	if text == nil {
		return nil
	}
	text = escapeText(text)
	if len(text) >= 2 && text[0] == '\\' && text[1] == 'x' {
		to := make([]byte, 0, (len(text)-2)/2)
		for i := 2; i < len(text); {
			hi, ok := escapeHexDigit(text[i])
			i++
			if !ok {
				continue
			}
			if i == len(text) {
				break
			}
			lo, ok := escapeHexDigit(text[i])
			i++
			if ok {
				to = append(to, hi<<4|lo)
			}
		}
		return to
	}
	to := make([]byte, 0, len(text))
	for i := 0; i < len(text); {
		if text[i] != '\\' {
			to = append(to, text[i])
			i++
			continue
		}
		i++
		if i < len(text) && text[i] == '\\' {
			to = append(to, '\\')
			i++
		} else if len(text)-i >= 3 && text[i] >= '0' && text[i] <= '3' &&
			text[i+1] >= '0' && text[i+1] <= '7' && text[i+2] >= '0' && text[i+2] <= '7' {
			to = append(to, (text[i]-'0')<<6|(text[i+1]-'0')<<3|(text[i+2]-'0'))
			i += 3
		}
	}
	return to
}
