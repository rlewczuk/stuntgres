package functions

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqltype"
)

// BackendRuntime is what the backend functions call on the statement: session
// activity, memory contexts, backend inquiries and server and session signals.
// Each call borrows the executing statement, never prepared state.
type BackendRuntime interface {
	// SessionActivityValue borrows only the currently admitted frontend command.
	// Prepared recipes and cursor snapshots never own this capability.
	SessionActivityValue(SessionActivityKind, *sqltype.Descriptor) (sqltype.Value, error)

	// BackendMemoryContexts captures the statement session's memory contexts for
	// pg_backend_memory_contexts.
	BackendMemoryContexts(*sqltype.Descriptor) ([]sqltype.Value, error)

	// The three operations preserve SRF versus scalar cardinality in their types.
	BackendActivity(sqltype.Value, *sqltype.Descriptor) ([]sqltype.Value, error)
	BackendIO(int64, *sqltype.Descriptor) ([]sqltype.Value, error)
	BackendWAL(int64, *sqltype.Descriptor) (sqltype.Value, error)

	BackendIdentityIDs(*sqltype.Descriptor) ([]sqltype.Value, error)
	BackendIdentityValue(BackendIdentityKind, int64, *sqltype.Descriptor) (sqltype.Value, error)

	BackendStateValue(BackendStateKind, int64, *sqltype.Descriptor) (sqltype.Value, error)

	// ServerSignalValue is borrowed from the executing statement, never prepared state.
	ServerSignalValue(ServerSignalKind, int64, *sqltype.Descriptor) (sqltype.Value, error)

	// SessionSignalValue borrows the executing statement, never prepared authority.
	SessionSignalValue(expr.Context, SessionSignalKind, int64, int64, *sqltype.Descriptor) (sqltype.Value, error)
}
