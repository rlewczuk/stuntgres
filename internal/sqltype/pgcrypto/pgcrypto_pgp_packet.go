package pgcrypto

import "context"

type pgpTag uint8

const (
	pgpPKESK       pgpTag = 1
	pgpSKESK       pgpTag = 3
	pgpCompressed  pgpTag = 8
	pgpEncrypted   pgpTag = 9
	pgpLiteral     pgpTag = 11
	pgpSEIPD       pgpTag = 18
	pgpPartialSize        = 16384
	pgpMaxChunk           = 16 * 1024 * 1024
)

type pgpFraming uint8

const (
	pgpOuter pgpFraming = iota
	// The caller has decrypted the complete region and excluded any MDC.
	pgpDecryptedInner
	// EOF tolerance belongs only to recognized tag9 bodies/literal payloads.
	pgpNoMDCOuter
	pgpNoMDCInner
	// The RSA opener authenticates a complete tag18 MDC even at physical EOF.
	pgpRSAOuterData
)

// A borrowed byte view permits framing over immutable BYTEA input and owned
// authenticated scratch without copying either whole representation.
type pgpInput struct {
	text string
	data []byte
}

func (s pgpInput) len() int {
	if s.data != nil {
		return len(s.data)
	}
	return len(s.text)
}
func (s pgpInput) at(i int) byte {
	if s.data != nil {
		return s.data[i]
	}
	return s.text[i]
}
func (s pgpInput) sub(a, b int) pgpInput {
	if s.data != nil {
		return pgpInput{data: s.data[a:b]}
	}
	return pgpInput{text: s.text[a:b]}
}
func (s pgpInput) copyTo(dst []byte) int {
	if s.data != nil {
		return copy(dst, s.data)
	}
	return copy(dst, s.text)
}

// For partial bodies, wire includes the checked length/chunk sequence. A second
// bounded walk copies directly into the invocation's final decrypt scratch;
// there is no allocation per chunk or concatenated intermediate packet body.
type pgpPacket struct {
	tag     pgpTag
	body    pgpInput
	wire    pgpInput
	size    int
	partial bool
	bodyEOF bool
}

func pgpReadLength(s pgpInput) (size int, partial bool, width int, err error) {
	if s.len() < 1 {
		return 0, false, 0, pgpCorrupt()
	}
	b := s.at(0)
	switch {
	case b < 192:
		return int(b), false, 1, nil
	case b < 224:
		if s.len() < 2 {
			return 0, false, 0, pgpCorrupt()
		}
		return (int(b)-192)*256 + int(s.at(1)) + 192, false, 2, nil
	case b == 255:
		if s.len() < 5 {
			return 0, false, 0, pgpCorrupt()
		}
		n := uint64(s.at(1))<<24 | uint64(s.at(2))<<16 | uint64(s.at(3))<<8 | uint64(s.at(4))
		// The release bound applies to each chunk, never its packet aggregate.
		if n > pgpMaxChunk {
			return 0, false, 0, pgpCorrupt()
		}
		return int(n), false, 5, nil
	default:
		n := uint64(1) << uint(b&31)
		if n > pgpMaxChunk {
			return 0, false, 0, pgpCorrupt()
		}
		return int(n), true, 1, nil
	}
}

// A cursor parses lengths only as needed. In particular, observing a data
// header must not validate the body or the rest of a partial-length chain.
type pgpPacketCursor struct {
	input     pgpInput
	tag       pgpTag
	remaining int
	partial   bool
}

func pgpOpenPacket(ctx context.Context, s pgpInput, framing pgpFraming) (pgpPacketCursor, error) {
	var p pgpPacketCursor
	if err := ctx.Err(); err != nil {
		return p, err
	}
	if s.len() == 0 || s.at(0)&128 == 0 {
		return p, pgpCorrupt()
	}
	h := s.at(0)
	p.input = s.sub(1, s.len())
	if h&64 != 0 {
		p.tag = pgpTag(h & 63)
		err := p.readLength()
		return p, err
	}
	p.tag = pgpTag((h >> 2) & 15)
	kind := h & 3
	if kind == 3 {
		if framing != pgpDecryptedInner && framing != pgpNoMDCInner {
			return p, pgpCorrupt()
		}
		p.remaining = p.input.len()
		return p, nil
	}
	width := 1 << kind
	if p.input.len() < width {
		return p, pgpCorrupt()
	}
	var size uint64
	for i := range width {
		size = size<<8 | uint64(p.input.at(i))
	}
	if size > pgpMaxChunk {
		return p, pgpCorrupt()
	}
	p.remaining = int(size)
	p.input = p.input.sub(width, p.input.len())
	return p, nil
}

func (p *pgpPacketCursor) readLength() error {
	n, partial, width, err := pgpReadLength(p.input)
	if err != nil {
		return err
	}
	p.remaining, p.partial = n, partial
	p.input = p.input.sub(width, p.input.len())
	return nil
}

func (p *pgpPacketCursor) advance(n int) {
	p.remaining -= n
	p.input = p.input.sub(n, p.input.len())
}

func (p *pgpPacketCursor) available(ctx context.Context) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if p.remaining == 0 && p.partial {
		if err := p.readLength(); err != nil {
			return 0, err
		}
	}
	return min(p.remaining, p.input.len()), nil
}

func (p *pgpPacketCursor) readFull(ctx context.Context, dst []byte) error {
	for len(dst) > 0 {
		n, err := p.available(ctx)
		if err != nil {
			return err
		}
		if n == 0 {
			return pgpCorrupt()
		}
		n = min(n, len(dst), 4096)
		p.input.sub(0, n).copyTo(dst[:n])
		p.advance(n)
		dst = dst[n:]
	}
	return ctx.Err()
}

// Draining a skipped packet accepts physical EOF within a declared body, but
// exhausting a partial chunk requires its following length, even at EOF.
func (p *pgpPacketCursor) skip(ctx context.Context) error {
	for {
		n, err := p.available(ctx)
		if err != nil || n == 0 {
			return err
		}
		p.advance(n)
	}
}

func (p *pgpPacketCursor) expectEnd(ctx context.Context) error {
	n, err := p.available(ctx)
	if err != nil {
		return err
	}
	if n != 0 {
		return pgpCorrupt()
	}
	return nil
}

func pgpReadPacket(ctx context.Context, s pgpInput, framing pgpFraming) (pgpPacket, pgpInput, error) {
	body, err := pgpOpenPacket(ctx, s, framing)
	if err != nil {
		return pgpPacket{tag: body.tag, partial: body.partial}, pgpInput{}, err
	}
	return pgpReadPacketBody(ctx, s, framing, body)
}

func pgpReadPacketBody(ctx context.Context, s pgpInput, framing pgpFraming, body pgpPacketCursor) (pgpPacket, pgpInput, error) {
	p := pgpPacket{tag: body.tag, partial: body.partial}
	for {
		n := body.remaining
		if n > body.input.len() {
			if !pgpAllowsBodyEOF(framing, p.tag) {
				return p, pgpInput{}, pgpCorrupt()
			}
			n, p.bodyEOF = body.input.len(), true
		}
		// The sum cannot exceed the supplied input, so cannot overflow int.
		p.size += n
		if !p.partial {
			p.body = body.input.sub(0, n)
		}
		body.advance(n)
		if !body.partial || p.bodyEOF {
			if p.partial {
				p.wire = s.sub(1, s.len()-body.input.len())
			}
			return p, body.input, nil
		}
		if err := ctx.Err(); err != nil {
			return p, pgpInput{}, err
		}
		if err := body.readLength(); err != nil {
			return p, pgpInput{}, err
		}
	}
}

func pgpAllowsBodyEOF(framing pgpFraming, tag pgpTag) bool {
	return framing == pgpNoMDCOuter && tag == pgpEncrypted ||
		framing == pgpNoMDCInner && tag == pgpLiteral ||
		framing == pgpRSAOuterData && (tag == pgpEncrypted || tag == pgpSEIPD)
}

func (p pgpPacket) copyTo(ctx context.Context, dst []byte) error {
	if len(dst) != p.size {
		return pgpCorrupt()
	}
	if !p.partial {
		for pos := 0; pos < p.size; {
			if err := ctx.Err(); err != nil {
				return err
			}
			n := min(4096, p.size-pos)
			p.body.sub(pos, pos+n).copyTo(dst[pos : pos+n])
			pos += n
		}
		return ctx.Err()
	}
	s := p.wire
	written := 0
	for s.len() > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, partial, width, err := pgpReadLength(s)
		if err != nil {
			return err
		}
		if n > s.len()-width {
			if !p.bodyEOF {
				return pgpCorrupt()
			}
			n = s.len() - width
		}
		if n > len(dst)-written {
			return pgpCorrupt()
		}
		for offset := 0; offset < n; {
			if err := ctx.Err(); err != nil {
				return err
			}
			count := min(4096, n-offset)
			s.sub(width+offset, width+offset+count).copyTo(dst[written+offset : written+offset+count])
			offset += count
		}
		written += n
		s = s.sub(width+n, s.len())
		if !partial {
			break
		}
	}
	if written != len(dst) || s.len() != 0 {
		return pgpCorrupt()
	}
	return ctx.Err()
}

func pgpLengthWidth(n int) int {
	if n < 192 {
		return 1
	}
	if n < 8384 {
		return 2
	}
	return 5
}
func pgpWriteLength(dst []byte, n int) int {
	if n < 192 {
		dst[0] = byte(n)
		return 1
	}
	if n < 8384 {
		v := n - 192
		dst[0], dst[1] = byte(v>>8)+192, byte(v)
		return 2
	}
	dst[0], dst[1], dst[2], dst[3], dst[4] = 255, byte(n>>24), byte(n>>16), byte(n>>8), byte(n)
	return 5
}
func pgpPacketSize(n int) int {
	if n < 0 {
		return -1
	}
	overhead := 1 + n/pgpPartialSize + pgpLengthWidth(n%pgpPartialSize)
	if n > int(^uint(0)>>1)-overhead {
		return -1
	}
	return n + overhead
}

// Writes one new-format packet into exactly sized owned output. visit receives
// only writable payload slices, never framing bytes, and is never retained.
func pgpWritePacket(ctx context.Context, dst []byte, tag pgpTag, n int, visit func([]byte) error) error {
	if len(dst) != pgpPacketSize(n) {
		return pgpCorrupt()
	}
	dst[0] = 192 | byte(tag)
	pos := 1
	for n >= pgpPartialSize {
		if err := ctx.Err(); err != nil {
			return err
		}
		dst[pos] = 238
		pos++
		if err := visit(dst[pos : pos+pgpPartialSize]); err != nil {
			return err
		}
		pos += pgpPartialSize
		n -= pgpPartialSize
	}
	pos += pgpWriteLength(dst[pos:], n)
	if err := ctx.Err(); err != nil {
		return err
	}
	return visit(dst[pos : pos+n])
}
