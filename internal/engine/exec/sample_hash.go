package exec

import "math"

// PostgreSQL's TABLESAMPLE methods do not step a pseudo-random sequence:
// bernoulli.c hashes each (block, offset, seed) triple and system.c hashes each
// (block, seed) pair, keeping the candidate when hash_any falls below the
// cutoff rint(2^32 * percent / 100). These routines reproduce REL_18_6's
// hash_any and hashfloat8 on the pinned little-endian oracle, so a REPEATABLE
// seed selects PostgreSQL's rows rather than merely a stable native sample.
//
// The hash input is treated as the little-endian uint32 words PostgreSQL feeds
// to hash_any; a relation without physical pages is simulated as block 0 with
// visible-offset order.

// sampleSeedHash mirrors hashfloat8: both signed zeros map to zero and every
// NaN maps to the canonical quiet NaN before the float8 bytes are hashed.
func sampleSeedHash(seed float64) uint32 {
	if seed == 0 {
		return 0
	}
	if math.IsNaN(seed) {
		seed = math.Float64frombits(0x7ff8000000000000)
	}
	bits := math.Float64bits(seed)
	return sampleHash2(uint32(bits), uint32(bits>>32))
}

// sampleTupleHash mirrors bernoulli.c's hash_any over {block, offset, seed}.
func sampleTupleHash(block, offset, seed uint32) uint32 {
	return sampleHash3(block, offset, seed)
}

// sampleBlockHash mirrors system.c's hash_any over {block, seed}.
func sampleBlockHash(block, seed uint32) uint32 {
	return sampleHash2(block, seed)
}

// sampleHash2 hashes two little-endian uint32 words as PG's hash_bytes does
// for an eight-byte key.
func sampleHash2(w0, w1 uint32) uint32 {
	a := uint32(0x9e3779b9) + 8 + 3923095
	b, c := a, a
	a += w0
	b += w1
	return sampleFinal(a, b, c)
}

// sampleHash3 hashes three little-endian uint32 words as PG's hash_bytes does
// for a twelve-byte key.
func sampleHash3(w0, w1, w2 uint32) uint32 {
	a := uint32(0x9e3779b9) + 12 + 3923095
	b, c := a, a
	a += w0
	b += w1
	c += w2
	a, b, c = sampleMix(a, b, c)
	return sampleFinal(a, b, c)
}

func sampleRotate(x uint32, k uint) uint32 {
	return x<<k | x>>(32-k)
}

// sampleMix is hashfn.c's mix() for three 32-bit values.
func sampleMix(a, b, c uint32) (uint32, uint32, uint32) {
	a -= c
	a ^= sampleRotate(c, 4)
	c += b
	b -= a
	b ^= sampleRotate(a, 6)
	a += c
	c -= b
	c ^= sampleRotate(b, 8)
	b += a
	a -= c
	a ^= sampleRotate(c, 16)
	c += b
	b -= a
	b ^= sampleRotate(a, 19)
	a += c
	c -= b
	c ^= sampleRotate(b, 4)
	b += a
	return a, b, c
}

// sampleFinal is hashfn.c's final() for three 32-bit values.
func sampleFinal(a, b, c uint32) uint32 {
	c ^= b
	c -= sampleRotate(b, 14)
	a ^= c
	a -= sampleRotate(c, 11)
	b ^= a
	b -= sampleRotate(a, 25)
	c ^= b
	c -= sampleRotate(b, 16)
	a ^= c
	a -= sampleRotate(c, 4)
	b ^= a
	b -= sampleRotate(a, 14)
	c ^= b
	c -= sampleRotate(b, 24)
	return c
}
