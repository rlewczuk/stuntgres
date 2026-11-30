package pgcrypto

import (
	"context"
	"crypto/rsa"
	"crypto/subtle"
	"encoding/binary"
	"math/big"
	"math/bits"
)

// PostgreSQL accepts legacy OpenPGP keys below crypto/rsa's 1024-bit floor.
// This fixed-width private operation is only for importing those existing PGP
// keys. It does not change the process-wide RSA policy or generate legacy keys.
// All Montgomery loops and exponent selection depend on public modulus width,
// not private exponent bits or decrypted data.
func pgpOpenLegacyRSA(ctx context.Context, key *rsa.PrivateKey, ciphertext *big.Int) ([]byte, error) {
	width := key.Size()
	if width < 11 || width > 128 || key.N.Bit(0) == 0 || key.D.Sign() <= 0 || key.D.BitLen() > width*8 {
		return nil, rsa.ErrDecryption
	}
	limbs := (width + 7) / 8
	var w pgpLegacyMontgomery
	defer func() { w = pgpLegacyMontgomery{} }()
	mod := w.mod[:limbs]
	var scratch [128]byte
	defer clear(scratch[:])
	pgpLegacyDecode(mod, key.N, scratch[:limbs*8])
	// Newton iteration: x^-1 = x^-1 * (2 - x*x^-1) mod 2^64.
	inv := uint64(1)
	for range 6 {
		inv *= 2 - mod[0]*inv
	}
	w.negativeInverse = -inv
	var residue big.Int
	var base, result, square, product [16]uint64
	defer clear(base[:])
	defer clear(result[:])
	defer clear(square[:])
	defer clear(product[:])
	// The modulus and ciphertext representative are public. Only their
	// Montgomery conversion uses math/big, never private exponentiation.
	residue.Lsh(big.NewInt(1), uint(limbs*64))
	residue.Mod(&residue, key.N)
	pgpLegacyDecode(result[:limbs], &residue, scratch[:limbs*8])
	residue.Mul(&residue, ciphertext)
	residue.Mod(&residue, key.N)
	pgpLegacyDecode(base[:limbs], &residue, scratch[:limbs*8])
	key.D.FillBytes(scratch[:width])
	for _, octet := range scratch[:width] {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for bit := 7; bit >= 0; bit-- {
			w.mul(square[:limbs], result[:limbs], result[:limbs])
			w.mul(product[:limbs], square[:limbs], base[:limbs])
			mask := -uint64(octet >> bit & 1)
			for i := range limbs {
				result[i] = square[i] ^ ((square[i] ^ product[i]) & mask)
			}
		}
	}
	clear(base[:])
	base[0] = 1
	w.mul(square[:limbs], result[:limbs], base[:limbs])
	for i := range limbs {
		binary.BigEndian.PutUint64(scratch[8*(limbs-1-i):], square[i])
	}
	return pgpLegacyUnpad(scratch[limbs*8-width : limbs*8])
}

type pgpLegacyMontgomery struct {
	mod             [16]uint64
	product         [33]uint64
	negativeInverse uint64
}

// Carry out the word-at-a-time Montgomery REDC operation (HAC §14.3.2).
// Inputs are below N and output is reduced with one conditional subtraction.
func (w *pgpLegacyMontgomery) mul(out, a, b []uint64) {
	n := len(out)
	p := w.product[:2*n+1]
	clear(p)
	for i, word := range b {
		p[i+n] = pgpLegacyAddProduct(p[i:i+n], a, word)
	}
	for i := range n {
		carry := pgpLegacyAddProduct(p[i:i+n], w.mod[:n], p[i]*w.negativeInverse)
		var overflow uint64
		p[i+n], overflow = bits.Add64(p[i+n], carry, 0)
		for j := i + n + 1; j <= 2*n; j++ {
			p[j], overflow = bits.Add64(p[j], 0, overflow)
		}
	}
	var borrow uint64
	for i := range n {
		out[i], borrow = bits.Sub64(p[n+i], w.mod[i], borrow)
	}
	// The extra high word is at most one. A borrow only calls for restoring
	// the unsubtracted value when that extra word is zero.
	mask := -(borrow & (1 ^ p[2*n]))
	for i := range out {
		out[i] ^= (out[i] ^ p[n+i]) & mask
	}
}

func pgpLegacyAddProduct(dst, src []uint64, word uint64) uint64 {
	var carry uint64
	for i, srcWord := range src {
		upper, lower := bits.Mul64(srcWord, word)
		lower, c := bits.Add64(lower, dst[i], 0)
		upper += c
		dst[i], c = bits.Add64(lower, carry, 0)
		carry = upper + c
	}
	return carry
}

func pgpLegacyDecode(dst []uint64, src *big.Int, scratch []byte) {
	src.FillBytes(scratch)
	for i := range dst {
		dst[i] = binary.BigEndian.Uint64(scratch[8*(len(dst)-1-i):])
	}
}

func pgpLegacyUnpad(encoded []byte) ([]byte, error) {
	valid := subtle.ConstantTimeByteEq(encoded[0], 0) & subtle.ConstantTimeByteEq(encoded[1], 2)
	searching, separator := 1, 0
	for i := 2; i < len(encoded); i++ {
		zero := subtle.ConstantTimeByteEq(encoded[i], 0)
		separator = subtle.ConstantTimeSelect(searching&zero, i, separator)
		searching &= 1 ^ zero
	}
	valid &= (1 ^ searching) & subtle.ConstantTimeLessOrEq(10, separator)
	if valid == 0 {
		return nil, rsa.ErrDecryption
	}
	return append([]byte(nil), encoded[separator+1:]...), nil
}
