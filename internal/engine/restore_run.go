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
	"stuntgres/internal/engine/view"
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
	stage                *core.Engine
	tablespaceRepairs    core.TablespaceRepairs
	source               string
	statements           []parser.Statement
	hostRequirements     map[string]bool
	externalRequirements map[externalRequirementKey]bool
	hostContext          context.Context
	hostAbsences         *hostAbsenceState

	// Records decoded from the script's line comments.
	domainReplays            []typedef.PositionedDomainReplay
	domainReplayPairs        map[*parser.Insert]typedef.DomainReplayRecord
	domainDefaults           []typedef.PositionedDomainDefault
	domainDefaultPairs       map[*parser.CreateDomain]typedef.DomainDefaultSnapshot
	triggerClones            []stored.PositionedTriggerClone
	triggerClonePairs        map[*parser.CreateTrigger]stored.TriggerCloneReplay
	plChecked                []routine.PositionedPLChecked
	plCheckedPairs           map[*parser.CreateFunction]routine.PLCheckedReplay
	triggerCloneCaptures     []viewcmds.RestoredTriggerClone
	foreignKeyModes          []stored.PositionedForeignKeyMode
	foreignKeySnapshotValid  bool
	extensionOwners          []extension.OwnerRecord
	snapshots                []view.MaterializedSnapshot
	extendedStatistics       []storage.ExtendedStatisticsSnapshot
	attributeStatistics      []storage.AttributeStatisticsSnapshot
	relationStatistics       []storage.RelationStatisticsSnapshot
	auxiliaryForks           []storage.AuxiliaryForkSnapshot
	initialPrivileges        *control.InitialPrivilegesMetadata
	ginIndexes               []index.GinDumpIndex
	ginRows                  []index.PositionedGinRow
	ginRowPairs              map[*parser.Insert]index.GinDumpRow
	ginIdentities            map[[2]string]map[int]index.RowIdentity
	sepgsqlRequirement       *control.SepgsqlRequirement
	sepgsqlAuthority         *core.ControlSepgsqlAuthority
	controlOrigin            controlOrigin
	membershipHistoryRepairs map[restoreMembershipHistoryKey]bool
	comparison               control.ComparisonRestore
	attributePairs           control.AttributeConstructorPairs
	attributeConstructors    map[control.AttributeDropTarget]ids.ObjectRef

	// Installed declaration metadata is checked once at its first generated
	// OWNER use. Finish still validates the complete final symbolic state.
	extensionOwnerReplayValidated bool

	// Table, NOT NULL and foreign key captures.
	pendingForeignKeys      []table.RestoredForeignKeys
	pairedPhysical          *table.RestoredPhysicalNotNull
	deferredPhysical        *table.RestoredPhysicalNotNull
	physicalIndexes         map[ids.ObjectAddress]*catalog.Relation
	physicalForeignProvider *table.RestoredPhysicalForeignKeyProvider

	// Inheritance captures.
	placeholderOrigins  map[table.RestoredGenerationKey]table.RestoredGenerationRecipe
	generationRepairs   []table.RestoredGenerationRecipe
	historicalRefs      map[ids.ObjectAddress]ids.ObjectRef
	historicalAuthority *table.RestoredHistoryAuthority

	// Partition captures.
	partitionTeardowns map[ids.ObjectAddress]partition.ReplayTeardown
	pendingDetaches    []partition.PendingDetachReplay

	// Owner directives: the last owner directive's principal, the owner a
	// following CREATE inherits, and the owner pairs a following ALTER OWNER
	// consumes.
	lastAuthorization, createOwner authorization.PrincipalRef
	pairedOwner                    table.RestoredInheritedOwner
	pairedTypeOwner                typedef.RestoredTypeOwner

	cur restoreStatement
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
	r.attributeConstructors = make(map[control.AttributeDropTarget]ids.ObjectRef)
	r.partitionTeardowns = make(map[ids.ObjectAddress]partition.ReplayTeardown)
	r.physicalIndexes = make(map[ids.ObjectAddress]*catalog.Relation)
	r.placeholderOrigins = make(map[table.RestoredGenerationKey]table.RestoredGenerationRecipe)
	r.historicalRefs = make(map[ids.ObjectAddress]ids.ObjectRef)
	r.historicalAuthority = &table.RestoredHistoryAuthority{Facts: make(map[ids.OID]table.RestoredHistoricalFact), Archives: make(map[uint64]uint64), Sources: make(map[table.RetiredSourceIdentity]table.RetiredSourceDescription), NextArchive: archiveHighWater}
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
	r.attributePairs, err = control.PairAttributeConstructors(r.statements)
	if err != nil {
		return err
	}
	r.domainReplayPairs, err = typedef.PairDomainReplay(r.source, r.statements, r.domainReplays)
	if err != nil {
		return err
	}
	r.domainDefaultPairs, err = typedef.PairDomainDefaults(r.source, r.statements, r.domainDefaults)
	if err != nil {
		return err
	}
	r.triggerClonePairs, err = stored.PairTriggerClones(r.source, r.statements, r.triggerClones)
	if err != nil {
		return err
	}
	r.plCheckedPairs, err = routine.PairPLChecked(r.source, r.statements, r.plChecked)
	if err != nil {
		return err
	}
	r.foreignKeySnapshotValid, err = stored.ValidateForeignKeyModeFooter(r.source, r.foreignKeyModes)
	if err != nil {
		return err
	}
	r.ginRowPairs, err = index.PairGinRows(r.source, r.statements, r.ginRows)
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
	core.OperationReplay(op).StagingEffects = true
	core.OperationReplay(op).TablespaceRepairs = &h.run.tablespaceRepairs
	end := func() {
		clearRestoreMembershipHistory(op)
		clear(h.run.partitionTeardowns)
		core.OperationReplay(op).StagingEffects = false
		core.OperationReplay(op).TablespaceRepairs = nil
		core.OperationReplay(op).SQLBodies = false
		core.OperationReplay(op).PLChecked = nil
		core.OperationReplay(op).GinInsert = nil
		core.OperationReplay(op).DefaultReplay = false
		core.OperationReplay(op).LargeObjectAuthority = false
		core.OperationReplay(op).PartitionAttach = false
		core.OperationReplay(op).PartitionCheck = nil
		core.OperationReplay(op).PartitionUsingIndex = nil
		core.OperationReplay(op).PartitionUnique = nil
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
	if err := h.run.controlOrigin.validate(h.target, h.run.sepgsqlAuthority); err != nil {
		return err
	}
	if h.run.controlOrigin == detachedPublicControl {
		_, err := h.target.ReplaceCatalogWithControl(ctx, h.run.stage, h.run.stage.CatalogRead(), op, h.run.sepgsqlAuthority)
		return err
	}
	_, err := h.target.ReplaceCatalogInOperation(ctx, h.run.stage, h.run.stage.CatalogRead(), op)
	return err
}

// execute runs one admitted statement on the stage, then clears the
// per-statement replay flags, closes any rows and detaches the notices.
func (r *restoreRun) execute(op *session.Operation, stmt parser.Statement) (control.Outcome, error) {
	defer func() { core.OperationReplay(op).PLChecked = nil }()
	defer clearRestoreMembershipHistory(op)
	var err error
	defer func() {
		core.OperationReplay(op).GinInsert = nil
		if err != nil {
			r.cur.ginInsert = core.RestoreInsertCapture{}
		}
	}()
	var result core.Result
	if domain, ok := stmt.(*parser.CreateDomain); ok {
		if record, paired := r.domainDefaultPairs[domain]; paired {
			core.OperationReplay(op).DomainDefault = &core.DomainDefaultReplayCapture{Statement: domain, Record: record}
			defer func() { core.OperationReplay(op).DomainDefault = nil }()
		}
	}
	if insertion, ok := stmt.(*parser.Insert); ok {
		if record, paired := r.domainReplayPairs[insertion]; paired {
			result, err = typecmds.ExecuteDomainReplayInsert(r.stage, op, insertion, record)
		} else {
			result, err = r.stage.Execute(op, stmt, 0, nil)
		}
	} else {
		result, err = r.stage.Execute(op, stmt, 0, nil)
	}
	core.OperationReplay(op).DefaultReplay = false
	core.OperationReplay(op).LargeObjectAuthority = false
	core.OperationReplay(op).PartitionAttach = false
	core.OperationReplay(op).PartitionCheck = nil
	core.OperationReplay(op).PartitionUsingIndex = nil
	core.OperationReplay(op).PartitionUnique = nil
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
		for address, record := range r.partitionTeardowns {
			if record.Extension != nil && record.Extension.Statement == stmt {
				record.Extension = nil
				r.partitionTeardowns[address] = record
			}
		}
	}
	return control.Outcome{Created: result.Created}, err
}
