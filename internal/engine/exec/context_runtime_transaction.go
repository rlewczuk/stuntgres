package exec

import (
	"fmt"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/sqltype"
)

var _ functions.TransactionInquiryRuntime = (*Context)(nil)

func (c *Context) CheckTransactionInquiryContext() error { return EvaluationContext(c) }

func (c *Context) RequireTransactionIdentityScope() error {
	if c.LiveHost() == nil {
		return fmt.Errorf("stuntgres: transaction identity lacks statement scope")
	}
	return nil
}

func (c *Context) TransactionAge(xid uint32) (int32, error) {
	host := c.LiveHost()
	if host == nil {
		return 0, fmt.Errorf("stuntgres: transaction identity lacks statement scope")
	}
	return host.TransactionInquiry().TransactionAge(xid)
}

func (c *Context) MultiTransactionAge(xid uint32) (int32, error) {
	host := c.LiveHost()
	if host == nil {
		return 0, fmt.Errorf("stuntgres: transaction identity lacks statement scope")
	}
	return host.TransactionInquiry().MultiTransactionAge(xid)
}

func (c *Context) CurrentTransactionID(assign bool) (uint64, error) {
	host := c.LiveHost()
	if host == nil {
		return 0, fmt.Errorf("stuntgres: transaction identity lacks statement scope")
	}
	return host.TransactionInquiry().CurrentTransactionID(assign)
}

func (c *Context) CurrentSnapshot() (*sqltype.Snapshot, error) {
	host := c.LiveHost()
	if host == nil {
		return nil, fmt.Errorf("stuntgres: snapshot inquiry lacks statement scope")
	}
	return host.TransactionInquiry().CurrentSnapshot()
}

func (c *Context) ExportSnapshot() (string, error) {
	if err := EvaluationContext(c); err != nil {
		return "", err
	}
	host := c.LiveHost()
	if host == nil {
		return "", fmt.Errorf("stuntgres: snapshot export lacks statement scope")
	}
	return host.ExportSnapshot()
}

func (c *Context) TransactionStatus(full uint64) (string, bool, error) {
	host := c.LiveHost()
	if host == nil {
		return "", false, fmt.Errorf("stuntgres: transaction identity lacks statement scope")
	}
	return host.TransactionInquiry().TransactionStatus(full)
}

func (c *Context) TransactionMembers(xid uint32, result *sqltype.Descriptor) ([]sqltype.Value, error) {
	host := c.LiveHost()
	if host == nil {
		return nil, fmt.Errorf("stuntgres: MultiXact lacks statement scope")
	}
	return host.TransactionInquiry().TransactionMembers(xid, result)
}

func (c *Context) CommitTimestamp(xid uint32) (int64, uint32, bool, error) {
	host := c.LiveHost()
	if host == nil {
		return 0, 0, false, fmt.Errorf("stuntgres: missing commit timestamp scope")
	}
	return host.TransactionInquiry().CommitTimestamp(xid)
}

func (c *Context) LastCommittedTransaction() (uint32, int64, uint32, bool, error) {
	host := c.LiveHost()
	if host == nil {
		return 0, 0, 0, false, fmt.Errorf("stuntgres: missing commit timestamp scope")
	}
	return host.TransactionInquiry().LastCommittedTransaction()
}
