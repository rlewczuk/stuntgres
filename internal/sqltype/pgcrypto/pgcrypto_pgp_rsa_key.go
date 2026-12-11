package pgcrypto

import (
	"context"
	"crypto/cipher"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/binary"
	"math/big"
	"math/bits"
)

const (
	pgpSecretPrimary pgpTag = 5
	pgpPublicPrimary pgpTag = 6
	pgpSecretSubkey  pgpTag = 7
	pgpPublicSubkey  pgpTag = 14

	pgpRSAEncryptSign = 1
	pgpRSAEncryptOnly = 2
	pgpRSASignOnly    = 3
	pgpElGamalEncrypt = 16
	pgpDSASign        = 17
)

type pgpPublicKey struct {
	id        [8]byte
	algorithm byte
	public    rsa.PublicKey
	private   *rsa.PrivateKey
	elg       *pgpElGamalKey
}

func pgpClearKeyInt(n *big.Int) {
	if n != nil {
		words := n.Bits()
		clear(words[:cap(words)])
		n.SetInt64(0)
	}
}

func (k *pgpPublicKey) clear() {
	if p := k.private; p != nil {
		pgpClearKeyInt(p.D)
		for _, prime := range p.Primes {
			pgpClearKeyInt(prime)
		}
		pgpClearKeyInt(p.Precomputed.Dp)
		pgpClearKeyInt(p.Precomputed.Dq)
		pgpClearKeyInt(p.Precomputed.Qinv)
		*p = rsa.PrivateKey{} // Release opaque schedules; only our integers are erasable.
	}
	pgpClearKeyInt(k.public.N)
	k.elg.clear()
	*k = pgpPublicKey{}
}

func (k *pgpPublicKey) modulusBytes() int {
	if k.algorithm == pgpElGamalEncrypt {
		return k.elg.pBytes
	}
	return k.public.Size()
}

func pgpRSAEncryption(algorithm byte) bool {
	return algorithm == pgpRSAEncryptSign || algorithm == pgpRSAEncryptOnly
}

func pgpKeyAncillary(tag pgpTag) bool {
	switch tag {
	case 2, 10, 12, 13, 17, 61: // Signature, marker, trust, user ID/attribute, private 61.
		return true
	}
	return false
}

func pgpMultipleKeys() error {
	return pgpError("Several keys given - pgcrypto does not handle keyring")
}

func pgpNoEncryptionKey() error { return pgpError("No encryption key found") }

type pgpWireKeyMPI struct {
	start, end, bits int
}

func (m pgpWireKeyMPI) value(wire []byte) []byte { return wire[m.start:m.end] }

// Keep each length field with its original wire octets for the fingerprint or
// integrity trailer. Do not require canonical integers at this framing layer.
func pgpReadKeyMPIs(ctx context.Context, pkt *pgpPacketCursor, stream cipher.Stream, wire *pgpScratch, mpis []pgpWireKeyMPI) error {
	var header [2]byte
	defer clear(header[:])
	for i := range mpis {
		if err := pkt.readFull(ctx, header[:]); err != nil {
			return err
		}
		if stream != nil {
			stream.XORKeyStream(header[:], header[:])
		}
		bitCount := int(binary.BigEndian.Uint16(header[:]))
		width := (bitCount + 7) / 8
		if width > pkt.input.len() {
			return pgpCorrupt()
		}
		start := len(wire.data) + len(header)
		field, err := wire.extend(len(header) + width)
		if err != nil {
			return err
		}
		copy(field, header[:])
		value := field[len(header):]
		if err := pkt.readFull(ctx, value); err != nil {
			return err
		}
		if stream != nil {
			stream.XORKeyStream(value, value)
		}
		mpis[i] = pgpWireKeyMPI{start: start, end: len(wire.data), bits: bitCount}
	}
	return ctx.Err()
}

type pgpKeyPrefix struct {
	id        [8]byte
	algorithm byte
	public    rsa.PublicKey
	elg       *pgpElGamalKey
	invalid   bool
}

func (p pgpKeyPrefix) canEncrypt() bool {
	return pgpRSAEncryption(p.algorithm) || p.algorithm == pgpElGamalEncrypt
}

func pgpReadKeyPrefix(ctx context.Context, pkt *pgpPacketCursor, numeric bool) (pgpKeyPrefix, error) {
	var p pgpKeyPrefix
	const header = 3 + 6 // Fingerprint framing and fixed v4 prefix.
	var initial [1024]byte
	wire := pgpScratch{data: initial[:header]}
	if err := pkt.readFull(ctx, wire.data[3:4]); err != nil {
		return p, err
	}
	if wire.data[3] != 4 {
		return p, pgpError("Only V4 key packets are supported")
	}
	if err := pkt.readFull(ctx, wire.data[4:header]); err != nil {
		return p, err
	}
	p.algorithm = wire.data[8]
	var count int
	switch p.algorithm {
	case pgpRSAEncryptSign, pgpRSAEncryptOnly, pgpRSASignOnly:
		count = 2
	case pgpElGamalEncrypt:
		count = 3
	case pgpDSASign:
		count = 4
	default:
		return p, pgpError("Unknown public-key encryption algorithm")
	}
	var mpis [4]pgpWireKeyMPI
	err := pgpReadKeyMPIs(ctx, pkt, nil, &wire, mpis[:count])
	if err != nil || !p.canEncrypt() {
		return p, err
	}
	wire.data[0] = 0x99
	binary.BigEndian.PutUint16(wire.data[1:3], uint16(len(wire.data)-3))
	sum, err := pgpSHA1Sum(ctx, wire.data)
	if err != nil {
		return p, err
	}
	copy(p.id[:], sum[sha1.Size-len(p.id):])
	if numeric && pgpRSAEncryption(p.algorithm) {
		p.public.N = new(big.Int).SetBytes(mpis[0].value(wire.data))
		e, ok := pgpRSAExponent(mpis[1].value(wire.data), mpis[1].bits)
		p.public.E = e
		nBits := p.public.N.BitLen()
		p.invalid = !ok || nBits != mpis[0].bits || nBits < 2 || p.public.N.Bit(0) == 0
	} else if numeric && p.algorithm == pgpElGamalEncrypt {
		p.elg = &pgpElGamalKey{
			p:      new(big.Int).SetBytes(mpis[0].value(wire.data)),
			g:      new(big.Int).SetBytes(mpis[1].value(wire.data)),
			y:      new(big.Int).SetBytes(mpis[2].value(wire.data)),
			pBits:  mpis[0].bits,
			gBits:  mpis[1].bits,
			yBits:  mpis[2].bits,
			pBytes: (mpis[0].bits + 7) / 8,
		}
	}
	return p, nil
}

func pgpRSAExponent(value []byte, nbits int) (int, bool) {
	if len(value) > bits.UintSize/8 {
		return 0, false
	}
	var e uint
	for _, octet := range value {
		e = e<<8 | uint(octet)
	}
	return int(e), bits.Len(e) == nbits && e <= ^uint(0)>>1 && e >= 3 && e&1 != 0
}

func pgpReadPublicKey(ctx context.Context, wire string, secret bool, password string, passwordPresent bool) (result *pgpPublicKey, err error) {
	var selected *pgpPublicKey
	var gotPrimary, invalid bool
	defer func() {
		if selected != nil && result == nil {
			selected.clear()
		}
	}()
	for input := (pgpInput{text: wire}); input.len() != 0; {
		pkt, err := pgpOpenPacket(ctx, input, pgpOuter)
		if err != nil {
			return nil, err
		}
		switch pkt.tag {
		case pgpSecretPrimary, pgpPublicPrimary:
			if gotPrimary {
				return nil, pgpMultipleKeys()
			}
			gotPrimary = true
			err = pkt.skip(ctx)
		case pgpSecretSubkey, pgpPublicSubkey:
			if secret && pkt.tag != pgpSecretSubkey {
				return nil, pgpError("Cannot decrypt with public key")
			}
			if !secret && pkt.tag != pgpPublicSubkey {
				return nil, pgpError("Refusing to encrypt with secret key")
			}
			p, err := pgpReadKeyPrefix(ctx, &pkt, true)
			if err != nil {
				return nil, err
			}
			var private *rsa.PrivateKey
			if secret {
				// Even a sign-only secret subkey must be parsed and unlocked.
				var invalidD bool
				private, invalidD, err = pgpReadSecretKey(ctx, &pkt, p, password, passwordPresent)
				if err != nil {
					pgpClearKeyInt(p.public.N)
					p.elg.clear()
					return nil, err
				}
				p.invalid = p.invalid || invalidD
			}
			// Public imports consume just their prefix; the observer, by
			// contrast, drains any remaining public or secret packet bytes.
			if p.canEncrypt() {
				key := &pgpPublicKey{id: p.id, algorithm: p.algorithm, public: p.public, private: private, elg: p.elg}
				if selected != nil {
					key.clear()
					return nil, pgpError("Several subkeys not supported")
				}
				selected, invalid = key, p.invalid
			}
		default:
			if !pgpKeyAncillary(pkt.tag) {
				return nil, pgpError("Unexpected packet in key data")
			}
			err = pkt.skip(ctx)
		}
		if err != nil {
			return nil, err
		}
		input = pkt.input
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if selected == nil {
		return nil, pgpNoEncryptionKey()
	}
	if pgpRSAEncryption(selected.algorithm) {
		if invalid {
			return nil, pgpError("Math operation failed")
		}
		if private := selected.private; private != nil {
			// Bound work in the opaque CRT setup using the admitted modulus.
			for _, factor := range private.Primes {
				if factor.Cmp(private.N) >= 0 {
					return nil, pgpError("Math operation failed")
				}
			}
			// Precompute validates a two-prime key without imposing the operational
			// 1024-bit floor. On failure it leaves the CRT values unset.
			private.Precompute()
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if private.Precomputed.Dp == nil {
				return nil, pgpError("Math operation failed")
			}
		}
	}
	return selected, nil
}

func pgpReadSecretKey(ctx context.Context, pkt *pgpPacketCursor, pub pgpKeyPrefix, password string, passwordPresent bool) (*rsa.PrivateKey, bool, error) {
	var first [1]byte
	if err := pkt.readFull(ctx, first[:]); err != nil {
		return nil, false, err
	}
	usage := first[0]
	var stream cipher.Stream
	switch usage {
	case 0:
	case 254, 255:
		if !passwordPresent {
			return nil, false, pgpError("Need password for secret key")
		}
		if err := pkt.readFull(ctx, first[:]); err != nil {
			return nil, false, err
		}
		cipherID := pgpCipher(first[0])
		s2k, err := pgpReadS2K(func(dst []byte) error { return pkt.readFull(ctx, dst) })
		if err != nil {
			return nil, false, err
		}
		keySize, ivSize := pgpCipherSize(cipherID)
		if keySize == 0 {
			return nil, false, pgpError("Unsupported cipher algorithm")
		}
		var key [32]byte
		defer clear(key[:])
		if err := pgpS2KKey(ctx, key[:keySize], password, s2k.salt[:], s2k.mode, s2k.digest, s2k.encoded); err != nil {
			return nil, false, err
		}
		var iv [16]byte
		defer clear(iv[:])
		if err := pkt.readFull(ctx, iv[:ivSize]); err != nil {
			return nil, false, err
		}
		block, err := pgpNewBlock(cipherID, key[:keySize])
		if err != nil {
			return nil, false, err
		}
		defer block.clear()
		stream = pgpNewCFBStream(block.Block, iv[:ivSize], true)
	default:
		return nil, false, pgpError("Corrupt key packet")
	}

	// RSA uses d, p, q and u. u is integrity-checked but does not become
	// Go's CRT coefficient, which uses the opposite prime convention.
	count := 1
	if pgpRSAEncryption(pub.algorithm) || pub.algorithm == pgpRSASignOnly {
		count = 4
	}
	var initial [1536]byte
	wire := pgpScratch{data: initial[:0]}
	defer wire.clear()
	var mpis [4]pgpWireKeyMPI
	if err := pgpReadKeyMPIs(ctx, pkt, stream, &wire, mpis[:count]); err != nil {
		return nil, false, err
	}
	var integrity [sha1.Size]byte
	defer clear(integrity[:])
	trailer := integrity[:2]
	if usage == 254 {
		trailer = integrity[:]
	}
	if err := pkt.readFull(ctx, trailer); err != nil {
		return nil, false, err
	}
	if stream != nil {
		stream.XORKeyStream(trailer, trailer)
	}
	if usage == 254 {
		sum, err := pgpSHA1Sum(ctx, wire.data)
		if err != nil {
			return nil, false, err
		}
		match := subtle.ConstantTimeCompare(sum[:], trailer)
		clear(sum[:])
		if match != 1 {
			return nil, false, pgpError("Corrupt key packet")
		}
	} else {
		var sum uint16
		for i, octet := range wire.data {
			if i&4095 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, false, err
				}
			}
			sum += uint16(octet)
		}
		if sum != binary.BigEndian.Uint16(trailer) {
			return nil, false, pgpError("Corrupt key packet")
		}
	}
	if err := pkt.expectEnd(ctx); err != nil {
		return nil, false, err
	}
	if pub.algorithm == pgpElGamalEncrypt {
		pub.elg.x = new(big.Int).SetBytes(mpis[0].value(wire.data))
		pub.elg.xBits = mpis[0].bits
		return nil, false, nil
	}
	if !pgpRSAEncryption(pub.algorithm) {
		return nil, false, nil
	}
	parts := new([3]big.Int)
	for i := range parts {
		parts[i].SetBytes(mpis[i].value(wire.data))
	}
	return &rsa.PrivateKey{
		PublicKey: pub.public,
		D:         &parts[0],
		Primes:    []*big.Int{&parts[1], &parts[2]},
	}, parts[0].BitLen() != mpis[0].bits, nil
}
