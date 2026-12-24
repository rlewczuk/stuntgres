package core

import (
	"context"
	"time"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqltype"
)

// ScopeAcquireAdvisory calls x.acquireAdvisory.
func ScopeAcquireAdvisory(x *StatementScope, ctx context.Context, ref lock.Resource, mode lock.Mode, lifetime functions.AdvisoryLifetime, try bool) (bool, error) {
	return x.acquireAdvisory(ctx, ref, mode, lifetime, try)
}

// ScopeActiveSQLRoutineDepth returns x.invocation.depth.
func ScopeActiveSQLRoutineDepth(x *StatementScope) int { return x.invocation.depth }

// ScopeAuthority returns x.authority.
func ScopeAuthority(x *StatementScope) *exec.Authority { return x.authority }

// ScopeCTEInvocation returns x.cteInvocation.
func ScopeCTEInvocation(x *StatementScope) *exec.CTEInvocation { return x.cteInvocation }

// ScopeCurrentSnapshot returns x.snap.current.
func ScopeCurrentSnapshot(x *StatementScope) *sqltype.Snapshot { return x.snap.current }

// ScopeEffectCommand returns x.triggers.effectCommand.
func ScopeEffectCommand(x *StatementScope) uint64 { return x.triggers.effectCommand }

// ScopeEffectSerial returns x.triggers.effectSerial.
func ScopeEffectSerial(x *StatementScope) uint64 { return x.triggers.effectSerial }

// ScopeForeignActionsSlot returns x.foreignKeyActionsSlot.
func ScopeForeignActionsSlot(x *StatementScope) *dml.ForeignKeyActionScope {
	return x.foreignKeyActionsSlot
}

// ScopeImplicit returns x.implicit.
func ScopeImplicit(x *StatementScope) bool { return x.implicit }

// ScopeIndexesSlot returns x.indexesSlot.
func ScopeIndexesSlot(x *StatementScope) *index.Scope { return x.indexesSlot }

// ScopeLease returns x.lease.
func ScopeLease(x *StatementScope) session.StatementLease { return x.lease }

// ScopeLeaseRef returns &x.lease.
func ScopeLeaseRef(x *StatementScope) *session.StatementLease { return &x.lease }

// ScopeMessage returns x.outcome.message.
func ScopeMessage(x *StatementScope) bool { return x.outcome.message }

// ScopeMultiEvents returns x.multiEvents.
func ScopeMultiEvents(x *StatementScope) []lock.MultiEvent { return x.multiEvents }

// ScopeMutations returns x.mutations.
func ScopeMutations(x *StatementScope) []StatementMutation { return x.mutations }

// ScopeNotificationEvents returns the statement's pending notification events.
func ScopeNotificationEvents(x *StatementScope) []session.Notification {
	return x.commit.NotificationEvents
}

// ScopeRoutinePrograms returns x.receipts.routinePrograms.
func ScopeRoutinePrograms(x *StatementScope) []commandRoutineProgram {
	return x.receipts.routinePrograms
}

// ScopeSQLRoutine returns x.sqlRoutineDemandOrZero().
func ScopeSQLRoutine(x *StatementScope) sqlRoutineDemand { return x.sqlRoutineDemandOrZero() }

// ScopeSQLRoutineRef returns x.sqlRoutineDemand().
func ScopeSQLRoutineRef(x *StatementScope) *sqlRoutineDemand { return x.sqlRoutineDemand() }

// ScopeSessionCompleted returns x.sessionCompleted.
func ScopeSessionCompleted(x *StatementScope) bool { return x.sessionCompleted }

// ScopeSessionCompletedRef returns &x.sessionCompleted.
func ScopeSessionCompletedRef(x *StatementScope) *bool { return &x.sessionCompleted }

// ScopeSnapshotFrontier returns x.snap.frontier.
func ScopeSnapshotFrontier(x *StatementScope) ids.CommitSeq { return x.snap.frontier }

// ScopeStatementStart returns x.statementStart.
func ScopeStatementStart(x *StatementScope) time.Time { return x.statementStart }

// ScopeTransactionStart returns x.transactionStart.
func ScopeTransactionStart(x *StatementScope) time.Time { return x.transactionStart }

// SetScopeAuthority sets x.authority.
func SetScopeAuthority(x *StatementScope, v *exec.Authority) { x.authority = v }

// SetScopeEffectCommand sets x.triggers.effectCommand.
func SetScopeEffectCommand(x *StatementScope, v uint64) { x.triggers.effectCommand = v }

// SetScopeEffectSerial sets x.triggers.effectSerial.
func SetScopeEffectSerial(x *StatementScope, v uint64) { x.triggers.effectSerial = v }

// SetScopeForeignActionsSlot sets x.foreignKeyActionsSlot.
func SetScopeForeignActionsSlot(x *StatementScope, v *dml.ForeignKeyActionScope) {
	x.foreignKeyActionsSlot = v
}

// SetScopeIndexesSlot sets x.indexesSlot.
func SetScopeIndexesSlot(x *StatementScope, v *index.Scope) { x.indexesSlot = v }

// SetScopeLargeObjectRead sets x.largeObjectRead.
func SetScopeLargeObjectRead(x *StatementScope, v catalog.Read) { x.largeObjectRead = v }

// SetScopeMultiEvents sets x.multiEvents.
func SetScopeMultiEvents(x *StatementScope, v []lock.MultiEvent) { x.multiEvents = v }

// SetScopeNotificationEvents sets the statement's pending notification events.
func SetScopeNotificationEvents(x *StatementScope, v []session.Notification) {
	x.commit.NotificationEvents = v
}

// SetScopeSelf sets x.self.
func SetScopeSelf(x *StatementScope, v *StatementScope) { x.self = v }

// ScopeFields holds the StatementScope fields tests set.
type ScopeFields struct {
	Owner                 *session.TransactionOwner
	Op                    *session.Operation
	NotificationActions   []session.NotificationAction
	NotificationEvents    []session.Notification
	Expected              *Description
	StatementStart        time.Time
	TransactionStart      time.Time
	ActiveSQLRoutineDepth int
	Catalog               *session.Journal
	LargeObjectRead       catalog.Read
	SQLRoutine            sqlRoutineDemand
}

// NewScope builds a StatementScope from f.
func NewScope(f ScopeFields) *StatementScope {
	var routine *sqlRoutineDemand
	if !SameSQLRoutineDemand(f.SQLRoutine, sqlRoutineDemand{}) {
		demand := f.SQLRoutine
		routine = &demand
	}
	scope := &StatementScope{Owner: f.Owner, Op: f.Op, pendingState: pendingState{commit: session.CommitEffects{NotificationActions: f.NotificationActions, NotificationEvents: f.NotificationEvents}}, lexicalState: lexicalState{Expected: f.Expected, largeObjectRead: f.LargeObjectRead, sqlRoutine: routine}, statementStart: f.StatementStart, transactionStart: f.TransactionStart, invocation: routineInvocation{depth: f.ActiveSQLRoutineDepth}}
	scope.InstallCatalog(f.Catalog)
	return scope
}

// ScopeLargeObjectRead returns x.largeObjectRead.
func ScopeLargeObjectRead(x *StatementScope) catalog.Read { return x.largeObjectRead }

// ScopeRLSActive returns x.rls.active.
func ScopeRLSActive(x *StatementScope) []ids.ObjectAddress { return x.rls.active }

// ScopeRLSAdmissionDepth returns x.rls.depth.
func ScopeRLSAdmissionDepth(x *StatementScope) int { return x.rls.depth }

// ScopeRLSAdmissionDepthRef returns &x.rls.depth.
func ScopeRLSAdmissionDepthRef(x *StatementScope) *int { return &x.rls.depth }

// ScopeRLSCommand returns x.rlsCommand.
func ScopeRLSCommand(x *StatementScope) *admittedCommand { return x.rlsCommand }

// ScopeRLSCommandRef returns &x.rlsCommand.
func ScopeRLSCommandRef(x *StatementScope) **admittedCommand { return &x.rlsCommand }

// ScopeRLSDataRefs returns x.rlsDataRefs.
func ScopeRLSDataRefs(x *StatementScope) []ids.ObjectRef { return x.rlsDataRefs }

// ScopeRLSImportWaits returns x.rls.importWaits.
func ScopeRLSImportWaits(x *StatementScope) uint64 { return x.rls.importWaits }

// ScopeRLSImportWaitsRef returns &x.rls.importWaits.
func ScopeRLSImportWaitsRef(x *StatementScope) *uint64 { return &x.rls.importWaits }

// ScopeRLSPrograms returns x.rls.programs.
func ScopeRLSPrograms(x *StatementScope) []*rowSecurityProgram { return x.rls.programs }

// SetScopeActiveSQLRoutineDepth sets x.invocation.depth.
func SetScopeActiveSQLRoutineDepth(x *StatementScope, v int) { x.invocation.depth = v }

// SetScopeRLSCommand sets x.rlsCommand.
func SetScopeRLSCommand(x *StatementScope, v *admittedCommand) { x.rlsCommand = v }

// SetScopeRLSDataRefs sets x.rlsDataRefs.
func SetScopeRLSDataRefs(x *StatementScope, v []ids.ObjectRef) { x.rlsDataRefs = v }

// SetScopeRLSPrograms sets x.rls.programs.
func SetScopeRLSPrograms(x *StatementScope, v []*rowSecurityProgram) { x.rls.programs = v }

// SetWriteStageScope sets x.scope.
func SetWriteStageScope(x *WriteStage, v *StatementScope) { x.scope = v }

// SetWriteStageSelf sets x.self.
func SetWriteStageSelf(x *WriteStage, v *WriteStage) { x.self = v }

// WriteStageScope returns x.scope.
func WriteStageScope(x *WriteStage) *StatementScope { return x.scope }

// WriteStageSelf returns x.self.
func WriteStageSelf(x *WriteStage) *WriteStage { return x.self }
