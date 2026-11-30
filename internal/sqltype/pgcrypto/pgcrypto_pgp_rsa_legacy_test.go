package pgcrypto

import (
	"encoding/binary"
	"math/big"
	"math/rand/v2"
	"testing"
)

func TestPgcryptoPGPPublicRSALegacyMontgomery(t *testing.T) {
	random := rand.New(rand.NewPCG(74, 815))
	one := big.NewInt(1)
	for _, width := range []int{63, 64, 65, 127, 128, 129, 511, 512, 513, 1023} {
		limit := new(big.Int).Lsh(one, uint(width))
		for i := range 12 {
			// Test both moduli near their width maximum and moduli with many
			// leading zeroes in their Montgomery limb representation.
			mod := new(big.Int).Sub(limit, big.NewInt(int64(i*2+1)))
			base := new(big.Int).Lsh(one, uint(((width+63)/64)*64))
			var w pgpLegacyMontgomery
			var scratch [128]byte
			n := (width + 63) / 64
			pgpLegacyDecode(w.mod[:n], mod, scratch[:n*8])
			inv := uint64(1)
			for range 6 {
				inv *= 2 - w.mod[0]*inv
			}
			w.negativeInverse = -inv
			for j := range n {
				binary.BigEndian.PutUint64(scratch[j*8:], random.Uint64())
			}
			left := new(big.Int).Mod(new(big.Int).SetBytes(scratch[:n*8]), mod)
			right := new(big.Int).Sub(mod, big.NewInt(int64(i+1)))
			want := new(big.Int).Mul(left, right)
			want.Mul(want, new(big.Int).ModInverse(base, mod)).Mod(want, mod)
			var a, b, got [16]uint64
			pgpLegacyDecode(a[:n], left, scratch[:n*8])
			pgpLegacyDecode(b[:n], right, scratch[:n*8])
			w.mul(got[:n], a[:n], b[:n])
			for j := range n {
				binary.BigEndian.PutUint64(scratch[(n-1-j)*8:], got[j])
			}
			if new(big.Int).SetBytes(scratch[:n*8]).Cmp(want) != 0 {
				t.Fatalf("Montgomery reduction disagrees at modulus width %d, vector %d", width, i)
			}
		}
	}
}
