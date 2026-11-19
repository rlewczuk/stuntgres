package spq

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"stuntgres/internal/sqltype/pgencoding18"
)

// FormatError renders error or notice fields as libpq does. query is the text kept for
// LINE display ("" when none); isError selects the CONTEXT rule.
func FormatError(fields []ErrorField, query string, encoding int, isError bool,
	v Verbosity, cv ContextVisibility) string {
	var out strings.Builder
	if s, ok := field(fields, 'S'); ok {
		out.WriteString(s)
		out.WriteString(":  ")
	}
	if v == ErrorsSQLState {
		if s, ok := field(fields, 'C'); ok {
			out.WriteString(s)
			out.WriteByte('\n')
			return out.String()
		}
		v = ErrorsTerse
	}
	if v == ErrorsVerbose {
		if s, ok := field(fields, 'C'); ok {
			out.WriteString(s)
			out.WriteString(": ")
		}
	}
	message, _ := field(fields, 'M')
	out.WriteString(message)
	var text, position string
	if p, ok := field(fields, 'P'); ok {
		if v != ErrorsTerse && query != "" {
			text, position = query, p
		} else {
			out.WriteString(" at character ")
			out.WriteString(p)
		}
	} else if p, ok := field(fields, 'p'); ok {
		q, present := field(fields, 'q')
		if v != ErrorsTerse && present {
			text, position = q, p
		} else {
			out.WriteString(" at character ")
			out.WriteString(p)
		}
	}
	out.WriteByte('\n')
	if v != ErrorsTerse {
		if pos := leadingInt(position); pos > 0 {
			out.WriteString(positionDisplay(text, pos, encoding))
		}
		for _, item := range [...]struct {
			code  byte
			label string
		}{
			{'D', "DETAIL:  "}, {'H', "HINT:  "}, {'q', "QUERY:  "}, {'W', "CONTEXT:  "},
		} {
			if item.code == 'W' && cv != ShowContextAlways && !(cv == ShowContextErrors && isError) {
				continue
			}
			if s, ok := field(fields, item.code); ok {
				out.WriteString(item.label)
				out.WriteString(s)
				out.WriteByte('\n')
			}
		}
	}
	if v == ErrorsVerbose {
		for _, item := range [...]struct {
			code  byte
			label string
		}{
			{'s', "SCHEMA NAME:  "}, {'t', "TABLE NAME:  "}, {'c', "COLUMN NAME:  "},
			{'d', "DATATYPE NAME:  "}, {'n', "CONSTRAINT NAME:  "},
		} {
			if s, ok := field(fields, item.code); ok {
				out.WriteString(item.label)
				out.WriteString(s)
				out.WriteByte('\n')
			}
		}
		r, hasR := field(fields, 'R')
		f, hasF := field(fields, 'F')
		l, hasL := field(fields, 'L')
		if hasR || hasF || hasL {
			out.WriteString("LOCATION:  ")
			if hasR {
				out.WriteString(r)
				out.WriteString(", ")
			}
			if hasF && hasL {
				out.WriteString(f)
				out.WriteByte(':')
				out.WriteString(l)
			}
			out.WriteByte('\n')
		}
	}
	return out.String()
}

func field(fields []ErrorField, code byte) (string, bool) {
	for i := len(fields) - 1; i >= 0; i-- {
		if fields[i].Code == code {
			return fields[i].Value, true
		}
	}
	return "", false
}

func leadingInt(s string) int {
	n := 0
	max := int(^uint(0) >> 1)
	for i := 0; i < len(s) && s[i] >= '0' && s[i] <= '9'; i++ {
		d := int(s[i] - '0')
		if n > (max-d)/10 {
			return max
		}
		n = n*10 + d
	}
	return n
}

func charWidth(r rune) int {
	if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) {
		return 1
	}
	if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hangul, r) ||
		unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) ||
		(r >= 0xff00 && r <= 0xff60) || (r >= 0xffe0 && r <= 0xffe6) {
		return 2
	}
	return 1
}

// displayChar is called only on a nonempty remainder. Its byte length is
// bounded even for malformed or truncated client-encoding characters.
func displayChar(s string, encoding int) (size, width int) {
	if encoding == 6 {
		r, n := utf8.DecodeRuneInString(s)
		return n, charWidth(r)
	}
	n := pgencoding18.Length(encoding, s)
	if n < 1 {
		n = 1
	}
	if n > len(s) {
		n = len(s)
	}
	return n, 1
}

func positionDisplay(text string, pos int, encoding int) string {
	if pos <= 0 {
		return ""
	}
	loc := pos - 1
	start, line, index, offset, column := 0, 1, 0, 0, 0
	// Find the target with byte offsets and character counts kept separately.
	for index < loc && offset < len(text) {
		n, w := displayChar(text[offset:], encoding)
		if text[offset] == '\r' || text[offset] == '\n' {
			cr := text[offset] == '\r'
			offset += n
			index++
			if cr && offset < len(text) && text[offset] == '\n' && index < loc {
				offset++
				index++
			}
			start, column = offset, 0
			line++
		} else {
			offset += n
			index++
			column += w
		}
	}
	if index < loc {
		return ""
	}
	// Measure the complete target line. All later cuts are at character
	// boundaries, including for non-UTF8 encodings.
	end, total := start, 0
	for end < len(text) && text[end] != '\r' && text[end] != '\n' {
		n, w := displayChar(text[end:], encoding)
		end += n
		total += w
	}
	leftCut, rightCut := false, false
	leftColumn := 0
	if total > 60 {
		limit := 60
		if column > 50 {
			limit = column + 10
		}
		if total > limit {
			cut, width := start, 0
			for cut < end {
				n, w := displayChar(text[cut:], encoding)
				if width+w > limit {
					break
				}
				cut += n
				width += w
			}
			end, total, rightCut = cut, width, true
		}
		for total-leftColumn > 60 {
			n, w := displayChar(text[start:], encoding)
			start += n
			leftColumn += w
			leftCut = true
		}
	}
	var out strings.Builder
	out.WriteString("LINE ")
	var digits [20]byte
	number := strconv.AppendInt(digits[:0], int64(line), 10)
	out.Write(number)
	out.WriteString(": ")
	prefix := 7 + len(number)
	if leftCut {
		out.WriteString("...")
		prefix += 3
	}
	for i := start; i < end; {
		n, _ := displayChar(text[i:], encoding)
		if text[i] == '\t' {
			out.WriteByte(' ')
		} else {
			out.WriteString(text[i : i+n])
		}
		i += n
	}
	if rightCut {
		out.WriteString("...")
	}
	out.WriteByte('\n')
	for range prefix + column - leftColumn {
		out.WriteByte(' ')
	}
	out.WriteString("^\n")
	return out.String()
}
