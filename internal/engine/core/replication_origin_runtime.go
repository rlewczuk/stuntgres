package core

import (
	"fmt"
	"strconv"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func originNameError(name string) error {
	if strings.EqualFold(name, "any") || strings.EqualFold(name, "none") || strings.HasPrefix(name, "pg_") {
		return &sqlstate.Error{
			Severity:            "ERROR",
			SeverityUnlocalized: "ERROR",
			Code:                "42939",
			Message:             fmt.Sprintf(`replication origin name "%s" is reserved`, name),
			Detail:              `Origin names "any", "none", and names starting with "pg_" are reserved.`,
		}
	}
	if len(name) > 512 {
		return &sqlstate.Error{
			Severity:            "ERROR",
			SeverityUnlocalized: "ERROR",
			Code:                "54000",
			Message:             "replication origin name is too long",
			Detail:              "Replication origin names must be no longer than 512 bytes.",
		}
	}
	return nil
}
func originDuplicate(name string) error {
	return &sqlstate.Error{
		Severity:            "ERROR",
		SeverityUnlocalized: "ERROR",
		Code:                "23505",
		Message:             `duplicate key value violates unique constraint "pg_replication_origin_roname_index"`,
		Detail:              fmt.Sprintf("Key (roname)=(%s) already exists.", name),
		Schema:              "pg_catalog",
		Table:               "pg_replication_origin",
		Constraint:          "pg_replication_origin_roname_index",
	}
}
func (h DDLHost) ClearReplicationOrigin(id ids.OID) error {
	if err := h.E.waitOriginReleaseLocked(h.Op, id); err != nil {
		return err
	}
	read := h.StageRead()
	if d, ok := read.Get(ids.ObjectAddress{ClassID: ids.ReplicationOriginClassID, ObjectID: id}).(*catalog.ReplicationOrigin); ok {
		h.E.bumpOriginProgressLocked(read, d)
	}
	delete(h.E.Cluster.origins.progress, id)
	return nil
}

// A rejected active DROP must not acquire an otherwise unnecessary public XID
// through its name claim. Recheck after ordinary name admission to cover races;
// missing names and every other predecessor path retain their existing ordering.
func (s *StatementScope) preflightOriginDrop(key ids.NameKey) error {
	e := s.Engine()
	e.Mu.Lock()
	defer e.Mu.Unlock()
	if err := s.Op.Context().Err(); err != nil {
		return err
	}
	if s.TxRef.Epoch() != e.Catalog.State.Epoch() {
		return ids.ErrCatalogReplaced
	}
	auth, err := s.callableAuthorizationLocked(e)
	if err != nil {
		return err
	}
	if d, ok := auth.Catalog.Get(auth.Catalog.NameAddress(key)).(*catalog.ReplicationOrigin); ok {
		return e.Cluster.originActiveErrorLocked(d.Address().ObjectID, true)
	}
	return nil
}

// ReplicationOrigin resolves every demand through the current private catalog.
// The cluster mutex owns progress, which deliberately has no journal backing.
func (h *functionHost) ReplicationOrigin(kind functions.ReplicationOriginKind, values [2]sqltype.Value, result *sqltype.Descriptor) (sqltype.Value, error) {
	s := h.scope()
	if err := s.Active(); err != nil {
		return sqltype.Value{}, err
	}
	capacity := 0
	if kind == functions.ReplicationOriginAdvance ||
		kind == functions.ReplicationOriginProgress ||
		kind >= functions.ReplicationOriginSessionSetup && kind != functions.ReplicationOriginSessionIsSetup {
		text, _ := s.Op.Setting("max_active_replication_origins")
		var err error
		capacity, err = strconv.Atoi(text)
		if err != nil {
			return sqltype.Value{}, err
		}
		if capacity == 0 {
			return sqltype.Value{}, sqlstate.New("55000", `cannot query or manipulate replication origin when "max_active_replication_origins" is 0`)
		}
	}
	if kind > functions.ReplicationOriginSessionSetup {
		return h.host().replicationOriginSessionCall(kind, values, result)
	}
	name, err := values[0].Text()
	if err != nil {
		return sqltype.Value{}, err
	}
	if kind == functions.ReplicationOriginCreate {
		if err := originNameError(name); err != nil {
			return sqltype.Value{}, err
		}
	}
	e := s.Engine()
	key := catalog.ReplicationOriginNameKey(name)
	if kind == functions.ReplicationOriginDrop {
		if err := s.preflightOriginDrop(key); err != nil {
			return sqltype.Value{}, err
		}
	}
	if kind == functions.ReplicationOriginCreate || kind == functions.ReplicationOriginDrop {
		resource := lock.Resource{ObjectRef: e.Catalog.Domain.Ref(s.TxRef.Epoch(), ids.ObjectAddress{}), Name: key}
		if err := s.AcquireCatalogResource(resource, lock.AccessExclusive); err != nil {
			return sqltype.Value{}, err
		}
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	if err := s.Op.Context().Err(); err != nil {
		return sqltype.Value{}, err
	}
	if s.TxRef.Epoch() != e.Catalog.State.Epoch() {
		return sqltype.Value{}, ids.ErrCatalogReplaced
	}
	auth, err := s.callableAuthorizationLocked(e)
	if err != nil {
		return sqltype.Value{}, err
	}
	view := auth.Catalog
	d, _ := view.Get(view.NameAddress(key)).(*catalog.ReplicationOrigin)
	if kind == functions.ReplicationOriginOID {
		if d == nil {
			return sqltype.Null(result), nil
		}
		return sqltype.OIDValue(result, uint32(d.Address().ObjectID))
	}
	if kind == functions.ReplicationOriginCreate {
		if d != nil {
			return sqltype.Value{}, originDuplicate(name)
		}
		occupancy := e.replicationOriginOccupancyLocked(false)
		for _, origin := range view.ReplicationOrigins() {
			occupancy.add(origin.Address().ObjectID)
		}
		id, err := occupancy.allocate(s.Op.Context())
		if err != nil {
			return sqltype.Value{}, err
		}
		revision, err := e.Catalog.RevisionLocked()
		if err != nil {
			return sqltype.Value{}, err
		}
		if err := e.AssignTransactionXIDLocked(s.TxRef); err != nil {
			return sqltype.Value{}, err
		}
		d = &catalog.ReplicationOrigin{
			ObjectAddress:  ids.ObjectAddress{ClassID: ids.ReplicationOriginClassID, ObjectID: id},
			ObjectRevision: revision,
			ObjectName:     name,
		}
		changes := s.Catalog
		if changes == nil {
			changes = s.PendingCatalog().Clone()
		}
		e.CatalogChangeLocked(changes, d.Address(), d)
		if e.Cluster.origins.reservations == nil {
			e.Cluster.origins.reservations = make(map[ids.OID]replicationOriginReservation)
		}
		e.Cluster.origins.reservations[id] = replicationOriginReservation{Ref: s.TxRef, Address: d.Address()}
		s.Catalog = changes
		return sqltype.OIDValue(result, uint32(id))
	}
	if d == nil {
		return sqltype.Value{}, sqlstate.New("42704", fmt.Sprintf(`replication origin "%s" does not exist`, name))
	}
	id := d.Address().ObjectID
	switch kind {
	case functions.ReplicationOriginSessionSetup:
		if err := e.setupOriginSessionLocked(s.Op.Session, view, d, capacity); err != nil {
			return sqltype.Value{}, err
		}
		return sqltype.VoidValue(result), nil
	case functions.ReplicationOriginDrop:
		if err := e.Cluster.originActiveErrorLocked(id, true); err != nil {
			return sqltype.Value{}, err
		}
		changes := s.Catalog
		if changes == nil {
			changes = s.PendingCatalog().Clone()
		}
		if err := e.AssignTransactionXIDLocked(s.TxRef); err != nil {
			return sqltype.Value{}, err
		}
		delete(e.Cluster.origins.progress, id)
		e.bumpOriginProgressLocked(view, d)
		e.CatalogChangeLocked(changes, d.Address(), nil)
		s.Catalog = changes
		return sqltype.VoidValue(result), nil
	case functions.ReplicationOriginAdvance:
		if err := e.Cluster.originActiveErrorLocked(id, false); err != nil {
			return sqltype.Value{}, err
		}
		position, err := values[1].PGLSN()
		if err != nil {
			return sqltype.Value{}, err
		}
		if _, active := e.Cluster.origins.progress[id]; !active && len(e.Cluster.origins.progress) >= capacity {
			return sqltype.Value{}, originSlotFull(id)
		}
		if e.Cluster.origins.progress == nil {
			e.Cluster.origins.progress = make(map[ids.OID]uint64)
		}
		e.Cluster.origins.progress[id] = position
		e.bumpOriginProgressLocked(view, d)
		return sqltype.VoidValue(result), nil
	case functions.ReplicationOriginProgress:
		flush, err := values[1].Boolean()
		if err != nil {
			return sqltype.Value{}, err
		}
		if flush {
			return sqltype.Value{}, sqlstate.New(
				"0A000",
				"pg_replication_origin_progress with flush=true requires durable WAL flushing, which is unsupported in embedded mode",
			)
		}
		position := e.Cluster.origins.progress[id]
		if position == 0 {
			return sqltype.Null(result), nil
		}
		return sqltype.PGLSNValue(result, position)
	}
	return sqltype.Value{}, fmt.Errorf("stuntgres: invalid replication origin operation")
}
