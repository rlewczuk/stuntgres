package sqltype

import (
	"fmt"
	"math"
	"time"

	"stuntgres/internal/sqlstate"
)

// PostgreSQL DATE is a civil day, not a timestamp or an instant. Julian day
// zero and DATE_END_JULIAN-1 are the inclusive finite endpoints (REL_18_0).
const (
	dateNegativeInfinity int64 = math.MinInt64
	datePositiveInfinity int64 = math.MaxInt64
	dateMinimum          int64 = -2451545
	dateMaximum          int64 = 2145031948
)

func DateValue(d *Descriptor, days int64) (Value, error) {
	if d == nil || d.id != Date {
		return Value{}, fmt.Errorf("invalid date descriptor")
	}
	if days != dateNegativeInfinity && days != datePositiveInfinity && (days < dateMinimum || days > dateMaximum) {
		return Value{}, sqlstate.New("22008", "date out of range")
	}
	return Value{typ: d, integer: days}, nil
}

func (v Value) Date() (int64, error) {
	if v.null || v.typ == nil || v.typ.id != Date {
		return 0, fmt.Errorf("not a date value")
	}
	return v.integer, nil
}

// DateTime returns the civil day at UTC midnight, or the nonempty spelling of
// an infinite date. The result is independent of the SQL output environment.
func (v Value) DateTime() (stamp time.Time, infinity string, err error) {
	days, err := v.Date()
	if err != nil {
		return time.Time{}, "", err
	}
	switch days {
	case dateNegativeInfinity:
		return time.Time{}, "-infinity", nil
	case datePositiveInfinity:
		return time.Time{}, "infinity", nil
	}
	y, m, d := dayCivil(days)
	return time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC), "", nil
}

func (d *Descriptor) dateFromCivil(text string, y, m, day int) (Value, error) {
	// Bound the year before civil arithmetic, without imposing TIMESTAMP's
	// much smaller range or multiplying days into overflowing microseconds.
	if y < -4713 || y > 5874897 {
		return Value{}, civilInputError("date", text, "range", false)
	}
	days := civilDay(y, m, day)
	if days < dateMinimum || days > dateMaximum {
		return Value{}, civilInputError("date", text, "range", false)
	}
	return DateValue(d, days)
}

// DateFromTime preserves the written date in t's own location, ignores clock
// fields, and uses Go's astronomical year zero as PostgreSQL 1 BC.
func DateFromTime(d *Descriptor, t time.Time) (Value, error) {
	if d == nil || d.id != Date {
		return Value{}, fmt.Errorf("invalid date descriptor")
	}
	y, m, day := t.Date()
	// Numeric year decoding precedes final DATE-domain validation.
	if y > math.MaxInt32 || y < 1-math.MaxInt32 {
		return Value{}, civilInputError("date", timestampTimeInput(t), "field", false)
	}
	if y < -4713 || y > 5874897 {
		return Value{}, civilInputError("date", timestampTimeInput(t), "range", false)
	}
	v, err := DateValue(d, civilDay(y, int(m), day))
	if err != nil {
		return Value{}, civilInputError("date", timestampTimeInput(t), "range", false)
	}
	return v, nil
}

func dateOutput(days int64) string {
	if days == dateNegativeInfinity {
		return "-infinity"
	}
	if days == datePositiveInfinity {
		return "infinity"
	}
	y, m, day := dayCivil(days)
	bc := y <= 0
	if bc {
		y = 1 - y
	}
	text := fmt.Sprintf("%04d-%02d-%02d", y, m, day)
	if bc {
		text += " BC"
	}
	return text
}
