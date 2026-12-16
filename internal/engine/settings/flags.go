package settings

import "stuntgres/internal/sqltype"

// Flags are immutable release metadata, independent of access and value visibility.
// They are the explicit REL_18_6 guc_tables.c classification. The
// plpgsql.check_asserts definition is in plpgsql/src/pl_handler.c; the five
// pg_stat_statements definitions are in contrib/pg_stat_statements.
// Unknown source-owned additions must be classified, never silently defaulted.
type Flags uint8

const (
	flagExplain Flags = 1 << iota
	flagNoReset
	flagNoResetAll
	flagNoShowAll
	flagNotInSample
	flagRuntimeComputed
)

const PlaceholderFlags = flagNoShowAll | flagNotInSample

// NoShowAll reports whether the setting is hidden from SHOW ALL and pg_settings.
func (f Flags) NoShowAll() bool {
	return f&flagNoShowAll != 0
}

// Array constructs one owned TEXT[] in PostgreSQL's exposed label order.
func (f Flags) Array(result *sqltype.Descriptor) (sqltype.Value, error) {
	labels := [...]string{"EXPLAIN", "NO_RESET", "NO_RESET_ALL", "NO_SHOW_ALL", "NOT_IN_SAMPLE", "RUNTIME_COMPUTED"}
	count := 0
	for i := range labels {
		if f&(1<<i) != 0 {
			count++
		}
	}
	values := make([]sqltype.Value, 0, count)
	for i, label := range labels {
		if f&(1<<i) != 0 {
			values = append(values, sqltype.String(result.Element(), label))
		}
	}
	var dimensions []sqltype.ArrayDimension
	if count != 0 {
		dimensions = []sqltype.ArrayDimension{{Lower: 1, Length: int32(count)}}
	}
	return sqltype.OwnedArrayValue(result, dimensions, values)
}

// LookupFlags is a noncreating metadata lookup; aliases do not affect setters.
func (r Registry) LookupFlags(name string) (Flags, bool) {
	key := CanonicalAlias(name)
	if d, ok := r.definitions[key]; ok {
		return d.Flags, true
	}
	switch key {
	case "role", "session_authorization":
		return flagNoResetAll | flagNoShowAll | flagNotInSample, true
	case "seed":
		return flagNoReset | flagNoResetAll | flagNoShowAll | flagNotInSample, true
	}
	return 0, false
}
