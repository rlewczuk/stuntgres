package indexcmds

import (
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/tablecmds"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

func runConcurrentDropIndexPhases(scope *core.StatementScope, g *index.MaintenanceGrant, drop *parser.DropIndex, auth core.AuthorizationView) error {
	e := scope.Engine()
	if err := preflightConcurrentDropIndex(scope, g, drop, auth); err != nil {
		return err
	}
	heap := g.Parents[0]
	target := lock.Resource{ObjectRef: g.Targets[0]}
	// Keep only the maintenance grants across the internal commits. The
	// transaction ticket survives; session advisory grants use a different ticket.
	keep := lock.Checkpoint{
		{ObjectRef: heap}: {Mode: lock.ShareUpdateExclusive},
		target:            {Mode: lock.ShareUpdateExclusive},
	}
	if err := publishConcurrentDropIndexFlags(scope, g, drop, false); err != nil {
		return err
	}
	e.Locks.Restore(scope.LockTicket, keep)
	if err := waitConcurrentDropIndexHolders(scope, heap); err != nil {
		return err
	}
	if err := publishConcurrentDropIndexFlags(scope, g, drop, true); err != nil {
		return err
	}
	e.Locks.Restore(scope.LockTicket, keep)
	if err := waitConcurrentDropIndexHolders(scope, heap); err != nil {
		return err
	}
	// Only the index upgrades. The ordinary final drop stage rechecks this
	// grant against the exact descriptors after the upgrade has been granted.
	if err := scope.AcquireCatalogResource(target, lock.AccessExclusive); err != nil {
		return err
	}
	return e.Locks.ReleaseConcurrentDropIndexSUE(scope.LockTicket, target.ObjectRef)
}

func preflightConcurrentDropIndex(scope *core.StatementScope, g *index.MaintenanceGrant, drop *parser.DropIndex, auth core.AuthorizationView) error {
	e := scope.Engine()
	stage, err := beginIndexDropStage(scope, auth)
	if err != nil {
		return err
	}
	defer e.DiscardCatalogStage(stage)
	// This stage contributes no removal or event record. The final drop must
	// build its own dependency plan over the then-current catalog.
	_, _, err = prepareIndexDropDependencies(scope, stage, g, drop.Mode)
	return err
}

func stageConcurrentDropIndexFlagsLocked(
	scope *core.StatementScope,
	g *index.MaintenanceGrant,
	drop *parser.DropIndex,
	dead bool,
) (concurrentPhase, error) {
	e := scope.Engine()
	auth, err := checkIndexMaintenanceLocked(scope, g, drop)
	if err != nil {
		return concurrentPhase{}, err
	}
	if !dead && e.Visibility.FullXIDLocked(scope.TxRef) != 0 {
		return concurrentPhase{}, sqlstate.New("0A000", "DROP INDEX CONCURRENTLY must be first action in transaction")
	}
	if err := e.VisibilityWriteLocked(scope.TxRef); err != nil {
		return concurrentPhase{}, err
	}
	current := g.Descriptors[g.Targets[0].Address]
	next, definition := *current, *current.SQLIndex
	definition.Valid, definition.Clustered, definition.ReplicaIdentity = false, false, false
	if dead {
		definition.Ready, definition.Live = false, false
	}
	next.SQLIndex = &definition
	next.ObjectRevision, err = e.Catalog.RevisionLocked()
	if err != nil {
		return concurrentPhase{}, err
	}
	stage := e.BeginAuthorizedCatalogStage(auth, scope.Op.Session)
	if err := index.StageMaintenance(tablecmds.NewTableHost(e, scope.Op, stage), g, drop); err != nil {
		return concurrentPhase{stage: stage, auth: auth, next: &next}, err
	}
	return concurrentPhase{stage: stage, auth: auth, next: &next}, nil
}

func publishConcurrentDropIndexFlags(scope *core.StatementScope, g *index.MaintenanceGrant, drop *parser.DropIndex, dead bool) error {
	e := scope.Engine()
	e.Mu.Lock()
	phase, err := stageConcurrentDropIndexFlagsLocked(scope, g, drop, dead)
	e.Mu.Unlock()
	if phase.stage != nil {
		defer e.DiscardCatalogStage(phase.stage)
	}
	if err != nil {
		return err
	}
	if err := phase.stage.Replace(phase.next); err != nil {
		return err
	}
	if err := e.PublishConcurrentDropIndexPhase(scope, phase.stage, phase.auth.Catalog.Epoch()); err != nil {
		return err
	}
	// Publication installed this immutable revision. Never adopt whichever
	// descriptor happens to occupy the index name after a wait or replacement.
	g.Descriptors[phase.next.Address()] = phase.next
	return nil
}

func waitConcurrentDropIndexHolders(scope *core.StatementScope, heap ids.ObjectRef) error {
	// Take a fresh snapshot for each phase. Do not queue heap AX or wait for
	// sessions that acquire compatible heap grants after this snapshot.
	holders, err := scope.Engine().Locks.RelationHolders(scope.LockTicket, heap, lock.AccessExclusive)
	if err != nil {
		return err
	}
	for _, holder := range holders {
		if err := scope.WriteHost().WaitTransaction(holder, lock.CompletionVirtual); err != nil {
			return err
		}
	}
	return nil
}
