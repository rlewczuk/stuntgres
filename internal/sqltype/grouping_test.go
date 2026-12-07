package sqltype

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
)

func TestGroupingConcreteTypes(t *testing.T) {
	types := testTypes()
	ctx := context.Background()
	for _, tc := range []struct {
		id    ID
		a, b  string
		equal bool
	}{
		{Bool, "true", "false", false}, {Int2, "1", "1", true}, {Int4, "1", "2", false}, {Int8, "9223372036854775807", "9223372036854775807", true},
		{Text, "a", "a ", false}, {VarChar, "a", "a ", false}, {BPChar, "a", "a ", true}, {Name, "a", "b", false},
		{Numeric, "1", "1.00", true}, {Numeric, "-0", "0.00", true}, {Numeric, "NaN", "NaN", true}, {Numeric, "Infinity", "-Infinity", false},
		{Float4, "-0", "0", true}, {Float8, "NaN", "NaN", true}, {Float8, "Infinity", "-Infinity", false},
		{Bytea, `\x00ff`, `\x0000`, false}, {Date, "infinity", "infinity", true}, {Date, "-infinity", "infinity", false},
		{Time, "01:00:00", "02:00:00", false}, {Timestamp, "infinity", "infinity", true},
		{UUID, "00000000-0000-0000-0000-000000000001", "00000000-0000-0000-0000-000000000002", false},
		{Regclass, "0", "0", true}, {Regclass, "4294967295", "4294967295", true}, {Regclass, "0", "4294967295", false},
	} {
		t.Run(tc.a+"/"+tc.b+"/"+types[tc.id].Name(), func(t *testing.T) {
			d := types[tc.id]
			input := func(s string) Value {
				if tc.id == Name || tc.id == Regclass {
					return String(d, s)
				}
				v, err := d.Input(ctx, s, -1)
				if err != nil {
					t.Fatal(err)
				}
				return v
			}
			a, b := input(tc.a), input(tc.b)
			g, err := BindGrouping(d.Usage())
			if err != nil {
				t.Fatal(err)
			}
			equal, err := g.Equal(ctx, a, b)
			if err != nil || equal != tc.equal {
				t.Fatal(equal, err, tc)
			}
			ah, err := g.Hash(ctx, a)
			if err != nil {
				t.Fatal(err)
			}
			bh, err := g.Hash(ctx, b)
			if err != nil {
				t.Fatal(err)
			}
			if equal && ah != bh {
				t.Fatal("equal key hash mismatch", ah, bh)
			}
			for _, v := range []Value{a, b} {
				same, err := g.Equal(ctx, v, v)
				if !same || err != nil {
					t.Fatal(same, err)
				}
				equal, err = g.Equal(ctx, Null(d), v)
				if equal || err != nil {
					t.Fatal(equal, err)
				}
			}
			equal, err = g.Equal(ctx, Null(d), Null(d))
			if !equal || err != nil {
				t.Fatal(equal, err)
			}
			strict, err := BindComparisonPredicate(CompareEqual, d, d, types[Bool], d.Usage().Collation, false)
			if err != nil {
				t.Fatal(err)
			}
			v, err := strict.Evaluate(ctx, Null(d), Null(d), InputEnvironment{})
			if err != nil || !v.IsNull() {
				t.Fatal(v, err)
			}
		})
	}
	// Different NaN payloads are one SQL key, not Go bit identity.
	g, _ := BindGrouping(types[Float8].Usage())
	a := Value{typ: types[Float8], floating: math.Float64frombits(0x7ff8000000000001)}
	b := Value{typ: types[Float8], floating: math.Float64frombits(0x7ff8000000000002)}
	ah, _ := g.Hash(ctx, a)
	bh, _ := g.Hash(ctx, b)
	same, err := g.Equal(ctx, a, b)
	if !same || err != nil || ah != bh {
		t.Fatal(same, err, ah, bh)
	}
}

func TestGroupingBitStrings(t *testing.T) {
	types := testTypes()
	ctx := context.Background()
	fixed := Usage{Type: types[Bit], Typmod: 8}
	varying := Usage{Type: types[VarBit], Typmod: 8}
	input := func(usage Usage, text string) Value {
		t.Helper()
		v, err := usage.Type.Input(ctx, text, usage.Typmod)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	bind := func(usage Usage) Grouping {
		t.Helper()
		g, err := BindGrouping(usage)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	checkPair := func(g Grouping, a, b Value, wantEqual bool) {
		t.Helper()
		equal, err := g.Equal(ctx, a, b)
		if err != nil || equal != wantEqual {
			t.Fatalf("grouping equality = %v, %v; want %v", equal, err, wantEqual)
		}
		ah, err := g.Hash(ctx, a)
		if err != nil {
			t.Fatal(err)
		}
		bh, err := g.Hash(ctx, b)
		if err != nil {
			t.Fatal(err)
		}
		// In addition to equal-key agreement, these specific unequal pairs
		// witness that digits, actual width and NULL framing affect hashing.
		if (ah == bh) != wantEqual {
			t.Fatalf("grouping hashes = %d and %d; want equality %v", ah, bh, wantEqual)
		}
	}
	fg, vg := bind(fixed), bind(varying)
	f, v := input(fixed, "00000001"), input(varying, "01")
	checkPair(fg, f, input(fixed, strings.Clone("00000001")), true)
	checkPair(fg, f, input(fixed, "00000000"), false)
	checkPair(vg, v, input(varying, strings.Clone("01")), true)
	checkPair(vg, v, input(varying, "00"), false)
	// Both values would pack to the same padded byte.
	checkPair(vg, input(varying, "1"), input(varying, "10"), false)
	null := Null(varying.Type)
	checkPair(vg, null, Null(varying.Type), true)
	checkPair(vg, input(varying, ""), null, false)

	foreign := Usage{Type: testTypes()[VarBit], Typmod: 8}
	for _, tc := range []struct {
		name string
		a, b Value
	}{
		{"foreign datum", v, input(foreign, "01")},
		{"foreign NULL", null, Null(foreign.Type)},
		{"wrong family", input(varying, "00000001"), f},
	} {
		if key, err := vg.Hash(ctx, tc.b); err == nil || key != 0 {
			t.Fatalf("%s hash = %d, %v; want rejection", tc.name, key, err)
		}
		if equal, err := vg.Equal(ctx, tc.a, tc.b); err == nil || equal {
			t.Fatalf("%s equality = %v, %v; want rejection", tc.name, equal, err)
		}
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if key, err := vg.Hash(canceled, v); !errors.Is(err, context.Canceled) || key != 0 {
		t.Fatalf("pre-canceled hash = %d, %v; want cancellation without a key", key, err)
	}
	if equal, err := vg.Equal(canceled, v, v); !errors.Is(err, context.Canceled) || equal {
		t.Fatalf("pre-canceled equality = %v, %v; want cancellation", equal, err)
	}
	unbounded := varying.Type.Usage()
	long := input(unbounded, strings.Repeat("10", 1024))
	// Entry and digit zero succeed; the checkpoint at digit 1024 cancels.
	midHash := &groupingCancelContext{Context: ctx, at: 3}
	if key, err := bind(unbounded).Hash(midHash, long); !errors.Is(err, context.Canceled) || key != 0 {
		t.Fatalf("mid-scan hash = %d, %v; want cancellation without a key", key, err)
	}
}

func TestGroupingOwnershipAndCancellation(t *testing.T) {
	types := testTypes()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	g, _ := BindGrouping(types[Text].Usage())
	a := String(types[Text], "a")
	if _, err := g.Hash(ctx, a); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := g.Equal(ctx, a, a); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := BindGrouping(Usage{}); err == nil {
		t.Fatal("unknown key admitted")
	}
	foreign := testTypes()
	if _, err := g.Hash(context.Background(), String(foreign[Text], "a")); err == nil {
		t.Fatal("foreign descriptor admitted")
	}
	oid, _ := BindGrouping(types[Regclass].Usage())
	for _, s := range []string{"01", "+1", "name", "4294967296", ""} {
		if _, err := oid.Hash(context.Background(), String(types[Regclass], s)); err == nil {
			t.Fatal("noncanonical OID", s)
		}
	}
}

type groupingCancelContext struct {
	context.Context
	calls, at int
}

func (c *groupingCancelContext) Err() error {
	c.calls++
	if c.calls >= c.at {
		return context.Canceled
	}
	return nil
}
func TestGroupingMidHashAndEqualityCancellation(t *testing.T) {
	types := testTypes()
	g, _ := BindGrouping(types[Text].Usage())
	value := String(types[Text], strings.Repeat("x", 2048))
	hashContext := &groupingCancelContext{Context: context.Background(), at: 3}
	if _, err := g.Hash(hashContext, value); !errors.Is(err, context.Canceled) || hashContext.calls != 3 {
		t.Fatal(err, hashContext.calls)
	}
	equalContext := &groupingCancelContext{Context: context.Background(), at: 3}
	if _, err := g.Equal(equalContext, value, value); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
