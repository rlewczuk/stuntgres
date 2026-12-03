package functions

import (
	"stuntgres/internal/sqltype"
)

// StatisticsRuntime is what the statistics functions call on the statement:
// snapshot reads, transaction block counts, statistics resets and statistics
// import.
type StatisticsRuntime interface {
	StatsSnapshotValue(bool, *sqltype.Descriptor) (sqltype.Value, error)
	// StatsForceNextFlush makes the session's next idle report bypass the
	// flush throttle, as PostgreSQL's pgStatForceNextFlush does.
	StatsForceNextFlush() error

	StatsXactBlocksValue(StatsXactBlocksKind, uint32, *sqltype.Descriptor) (sqltype.Value, error)

	StatsResetDatabase(StatsResetDatabaseKind, sqltype.Value, *sqltype.Descriptor) (sqltype.Value, error)

	StatsResetReplication(StatsResetReplicationKind, sqltype.Value, *sqltype.Descriptor) (sqltype.Value, error)

	StatsResetShared(StatsResetSharedKind, sqltype.Value, *sqltype.Descriptor) (sqltype.Value, error)

	AttributeStatistics(clear, variadic bool, values []sqltype.Value) (bool, error)

	RelationStatistics(clear, variadic bool, values []sqltype.Value) (bool, error)
}
