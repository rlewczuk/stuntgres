package dml

import (
	"context"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// Host is the engine side of the write executors: one statement's runtime,
// its unique and exclusion windows, its foreign write runtime, and the DML
// pieces below. Every piece has one owner, so Host composes them rather than
// exposing engine internals. The engine's statementHost implements it. No
// method takes a callback; the lock contract is stated per method, and a
// caller never holds Engine.mu.
type Host interface {
	exec.Host        // context, environments, replacement read, foreign enlistment, ...
	index.WriteHost  // unique and exclusion windows and waits
	fdw.WriteRuntime // foreign participants and modification tracking
	// CopyInputContext projects the actual selected COPY child for detached decoding.
	// It reuses the current projection; never call under engine/session locks.
	CopyInputContext() context.Context
	// CaptureForeignPartition captures the already routed and locked foreign
	// destination. It takes Engine.mu, never waits or invokes a provider.
	CaptureForeignPartition(ids.ObjectRef) (*exec.ForeignQuerySource, error)
	statement
	Stage
	// AdmitDeferredEvent refuses, before a constraint event is queued, one that
	// would fire after the end of a security-restricted operation. No locks.
	AdmitDeferredEvent(constraint ids.OID, deferrable, initiallyDeferred bool) error
	// StageInsertAttempt records the actual immutable insertion before index
	// rejection. It publishes no table effect; the accepted stage owns that.
	StageInsertAttempt(ids.ObjectRef, *index.WriteCandidate) error
	rowLocks
	presentation
	// BeforeRow captures live trigger provenance under synchronization, then
	// admits/evaluates WHEN and the PL body unlocked in the caller's stage.
	BeforeRow(BeforeRow) (BeforeResult, error)
	// BeforeStatement consumes the query-owned logical relation/event boundary
	// before source or row effects, with unlocked eligibility and invocation.
	BeforeStatement(ids.ObjectRef, stored.TriggerEvent, []int32) error
	AfterRow(BeforeRow) error
	// AfterTransition captures accepted named-target images without ROW firing.
	AfterTransition(BeforeRow) error
	AfterStatement(ids.ObjectRef, stored.TriggerEvent, []int32) error
	CompleteAfterStatement(ids.ObjectRef, stored.TriggerEvent) error
}

// FinishHost is Host plus the foreign-key runtime that statement Finish runs:
// FK actions, then FK checks. The engine's statementHost implements it.
type FinishHost interface {
	Host
	foreignKeys
	ExposeAfterStatement(ids.ObjectRef, stored.TriggerEvent) error
}

// Authority is the statement authority that FK enforcement and actions check
// and evaluate with. The engine's *AuthorizationView implements it, so it
// doubles as an exec.Context's RoutineAuthority.
type Authority interface {
	// Access is the privilege view the authority checks against.
	Access() access.View
	access.Environment
	exec.AdmissionAuthority
	// ActingAs is a copy of the authority running as owner, as RI actions run
	// as the referencing table's owner. A zero owner returns the receiver.
	ActingAs(owner authorization.PrincipalRef) Authority
}

// foreignKeys is the FK runtime's engine side. The caller holds nothing; the
// lock contract is stated per method.
type foreignKeys interface {
	// Internal trigger entry is per admitted RI callback, never per queue.
	// These paired operations borrow the root invocation owner and never lock.
	EnterForeignKeyTrigger()
	LeaveForeignKeyTrigger()
	// ForeignKeyJobs captures the write authority over the statement's
	// private catalog and the FK jobs and relation lock modes that the staged
	// rows reach (ForeignKeyReach). Locks once, never waits.
	ForeignKeyJobs() ([]ForeignKeyJob, map[ids.ObjectRef]lock.Mode, Authority, error)
	// RecaptureAuthority is a copy of a over the statement's current private
	// catalog. Locks once.
	RecaptureAuthority(a Authority) Authority
	// ForeignKeyAuthority validates the operation and captures its authority
	// over the statement's private catalog. Locks twice, never waits.
	ForeignKeyAuthority() (Authority, error)
	// ForeignKeyRows is the borrowed row image of ref, with idx's index root
	// when idx is set. Locks once.
	ForeignKeyRows(ref ids.ObjectRef, idx ids.ObjectAddress) (table.ForeignKeyRows, error)
	// RetainedForeignKeyRows is current over the transaction snapshot's
	// committed rows of ref under stable isolation, and empty otherwise.
	// Locks once.
	RetainedForeignKeyRows(ref ids.ObjectRef, current table.ForeignKeyRows) (table.ForeignKeyRows, error)
	// RefreshForeignKeyRows moves rows to ref's current committed rows and
	// index root. Locks once.
	RefreshForeignKeyRows(ref ids.ObjectRef, rows *table.ForeignKeyRows) error
	// CheckForeignKeySnapshot probes the original stable supporting root after
	// a current miss, rejecting isolation-specific snapshot disagreement.
	// Captures pointers under Engine.mu; provider comparisons run unlocked.
	CheckForeignKeySnapshot(ref ids.ObjectRef, job ForeignKeyJob, child []sqltype.Value) error
	// GrantForeignKey takes ref (or its row) in mode. Waits with the caller
	// holding nothing, releasing the replacement read across the wait; then
	// locks once to revalidate ref and, when set, its storage.
	GrantForeignKey(ref ids.ObjectRef, row storage.RowVersion, mode lock.Mode, stored *storage.Relation) error
	// RefreshForeignKeyActionJob refreshes job over the owner's private catalog
	// (RefreshForeignKeyActionJob). Locks once.
	RefreshForeignKeyActionJob(job *ForeignKeyJob) error
	// AdmitForeignKeyAction admits ref as job's referencing relation for an
	// internal action, writable or read-only. Locks once.
	AdmitForeignKeyAction(ref ids.ObjectRef, job *ForeignKeyJob, writable bool) error
	// ForeignKeyActionRow is the latest physical version of an admitted
	// referencing row and whether it is live. Readmits a genuine successor
	// outside metadata locks before returning the canonical current version.
	ForeignKeyActionRow(ref ids.ObjectRef, candidate storage.RowVersion, mode lock.Mode) (storage.RowVersion, bool, error)
	// DeleteForeignKeyAction stages a CASCADE deletion of a granted referencing
	// row: the owner mutex then Engine.mu; flushes its physical row event after
	// unlocking.
	DeleteForeignKeyAction(ref ids.ObjectRef, old storage.RowVersion) error
	// PlanForeignKeyActionInput fills plan's input environment: the type
	// diagnostic names when the targets carry domain checks, and for SET
	// DEFAULT the bound defaults and retained original child-owner calls.
	// event supplies the actual action diagnostic frame. Locks; never waits.
	PlanForeignKeyActionInput(
		ctx context.Context,
		a Authority,
		job *ForeignKeyJob,
		plan *ForeignKeyActionPlan,
		event ForeignKeyActionTransition,
		action parser.ForeignKeyAction,
	) error
	// BeginForeignKeyActionSnapshot enters the generated SPI command's active
	// snapshot before default planning or trigger evaluation. A non-nil restore
	// balances the lexical pair on every success/error/cancellation.
	BeginForeignKeyActionSnapshot(job *ForeignKeyJob, event ForeignKeyActionTransition, action parser.ForeignKeyAction) (func(), error)
	// SwapForeignKeyActionAuthority installs next as the running RI action's
	// authority (nil clears it) and returns the previous one, nil when none.
	// Never locks.
	SwapForeignKeyActionAuthority(next Authority) Authority
}

// statement is the active command's state. Its methods never lock and never
// wait; they read the statement at call time, because writable CTEs, rules
// and SQL routine bodies swap the active command while an executor runs.
type statement interface {
	// Command is the active command's DML state: a pointer to the active
	// slot, so it follows every command switch.
	Command() *Command
	// Target is the admitted target and its storage.
	Target() (ids.ObjectRef, *storage.Relation)
	// PrivateRows is the statement's own and staged rows and deletions of a,
	// valid until the next host call that stages or evaluates.
	PrivateRows(a ids.ObjectAddress) PrivateRows
	// PrivateUniqueKeys is the unique-key index of the transaction's private
	// rows, allocated on first use.
	PrivateUniqueKeys() *PrivateUniqueKeys
	// Snapshot is the owner's isolation (stable for REPEATABLE READ and
	// SERIALIZABLE) and snapshot frontier.
	Snapshot() (stable bool, frontier ids.CommitSeq)
	// UniqueJournal is the statement ticket's unique-key journal.
	UniqueJournal() lock.UniqueJournal
	// QueryAuthority is the statement's query authority, for frozen view
	// write sources.
	QueryAuthority() *exec.Authority
	// ForeignKeyActions is the statement's FK action scope. With allocate it is
	// allocated on first use; without, it is nil until then.
	ForeignKeyActions(allocate bool) *ForeignKeyActionScope
	// IndexScope is the statement's index scope (existing-row outputs and
	// the exclusion projection modes), allocated like ForeignKeyActions.
	IndexScope(allocate bool) *index.Scope
	// Ticket is the statement's transaction lock ticket.
	Ticket() *lock.Ticket
	// CatalogRead is a read of state owned by the engine's catalog store.
	CatalogRead(state *catalog.State) catalog.Read
	// PositionedRow is the row WHERE CURRENT OF names in b, read from the
	// session's cursor registry.
	PositionedRow(b analyze.Binding) (MutationRowIdentity, error)
	// CheckWriteBinding is the ON CONFLICT binding privilege check over v.
	CheckWriteBinding(v access.View, b analyze.Binding) error
	// DisclosureEnv is the operation's access environment over v, for key
	// disclosure decisions on error paths.
	DisclosureEnv(v access.View) access.Environment
	// CommandError maps a statement timeout or cancellation of the
	// operation to its SQL error.
	CommandError(err error) error
	// CopyCommandError is CommandError for COPY, which also maps wire
	// protocol cancellation.
	CopyCommandError(err error) error
	// Operation is the statement's operation: its COPY input state, pending
	// COPY input error and context source.
	Operation() *session.Operation
}

// PrivateRows is the statement's view of one relation's private rows: the
// transaction's own writes and deletions and this statement's staged ones.
type PrivateRows struct {
	Own           []storage.RowVersion
	OwnDeletes    *visibility.PrivateDeletes
	Staged        []storage.RowVersion
	StagedDeletes *visibility.PrivateDeletes
}

// ReplacementStageResult distinguishes index rebinding from a failed producer
// proposal. RecheckIndex is -1 unless the entire unaccepted window needs EPQ;
// otherwise it identifies its first changed/nonlive predecessor without an
// allocation, mutable host mailbox or escaped physical authority.
type ReplacementStageResult struct {
	IndexStale   bool
	RecheckIndex int
}

// Stage owns write acceptance. It takes Owner.Mu then Engine.Mu for publication,
// never calls the manager under either, and expects the caller to hold nothing.
// Replacement/deletion may readmit a changed repair key outside both mutexes
// before retrying the final acceptance window. Key classification and index
// validation/revalidation remain the caller's.
type Stage interface {
	// Active fails once the statement has finished or its operation is no
	// longer current. It takes no engine lock.
	Active() error
	// ReadmitRevalidation recaptures the statement's write authority on
	// current's catalog under Engine.mu, then readmits the prepared programs
	// and prior's index programs unlocked, before rows staged under prior
	// are revalidated. Never waits.
	ReadmitRevalidation(prior, current *index.UniqueWriteBinding) error
	// PrepareReplacement checks the stage authority, the active statement,
	// inherited replacements and an internal FK action's admission and row
	// grants, in that order, before a replacement.
	PrepareReplacement(ref ids.ObjectRef, old []storage.RowVersion) error
	// StageInsert stages a validated insert batch. stale reports that the
	// unique binding's catalog moved; nothing is staged and the caller
	// revalidates and retries.
	StageInsert(ref ids.ObjectRef, batch index.WriteBatch) (stale bool, err error)
	// StageReplacement stages old's successors. A tuple recheck accepts NONE
	// of the window and identifies the failing predecessor for the producer.
	// IndexStale is consumed only by index/catalog revalidation.
	StageReplacement(ref ids.ObjectRef, old []storage.RowVersion, batch index.WriteBatch, modes []lock.MultiMode, lane ReplaceLane) (ReplacementStageResult, error)
	// AppendAcceptedInsert appends one validated RETURNING insert, checking
	// the INSERT binding in the same window. stale is as for StageInsert. c
	// is passed by value so per-row candidates stay off the heap.
	AppendAcceptedInsert(ref ids.ObjectRef, c index.WriteCandidate) (accepted, stale bool, physical storage.RowVersion, err error)
	// Delete stages an exact granted deletion, readmitting changed keys unlocked.
	// It reports false when no longer live and flushes its event after unlocking.
	Delete(c visibility.DeleteCandidate, expected storage.RowVersion) (bool, error)
	// Update movement borrows one lexical accepted-image owner across its
	// physical DELETE/INSERT. End preserves a deletion if INSERT is vetoed.
	BeginUpdateMove(destination ids.ObjectRef)
	EndUpdateMove()
}

// ReplaceLane is how StageReplacement stages successors.
type ReplaceLane uint8

const (
	// ReplaceMerge merges the successors into the staged rows.
	ReplaceMerge ReplaceLane = iota
	// ReplaceAppend appends them: ordinary UPDATE has already proved each
	// target distinct from the staged rows.
	ReplaceAppend
	// ReplaceConflict appends ON CONFLICT DO UPDATE successors after the
	// affected-row cardinality check. A predecessor that an earlier command of
	// a routine staged needs ReplaceMerge: appending would leave both live.
	ReplaceConflict

	// ReplaceForeignKey merges an internal referential action's successors.
	ReplaceForeignKey
)

// TupleOperation is the SQL producer phase of a tuple wait, separate from the
// grant's strength and the executor's latest-row policy. Zero leaves internal
// waits without a bare tuple diagnostic.
type TupleOperation uint8

const (
	TupleLock TupleOperation = iota + 1
	TupleUpdate
	TupleDelete
	TupleLockUpdated
	TupleRecheckUpdated
)

// TupleWait describes an acquisition's SQL diagnostic, not its lock identity.
type TupleWait struct {
	Operation         TupleOperation
	DiagnosticVersion ids.VersionID // Zero uses the exact admitted version.
}

// TupleOperation identifies the replacement's grant and stage readmission.
func (l ReplaceLane) TupleOperation() TupleOperation {
	if l == ReplaceForeignKey {
		return 0
	}
	return TupleUpdate
}

// rowLocks is row acquisition and the latest-row reads.
type rowLocks interface {
	// LastCommand is the identity of the latest nested SQL command this
	// statement started, zero before the first; identities only grow. Never locks.
	LastCommand() uint64
	// AcquireRow takes c's row FOR UPDATE after checking the candidate's
	// authority. Waits with the caller holding nothing, releasing the
	// replacement read across the wait; then locks once to revalidate.
	AcquireRow(c visibility.DeleteCandidate, operation TupleOperation) error
	// AcquireUpdateRow takes row in mode for the given SQL producer phase.
	// Waits like AcquireRow; then locks once to revalidate the target.
	AcquireUpdateRow(ref ids.ObjectRef, row storage.RowVersion, mode lock.Mode, wait TupleWait) error
	// AcquirePartitionLock takes a partition's relation lock in mode. Waits;
	// then locks once to record the partition.
	AcquirePartitionLock(ref ids.ObjectRef, mode lock.Mode) error
	// LatestUpdateRow reads the current version of an UPDATE predecessor,
	// checking both catalog epochs, the repeatable-read conflict and movement.
	// Capture and readmission may repeat; manager admission always runs outside
	// owner/Engine mutexes.
	LatestUpdateRow(UpdateRowRequest) (LatestRow, error)
	// LatestDeleteRow reads a DELETE predecessor, checking the candidate's
	// storage identity, the repeatable-read conflict and movement.
	LatestDeleteRow(DeleteRowRequest) (LatestRow, error)
	// LatestMergeRow reads a MERGE target predecessor, checking both catalog
	// epochs, preferring the transaction's own version and rejecting committed
	// successors outside a retained snapshot.
	LatestMergeRow(MergeRowRequest) (LatestRow, error)
	// LatestConflictUpdateRow reads an ON CONFLICT DO UPDATE predecessor,
	// checking the ref epoch, Parent's row shape, the write authority and the
	// ON CONFLICT binding, and reports Parent and Schema.
	LatestConflictUpdateRow(ConflictUpdateRowRequest) (ConflictLatestRow, error)
	// PhysicalRowLock records an actual lock-only effect on the already
	// admitted resource. Engine.mu only assigns the transaction ID; manager
	// publication is unlocked and never waits. Updating events belong to Stage.
	PhysicalRowLock(ref ids.ObjectRef, row storage.RowVersion, mode lock.Mode) error
}

// RowLookup names one row for a latest-row read. Hint is the expected
// position of the row in its source.
type RowLookup struct {
	Ref                   ids.ObjectRef
	Row                   ids.RowID
	Physical              ids.VersionID // Exact captured tuple; successor links arbitrate waits.
	WaitVersion           ids.VersionID // Already acquired version, or Physical when zero.
	GrantMode             lock.Mode     // Exact successor readmission keeps the producer's row mode.
	WaitOp                TupleOperation
	WaitDiagnosticVersion ids.VersionID // Overrides the CTID only on exact WaitVersion readmission.
	Own                   bool
	Hint                  int
	// Snapshot marks a candidate from the command's own snapshot, as opposed to
	// a caller that follows the row whoever changed it.
	Snapshot bool
	// Selection are the nested commands whose changes of a Snapshot candidate
	// are followed instead of reported as Triggered.
	Selection CommandWindow
}

// CommandWindow is the nested SQL commands after After up to Until. An executor
// that freezes its candidates before it changes the first one uses it for the
// commands that its selection ran after it had qualified a candidate: PostgreSQL
// changes a row as soon as it qualifies, so there they ran after that change.
type CommandWindow struct{ After, Until uint64 }

func (w CommandWindow) contains(command uint64) bool {
	return w.After < command && command <= w.Until
}

// triggered reports whether command, which ended the candidate, is an error
// for the running command.
func (r RowLookup) triggered(command, running uint64) bool {
	return r.Snapshot && command != running && !r.Selection.contains(command)
}

// UpdateRowRequest is an UPDATE candidate's latest-row read.
type UpdateRowRequest struct{ RowLookup }

// DeleteRowRequest is a deletion candidate's latest-row read. Storage is the
// candidate's storage.
type DeleteRowRequest struct {
	RowLookup
	Storage *storage.Relation
}

// MergeRowRequest is a MERGE target candidate's latest-row read.
type MergeRowRequest struct{ RowLookup }

// ConflictUpdateRowRequest is an ON CONFLICT DO UPDATE latest-row read.
// Parent is the probed parent relation.
type ConflictUpdateRowRequest struct {
	RowLookup
	Parent *catalog.Relation
}

// LatestRow is the current version of a requested row and whether it is
// live. Hint is its validated vector ordinal, or -1 for a historical/additional
// tuple; every later lookup must validate its exact VersionID again. Triggered
// reports that another command of this transaction ended a Snapshot candidate
// outside its Selection; such a row is not Live.
type LatestRow struct {
	Version   storage.RowVersion
	Hint      int
	Live      bool
	Triggered bool
}

// ConflictLatestRow is a conflict update's latest row with its resolved parent
// and parent schema name.
type ConflictLatestRow struct {
	LatestRow
	Parent *catalog.Relation
	Schema string
}

// NewUpdateRowRequest is the update request of an UPDATE candidate.
func NewUpdateRowRequest(ref ids.ObjectRef, c UpdateCandidate) UpdateRowRequest {
	lookup := RowLookup{Ref: ref, Row: c.Row, Own: c.Born == 0 && !c.ForcedFrozen, Hint: c.Slot, GrantMode: lock.ForNoKeyUpdate, WaitOp: TupleUpdate}
	lookup.Physical, lookup.Snapshot = c.Version, true
	return UpdateRowRequest{RowLookup: lookup}
}

// NewMergeRowRequest is the merge request of a MERGE target candidate.
func NewMergeRowRequest(ref ids.ObjectRef, c UpdateCandidate) MergeRowRequest {
	lookup := RowLookup{Ref: ref, Row: c.Row, Hint: c.Slot, GrantMode: lock.ForNoKeyUpdate, WaitOp: TupleLock}
	lookup.Physical = c.Version
	return MergeRowRequest{RowLookup: lookup}
}

// NewDeleteRowRequest is the delete request of a deletion candidate.
func NewDeleteRowRequest(c visibility.DeleteCandidate) DeleteRowRequest {
	lookup := RowLookup{Ref: c.Ref, Row: c.Row, Own: c.Own, Hint: c.Ordinal, GrantMode: lock.ForUpdate, WaitOp: TupleDelete}
	lookup.Physical, lookup.Snapshot = c.Version, true
	return DeleteRowRequest{RowLookup: lookup, Storage: c.Storage}
}

// presentation is diagnostic and output presentation. Each method locks
// once and never waits.
type presentation interface {
	// RowDetail is the failing-row detail of row for b, limited to the
	// columns the actor may SELECT.
	RowDetail(b *analyze.Binding, row []sqltype.Value, p DetailPurpose) (string, error)
	// SchemaName is the name of namespace ns in the statement's catalog.
	SchemaName(ns ids.ObjectAddress) (string, bool)
	// CaptureRegclassOutput captures the reg* and ACL presentation of rows.
	CaptureRegclassOutput(rows *exec.FinalRows) error
}

// DetailPurpose selects a RowDetail rendering.
type DetailPurpose uint8

const (
	// detailConstraint is a constraint violation's detail; a row routed into
	// a partition is shown as the named target row, and an empty detail is
	// kept.
	detailConstraint DetailPurpose = iota
	// DetailViewCheck is a view CHECK OPTION detail; it is empty when the
	// actor may see no column.
	DetailViewCheck
)

// Outcome is an executor's result: the row count and, with RETURNING, the
// output rows.
type Outcome struct {
	Count int64
	Rows  *exec.FinalRows
}

// Rowwise commands have no final query stage to finish scalar-only captures.
// A required producer close can veto their result, never a primary failure.
func (out *Outcome) finishSources(state *exec.State, err *error) {
	*err = state.FinishSources(*err)
	if *err != nil {
		if out.Rows != nil {
			out.Rows.Close()
		}
		*out = Outcome{}
	}
}

// A local FROM/USING stage can consume its producer's first required Close
// error. Settle that error before the outer source owner finishes; a later
// idempotent Close cannot recover it. An existing primary failure always wins.
func (out *Outcome) finishQueryStage(stage *exec.Stage, err *error) {
	closeErr := stage.Close()
	if *err == nil {
		*err = closeErr
	}
	if *err != nil {
		if out.Rows != nil {
			out.Rows.Close()
		}
		*out = Outcome{}
	}
}
