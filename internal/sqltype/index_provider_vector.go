package sqltype

import (
	"cmp"
	"context"
)

// compareOIDVectorWords is the native btoidvectorcmp kernel: vector length
// first, then unsigned elements. It does not bind or resolve an operation.
func compareOIDVectorWords(ctx context.Context, aLen, bLen int, a, b func(int) uint64) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if sign := cmp.Compare(aLen, bLen); sign != 0 {
		return sign, nil
	}
	for i := range aLen {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if sign := cmp.Compare(a(i), b(i)); sign != 0 {
			return sign, nil
		}
	}
	return 0, nil
}
