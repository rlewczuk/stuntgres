package core

import (
	"context"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"

	"stuntgres/internal/sqlstate"
)

// Engine.Mu owns every transition. A stage owns provisional exclusion until
// its immutable candidate is transferred to a statement journal.
type replicationOriginReservation struct {
	Ref      ids.TxRef
	Address  ids.ObjectAddress
	Stage    *CatalogStage
	TwoPhase bool
	// Zero denotes a standalone claim; subscription claims retain this scope
	// through journal, savepoint and prepared ownership transfers.
	SubscriptionDatabase ids.ObjectAddress
}

type replicationOriginOccupancy [1024]uint64

func (b *replicationOriginOccupancy) add(id ids.OID) {
	if id > 0 && id < 65535 {
		b[id/64] |= uint64(1) << (id % 64)
	}
}

func (b *replicationOriginOccupancy) allocate(ctx context.Context) (ids.OID, error) {
	for id := ids.OID(1); id < 65535; id++ {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if b[id/64]&(uint64(1)<<(id%64)) == 0 {
			b.add(id)
			return id, nil
		}
	}
	return 0, sqlstate.New("54000", "could not find free replication origin ID")
}

// Replacements disregard selected published definitions, but never pending
// claims: their old transaction may still own recoverable journal backing.
func (e *Engine) replicationOriginOccupancyLocked(replacingSelected bool) replicationOriginOccupancy {
	var occupied replicationOriginOccupancy
	for _, d := range e.Catalog.Current().ReplicationOrigins() {
		sub, _ := e.Catalog.Current().Get(d.Subscription).(*catalog.Subscription)
		if !replacingSelected || sub != nil && sub.Database != e.Catalog.DatabaseAddress() {
			occupied.add(d.Address().ObjectID)
		}
	}
	if e.Cluster != nil {
		for id := range e.Cluster.origins.reservations {
			occupied.add(id)
		}
		if replacingSelected {
			for id, owner := range e.Cluster.origins.owners {
				if e.retainedPeerOriginSessionLocked(owner) {
					occupied.add(id)
				}
			}
		}
	}
	return occupied
}

func (h DDLHost) AllocateReplicationOrigin() (ids.OID, error) {
	occupied := h.E.replicationOriginOccupancyLocked(false)
	for _, d := range h.StageRead().ReplicationOrigins() {
		occupied.add(d.Address().ObjectID)
	}
	id, err := occupied.allocate(h.Context())
	if err != nil {
		return 0, err
	}
	stage := h.CatalogStage
	ref := stage.Initial.Tx
	if stage.statement != nil {
		ref = stage.statement.TxRef
	}
	if h.E.Cluster.origins.reservations == nil {
		h.E.Cluster.origins.reservations = make(map[ids.OID]replicationOriginReservation)
	}
	h.E.Cluster.origins.reservations[id] = replicationOriginReservation{
		Ref:                  ref,
		Address:              ids.ObjectAddress{ClassID: ids.ReplicationOriginClassID, ObjectID: id},
		Stage:                stage,
		SubscriptionDatabase: h.E.Catalog.DatabaseAddress(),
	}
	stage.replication.origins = append(stage.replication.origins, id)
	return id, nil
}

func (h DDLHost) AbandonReplicationOrigin() {
	h.E.Cluster.releaseStageReplicationOriginsLocked(h.CatalogStage)
}

func (cluster *DatabaseCluster) releaseStageReplicationOriginsLocked(stage *CatalogStage) {
	for _, id := range stage.replication.origins {
		if reservation, ok := cluster.origins.reservations[id]; ok && reservation.Stage == stage {
			delete(cluster.origins.reservations, id)
		}
	}
	stage.replication.origins = nil
}

func (cluster *DatabaseCluster) transferReplicationOriginsLocked(stage *CatalogStage, ref ids.TxRef) {
	for _, id := range stage.replication.origins {
		if reservation, ok := cluster.origins.reservations[id]; ok && reservation.Stage == stage {
			reservation.Stage, reservation.Ref = nil, ref
			cluster.origins.reservations[id] = reservation
		}
	}
	stage.replication.origins = nil
}

func journalOwnsReplicationOrigin(journal *session.Journal, id ids.OID, address ids.ObjectAddress) bool {
	if journal == nil {
		return false
	}
	d, ok := journal.Descriptors[address].(*catalog.ReplicationOrigin)
	return ok && d.Address().ObjectID == id
}

// The caller owns t.Mu/admission; never inspect another transaction's journal.
func (cluster *DatabaseCluster) reconcileReplicationOriginsLocked(t *session.TransactionOwner) {
	cluster.reconcileStatementReplicationOriginsLocked(t, nil)
}

func (cluster *DatabaseCluster) reconcileStatementReplicationOriginsLocked(t *session.TransactionOwner, statement *session.Journal) {
	for id, reservation := range cluster.origins.reservations {
		if reservation.Ref != t.Ref || reservation.TwoPhase || reservation.Stage != nil {
			continue
		}
		retained := journalOwnsReplicationOrigin(t.Journal(), id, reservation.Address) || journalOwnsReplicationOrigin(statement, id, reservation.Address)
		for _, mark := range t.Savepoints {
			retained = retained ||
				journalOwnsReplicationOrigin(mark.Journal(), id, reservation.Address) ||
				journalOwnsReplicationOrigin(mark.StatementCatalog, id, reservation.Address)
		}
		if !retained {
			delete(cluster.origins.reservations, id)
		}
	}
}

func (cluster *DatabaseCluster) releaseReplicationOriginsLocked(ref ids.TxRef) {
	for id, reservation := range cluster.origins.reservations {
		if reservation.Ref == ref && !reservation.TwoPhase {
			delete(cluster.origins.reservations, id)
		}
	}
}

func releaseReplicationOrigins(t *session.TransactionOwner) {
	e := EngineOf(t.Session)
	e.Mu.Lock()
	defer e.Mu.Unlock()
	e.Cluster.releaseReplicationOriginsLocked(t.Ref)
}

func (cluster *DatabaseCluster) prepareReplicationOriginsLocked(ref ids.TxRef, prepared bool) {
	for id, reservation := range cluster.origins.reservations {
		if reservation.Ref == ref {
			reservation.TwoPhase = prepared
			cluster.origins.reservations[id] = reservation
		}
	}
}

func (e *Engine) retireReplacedReplicationOriginsLocked() {
	// CREATE DATABASE prepares an unregistered runtime before attaching it to
	// the cluster. It owns no pending exclusions to retire at this boundary.
	if e.Cluster == nil {
		return
	}
	for id, reservation := range e.Cluster.origins.reservations {
		if reservation.Ref.Domain() == e.Catalog.Domain && reservation.Ref.Epoch() != e.Catalog.State.Epoch() {
			delete(e.Cluster.origins.reservations, id)
		}
	}
}

func (e *Engine) validateReplacementReplicationOriginsLocked(next *catalog.State) error {
	read := e.Catalog.Read(next)
	if err := catalog.ValidateReplicationOrigins(read); err != nil {
		return err
	}
	for _, d := range read.ReplicationOrigins() {
		sub, _ := read.Get(d.Subscription).(*catalog.Subscription)
		if sub != nil && sub.Database != e.Catalog.DatabaseAddress() {
			continue
		}
		if e.Cluster != nil {
			if _, exists := e.Cluster.origins.reservations[d.Address().ObjectID]; exists {
				return ids.ErrCatalogReplaced
			}
			if e.retainedPeerOriginSessionLocked(e.Cluster.origins.owners[d.Address().ObjectID]) {
				return ids.ErrCatalogReplaced
			}
		}
	}
	// Retained peers must still be their exact current immutable descriptors.
	for address, d := range e.Catalog.Current().Subscriptions() {
		if d.Database == e.Catalog.DatabaseAddress() {
			continue
		}
		if read.Get(address) != d {
			return ids.ErrCatalogReplaced
		}
		for originAddress, origin := range e.Catalog.Current().ReplicationOrigins() {
			if origin.Subscription == address && read.Get(originAddress) != origin {
				return ids.ErrCatalogReplaced
			}
		}
	}
	return nil
}
