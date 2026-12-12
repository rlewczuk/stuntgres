package core

import (
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/sqltype"
	"time"
)

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (c *catalogCapture) captureStatBGWriterLocked() (captureFinish, error) {
	auth, err := c.engine.AuthorizationLocked(c.scope.Op)
	if err != nil {
		return 0, err
	}
	if err := admitScalarStatsGetters(auth, c.oid, c.outputUses); err != nil {
		return 0, err
	}
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	if (c.outputUses == nil || len(c.outputUses) != 0) && !c.suppressScalarStatsRead {
		reader := statsReader(c.scope.Op.Session, c.scope.Op.EffectiveSettings())
		captureDatabaseStats(c.engine, reader)
		if c.oid == pgcatalog.StatCheckpointerOID {
			c.in.Checkpointer = reader.ReadShared(&c.engine.Statistics, statistics.Checkpointer, time.Time{})
		} else {
			c.in.BGWriter = reader.ReadShared(&c.engine.Statistics, statistics.BGWriter, time.Time{})
		}
	}
	return captureUnlocked, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (c *catalogCapture) captureStatArchiverLocked() (captureFinish, error) {
	auth, err := c.engine.AuthorizationLocked(c.scope.Op)
	if err != nil {
		return 0, err
	}
	// View/column SELECT was admitted by the common query manifest. Check
	// current backing EXECUTE before even configuring the session Reader.
	procedure := ids.OID(procPgStatGetArchiver)
	if c.oid == pgcatalog.StatSLRUOID {
		procedure = procPgStatGetSlru
	} else if c.oid == pgcatalog.StatWALOID {
		procedure = procPgStatGetWal
	}
	if err := auth.Check(
		access.Requirement{Object: auth.Ref(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: procedure}), Privileges: authorization.ExecutePrivilege},
	); err != nil {
		return 0, err
	}
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	reader := statsReader(c.scope.Op.Session, c.scope.Op.EffectiveSettings())
	captureDatabaseStats(c.engine, reader)
	if c.oid == pgcatalog.StatSLRUOID {
		c.in.SLRU = reader.ReadSLRUs(&c.engine.Statistics, time.Time{})
	} else if c.oid == pgcatalog.StatWALOID {
		c.in.WAL = reader.ReadShared(&c.engine.Statistics, statistics.SharedWAL, time.Time{})
	} else {
		c.in.Archiver = reader.ReadShared(&c.engine.Statistics, statistics.Archiver, time.Time{})
	}
	return captureUnlocked, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (c *catalogCapture) captureReplicationOriginStatusLocked() (captureFinish, error) {
	auth, err := c.engine.AuthorizationLocked(c.scope.Op)
	if err != nil {
		return 0, err
	}
	procedure := ids.OID(procPgShowReplicationOriginStatus)
	if c.oid == pgcatalog.ReplicationSlotsOID {
		procedure = procPgGetReplicationSlots
	}
	// The common manifest admits view/column SELECT independently.
	if err := auth.Check(
		access.Requirement{Object: auth.Ref(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: procedure}), Privileges: authorization.ExecutePrivilege},
	); err != nil {
		return 0, err
	}
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	if c.oid == pgcatalog.ReplicationOriginStatusOID {
		c.in.ReplicationOriginProgress = c.engine.Cluster.CopyReplicationOriginProgressLocked()
	} else {
		c.in.ReplicationSlots = c.engine.Cluster.replicationSlotsLocked()
	}
	return captureUnlocked, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (c *catalogCapture) captureStatRecoveryPrefetchLocked() (captureFinish, error) {
	auth, err := c.engine.AuthorizationLocked(c.scope.Op)
	if err != nil {
		return 0, err
	}
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	// Engine.Mu serializes reset/replacement before the leaf provider lock.
	// Copy the current fact without constructing a cumulative snapshot.
	c.in.RecoveryPrefetch = c.engine.Statistics.ReadShared(statistics.RecoveryPrefetch)
	return captureUnlocked, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (c *catalogCapture) captureStatGSSAPILocked() (captureFinish, error) {
	auth, err := c.engine.AuthorizationLocked(c.scope.Op)
	if err != nil {
		return 0, err
	}
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	c.in.GSSAPISessions, err = c.engine.captureGSSAPISessionsLocked(c.scope, auth)
	if err != nil {
		return 0, err
	}
	return captureUnlocked, nil
}

func usesAnyDatabaseConflictCounter(uses []int) bool {
	if uses == nil {
		return true
	}
	for _, slot := range uses {
		if slot >= 2 && slot <= 7 {
			return true
		}
	}
	return false
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (c *catalogCapture) captureStatDatabaseConflictsLocked() (captureFinish, error) {
	auth, err := c.engine.AuthorizationLocked(c.scope.Op)
	if err != nil {
		return 0, err
	}
	if err := admitScalarStatsGetters(auth, c.oid, c.outputUses); err != nil {
		return 0, err
	}
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	if usesAnyDatabaseConflictCounter(c.outputUses) && !c.suppressScalarStatsRead {
		reader := statsReader(c.scope.Op.Session, c.scope.Op.EffectiveSettings())
		captureDatabaseStats(c.engine, reader)
		conflicts := make(map[ids.OID]statistics.DatabaseRecoveryConflicts, len(c.engine.Cluster.Targets))
		for _, target := range c.engine.Cluster.Targets {
			if target == nil {
				continue
			}
			address := target.Catalog.DatabaseAddress()
			oid := address.ObjectID
			if c.keep.Test != nil {
				if c.keep.Rejects(0, func() (sqltype.Value, error) {
					return sqltype.OIDValue(c.source.Columns[0].Usage.Type, uint32(oid))
				}) {
					continue
				}
				if db, ok := auth.Catalog.Database(address); ok && c.keep.Rejects(1, func() (sqltype.Value, error) {
					return sqltype.String(c.source.Columns[1].Usage.Type, db.Name()), nil
				}) {
					continue
				}
			}
			conflicts[oid] = reader.Read(&target.Statistics, databaseStatsKey(target), time.Time{}).Database.RecoveryConflicts
		}
		c.in.DatabaseConflicts = conflicts
	}
	return captureUnlocked, nil
}
