package functions

import "stuntgres/internal/sqltype"

// temporalTypesFor supplies the binding catalog's usages for the types a
// prepared datetime resolution demands, and nothing else.
func temporalTypesFor(b interface {
	Type(sqltype.ID) *sqltype.Descriptor
}, demand TemporalDemand) temporalTypes {
	var types temporalTypes
	if demand == 0 {
		return types
	}
	if demand&needText != 0 {
		types.Text = b.Type(sqltype.Text).Usage()
	}
	if demand&needDate != 0 {
		types.Date = b.Type(sqltype.Date).Usage()
	}
	if demand&needTime != 0 {
		types.Time = b.Type(sqltype.Time).Usage()
	}
	if demand&needTimetz != 0 {
		types.Timetz = b.Type(sqltype.Timetz).Usage()
	}
	if demand&needTimestamp != 0 {
		types.Timestamp = b.Type(sqltype.Timestamp).Usage()
	}
	if demand&needTimestamptz != 0 {
		types.Timestamptz = b.Type(sqltype.Timestamptz).Usage()
	}
	if demand&needInterval != 0 {
		types.Interval = b.Type(sqltype.Interval).Usage()
	}
	if demand&needInt4 != 0 {
		types.Int4 = b.Type(sqltype.Int4).Usage()
	}
	if demand&needFloat8 != 0 {
		types.Float8 = b.Type(sqltype.Float8).Usage()
	}
	return types
}
