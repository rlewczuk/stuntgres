package contrib

import (
	"context"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/parser"

	"stuntgres/internal/sqltype"
)

// Host is the statement a contrib function runs in. Core implements it on its
// statement host; every call reads the live statement, never a copy. Methods
// only one module calls are declared beside that module, in an interface
// embedding Host.
//
// Contrib functions are entered with no lock held. LockEngine takes
// Engine.Mu and UnlockEngine releases it; LockOwnerEngine takes
// the transaction owner's mutex, then Engine.Mu, and UnlockOwnerEngine
// releases both. The methods named …Locked need Engine.Mu. Lock waits, nested
// SQL and the maintenance-owner check run with nothing held.
type Host[A Authority] interface {
	// NestedSQL runs crosstab's and connectby's source SQL.
	exec.NestedSQL
	Context() context.Context
	Operation() *session.Operation
	Environments() (sqltype.InputEnvironment, sqltype.OutputEnvironment)
	// Active fails once the statement is finished or its operation is no
	// longer valid.
	Active() error
	LockEngine()
	UnlockEngine()
	LockOwnerEngine()
	UnlockOwnerEngine()

	// RoutineAuthorizationLocked is the executing routine's authorization;
	// WriteAuthorizationLocked the statement's admitted query authority.
	RoutineAuthorizationLocked() (A, error)
	WriteAuthorizationLocked() (A, error)
	// ResolveRelationName resolves a utility-qualified relation name in auth.
	ResolveRelationName(auth A, name parser.ObjectName) (ids.ObjectRef, error)
	// ClassInput resolves regclass text in auth over path.
	ClassInput(auth A, path []ids.ObjectAddress) regobj.ClassInput

	CatalogDomain() *ids.Domain
	CatalogEpochLocked() ids.CatalogEpoch
	// PendingCatalog is the statement's private catalog journal.
	PendingCatalog() *session.Journal
	PrivateCatalogLocked(changes *session.Journal) catalog.Read
	// PrivateStorageLocked is the relation's storage over PendingCatalog.
	PrivateStorageLocked(address ids.ObjectAddress) *storage.Relation
	EngineStorageLocked() *storage.Store
	SequenceGeneratorLocked(address ids.ObjectAddress) *storage.SequenceGenerator
	// RelationAllocationLocked borrows the existing genuine index allocation roots.
	RelationAllocationLocked(view catalog.Read, relation *catalog.Relation) storage.Allocation
	CommitSequenceLocked() ids.CommitSeq
	// ColumnProjectionRoots is the statement's own private writes and deletes
	// of the relation.
	ColumnProjectionRoots(address ids.ObjectAddress) ([]storage.RowVersion, *visibility.PrivateDeletes)
	// MarkTemporaryTargetLocked records the sticky transaction TEMP footprint
	// of an opened target.
	MarkTemporaryTargetLocked(ref ids.ObjectRef)
	// RelationDataViewLocked is the statement's data view of ref: the
	// statement's own, or a local capture over it (local) that the caller
	// releases.
	RelationDataViewLocked(ref ids.ObjectRef) (view *visibility.View, local bool, err error)

	LockManager() *lock.Manager
	Ticket() *lock.Ticket
	// AcquireRelationContribution waits for a temporary relation lock
	// contribution with nothing held, dropping the replacement read around a
	// queued wait and rejoining it for an implicit transaction. The caller
	// releases the contribution with LockManager().ReleaseRelation.
	AcquireRelationContribution(ref ids.ObjectRef, mode lock.Mode, contribution *lock.RelationContribution) error

	// LockHeapStatisticsCohort locks every live transaction owner in session
	// token order, then Engine.Mu, retrying until the cohort is current;
	// UnlockHeapStatisticsCohort releases them in reverse.
	LockHeapStatisticsCohort() ([]*session.TransactionOwner, error)
	UnlockHeapStatisticsCohort(owners []*session.TransactionOwner)
	// HeapStatisticsFactsLocked captures the cohort's and prepared
	// transactions' versions of store.
	HeapStatisticsFactsLocked(
		owners []*session.TransactionOwner,
		store *storage.Relation,
		address ids.ObjectAddress,
		writes []storage.RowVersion,
		deletes *visibility.PrivateDeletes,
	) []storage.HeapTupleFact
	// Map roots are incarnation-owned. Producer-only catalog heaps use the
	// existing relation metadata, never synthetic tuples or a session registry.
	PgvisibilityMapLocked(target *catalog.Relation, store *storage.Relation) *storage.VisibilityRoot
	SetPgvisibilityMapLocked(target *catalog.Relation, store *storage.Relation, root *storage.VisibilityRoot)
	// PgvisibilityCatalogBytes enters with no mutex and consumes a real
	// registered catalog producer, without inheriting SQL projection filters.
	PgvisibilityCatalogBytes(ref ids.ObjectRef, target *catalog.Relation) (int64, error)
}

// Authority is the operation's authorization, held by value: capturing it
// never allocates. It is the access.Environment of its privilege checks.
type Authority interface {
	access.Environment
	Access() access.View
	Check(access.Requirement) error
}
