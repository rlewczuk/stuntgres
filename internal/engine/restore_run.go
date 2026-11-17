package engine

import (
	"context"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/control"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/typecmds"
	"stuntgres/internal/engine/typedef"

	"stuntgres/internal/engine/viewcmds"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/sqlstate"
)

// restoreRun is the state of one native Restore: the parsed script, the
// records the comment decoders collected, and the captures carried from one
// statement to the next. It lives for one Restore call and only the goroutine
// running that call touches it. Every step runs against stage, the private
// restore engine, never against the target engine.
type restoreRun struct {
	stage             *core.Engine
	tablespaceRepairs core.TablespaceRepairs
	source            string
	statements        []parser.Statement
	prerequisites     restorePrerequisites

	domains restoreDomains

	triggers restoreTriggers

	plChecked restorePLChecked

	extensions restoreExtensions
	matviews   restoreMatviews
	statistics restoreStatistics

	initialPrivileges *control.InitialPrivilegesMetadata
	gin               restoreGin

	sepgsql restoreSepgsql

	controlOrigin controlOrigin

	comparison control.ComparisonRestore
	attributes restoreAttributes

	physical restorePhysical

	history restoreHistory

	partitions restorePartitions

	owners restoreOwners

	cur restoreStatement
}
type restorePrerequisites struct {
	hostRequirements     map[string]bool
	externalRequirements map[externalRequirementKey]bool
	hostContext          context.Context
	hostAbsences         *hostAbsenceState
}
type restoreTriggers struct {
	clones                  []stored.PositionedTriggerClone
	clonePairs              map[*parser.CreateTrigger]stored.TriggerCloneReplay
	cloneCaptures           []viewcmds.RestoredTriggerClone
	foreignKeyModes         []stored.PositionedForeignKeyMode
	foreignKeySnapshotValid bool
}
type restoreExtensions struct {
	owners                   []extension.OwnerRecord
	membershipHistoryRepairs map[restoreMembershipHistoryKey]bool
	// Installed declaration metadata is checked once at its first generated
	// OWNER use. Finish still validates the complete final symbolic state.
	ownerReplayValidated bool
}
type restoreStatistics struct {
	extended       []storage.ExtendedStatisticsSnapshot
	attributes     []storage.AttributeStatisticsSnapshot
	relations      []storage.RelationStatisticsSnapshot
	auxiliaryForks []storage.AuxiliaryForkSnapshot
}
type restoreAttributes struct {
	pairs        control.AttributeConstructorPairs
	constructors map[control.AttributeDropTarget]ids.ObjectRef
}
type restorePhysical struct {
	// Table, NOT NULL and foreign key captures.
	pendingForeignKeys []table.RestoredForeignKeys
	paired             *table.RestoredPhysicalNotNull
	deferred           *table.RestoredPhysicalNotNull
	indexes            map[ids.ObjectAddress]*catalog.Relation
	foreignKeyProvider *table.RestoredPhysicalForeignKeyProvider
}
type restoreHistory struct {
	// Inheritance captures.
	placeholderOrigins map[table.RestoredGenerationKey]table.RestoredGenerationRecipe
	generationRepairs  []table.RestoredGenerationRecipe
	refs               map[ids.ObjectAddress]ids.ObjectRef
	authority          *table.RestoredHistoryAuthority
}
type restorePartitions struct {
	// Partition captures.
	teardowns       map[ids.ObjectAddress]partition.ReplayTeardown
	pendingDetaches []partition.PendingDetachReplay
}
type restoreOwners struct {
	// Owner directives: the last owner directive's principal, the owner a
	// following CREATE inherits, and the owner pairs a following ALTER OWNER
	// consumes.
	lastAuthorization authorization.PrincipalRef
	createOwner       authorization.PrincipalRef
	paired            table.RestoredInheritedOwner
	pairedType        typedef.RestoredTypeOwner
}

// restoreStatement is the state of the statement being replayed. Restore
// resets it before each statement.
type restoreStatement struct {
	index                 int
	physicalConstructor   *table.PhysicalNotNullConstructor
	physicalIndexBase     catalog.Read
	pending               table.RestoredForeignKeys // CREATE TABLE foreign keys bound at finish
	attributeConstruction bool
	attributeAdd          *control.AttributeAddPair
	// Owner directive state as it was before this statement.
	priorAuthorization, ownerForCreate authorization.PrincipalRef
	ownerPair                          table.RestoredInheritedOwner
	typeOwnerPair                      typedef.RestoredTypeOwner
	plChecked                          *core.PLCheckedReplayCapture
	ginInsert                          core.RestoreInsertCapture
}

// startCaptures allocates the capture maps once the restore session is
// running. archiveHighWater is the highest retired-history archive number
// already in the target catalog.
func (r *restoreRun) startCaptures(archiveHighWater uint64) {
	r.attributes.constructors = make(map[control.AttributeDropTarget]ids.ObjectRef)
	r.partitions.teardowns = make(map[ids.ObjectAddress]partition.ReplayTeardown)
	r.physical.indexes = make(map[ids.ObjectAddress]*catalog.Relation)
	r.history.placeholderOrigins = make(map[table.RestoredGenerationKey]table.RestoredGenerationRecipe)
	r.history.refs = make(map[ids.ObjectAddress]ids.ObjectRef)
	r.history.authority = &table.RestoredHistoryAuthority{Facts: make(map[ids.OID]table.RestoredHistoricalFact), Archives: make(map[uint64]uint64), Sources: make(map[table.RetiredSourceIdentity]table.RetiredSourceDescription), NextArchive: archiveHighWater}
}

// restoreHost is the root's side of one Restore. Only Start and Publish touch
// target, the engine being restored; every hook entry runs on run.stage.
type restoreHost struct {
	target *core.Engine
	run    *restoreRun
}

// Begin records the parsed script on the run and pairs the decoded domain
// replay records with their INSERT statements.
func (h *restoreHost) Begin(source string, statements []parser.Statement) error {
	r := h.run
	r.source, r.statements = source, statements
	if err := pairRestoreHostAbsences(r); err != nil {
		return err
	}
	var err error
	r.attributes.pairs, err = control.PairAttributeConstructors(r.statements)
	if err != nil {
		return err
	}
	r.domains.replayPairs, err = typedef.PairDomainReplay(r.source, r.statements, r.domains.replays)
	if err != nil {
		return err
	}
	r.domains.defaultPairs, err = typedef.PairDomainDefaults(r.source, r.statements, r.domains.defaults)
	if err != nil {
		return err
	}
	r.triggers.clonePairs, err = stored.PairTriggerClones(r.source, r.statements, r.triggers.clones)
	if err != nil {
		return err
	}
	r.plChecked.pairs, err = routine.PairPLChecked(r.source, r.statements, r.plChecked.records)
	if err != nil {
		return err
	}
	r.triggers.foreignKeySnapshotValid, err = stored.ValidateForeignKeyModeFooter(r.source, r.triggers.foreignKeyModes)
	if err != nil {
		return err
	}
	r.gin.rowPairs, err = index.PairGinRows(r.source, r.statements, r.gin.rows)
	if err != nil {
		return err
	}
	return pairRestoreComparisonContext(r)
}

// Start starts a private maintenance session on the isolated replay stage,
// without public admission/counts. end clears replay flags, releases the
// operation and ends the session, in that order.
func (h *restoreHost) Start(ctx context.Context) (*session.Operation, func(), error) {
	stage := h.run.stage
	// The isolated role snapshot retains exact target identities for final remapping.
	sess, err := stage.StartRestoreSession(ctx, stage.RoleStore.Domain.Principal(10))
	if err != nil {
		return nil, nil, err
	}
	endSession := func() { sess.RequestEnd(session.CleanClose); _ = sess.WaitEnd(context.Background()) }
	op, err := sess.Acquire(ctx)
	if err != nil {
		endSession()
		return nil, nil, err
	}
	core.OperationReplay(op).Run.StagingEffects = true
	core.OperationReplay(op).Run.TablespaceRepairs = &h.run.tablespaceRepairs
	end := func() {
		clearRestoreMembershipHistory(op)
		clear(h.run.partitions.teardowns)
		core.OperationReplay(op).Run.StagingEffects = false
		core.OperationReplay(op).Run.TablespaceRepairs = nil
		core.OperationReplay(op).Run.SQLBodies = false
		core.OperationReplay(op).Statement.PLChecked = nil
		core.OperationReplay(op).Statement.GinInsert = nil
		core.OperationReplay(op).Execution.DefaultReplay = false
		core.OperationReplay(op).Execution.LargeObjectAuthority = false
		core.OperationReplay(op).Execution.PartitionAttach = false
		core.OperationReplay(op).Execution.PartitionCheck = nil
		core.OperationReplay(op).Execution.PartitionUsingIndex = nil
		core.OperationReplay(op).Execution.PartitionUnique = nil
		op.Done()
		endSession()
	}
	h.run.startCaptures(table.RetiredArchiveHighWater(h.target.CatalogRead()))
	return op, end, nil
}

// Statement resets the per-statement state before statement index.
func (h *restoreHost) Statement(index int) {
	h.run.cur = restoreStatement{index: index}
}

// Execute runs one admitted statement on the stage.
func (h *restoreHost) Execute(op *session.Operation, stmt parser.Statement) (control.Outcome, error) {
	return h.run.execute(op, stmt)
}

// Publish installs the stage catalog into the target atomically.
func (h *restoreHost) Publish(ctx context.Context, op *session.Operation) error {
	if err := h.run.controlOrigin.validate(h.target, h.run.sepgsql.authority); err != nil {
		return err
	}
	if h.run.controlOrigin == detachedPublicControl {
		_, err := h.target.ReplaceCatalogWithControl(ctx, h.run.stage, h.run.stage.CatalogRead(), op, h.run.sepgsql.authority)
		return err
	}
	_, err := h.target.ReplaceCatalogInOperation(ctx, h.run.stage, h.run.stage.CatalogRead(), op)
	return err
}

// execute runs one admitted statement on the stage, then clears the
// per-statement replay flags, closes any rows and detaches the notices.
func (r *restoreRun) execute(op *session.Operation, stmt parser.Statement) (control.Outcome, error) {
	defer func() { core.OperationReplay(op).Statement.PLChecked = nil }()
	defer clearRestoreMembershipHistory(op)
	var err error
	defer func() {
		core.OperationReplay(op).Statement.GinInsert = nil
		if err != nil {
			r.cur.ginInsert = core.RestoreInsertCapture{}
		}
	}()
	var result core.Result
	if domain, ok := stmt.(*parser.CreateDomain); ok {
		if record, paired := r.domains.defaultPairs[domain]; paired {
			core.OperationReplay(op).DomainDefault = &core.DomainDefaultReplayCapture{Statement: domain, Record: record}
			defer func() { core.OperationReplay(op).DomainDefault = nil }()
		}
	}
	if insertion, ok := stmt.(*parser.Insert); ok {
		if record, paired := r.domains.replayPairs[insertion]; paired {
			result, err = typecmds.ExecuteDomainReplayInsert(r.stage, op, insertion, record)
		} else {
			result, err = r.stage.Execute(op, stmt, 0, nil)
		}
	} else {
		result, err = r.stage.Execute(op, stmt, 0, nil)
	}
	core.OperationReplay(op).Execution.DefaultReplay = false
	core.OperationReplay(op).Execution.LargeObjectAuthority = false
	core.OperationReplay(op).Execution.PartitionAttach = false
	core.OperationReplay(op).Execution.PartitionCheck = nil
	core.OperationReplay(op).Execution.PartitionUsingIndex = nil
	core.OperationReplay(op).Execution.PartitionUnique = nil
	if selected, ok := stmt.(*parser.Select); ok && control.RestoresReplicationOrigin(selected) && err == nil {
		if result.Rows == nil {
			err = sqlstate.New("0A000", "restore replication origin state requires exactly one scalar result")
		} else {
			var value [1]sqltype.Value
			var next bool
			next, err = result.Rows.Next(op.Context(), value[:])
			if err == nil && (!next || value[0].IsNull()) {
				err = sqlstate.New("0A000", "restore replication origin state requires exactly one nonnull scalar result")
			}
			if err == nil {
				next, err = result.Rows.Next(op.Context(), value[:])
				if err == nil && next {
					err = sqlstate.New("0A000", "restore replication origin state requires exactly one scalar result")
				}
			}
		}
	}
	if result.Rows != nil {
		closeErr := result.Rows.Close()
		if err == nil {
			err = closeErr
		}
	}
	core.OperationReplay(op).CommentAuthority = false
	op.DetachNotices()
	if err != nil {
		for address, record := range r.partitions.teardowns {
			if record.Extension != nil && record.Extension.Statement == stmt {
				record.Extension = nil
				r.partitions.teardowns[address] = record
			}
		}
	}
	return control.Outcome{Created: result.Created}, err
}
