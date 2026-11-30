package pgcrypto

import (
	"context"

	"stuntgres/internal/sqltype"
)

// The collector owns final mutable payload until all structural and semantic
// validation succeeds. CRLF state resets at each literal, not packet chunks.
type pgpLiteralCollector struct {
	output                                                       pgpScratch
	binary, convert, nonText, gotLiteral, unsupportedCompression bool
	explicitOuterPacketLengths                                   bool
}

func (c *pgpLiteralCollector) read(ctx context.Context, input []byte, compressed, noMDC bool) error {
	remaining := input
	gotData := false
	for len(remaining) > 0 {
		if !compressed && c.explicitOuterPacketLengths && remaining[0]&0xc3 == 0x83 {
			// An old-format context length uses PostgreSQL's fixed-size MDC
			// buffer, so it cannot precede a five-octet MDC length.
			return pgpCorrupt()
		}
		framing := pgpDecryptedInner
		if noMDC {
			framing = pgpNoMDCInner
		}
		packet, tail, err := pgpReadPacket(ctx, pgpInput{data: remaining}, framing)
		if err != nil {
			return err
		}
		body := packet.body.data
		if packet.partial && packet.tag != pgpCompressed {
			body = remaining[:packet.size]
			if err = packet.copyTo(ctx, body); err != nil {
				return err
			}
		}
		if packet.tag == pgpCompressed {
			if compressed || gotData {
				return pgpCorrupt()
			}
			gotData = true
			if err = c.readCompressed(ctx, packet); err != nil {
				return err
			}
		} else {
			if packet.tag != pgpLiteral || len(body) < 6 {
				return pgpCorrupt()
			}
			start := 6 + int(body[1])
			if start > len(body) {
				return pgpCorrupt()
			}
			c.gotLiteral = true
			gotData = true
			c.nonText = c.nonText || body[0] != 't' && body[0] != 'u'
			if !c.convert || c.binary {
				if err = (pgpScratchWriter{ctx, &c.output}).writeAll(body[start:]); err != nil {
					return err
				}
			} else {
				// Compact this literal in place; it cannot overtake its unread payload.
				written := start
				for i := start; i < len(body); i++ {
					if i&4095 == 0 {
						if err = ctx.Err(); err != nil {
							return err
						}
					}
					if body[i] == '\r' && i+1 < len(body) && body[i+1] == '\n' {
						continue
					}
					body[written] = body[i]
					written++
				}
				if err = (pgpScratchWriter{ctx, &c.output}).writeAll(body[start:written]); err != nil {
					return err
				}
			}
		}
		remaining = tail.data
	}
	if !gotData {
		return pgpCorrupt()
	}
	return ctx.Err()
}

func (c *pgpLiteralCollector) readCompressed(ctx context.Context, packet pgpPacket) error {
	if packet.size == 0 {
		return pgpCorrupt()
	}
	body := packet.body.data
	if packet.partial {
		body = make([]byte, packet.size)
		defer clear(body)
		if err := packet.copyTo(ctx, body); err != nil {
			return err
		}
	}
	if body[0] == 0 {
		return c.read(ctx, body[1:], true, false)
	}
	if body[0] == 3 {
		c.unsupportedCompression = true
		return ctx.Err()
	}
	var expanded pgpScratch
	defer expanded.clear()
	if err := pgpDecompress(ctx, &expanded, body[1:], body[0], &packet); err != nil {
		return err
	}
	return c.read(ctx, expanded.data, true, false)
}

func (c *pgpLiteralCollector) value(ctx context.Context) (string, error) {
	if c.unsupportedCompression {
		return "", pgpError("Unsupported compression algorithm")
	}
	if !c.gotLiteral {
		return "", pgpCorrupt()
	}
	if !c.binary && c.nonText {
		return "", pgpError("Not text data")
	}
	if !c.binary {
		if err := sqltype.ValidateTextBytes(ctx, c.output.data); err != nil {
			return "", err
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return string(c.output.data), nil
}
