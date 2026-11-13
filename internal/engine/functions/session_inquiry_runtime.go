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
	BackendMemoryContexts(*sqltype.Descriptor) ([]sqltype.Value, error)
}
