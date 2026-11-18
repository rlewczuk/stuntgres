package functions

import (
	"stuntgres/internal/engine/expr"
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

// TransactionInquiryHost is a function host that hands out its
// TransactionInquiryRuntime without allocating.
type TransactionInquiryHost interface {
	TransactionInquiry() TransactionInquiryRuntime
}

// transactionInquiryRuntime is the TransactionInquiryRuntime of c's function
// host; false when c has no live statement.
func transactionInquiryRuntime(c expr.Context) (TransactionInquiryRuntime, bool) {
	host, ok := c.FunctionHost().(TransactionInquiryHost)
	if !ok {
		return nil, false
	}
	return host.TransactionInquiry(), true
}
