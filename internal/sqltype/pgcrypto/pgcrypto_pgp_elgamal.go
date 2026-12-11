package pgcrypto

import (
	"context"
	"encoding/binary"
	"math/big"
	"math/bits"
)

type pgpElGamalKey struct {
	p, g, y, x                 *big.Int
	pBits, gBits, yBits, xBits int
	pBytes                     int
}

func (e *pgpElGamalKey) clear() {
	if e == nil {
		return
	}
	pgpClearKeyInt(e.p)
	pgpClearKeyInt(e.g)
	pgpClearKeyInt(e.y)
	pgpClearKeyInt(e.x)
	*e = pgpElGamalKey{}
}

func (e *pgpElGamalKey) validPublic() bool {
	return e != nil && e.p != nil && e.g != nil && e.y != nil &&
		e.p.Sign() > 0 &&
		e.p.BitLen() == e.pBits &&
		e.g.BitLen() == e.gBits &&
		e.y.BitLen() == e.yBits
}

func (e *pgpElGamalKey) validSecret() bool {
	return e != nil && e.p != nil && e.x != nil &&
		e.p.Sign() > 0 &&
		e.p.BitLen() == e.pBits &&
		e.x.BitLen() == e.xBits
}

// Match PostgreSQL contrib/pgcrypto decide_k_bits.
func pgpElGamalKBits(pBits int) int {
	if pBits <= 5120 {
		return pBits/10 + 160
	}
	return (pBits/8 + 200) * 3 / 2
}

func pgpMPICanonical(bitCount int, raw []byte) bool {
	if len(raw) == 0 {
		return bitCount == 0
	}
	return (len(raw)-1)*8+bits.Len8(raw[0]) == bitCount
}

func pgpReadPacketMPI(ctx context.Context, packet *pgpPacketCursor) (int, []byte, error) {
	var header [2]byte
	if err := packet.readFull(ctx, header[:]); err != nil {
		return 0, nil, err
	}
	bitCount := int(binary.BigEndian.Uint16(header[:]))
	width := (bitCount + 7) / 8
	if width > packet.input.len() {
		return 0, nil, pgpCorrupt()
	}
	raw := make([]byte, width)
	if err := packet.readFull(ctx, raw); err != nil {
		clear(raw)
		return 0, nil, err
	}
	return bitCount, raw, nil
}

func pgpWrapElGamal(ctx context.Context, recipient *pgpPublicKey, algo pgpCipher, key []byte, entropy func([]byte) error) ([]byte, error) {
	elg := recipient.elg
	fullBytes := elg.pBytes - 1
	padLen := fullBytes - 2 - (len(key) + 3)
	if padLen < 8 {
		return nil, pgpError("pgcrypto bug")
	}
	encoded := make([]byte, fullBytes)
	defer clear(encoded)
	encoded[0] = 2
	padding := encoded[1 : 1+padLen]
	if err := pgpEntropy(ctx, entropy, padding); err != nil {
		return nil, err
	}
	for i := range padding {
		for padding[i] == 0 {
			if err := pgpEntropy(ctx, entropy, padding[i:i+1]); err != nil {
				return nil, err
			}
		}
	}
	msg := encoded[2+padLen:]
	msg[0] = byte(algo)
	copy(msg[1:], key)
	binary.BigEndian.PutUint16(msg[len(msg)-2:], pgpSessionChecksum(key))

	var m, k, c1, yk, c2 big.Int
	m.SetBytes(encoded)
	clear(encoded)
	defer pgpClearKeyInt(&m)
	defer pgpClearKeyInt(&k)
	defer pgpClearKeyInt(&yk)

	kBits := pgpElGamalKBits(elg.pBits)
	kBytes := (kBits + 7) / 8
	kBuf := make([]byte, kBytes)
	defer clear(kBuf)
	if err := pgpEntropy(ctx, entropy, kBuf); err != nil {
		return nil, err
	}
	topBit := uint((kBits - 1) % 8)
	kBuf[0] &= byte((uint(1) << (topBit + 1)) - 1)
	kBuf[0] |= byte(1 << topBit)
	k.SetBytes(kBuf)
	clear(kBuf)

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c1.Exp(elg.g, &k, elg.p)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	yk.Exp(elg.y, &k, elg.p)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c2.Mul(&m, &yk)
	c2.Mod(&c2, elg.p)
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	c1Bits, c2Bits := c1.BitLen(), c2.BitLen()
	c1Width, c2Width := (c1Bits+7)/8, (c2Bits+7)/8
	body := make([]byte, 10+2+c1Width+2+c2Width)
	body[0] = 3
	copy(body[1:9], recipient.id[:])
	body[9] = pgpElGamalEncrypt
	off := 10
	binary.BigEndian.PutUint16(body[off:off+2], uint16(c1Bits))
	c1.FillBytes(body[off+2 : off+2+c1Width])
	off += 2 + c1Width
	binary.BigEndian.PutUint16(body[off:off+2], uint16(c2Bits))
	c2.FillBytes(body[off+2 : off+2+c2Width])
	return body, nil
}

func pgpUnwrapElGamal(ctx context.Context, packet *pgpPacketCursor, elg *pgpElGamalKey) ([]byte, error) {
	c1Bits, c1Raw, err := pgpReadPacketMPI(ctx, packet)
	if err != nil {
		return nil, err
	}
	defer clear(c1Raw)
	c2Bits, c2Raw, err := pgpReadPacketMPI(ctx, packet)
	if err != nil {
		return nil, err
	}
	defer clear(c2Raw)
	if !pgpMPICanonical(c1Bits, c1Raw) || !pgpMPICanonical(c2Bits, c2Raw) || !elg.validSecret() {
		return nil, pgpError("Math operation failed")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var c1, c2, c1x, div, m big.Int
	c1.SetBytes(c1Raw)
	c2.SetBytes(c2Raw)
	defer pgpClearKeyInt(&c1x)
	defer pgpClearKeyInt(&div)
	defer pgpClearKeyInt(&m)

	c1x.Exp(&c1, elg.x, elg.p)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if div.ModInverse(&c1x, elg.p) == nil {
		return nil, pgpError("Math operation failed")
	}
	m.Mul(&c2, &div)
	m.Mod(&m, elg.p)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	plain := m.Bytes()
	defer clear(plain)
	return pgpUnpadPKCS1v15(plain)
}

func pgpUnpadPKCS1v15(plain []byte) ([]byte, error) {
	if len(plain) < 10 || plain[0] != 2 {
		return nil, pgpError("Wrong key")
	}
	sep := -1
	for i := 1; i < len(plain); i++ {
		if plain[i] == 0 {
			sep = i
			break
		}
	}
	if sep < 9 {
		return nil, pgpError("Wrong key")
	}
	msg := make([]byte, len(plain)-(sep+1))
	copy(msg, plain[sep+1:])
	return msg, nil
}
