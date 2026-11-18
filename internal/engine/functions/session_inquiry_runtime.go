package functions

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqltype"
)

// SessionInquiryRuntime borrows the executing statement's identity and physical
// session authority. Immutable expressions never retain that authority.
type SessionInquiryRuntime interface {
	IdentityValue(expr.Context, IdentityKind, *sqltype.Descriptor) (sqltype.Value, error)
	MyTempNamespace() (uint32, error)
	OtherTempNamespace(uint32) (bool, error)
	CurrentSchemas(bool, *sqltype.Descriptor) (sqltype.Value, error)
	ListeningChannels(*sqltype.Descriptor) ([]sqltype.Value, error)
	NotificationQueueUsage() (float64, error)
}

// SessionInquiryHost is a function host that hands out its
// SessionInquiryRuntime without allocating.
type SessionInquiryHost interface{ SessionInquiry() SessionInquiryRuntime }

// sessionInquiryRuntime is the SessionInquiryRuntime of c's function host;
// false when c has no live statement.
func sessionInquiryRuntime(c expr.Context) (SessionInquiryRuntime, bool) {
	host, ok := c.FunctionHost().(SessionInquiryHost)
	if !ok {
		return nil, false
	}
	return host.SessionInquiry(), true
}

// BackendMemoryRuntime captures the statement session's memory contexts for
// pg_backend_memory_contexts.
type BackendMemoryRuntime interface {
	BackendMemoryContexts(*sqltype.Descriptor) ([]sqltype.Value, error)
}
