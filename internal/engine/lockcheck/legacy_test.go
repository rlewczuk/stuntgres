package lockcheck

// legacy lists the functions whose name does not yet declare their Engine.Mu
// contract. Each entry gives the contract the function really has. The table
// may only shrink: a rename or a conversion deletes its entries.
var legacy = map[string]contract{
	// Held on entry, released on every return: to be renamed …AndUnlock.
	"core.Engine.ExecutePreparedCTECommandsLocked":     cConsume,
	"core.Engine.captureReplicationOriginStatusLocked": cConsume,
	"core.Engine.captureShdependLocked":                cConsume,
	"core.Engine.captureStatArchiverLocked":            cConsume,
	"core.Engine.captureStatBGWriterLocked":            cConsume,
	"core.Engine.captureStatGSSAPILocked":              cConsume,
	"core.Engine.captureStatRecoveryPrefetchLocked":    cConsume,
	"core.Engine.captureStatSubscriptionLocked":        cConsume,
	"core.Engine.captureStatSubscriptionStatsLocked":   cConsume,
	// Held on entry, released only when the bool result is true.
	"core.Engine.captureClassLocked":             cConsumeIfTrue,
	"core.Engine.captureDefaultLocked":           cConsumeIfTrue,
	"core.Engine.captureForeignObjectsLocked":    cConsumeIfTrue,
	"core.Engine.captureInformationSchemaLocked": cConsumeIfTrue,
	"core.Engine.captureSettingsLocked":          cConsumeIfTrue,
	"core.Engine.captureShmemAllocationsLocked":  cConsumeIfTrue,
	"core.Engine.captureStatDatabaseLocked":      cConsumeIfTrue,
	"core.Engine.captureStatIOLocked":            cConsumeIfTrue,
	"core.Statements.ExecuteLocked":              cConsumeIfTrue,
	"engine.familyStatements.ExecuteLocked":      cConsumeIfTrue,
	// Held on entry and on return, released inside: to be renamed …Relock.
	"core.Engine.materializePolicySourcesLocked": cRelock,
	"core.Engine.waitOriginReleaseLocked":        cRelock,
	// Held on entry; released when an error is returned.
	"core.Engine.AdmitRuleCommandsLocked":                 cReleaseOnError,
	"core.Engine.admitRuleCTEsLocked":                     cReleaseOnError,
	"core.StatementScope.admitSQLRoutineCTETargetsLocked": cReleaseOnError,
	"tablecmds.acquireInheritanceDefinitions":             cReleaseOnError,
	"tablecmds.acquirePartitionRenameDefinitions":         cReleaseOnError,
	// Not held on entry; held on return unless an error is returned.
	"core.StatementScope.lockDeletionStage": cAcquireOnSuccess,
	"core.StatementScope.lockTupleStage":    cAcquireOnSuccess,
	// Named …Locked for another mutex; they take Engine.Mu themselves.
	"core.Engine.beginLocked":                   cFree,
	"core.Engine.failExplicitTransactionLocked": cFree,
	"core.StatementScope.mergeSegmentLocked":    cFree,
}
