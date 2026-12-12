package enginetests

import (
	"errors"
	"math"
	"testing"

	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestBtreeGiSTScalarDistanceValues(t *testing.T) {
	types := make(map[sqltype.ID]*sqltype.Descriptor)
	for _, typ := range sqltype.Builtins() {
		types[typ.ID()] = typ
	}
	checkRange := func(err error, message string) {
		t.Helper()
		var diagnostic *sqlstate.Error
		if !errors.As(err, &diagnostic) || diagnostic.Code != "22003" || diagnostic.Message != message || diagnostic.Position != "" {
			t.Fatalf("range failure = %v, want unlocated 22003 %s", err, message)
		}
	}
	integer := func(typ *sqltype.Descriptor, n int64) sqltype.Value {
		t.Helper()
		v, err := sqltype.Integer(typ, n)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, tc := range []struct {
		id      sqltype.ID
		max     int64
		message string
	}{
		{sqltype.Int2, math.MaxInt16, "smallint out of range"},
		{sqltype.Int4, math.MaxInt32, "integer out of range"},
		{sqltype.Int8, math.MaxInt64, "bigint out of range"},
	} {
		typ := types[tc.id]
		min, max, zero := integer(typ, -tc.max-1), integer(typ, tc.max), integer(typ, 0)
		for _, args := range [][2]sqltype.Value{{max, zero}, {zero, max}, {integer(typ, -tc.max), zero}} {
			v, err := sqltype.BtreeGiSTDistance(typ, args[0], args[1])
			n, decode := v.Integer()
			if v.Type() != typ || n != tc.max || err != nil || decode != nil {
				t.Fatalf("type %d: %d, %v, %v", tc.id, n, err, decode)
			}
		}
		for _, args := range [][2]sqltype.Value{{min, zero}, {zero, min}, {min, max}, {max, min}} {
			_, err := sqltype.BtreeGiSTDistance(typ, args[0], args[1])
			checkRange(err, tc.message)
		}
		for _, args := range [][2]sqltype.Value{{sqltype.Null(typ), min}, {min, sqltype.Null(typ)}} {
			v, err := sqltype.BtreeGiSTDistance(typ, args[0], args[1])
			if v.Type() != typ || !v.IsNull() || err != nil {
				t.Fatalf("type %d: strict NULL = %v, %v", tc.id, v, err)
			}
		}
	}
	big := types[sqltype.Int8]
	v, err := sqltype.BtreeGiSTDistance(big, integer(big, 9007199254740993), integer(big, 9007199254740992))
	if n, decode := v.Integer(); n != 1 || err != nil || decode != nil {
		t.Fatalf("exact bigint distance = %d, %v, %v", n, err, decode)
	}

	floating := func(typ *sqltype.Descriptor, n float64) sqltype.Value {
		t.Helper()
		v, err := sqltype.Float(typ, n)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	nan, inf := math.NaN(), math.Inf(1)
	for _, id := range []sqltype.ID{sqltype.Float4, sqltype.Float8} {
		typ := types[id]
		max := math.MaxFloat64
		if id == sqltype.Float4 {
			max = math.MaxFloat32
		}
		_, err := sqltype.BtreeGiSTDistance(typ, floating(typ, max), floating(typ, -max))
		checkRange(err, "value out of range: overflow")
		for _, tc := range [][3]float64{{nan, nan, 0}, {inf, inf, 0}, {-inf, -inf, 0}, {math.Copysign(0, -1), 0, 0},
			{nan, 1, inf}, {nan, -inf, inf}, {inf, -inf, inf}, {1, -inf, inf}} {
			a, b := floating(typ, tc[0]), floating(typ, tc[1])
			for _, args := range [][2]sqltype.Value{{a, b}, {b, a}} {
				v, err := sqltype.BtreeGiSTDistance(typ, args[0], args[1])
				got, decode := v.Float()
				if v.Type() != typ || math.Float64bits(got) != math.Float64bits(tc[2]) || err != nil || decode != nil {
					t.Fatalf("type %d: %v = %v, %v, %v", id, tc, got, err, decode)
				}
			}
		}
	}
	real := types[sqltype.Float4]
	v, err = sqltype.BtreeGiSTDistance(real, floating(real, 1), floating(real, -0x1p-24))
	if got, decode := v.Float(); got != 1 || err != nil || decode != nil {
		t.Fatalf("binary32 halfway distance = %v, %v, %v", got, err, decode)
	}
	for _, id := range []sqltype.ID{sqltype.Bool, sqltype.Numeric} {
		typ := types[id]
		if _, err := sqltype.BtreeGiSTDistance(typ, sqltype.Null(typ), sqltype.Null(typ)); err == nil {
			t.Fatalf("admitted non-distance type %d", id)
		}
	}

	small, int4 := types[sqltype.Int2], types[sqltype.Int4]
	for _, tc := range [][2]int64{{-1, 0}, {0, 0}, {1, 1}, {2, 2}, {3, 3}, {4, 4}, {5, 5}, {6, 0}, {math.MaxInt32, 0}} {
		v, err := sqltype.BtreeGiSTTranslateComparison(small, integer(int4, tc[0]))
		got, decode := v.Integer()
		if v.Type() != small || got != tc[1] || err != nil || decode != nil {
			t.Fatalf("strategy translation of %d = %d, %v, %v", tc[0], got, err, decode)
		}
	}
	if v, err := sqltype.BtreeGiSTTranslateComparison(small, sqltype.Null(int4)); v.Type() != small || !v.IsNull() || err != nil {
		t.Fatalf("strict translation = %v, %v", v, err)
	}
}

func TestBtreeGiSTCompoundDistanceValues(t *testing.T) {
	types := make(map[sqltype.ID]*sqltype.Descriptor)
	for _, typ := range sqltype.Builtins() {
		types[typ.ID()] = typ
	}
	money := types[sqltype.Money]
	mkMoney := func(units int64) sqltype.Value {
		t.Helper()
		v, err := sqltype.MoneyValue(money, units)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	checkRange := func(err error) {
		t.Helper()
		var diagnostic *sqlstate.Error
		if !errors.As(err, &diagnostic) || diagnostic.Code != "22003" || diagnostic.Message != "money out of range" || diagnostic.Position != "" {
			t.Fatalf("money range failure = %v, want unlocated 22003 money out of range", err)
		}
	}
	for _, tc := range []struct {
		a, b, want int64
	}{
		{0, 0, 0},
		{725, 200, 525},
		{-150, 225, 375},
		{math.MaxInt64, 0, math.MaxInt64},
		{-math.MaxInt64, 0, math.MaxInt64},
		{math.MinInt64, math.MinInt64, 0},
		{math.MaxInt64, math.MaxInt64, 0},
		{math.MinInt64, -1, math.MaxInt64},
	} {
		left, right := mkMoney(tc.a), mkMoney(tc.b)
		for _, pair := range [][2]sqltype.Value{{left, right}, {right, left}} {
			v, err := sqltype.BtreeGiSTDistance(money, pair[0], pair[1])
			got, decode := v.MoneyUnits()
			if v.Type() != money || got != tc.want || err != nil || decode != nil {
				t.Fatalf("money distance(%d, %d) = %d, %v, %v", tc.a, tc.b, got, err, decode)
			}
		}
	}
	min, max, zero := mkMoney(math.MinInt64), mkMoney(math.MaxInt64), mkMoney(0)
	for _, pair := range [][2]sqltype.Value{{min, zero}, {zero, min}, {min, max}, {max, min}} {
		if _, err := sqltype.BtreeGiSTDistance(money, pair[0], pair[1]); err == nil {
			t.Fatalf("expected overflow for %v", pair)
		} else {
			checkRange(err)
		}
	}
	for _, pair := range [][2]sqltype.Value{{sqltype.Null(money), min}, {min, sqltype.Null(money)}} {
		v, err := sqltype.BtreeGiSTDistance(money, pair[0], pair[1])
		if v.Type() != money || !v.IsNull() || err != nil {
			t.Fatalf("money strict NULL = %v, %v", v, err)
		}
	}
	for _, id := range []sqltype.ID{sqltype.Bit, sqltype.VarBit} {
		typ := types[id]
		if _, err := sqltype.BtreeGiSTDistance(typ, sqltype.Null(typ), sqltype.Null(typ)); err == nil {
			t.Fatalf("admitted non-distance compound type %d", id)
		}
	}
}

func TestBtreeGiSTNetworkDistanceValues(t *testing.T) {
	types := make(map[sqltype.ID]*sqltype.Descriptor)
	for _, typ := range sqltype.Builtins() {
		types[typ.ID()] = typ
	}
	oidType := types[sqltype.Oid]
	mkOID := func(n uint32) sqltype.Value {
		t.Helper()
		v, err := sqltype.OIDValue(oidType, n)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, tc := range []struct {
		a, b, want uint32
	}{
		{0, 0, 0},
		{10, 3, 7},
		{0, math.MaxUint32, math.MaxUint32},
		{math.MaxUint32, 0, math.MaxUint32},
		{2147483648, 2147483647, 1},
		{math.MaxUint32, math.MaxUint32, 0},
	} {
		left, right := mkOID(tc.a), mkOID(tc.b)
		for _, pair := range [][2]sqltype.Value{{left, right}, {right, left}} {
			v, err := sqltype.BtreeGiSTDistance(oidType, pair[0], pair[1])
			got, decode := v.OID()
			if v.Type() != oidType || got != tc.want || err != nil || decode != nil {
				t.Fatalf("oid distance(%d, %d) = %d, %v, %v", tc.a, tc.b, got, err, decode)
			}
		}
	}
	for _, pair := range [][2]sqltype.Value{{sqltype.Null(oidType), mkOID(42)}, {mkOID(42), sqltype.Null(oidType)}, {sqltype.Null(oidType), sqltype.Null(oidType)}} {
		v, err := sqltype.BtreeGiSTDistance(oidType, pair[0], pair[1])
		if v.Type() != oidType || !v.IsNull() || err != nil {
			t.Fatalf("oid strict NULL = %v, %v", v, err)
		}
	}
	for _, id := range []sqltype.ID{sqltype.Inet, sqltype.Cidr, sqltype.Macaddr, sqltype.Macaddr8, sqltype.UUID} {
		typ := types[id]
		if _, err := sqltype.BtreeGiSTDistance(typ, sqltype.Null(typ), sqltype.Null(typ)); err == nil {
			t.Fatalf("admitted non-distance network type %d", id)
		}
	}
	// GiSTStorageKey length 32 acceptance and invalid-length rejection.
	key32, err := sqltype.GiSTStorageKey(50000, "gbtreekey32", "gbtreekey32", 32)
	if err != nil || !key32.IsGiSTStorageKey() || key32.PostgreSQLTypeLength() != 32 {
		t.Fatalf("GiSTStorageKey(32) = %v, %v", key32, err)
	}
	if _, err := sqltype.GiSTStorageKey(50001, "gbtreekey64", "gbtreekey64", 64); err == nil {
		t.Fatal("GiSTStorageKey admitted unsupported length 64")
	}
}
