package sqltype

import (
	"context"
	"fmt"
	"strings"

	"stuntgres/internal/sqlstate"
)

const nativeMaxAllocSize = (1 << 30) - 1 // PostgreSQL MaxAllocSize

func nativeStringInfoSizeError(length, needed uint64) error {
	e := sqlstate.New("54000", fmt.Sprintf("string buffer exceeds maximum allowed length (%d bytes)", nativeMaxAllocSize))
	e.Detail = fmt.Sprintf("Cannot enlarge string buffer containing %d bytes by %d more bytes.", length, needed)
	return e
}

func nativeOutputAllocationError(size uint64) error {
	return sqlstate.New("XX000", fmt.Sprintf("invalid memory alloc request size %d", size))
}

type datumQuote struct {
	chars     string
	delimiter byte // only array output has a type-specific delimiter
}

const datumQuoteSpace = " \t\n\r\f\v"

var recordDatumQuote = datumQuote{chars: "()," + datumQuoteSpace}
var rangeDatumQuote = datumQuote{chars: "()[]," + datumQuoteSpace}

func arrayDatumQuote(delimiter byte) datumQuote {
	return datumQuote{chars: "{}" + datumQuoteSpace, delimiter: delimiter}
}

func datumEscapeByte(c byte) bool { return c == '"' || c == '\\' }

// A native result is measured bottom up, retaining only literal output and
// quote scopes. Quoting adds two bytes and doubles every quote or backslash;
// an ancestor never needs to inspect the expanded text to count those bytes.
// Keep the whole GiST keys result in this form until all source limits pass.
type datumTextPart struct {
	text        string
	end         int // exclusive end of a quoted span; zero for a literal
	char        byte
	arrayEscape bool
	hasEscape   bool
}

type datumTextSize struct {
	length, escapes uint64
	chars           [4]uint64
	nullWord        bool
}

func (s *datumTextSize) addByte(c byte) {
	s.chars[c>>6] |= 1 << (c & 63)
	if datumEscapeByte(c) {
		s.escapes++
	}
}

func (s *datumTextSize) has(c byte) bool { return s.chars[c>>6]&(1<<(c&63)) != 0 }

func (q datumQuote) quotes(s *datumTextSize) bool {
	if s.length == 0 || s.escapes != 0 || q.delimiter != 0 && (s.nullWord || s.has(q.delimiter)) {
		return true
	}
	for i := range len(q.chars) {
		if s.has(q.chars[i]) {
			return true
		}
	}
	return false
}

// datumTextWriter drives the shared container printers. Ordinary logical
// output writes directly to its builder. Native output uses a single arena
// shared across all containers, without a builder per expanded result.
type datumTextWriter struct {
	ctx     context.Context
	env     *OutputEnvironment
	output  func(context.Context, Value, OutputEnvironment) (string, error)
	out     *strings.Builder
	parts   *[]datumTextPart
	size    datumTextSize
	bounded bool // the current output is a PostgreSQL StringInfo
	err     error
}

func (w *datumTextWriter) grow(n uint64, perByte bool) bool {
	if w.err != nil {
		return false
	}
	if w.bounded && n >= nativeMaxAllocSize-w.size.length {
		if perByte {
			w.err = nativeStringInfoSizeError(nativeMaxAllocSize-1, 1)
		} else {
			w.err = nativeStringInfoSizeError(w.size.length, n)
		}
		return false
	}
	w.size.length += n
	return true
}

func (w *datumTextWriter) byte(c byte) {
	if w.parts == nil {
		w.out.WriteByte(c)
	} else if w.grow(1, true) {
		w.size.addByte(c)
		*w.parts = append(*w.parts, datumTextPart{char: c})
	}
}

func (w *datumTextWriter) text(text string) {
	if w.parts == nil {
		w.out.WriteString(text)
	} else if text != "" && w.grow(uint64(len(text)), false) {
		escapes := w.size.escapes
		for i := range len(text) {
			if i&1023 == 0 {
				if err := w.ctx.Err(); err != nil {
					w.err = err
					return
				}
			}
			w.size.addByte(text[i])
		}
		*w.parts = append(*w.parts, datumTextPart{text: text, hasEscape: escapes != w.size.escapes})
	}
}

func (w *datumTextWriter) digits(digits []byte) {
	if w.parts == nil {
		w.out.Write(digits)
	} else {
		w.text(string(digits))
	}
}

func (w *datumTextWriter) value(v Value, quote datumQuote) error {
	if w.parts == nil {
		text, err := w.output(w.ctx, v, *w.env)
		if err != nil {
			return err
		}
		return quote.write(w.ctx, w.out, text)
	}
	if w.err != nil {
		return w.err
	}
	start, child := w.startValue()
	if err := child.nativeValue(v); err != nil {
		return err
	}
	return w.finishValue(start, &child.size, quote)
}

func (w *datumTextWriter) startValue() (int, datumTextWriter) {
	start := len(*w.parts)
	*w.parts = append(*w.parts, datumTextPart{}) // backpatch only if quoted
	return start, datumTextWriter{ctx: w.ctx, env: w.env, parts: w.parts}
}

func (w *datumTextWriter) finishValue(start int, s *datumTextSize, quote datumQuote) error {
	if quote.chars != "" && quote.quotes(s) {
		s.length += s.escapes + 2
		s.escapes *= 2
		s.addByte('"')
		s.escapes++
		(*w.parts)[start] = datumTextPart{end: len(*w.parts), arrayEscape: quote.delimiter != 0}
	}
	// range_bound_escape first constructs its own StringInfo one byte at
	// a time; range_deparse then appends that result in one operation.
	if quote == rangeDatumQuote && s.length >= nativeMaxAllocSize {
		return nativeStringInfoSizeError(nativeMaxAllocSize-1, 1)
	}
	if w.grow(s.length, quote == recordDatumQuote) {
		w.size.escapes += s.escapes
		for i, chars := range s.chars {
			w.size.chars[i] |= chars
		}
	}
	return w.err
}

func (q datumQuote) write(ctx context.Context, out *strings.Builder, text string) error {
	quoted := text == "" || q.delimiter != 0 && strings.EqualFold(text, "NULL")
	for i := range len(text) {
		if i&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		c := text[i]
		if datumEscapeByte(c) || q.delimiter != 0 && c == q.delimiter || strings.IndexByte(q.chars, c) >= 0 {
			quoted = true
			break
		}
	}
	if !quoted {
		out.WriteString(text)
		return nil
	}
	out.WriteByte('"')
	for i := range len(text) {
		if i&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		c := text[i]
		if datumEscapeByte(c) {
			if q.delimiter != 0 {
				out.WriteByte('\\')
			} else {
				out.WriteByte(c)
			}
		}
		out.WriteByte(c)
	}
	out.WriteByte('"')
	return nil
}

// Each quoted span adds one escape layer. Arrays prepend a backslash;
// records and range bounds duplicate the byte. Apply the innermost layer
// first, expanding only bytes that actually need escaping.
type datumEscapeLayer struct {
	outer       *datumEscapeLayer
	arrayEscape bool
}

func writeNativeEscapedByte(ctx context.Context, out *strings.Builder, c byte, layer *datumEscapeLayer) error {
	if layer == nil {
		if out.Len()&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		return out.WriteByte(c)
	}
	prefix := c
	if layer.arrayEscape {
		prefix = '\\'
	}
	if err := writeNativeEscapedByte(ctx, out, prefix, layer.outer); err != nil {
		return err
	}
	return writeNativeEscapedByte(ctx, out, c, layer.outer)
}

func renderNativeText(ctx context.Context, out *strings.Builder, parts []datumTextPart, start, end int, layer *datumEscapeLayer) error {
	for i := start; i < end; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		part := parts[i]
		switch {
		case part.end != 0:
			if err := writeNativeEscapedByte(ctx, out, '"', layer); err != nil {
				return err
			}
			inner := datumEscapeLayer{outer: layer, arrayEscape: part.arrayEscape}
			if err := renderNativeText(ctx, out, parts, i+1, part.end, &inner); err != nil {
				return err
			}
			if err := writeNativeEscapedByte(ctx, out, '"', layer); err != nil {
				return err
			}
			i = part.end - 1
		case part.char != 0:
			if datumEscapeByte(part.char) {
				if err := writeNativeEscapedByte(ctx, out, part.char, layer); err != nil {
					return err
				}
			} else {
				out.WriteByte(part.char)
			}
		case layer == nil || !part.hasEscape:
			out.WriteString(part.text)
		default:
			text := part.text
			for {
				at := strings.IndexAny(text, `"\`)
				if at < 0 {
					out.WriteString(text)
					break
				}
				out.WriteString(text[:at])
				if err := writeNativeEscapedByte(ctx, out, text[at], layer); err != nil {
					return err
				}
				text = text[at+1:]
			}
		}
	}
	return nil
}
