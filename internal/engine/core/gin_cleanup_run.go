package core

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
)

// ginCleanupRun is the run of one gin_clean_pending_list call after its target
// was authorized and its relation lock acquired: the target index and the
// statement it runs in. It lives in one GinCleanPendingList call.
type ginCleanupRun struct {
	h       *functionHost
	s       *StatementScope
	e       *Engine
	address ids.ObjectAddress
	target  *catalog.Relation
	ref     ids.ObjectRef
	ginCleanupAttempt
}

// ginCleanupAttempt is what one attempt of the GIN cleanup retry loop captures
// under the heap-statistics cohort lock and prepares without it: the locked
// transaction owners, the storage and catalog roots its fence compares, the
// captured owner and two-phase states, the prepared replacements and the page
// estimate. Every attempt starts from a zero ginCleanupAttempt.
type ginCleanupAttempt struct {
	owners        []*session.TransactionOwner
	parentAddress ids.ObjectAddress
	store         *storage.Relation
	root          *storage.IndexRoot
	catalogState  *catalog.State
	frontier      ids.CommitSeq
	generation    uint64
	ends          *storage.DeletionRoot
	rows          []storage.RowVersion
	committedRoot *storage.IndexRoot
	nextRoots     map[ids.ObjectAddress]*storage.IndexRoot
	captures      []ginOwnerCapture
	ownerRefs     []ids.TxRef
	ownerStates   []session.TxState
	ownerCatalogs []*session.Journal
	preparedCount int
	stage         map[ids.ObjectAddress][]storage.RowVersion
	own           map[ids.ObjectAddress][]storage.RowVersion
	journal       *session.Journal
	preparation   index.GinMaintenance
	authorities   []index.GinMaintenanceAuthority
	incidences    int64
	nextStage     map[ids.ObjectAddress][]storage.RowVersion
	nextOwn       map[ids.ObjectAddress][]storage.RowVersion
	nextJournal   *session.Journal
}
