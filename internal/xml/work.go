package xml

import (
	"context"
	"errors"
	"math"
	"strings"
	"unicode/utf8"
	"unsafe"
)

// work is the cancellation and checked-growth state of one XML operation.
// The first error is sticky: later checks leave it unchanged.
type work struct {
	ctx context.Context
	err error
}

func (p *work) poll() bool {
	if p.err == nil {
		p.err = p.ctx.Err()
	}
	return p.err == nil
}

// Collection storage uses the same checked append-size boundary as character
// and diagnostic buffers. The multiplication is checked before it is evaluated.
// A rejected append leaves the old collection owned by the failed operation.
func (p *work) collectionSize(length, width int) bool {
	if p.err != nil {
		return false
	}
	p.err = p.ctx.Err()
	if p.err != nil {
		return false
	}
	if length < 0 || width <= 0 || length > math.MaxInt/width {
		p.err = errors.New("XML parse collection size overflow")
		return false
	}
	current := length * width
	if !appendSize(current, width) {
		p.err = appendSizeError(current, width)
		return false
	}
	return true
}
func checkedAppend[T any](p *work, items []T, value T) []T {
	width := int(unsafe.Sizeof(value))
	if !p.collectionSize(len(items), width) {
		return items
	}
	if len(items) < cap(items) {
		return append(items, value)
	}
	capacity := len(items) + 1
	if len(items) <= math.MaxInt/2 {
		capacity = max(capacity, len(items)*2)
	}
	if capacity > math.MaxInt/width || !appendSize(0, capacity*width) {
		capacity = len(items) + 1
	}
	p.err = p.ctx.Err()
	if p.err != nil {
		return items
	}
	grown := make([]T, len(items), capacity)
	p.err = p.ctx.Err()
	if p.err != nil {
		return items
	}
	chunk := max(1, 4096/width)
	for at := 0; at < len(items); {
		p.err = p.ctx.Err()
		if p.err != nil {
			return items
		}
		end := at + min(chunk, len(items)-at)
		copy(grown[at:end], items[at:end])
		at = end
	}
	grown = append(grown, value)
	p.err = p.ctx.Err()
	if p.err != nil {
		return items
	}
	return grown
}

// strings.Builder's automatic growth copies the entire prior buffer without
// polling. Grow an empty builder instead, then copy the immutable prior prefix
// in bounded chunks. Existing strings remain immutable across Reset and Grow.
func (p *work) ensureBuilder(b *strings.Builder, additional int) bool {
	if p.err != nil {
		return false
	}
	if !appendSize(b.Len(), additional) {
		p.err = appendSizeError(b.Len(), additional)
		return false
	}
	if additional <= b.Cap()-b.Len() {
		return true
	}
	needed := b.Len() + additional
	capacity := needed
	if b.Cap() <= math.MaxInt/2 {
		capacity = max(capacity, b.Cap()*2)
	}
	if !appendSize(0, capacity) {
		capacity = needed
	}
	p.err = p.ctx.Err()
	if p.err != nil {
		return false
	}
	prior := b.String()
	b.Reset()
	b.Grow(capacity)
	p.err = p.ctx.Err()
	if p.err != nil {
		return false
	}
	for at := 0; at < len(prior); {
		p.err = p.ctx.Err()
		if p.err != nil {
			return false
		}
		end := at + min(4096, len(prior)-at)
		b.WriteString(prior[at:end])
		at = end
	}
	p.err = p.ctx.Err()
	return p.err == nil
}
func (p *work) builderByte(b *strings.Builder, value byte) bool {
	if !p.ensureBuilder(b, 1) {
		return false
	}
	b.WriteByte(value)
	return true
}

// joinMessage bounds copies of potentially long written names/version labels.
// It leaves cancellation/size errors ordinary and publishes no partial event.
func (p *work) joinMessage(parts ...string) string {
	if p.err != nil {
		return ""
	}
	total := 0
	for at, s := range parts {
		if at&255 == 0 {
			p.err = p.ctx.Err()
			if p.err != nil {
				return ""
			}
		}
		if !appendSize(total, len(s)) {
			p.err = appendSizeError(total, len(s))
			return ""
		}
		total += len(s)
	}
	p.err = p.ctx.Err()
	if p.err != nil {
		return ""
	}
	var b strings.Builder
	b.Grow(total)
	for _, s := range parts {
		for len(s) > 0 {
			if err := p.ctx.Err(); err != nil {
				p.err = err
				return ""
			}
			n := min(4096, len(s))
			b.WriteString(s[:n])
			s = s[n:]
		}
	}
	if err := p.ctx.Err(); err != nil {
		p.err = err
		return ""
	}
	return b.String()
}

func (p *work) appendValue(b *strings.Builder, s string) bool {
	if !appendSize(b.Len(), len(s)) {
		p.err = appendSizeError(b.Len(), len(s))
		return false
	}
	p.namespaceCopy(b, s)
	return p.err == nil
}
func (p *work) appendScalar(b *strings.Builder, r rune) bool {
	var data [4]byte
	n := utf8.EncodeRune(data[:], r)
	return p.appendValue(b, string(data[:n]))
}

func (p *work) namespaceCopy(dst *strings.Builder, s string) {
	if !p.ensureBuilder(dst, len(s)) {
		return
	}
	for len(s) > 0 {
		p.err = p.ctx.Err()
		if p.err != nil {
			return
		}
		n := min(4096, len(s))
		dst.WriteString(s[:n])
		s = s[n:]
	}
	if p.err == nil {
		p.err = p.ctx.Err()
	}
}

func (p *work) namespaceEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for len(a) > 0 {
		p.err = p.ctx.Err()
		if p.err != nil {
			return false
		}
		n := min(4096, len(a))
		if a[:n] != b[:n] {
			return false
		}
		a, b = a[n:], b[n:]
	}
	return true
}
