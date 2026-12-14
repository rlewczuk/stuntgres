package sqltype

import (
	"context"
	"errors"
	"math"
	"strconv"
	"testing"

	"stuntgres/internal/sqlstate"
)

func TestBuiltinRangeFromValues(t *testing.T) {
	ctx := context.Background()
	types := testTypes()
	int4Desc := types[Int4]
	int8Desc := types[Int8]
	numDesc := types[Numeric]
	dateDesc := types[Date]
	tsDesc := types[Timestamp]
	tstzDesc := types[Timestamptz]

	int4Range := types[Int4Range]
	int8Range := types[Int8Range]
	numRange := types[NumRange]
	dateRange := types[DateRange]
	tsRange := types[TimestampRange]
	tstzRange := types[TimestamptzRange]

	mustIn := func(d *Descriptor, s string) Value {
		t.Helper()
		v, err := d.Input(ctx, s, -1)
		if err != nil {
			t.Fatalf("%s.Input(%q): %v", d.Name(), s, err)
		}
		return v
	}
	mustOut := func(v Value) string {
		t.Helper()
		s, err := v.Type().Output(ctx, v)
		if err != nil {
			t.Fatalf("%s.Output: %v", v.Type().Name(), err)
		}
		return s
	}

	cases := []struct {
		name  string
		desc  *Descriptor
		lower Value
		upper Value
		flags string
		want  string
	}{
		{"int4_default", int4Range, mustIn(int4Desc, "0"), mustIn(int4Desc, "10"), "[)", "[0,10)"},
		{"int4_closed", int4Range, mustIn(int4Desc, "0"), mustIn(int4Desc, "10"), "[]", "[0,11)"},
		{"int4_open_closed", int4Range, mustIn(int4Desc, "0"), mustIn(int4Desc, "10"), "(]", "[1,11)"},
		{"int4_open", int4Range, mustIn(int4Desc, "0"), mustIn(int4Desc, "10"), "()", "[1,10)"},
		{"int4_empty_equal", int4Range, mustIn(int4Desc, "4"), mustIn(int4Desc, "4"), "[)", "empty"},
		{"int4_empty_open", int4Range, mustIn(int4Desc, "4"), mustIn(int4Desc, "5"), "()", "empty"},
		{"int4_singleton", int4Range, mustIn(int4Desc, "4"), mustIn(int4Desc, "4"), "[]", "[4,5)"},
		{"int4_null_lower", int4Range, Null(int4Desc), mustIn(int4Desc, "10"), "[)", "(,10)"},
		{"int4_null_upper", int4Range, mustIn(int4Desc, "0"), Null(int4Desc), "(]", "[1,)"},
		{"int4_null_both", int4Range, Null(int4Desc), Null(int4Desc), "[]", "(,)"},
		{"int8_default", int8Range, mustIn(int8Desc, "0"), mustIn(int8Desc, "10"), "[)", "[0,10)"},
		{"int8_closed", int8Range, mustIn(int8Desc, "1"), mustIn(int8Desc, "5"), "[]", "[1,6)"},
		{"num_default", numRange, mustIn(numDesc, "0"), mustIn(numDesc, "10"), "[)", "[0,10)"},
		{"num_closed", numRange, mustIn(numDesc, "1.50"), mustIn(numDesc, "2.50"), "[]", "[1.50,2.50]"},
		{"num_open", numRange, mustIn(numDesc, "1"), mustIn(numDesc, "2"), "()", "(1,2)"},
		{"num_empty", numRange, mustIn(numDesc, "2"), mustIn(numDesc, "2"), "[)", "empty"},
		{"num_inf_nan", numRange, mustIn(numDesc, "-Infinity"), mustIn(numDesc, "NaN"), "[]", "[-Infinity,NaN]"},
		{"date_default", dateRange, mustIn(dateDesc, "2024-01-01"), mustIn(dateDesc, "2024-01-10"), "[)", "[2024-01-01,2024-01-10)"},
		{"date_closed", dateRange, mustIn(dateDesc, "2024-01-01"), mustIn(dateDesc, "2024-01-10"), "[]", "[2024-01-01,2024-01-11)"},
		{"date_inf", dateRange, mustIn(dateDesc, "-infinity"), mustIn(dateDesc, "infinity"), "[]", "[-infinity,infinity]"},
		{"ts_default", tsRange, mustIn(tsDesc, "2024-01-01 00:00:00"), mustIn(tsDesc, "2024-01-10 00:00:00"), "[)", `["2024-01-01 00:00:00","2024-01-10 00:00:00")`},
		{"ts_inf", tsRange, mustIn(tsDesc, "-infinity"), mustIn(tsDesc, "infinity"), "()", "(-infinity,infinity)"},
		{"tstz_default", tstzRange, mustIn(tstzDesc, "2024-01-01 00:00:00+00"), mustIn(tstzDesc, "2024-01-10 00:00:00+00"), "[)", `["2024-01-01 00:00:00+00","2024-01-10 00:00:00+00")`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := BuiltinRangeFromValues(ctx, tc.desc, tc.lower, tc.upper, tc.flags)
			if err != nil {
				t.Fatalf("BuiltinRangeFromValues failed: %v", err)
			}
			if !got.validRange() {
				t.Fatalf("result failed validRange(): %#v", got)
			}
			if s := mustOut(got); s != tc.want {
				t.Fatalf("got %q, want %q", s, tc.want)
			}
		})
	}

	// Error cases
	assertSQLState := func(t *testing.T, err error, wantCode string) {
		t.Helper()
		if err == nil {
			t.Fatalf("expected SQLSTATE %s, got nil", wantCode)
		}
		var se *sqlstate.Error
		if !errors.As(err, &se) {
			t.Fatalf("expected *sqlstate.Error(%s), got %T: %v", wantCode, err, err)
		}
		if se.Code != wantCode {
			t.Fatalf("got SQLSTATE %s (%s), want %s", se.Code, se.Message, wantCode)
		}
	}

	t.Run("lower_gt_upper", func(t *testing.T) {
		_, err := BuiltinRangeFromValues(ctx, int4Range, mustIn(int4Desc, "10"), mustIn(int4Desc, "5"), "[)")
		assertSQLState(t, err, "22000")
	})
	t.Run("invalid_flags", func(t *testing.T) {
		for _, bad := range []string{"", "[", "[] ", "bad", "]["} {
			_, err := BuiltinRangeFromValues(ctx, int4Range, mustIn(int4Desc, "0"), mustIn(int4Desc, "10"), bad)
			assertSQLState(t, err, "42601")
		}
	})
	t.Run("int4_overflow", func(t *testing.T) {
		_, err := BuiltinRangeFromValues(ctx, int4Range, mustIn(int4Desc, "0"), mustIn(int4Desc, strconv.Itoa(math.MaxInt32)), "[]")
		assertSQLState(t, err, "22003")
	})
	t.Run("int8_overflow", func(t *testing.T) {
		_, err := BuiltinRangeFromValues(ctx, int8Range, mustIn(int8Desc, "0"), mustIn(int8Desc, strconv.FormatInt(math.MaxInt64, 10)), "[]")
		assertSQLState(t, err, "22003")
	})
	t.Run("date_overflow", func(t *testing.T) {
		_, err := BuiltinRangeFromValues(ctx, dateRange, mustIn(dateDesc, "2024-01-01"), Value{typ: dateDesc, integer: dateMaximum}, "[]")
		assertSQLState(t, err, "22008")
	})
	t.Run("authority_and_subtype_errors", func(t *testing.T) {
		if _, err := BuiltinRangeFromValues(ctx, nil, Null(int4Desc), Null(int4Desc), "[)"); err == nil {
			t.Fatal("expected error for nil descriptor")
		}
		if _, err := BuiltinRangeFromValues(ctx, int4Desc, Null(int4Desc), Null(int4Desc), "[)"); err == nil {
			t.Fatal("expected error for non-range descriptor")
		}
		if _, err := BuiltinRangeFromValues(ctx, int4Range, mustIn(int8Desc, "1"), mustIn(int4Desc, "2"), "[)"); err == nil {
			t.Fatal("expected error for subtype mismatch")
		}
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := BuiltinRangeFromValues(canceled, int4Range, Null(int4Desc), Null(int4Desc), "[)"); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})
}
