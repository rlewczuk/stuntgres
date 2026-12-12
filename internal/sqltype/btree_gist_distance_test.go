package sqltype

import (
	"context"
	"errors"
	"testing"

	"stuntgres/internal/sqlstate"
)

func TestBtreeGiSTDistanceTemporal(t *testing.T) {
	ctx := context.Background()
	types := testTypes()

	// GiSTStorageKey admits length 32 and rejects unsupported lengths.
	key32, err := GiSTStorageKey(90001, "gbtreekey32", "public.gbtreekey32", 32)
	if err != nil || !key32.IsGiSTStorageKey() || key32.PostgreSQLTypeLength() != 32 {
		t.Fatalf("GiSTStorageKey(32) = %v, err = %v", key32, err)
	}
	if _, err := GiSTStorageKey(90002, "gbtreekey64", "public.gbtreekey64", 64); err == nil {
		t.Fatal("GiSTStorageKey(64) unexpectedly succeeded")
	}

	parse := func(id ID, text string) Value {
		t.Helper()
		v, err := types[id].Input(ctx, text, -1)
		if err != nil {
			t.Fatalf("Input(%d, %q): %v", id, text, err)
		}
		return v
	}
	format := func(v Value) string {
		t.Helper()
		s, err := v.typ.Output(ctx, v)
		if err != nil {
			t.Fatalf("Output(%v): %v", v, err)
		}
		return s
	}
	assertSQLState := func(err error, code, msg string) {
		t.Helper()
		var diag *sqlstate.Error
		if !errors.As(err, &diag) || diag.Code != code || diag.Message != msg {
			t.Fatalf("got err=%v, want %s: %s", err, code, msg)
		}
	}

	// Date -> Int4
	for _, tc := range []struct {
		a, b string
		want int64
	}{
		{"2026-01-10", "2026-01-01", 9},
		{"2026-01-01", "2026-01-10", 9},
		{"2026-01-01", "2026-01-01", 0},
	} {
		v, err := BtreeGiSTDistance(types[Int4], parse(Date, tc.a), parse(Date, tc.b))
		if err != nil {
			t.Fatalf("date distance(%q,%q): %v", tc.a, tc.b, err)
		}
		got, err := v.Integer()
		if err != nil || got != tc.want {
			t.Fatalf("date distance(%q,%q) = %d (%v), want %d", tc.a, tc.b, got, err, tc.want)
		}
	}
	if v, err := BtreeGiSTDistance(types[Int4], Null(types[Date]), parse(Date, "2026-01-01")); err != nil || !v.IsNull() || v.Type() != types[Int4] {
		t.Fatalf("date NULL distance = %v, %v", v, err)
	}
	for _, pair := range [][2]string{{"infinity", "2026-01-01"}, {"2026-01-01", "-infinity"}, {"infinity", "infinity"}} {
		_, err := BtreeGiSTDistance(types[Int4], parse(Date, pair[0]), parse(Date, pair[1]))
		assertSQLState(err, "22008", "cannot subtract infinite dates")
	}

	// Time -> Interval
	for _, tc := range []struct{ a, b, want string }{
		{"00:00:00", "24:00:00", "24:00:00"},
		{"12:00:00", "09:30:00", "02:30:00"},
		{"09:30:00", "12:00:00", "02:30:00"},
		{"12:00:00", "12:00:00", "00:00:00"},
	} {
		v, err := BtreeGiSTDistance(types[Interval], parse(Time, tc.a), parse(Time, tc.b))
		if err != nil || format(v) != tc.want {
			t.Fatalf("time distance(%q,%q) = %v (%v), want %q", tc.a, tc.b, v, err, tc.want)
		}
	}
	if v, err := BtreeGiSTDistance(types[Interval], parse(Time, "12:00:00"), Null(types[Time])); err != nil || !v.IsNull() || v.Type() != types[Interval] {
		t.Fatalf("time NULL distance = %v, %v", v, err)
	}

	// Timestamp and Timestamptz -> Interval
	for _, id := range []ID{Timestamp, Timestamptz} {
		for _, tc := range []struct{ a, b, want string }{
			{"2026-01-03 12:30:00", "2026-01-01 10:00:00", "2 days 02:30:00"},
			{"2026-01-01 10:00:00", "2026-01-03 12:30:00", "2 days 02:30:00"},
			{"infinity", "2026-01-01 00:00:00", "infinity"},
			{"2026-01-01 00:00:00", "-infinity", "infinity"},
			{"infinity", "infinity", "infinity"},
			{"-infinity", "-infinity", "infinity"},
			{"infinity", "-infinity", "infinity"},
		} {
			v, err := BtreeGiSTDistance(types[Interval], parse(id, tc.a), parse(id, tc.b))
			if err != nil || format(v) != tc.want {
				t.Fatalf("ts(%d) distance(%q,%q) = %v (%v), want %q", id, tc.a, tc.b, v, err, tc.want)
			}
		}
		if v, err := BtreeGiSTDistance(types[Interval], Null(types[id]), parse(id, "2026-01-01 00:00:00")); err != nil || !v.IsNull() {
			t.Fatalf("ts(%d) NULL distance = %v, %v", id, v, err)
		}
		_, err := BtreeGiSTDistance(types[Interval], parse(id, "4713-01-01 00:00:00 BC"), parse(id, "294276-12-31 00:00:00"))
		assertSQLState(err, "22008", "interval out of range")
	}

	// Interval -> Interval
	for _, tc := range []struct{ a, b, want string }{
		{"5 days", "2 days", "3 days"},
		{"2 days", "5 days", "3 days"},
		{"1 month -40 days", "0", "-1 mons +40 days"},
		{"infinity", "1 day", "infinity"},
		{"1 day", "infinity", "infinity"},
		{"infinity", "-infinity", "infinity"},
	} {
		v, err := BtreeGiSTDistance(types[Interval], parse(Interval, tc.a), parse(Interval, tc.b))
		if err != nil || format(v) != tc.want {
			t.Fatalf("interval distance(%q,%q) = %v (%v), want %q", tc.a, tc.b, v, err, tc.want)
		}
	}
	for _, pair := range [][2]string{
		{"infinity", "infinity"},
		{"-infinity", "-infinity"},
		{"2147483647 months", "-2147483647 months"},
	} {
		_, err := BtreeGiSTDistance(types[Interval], parse(Interval, pair[0]), parse(Interval, pair[1]))
		assertSQLState(err, "22008", "interval out of range")
	}
	if v, err := BtreeGiSTDistance(types[Interval], Null(types[Interval]), parse(Interval, "1 day")); err != nil || !v.IsNull() {
		t.Fatalf("interval NULL distance = %v, %v", v, err)
	}

	// Reject Timetz and mismatched result descriptors.
	for _, tc := range []struct {
		res  ID
		a, b Value
	}{
		{Interval, parse(Timetz, "10:00:00+00"), parse(Timetz, "11:00:00+00")},
		{Timetz, parse(Timetz, "10:00:00+00"), parse(Timetz, "11:00:00+00")},
		{Date, parse(Date, "2026-01-01"), parse(Date, "2026-01-02")},
		{Time, parse(Time, "10:00:00"), parse(Time, "11:00:00")},
		{Timestamp, parse(Timestamp, "2026-01-01 00:00:00"), parse(Timestamp, "2026-01-02 00:00:00")},
		{Int4, parse(Interval, "1 day"), parse(Interval, "2 days")},
	} {
		if v, err := BtreeGiSTDistance(types[tc.res], tc.a, tc.b); err == nil {
			t.Fatalf("expected rejection for res=%d left=%d, got %v", tc.res, tc.a.Type().ID(), v)
		}
	}
}
