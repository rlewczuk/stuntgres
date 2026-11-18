package core

import (
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/logical"
	"stuntgres/internal/engine/remote"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/sqltype"
)

// publishRun is the run of one publishTransaction call for a transaction with
// private rows or a catalog journal: its inputs and queued effects, the rows and
// journal it publishes (recaptured when a GIN pending-list cleanup replaced
// them), whether its foreign transactions are settled and the Postgres FDW
// cleanup of the install. It lives in one publishTransaction call.
type publishRun struct {
	e               *Engine
	op              *session.Operation
	ref             ids.TxRef
	writes          map[ids.ObjectAddress][]storage.RowVersion
	deletes         map[ids.ObjectAddress]*visibility.PrivateDeletes
	c               *session.Journal
	authority       *session.CatalogAuthority
	phase           *session.TwoPhasePublish
	scope           *StatementScope
	materialize     bool
	actions         []session.NotificationAction
	events          []session.Notification
	changes         []logical.Change
	remoteSettled   bool
	postgresCleanup []remote.PostgresCleanup
	input           sqltype.InputEnvironment
	output          sqltype.OutputEnvironment
	sourceCatalog   *session.Journal
	ginRevision     uint64
	ginInsert       *RestoreInsertCapture
	publishAttempt
}

// publishAttempt is what one attempt of the publish retry loop captures under
// Engine.Mu and prepares without it: the roots its fences compare, the prepared
// row publications, the next catalog, storage and index roots. Every attempt
// starts from a zero publishAttempt.
type publishAttempt struct {
	notifications        *notificationPublish
	nextCatalog          *catalog.State
	prepared             []index.RowPublish
	mergedRoles          bool
	currentRoles         *access.RoleRecord
	current              *catalog.State
	frontier             ids.CommitSeq
	indexStores          map[ids.ObjectAddress]*storage.Relation
	indexPredecessors    map[ids.ObjectAddress]*storage.IndexRoot
	nextSequences        map[ids.ObjectAddress]*storage.SequenceGenerator
	nextStorage          map[ids.ObjectAddress]*storage.Relation
	materializedTokens   map[ids.ObjectAddress]*storage.MaterializedLineage
	disclosure           AuthorizationView
	materializedVersions map[ids.ObjectAddress][]storage.RowVersion
	indexCatalog         *catalog.State
	indexRoots           map[ids.ObjectAddress]*storage.IndexRoot
}
