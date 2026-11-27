package exec

import "stuntgres/internal/sqltype"

// Materialized sources keep every produced row in one flat []sqltype.Value,
// often thousands of wide rows. Above a few hundred elements append grows a
// slice by about 1.25x, so a large result is copied about five times as it
// grows. These helpers grow by doubling instead and otherwise behave exactly
// like the append they replace.

// growFlat returns flat with room for n more values past its length.
func growFlat(flat []sqltype.Value, n int) []sqltype.Value {
	if need := len(flat) + n; need > cap(flat) {
		grown := make([]sqltype.Value, len(flat), max(2*cap(flat), need, 64))
		copy(grown, flat)
		return grown
	}
	return flat
}

// appendFlat is append(flat, row...) with doubling growth.
func appendFlat(flat []sqltype.Value, row ...sqltype.Value) []sqltype.Value {
	return append(growFlat(flat, len(row)), row...)
}

// appendZeroFlat is append(flat, make([]sqltype.Value, n)...) with doubling
// growth: the n values past the old length are zero.
func appendZeroFlat(flat []sqltype.Value, n int) []sqltype.Value {
	flat = growFlat(flat, n)
	start := len(flat)
	flat = flat[:start+n]
	clear(flat[start:])
	return flat
}
