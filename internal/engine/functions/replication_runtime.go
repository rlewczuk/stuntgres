package functions

import (
	"stuntgres/internal/sqltype"
)

// ReplicationRuntime is what the replication functions call on the statement:
// logical decoding, replication slots and replication origins, on live cluster
// state.
type ReplicationRuntime interface {
	// LogicalDecoding decodes from live slot state. Every demanded call
	// reaches it after evaluating operands; the rows are materialized.
	LogicalDecoding(LogicalDecodingRequest) ([]LogicalDecodingRow, error)

	// ReplicationSlot performs the operation on live slot state and returns
	// the result value of descriptor result.
	ReplicationSlot(ReplicationSlotKind, uint8, [5]sqltype.Value, *sqltype.Descriptor) (sqltype.Value, error)

	SyncReplicationSlots() error

	ReplicationOrigin(ReplicationOriginKind, [2]sqltype.Value, *sqltype.Descriptor) (sqltype.Value, error)
}
