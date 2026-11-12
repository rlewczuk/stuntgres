package functions

import "stuntgres/internal/sqltype"

// temporalTypes contains only engine-supplied, generation-owned builtin usages.
type temporalTypes struct{ Text, Date, Time, Timetz, Timestamp, Timestamptz, Interval, Int4, Float8 sqltype.Usage }

func (t temporalTypes) Usage(id sqltype.ID) sqltype.Usage {
	switch id {
	case sqltype.Text:
		return t.Text
	case sqltype.Date:
		return t.Date
	case sqltype.Time:
		return t.Time
	case sqltype.Timetz:
		return t.Timetz
	case sqltype.Timestamp:
		return t.Timestamp
	case sqltype.Timestamptz:
		return t.Timestamptz
	case sqltype.Interval:
		return t.Interval
	case sqltype.Int4:
		return t.Int4
	case sqltype.Float8:
		return t.Float8
	}
	return sqltype.Usage{}
}

type TemporalDemand uint16

const (
	needText TemporalDemand = 1 << iota
	needDate
	needTime
	needTimetz
	needTimestamp
	needTimestamptz
	needInterval
	needInt4
	needFloat8
)

func temporalDemand(id sqltype.ID) TemporalDemand {
	switch id {
	case sqltype.Text:
		return needText
	case sqltype.Date:
		return needDate
	case sqltype.Time:
		return needTime
	case sqltype.Timetz:
		return needTimetz
	case sqltype.Timestamp:
		return needTimestamp
	case sqltype.Timestamptz:
		return needTimestamptz
	case sqltype.Interval:
		return needInterval
	case sqltype.Int4:
		return needInt4
	case sqltype.Float8:
		return needFloat8
	}
	return 0
}

type temporalSelection struct {
	Selected, Input sqltype.ID
	Resolution      resolution
	Unsupported     string
}
