package functions

import (
	"stuntgres/internal/sqltype"
)

// TransactionInquiryRuntime borrows the executing statement's canonical
// transaction authorities for one inquiry. Nodes retain no runtime state.
type TransactionInquiryRuntime interface {
	TransactionAge(uint32) (int32, error)
	MultiTransactionAge(uint32) (int32, error)
	CurrentTransactionID(bool) (uint64, error)
	CurrentSnapshot() (*sqltype.Snapshot, error)
	TransactionStatus(uint64) (string, bool, error)
	TransactionMembers(uint32, *sqltype.Descriptor) ([]sqltype.Value, error)
	CommitTimestamp(uint32) (int64, uint32, bool, error)
	LastCommittedTransaction() (uint32, int64, uint32, bool, error)
}
