package sqltype

import "testing"

func TestMathScalarExpDecimalRounding(t *testing.T) {
	for _, tc := range []struct {
		coefficient     string
		exponent, scale int64
		want            string
		wantExponent    int64
	}{
		{"125", -2, 1, "13", -1}, {"-125", -2, 1, "-13", -1},
		{"124", -2, 1, "12", -1}, {"-124", -2, 1, "-12", -1},
		{"9995", -3, 2, "1000", -2}, {"-9995", -3, 2, "-1000", -2},
		{"1", -20, 16, "0", -16}, {"-1", -20, 16, "0", -16},
		{"123", 0, 16, "123", 0},
	} {
		var w expScratch
		var value expDecimal
		value.coefficient.SetString(tc.coefficient, 10)
		value.exponent = tc.exponent
		w.round(&value, &value.coefficient, value.exponent, tc.scale)
		if value.coefficient.String() != tc.want || value.exponent != tc.wantExponent {
			t.Fatal(tc, value.coefficient.String(), value.exponent)
		}
	}
	var w expScratch
	for _, tc := range []struct {
		input string
		want  int64
	}{{"0", 1}, {"1", 1}, {"9", 1}, {"10", 2}, {"99", 2}, {"100", 3}, {"9999", 4}, {"10000", 5}} {
		var value expDecimal
		value.coefficient.SetString(tc.input, 10)
		if got := w.digits(&value.coefficient); got != tc.want {
			t.Fatal(tc, got)
		}
	}

	for _, tc := range []struct {
		dividend        string
		exponent        int64
		divisor, scale  int64
		want            string
		wantExponent    int64
	}{
		// Exact quotients across shift == 0, shift > 0, shift < 0.
		{"12", 0, 3, 0, "4", 0},
		{"1", 0, 4, 2, "25", -2},
		{"1200", -2, 3, 0, "4", 0},
		// Below-half remainders (positive and negative) across shift directions.
		{"7", 0, 3, 0, "2", 0},
		{"-7", 0, 3, 0, "-2", 0},
		{"1", 0, 3, 2, "33", -2},
		{"-1", 0, 3, 2, "-33", -2},
		{"149", -2, 1, 0, "1", 0},
		{"-149", -2, 1, 0, "-1", 0},
		// Above-half remainders.
		{"8", 0, 3, 0, "3", 0},
		{"-8", 0, 3, 0, "-3", 0},
		// Positive and negative half-way ties across shift directions.
		{"5", 0, 2, 0, "3", 0},
		{"-5", 0, 2, 0, "-3", 0},
		{"1", 0, 8, 2, "13", -2},
		{"-1", 0, 8, 2, "-13", -2},
		{"15", -1, 1, 0, "2", 0},
		{"-15", -1, 1, 0, "-2", 0},
		// Zero dividend across shift directions.
		{"0", 0, 3, 2, "0", -2},
		{"0", -3, 3, 1, "0", -1},
	} {
		var a, b, out expDecimal
		a.coefficient.SetString(tc.dividend, 10)
		a.exponent = tc.exponent
		b.coefficient.SetInt64(tc.divisor)

		w.divideInt(&out, &a, tc.divisor, tc.scale)
		if out.coefficient.String() != tc.want || out.exponent != tc.wantExponent {
			t.Fatalf("divideInt %+v: got %se%d", tc, out.coefficient.String(), out.exponent)
		}

		var aAlias expDecimal
		aAlias.coefficient.Set(&a.coefficient)
		aAlias.exponent = a.exponent
		w.divideInt(&aAlias, &aAlias, tc.divisor, tc.scale)
		if aAlias.coefficient.String() != tc.want || aAlias.exponent != tc.wantExponent {
			t.Fatalf("divideInt aliased %+v: got %se%d", tc, aAlias.coefficient.String(), aAlias.exponent)
		}

		w.divide(&out, &a, &b, tc.scale)
		if out.coefficient.String() != tc.want || out.exponent != tc.wantExponent {
			t.Fatalf("divide %+v: got %se%d", tc, out.coefficient.String(), out.exponent)
		}

		aAlias.coefficient.Set(&a.coefficient)
		aAlias.exponent = a.exponent
		w.divide(&aAlias, &aAlias, &b, tc.scale)
		if aAlias.coefficient.String() != tc.want || aAlias.exponent != tc.wantExponent {
			t.Fatalf("divide out==a %+v: got %se%d", tc, aAlias.coefficient.String(), aAlias.exponent)
		}

		var bAlias expDecimal
		bAlias.coefficient.Set(&b.coefficient)
		bAlias.exponent = b.exponent
		w.divide(&bAlias, &a, &bAlias, tc.scale)
		if bAlias.coefficient.String() != tc.want || bAlias.exponent != tc.wantExponent {
			t.Fatalf("divide out==b %+v: got %se%d", tc, bAlias.coefficient.String(), bAlias.exponent)
		}
	}

	for _, tc := range []struct {
		aCoeff       string
		aExp         int64
		bCoeff       string
		bExp, scale  int64
		want         string
		wantExponent int64
	}{
		// Negative decimal divisors across shift == 0, shift > 0, shift < 0.
		{"5", 0, "-2", 0, 0, "-3", 0},
		{"-5", 0, "-2", 0, 0, "3", 0},
		{"7", 0, "-3", 0, 0, "-2", 0},
		{"-7", 0, "-3", 0, 0, "2", 0},
		{"1", 0, "-8", 0, 2, "-13", -2},
		{"-1", 0, "-8", 0, 2, "13", -2},
		{"3", -1, "-2", -3, 0, "-150", 0},
		{"15", -2, "-1", -1, 0, "-2", 0},
		{"-15", -2, "-1", -1, 0, "2", 0},
		{"14", -2, "-1", -1, 0, "-1", 0},
		{"0", -2, "-5", -1, 2, "0", -2},
	} {
		var a, b, out expDecimal
		a.coefficient.SetString(tc.aCoeff, 10)
		a.exponent = tc.aExp
		b.coefficient.SetString(tc.bCoeff, 10)
		b.exponent = tc.bExp

		w.divide(&out, &a, &b, tc.scale)
		if out.coefficient.String() != tc.want || out.exponent != tc.wantExponent {
			t.Fatalf("divide neg %+v: got %se%d", tc, out.coefficient.String(), out.exponent)
		}

		var aAlias expDecimal
		aAlias.coefficient.Set(&a.coefficient)
		aAlias.exponent = a.exponent
		w.divide(&aAlias, &aAlias, &b, tc.scale)
		if aAlias.coefficient.String() != tc.want || aAlias.exponent != tc.wantExponent {
			t.Fatalf("divide neg out==a %+v: got %se%d", tc, aAlias.coefficient.String(), aAlias.exponent)
		}

		var bAlias expDecimal
		bAlias.coefficient.Set(&b.coefficient)
		bAlias.exponent = b.exponent
		w.divide(&bAlias, &a, &bAlias, tc.scale)
		if bAlias.coefficient.String() != tc.want || bAlias.exponent != tc.wantExponent {
			t.Fatalf("divide neg out==b %+v: got %se%d", tc, bAlias.coefficient.String(), bAlias.exponent)
		}
	}
}
