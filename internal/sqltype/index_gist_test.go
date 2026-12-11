package sqltype

import (
	"context"
	"testing"
)

func TestBindBtreeGiSTExclusionVarChar(t *testing.T) {
	types := testTypes()
	ctx := context.Background()
	textClass := IndexClass{Name: "gist_text_ops", Family: "gist_text_ops", input: Text, gist: true}
	coll := CollationRef{ID: 100, Derivation: Default}

	varcharDesc := types[VarChar]
	varcharUsage := Usage{Type: varcharDesc, Typmod: 16, Collation: coll}
	a, err := varcharDesc.Input(ctx, "zebra", 16)
	if err != nil {
		t.Fatal(err)
	}
	same, err := varcharDesc.Input(ctx, "zebra", 16)
	if err != nil {
		t.Fatal(err)
	}
	other, err := varcharDesc.Input(ctx, "zebra ", 16)
	if err != nil {
		t.Fatal(err)
	}
	nullVal := Null(varcharDesc)

	for _, tc := range []struct {
		strategy   int16
		member     uint32
		isEquality bool
	}{
		{3, 98, true},
		{6, 531, false},
	} {
		op, err := BindBtreeGiSTExclusion(varcharUsage, textClass, tc.strategy, tc.member)
		if err != nil {
			t.Fatalf("BindBtreeGiSTExclusion(varchar, strategy=%d) failed: %v", tc.strategy, err)
		}
		inputs, err := op.OperatorInputs()
		if err != nil || inputs != [2]ID{Text, Text} || op.Left != Text || op.Right != Text || op.IsEquality() != tc.isEquality {
			t.Fatalf("unexpected exclusion operator metadata: %#v inputs=%v err=%v", op, inputs, err)
		}
		for _, pair := range []struct {
			left, right Value
			want        bool
		}{
			{a, same, tc.isEquality},
			{a, other, !tc.isEquality},
			{other, a, !tc.isEquality},
			{a, nullVal, false},
			{nullVal, a, false},
			{nullVal, nullVal, false},
		} {
			got, err := op.Matches(ctx, pair.left, pair.right)
			if err != nil || got != pair.want {
				t.Fatalf("strategy %d Matches(%v, %v) = %t, %v; want %t", tc.strategy, pair.left, pair.right, got, err, pair.want)
			}
		}
	}

	// BPChar and Bytea must be rejected with gist_text_ops.
	for _, id := range []ID{BPChar, Bytea} {
		u := Usage{Type: types[id]}
		if id == BPChar {
			u.Collation = coll
		}
		if _, err := BindBtreeGiSTExclusion(u, textClass, 3, 98); err == nil {
			t.Fatalf("BindBtreeGiSTExclusion unexpectedly accepted %v with gist_text_ops", id)
		}
	}
}
