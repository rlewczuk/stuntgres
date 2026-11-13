package core

import (
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/statistics"
	"time"
)

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureStatBGWriterLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	auth, err := e.AuthorizationLocked(c.scope.Op)
	if err != nil {
		e.Mu.Unlock()
		return nil, true, err
	}
	if err := admitScalarStatsGetters(auth, c.oid, c.outputUses); err != nil {
		e.Mu.Unlock()
		return nil, true, err
	}
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	if (c.outputUses == nil || len(c.outputUses) != 0) && !c.suppressScalarStatsRead {
		reader := statsReader(c.scope.Op.Session, c.scope.Op.EffectiveSettings())
		captureDatabaseStats(e, reader)
		if c.oid == pgcatalog.StatCheckpointerOID {
			c.in.Checkpointer = reader.ReadShared(&e.Statistics, statistics.Checkpointer, time.Time{})
		} else {
			c.in.BGWriter = reader.ReadShared(&e.Statistics, statistics.BGWriter, time.Time{})
		}
	}
	e.Mu.Unlock()
	src, err = catalogrt.CaptureRows(c.in, c.produce)
	return src, true, err
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureStatArchiverLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	auth, err := e.AuthorizationLocked(c.scope.Op)
	if err != nil {
		e.Mu.Unlock()
		return nil, true, err
	}
	// View/column SELECT was admitted by the common query manifest. Check
	// current backing EXECUTE before even configuring the session Reader.
	procedure := ids.OID(procPgStatGetArchiver)
	if c.oid == pgcatalog.StatSLRUOID {
		procedure = procPgStatGetSlru
	} else if c.oid == pgcatalog.StatWALOID {
		procedure = procPgStatGetWal
	}
	if err := auth.Check(access.Requirement{Object: auth.Ref(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: procedure}), Privileges: authorization.ExecutePrivilege}); err != nil {
		e.Mu.Unlock()
		return nil, true, err
	}
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	reader := statsReader(c.scope.Op.Session, c.scope.Op.EffectiveSettings())
	captureDatabaseStats(e, reader)
	if c.oid == pgcatalog.StatSLRUOID {
		c.in.SLRU = reader.ReadSLRUs(&e.Statistics, time.Time{})
	} else if c.oid == pgcatalog.StatWALOID {
		c.in.WAL = reader.ReadShared(&e.Statistics, statistics.SharedWAL, time.Time{})
	} else {
		c.in.Archiver = reader.ReadShared(&e.Statistics, statistics.Archiver, time.Time{})
	}
	e.Mu.Unlock()
	src, err = catalogrt.CaptureRows(c.in, c.produce)
	return src, true, err
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureReplicationOriginStatusLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	auth, err := e.AuthorizationLocked(c.scope.Op)
	if err != nil {
		e.Mu.Unlock()
		return nil, true, err
	}
	procedure := ids.OID(procPgShowReplicationOriginStatus)
	if c.oid == pgcatalog.ReplicationSlotsOID {
		procedure = procPgGetReplicationSlots
	}
	// The common manifest admits view/column SELECT independently.
	if err := auth.Check(access.Requirement{Object: auth.Ref(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: procedure}), Privileges: authorization.ExecutePrivilege}); err != nil {
		e.Mu.Unlock()
		return nil, true, err
	}
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	if c.oid == pgcatalog.ReplicationOriginStatusOID {
		c.in.ReplicationOriginProgress = e.CopyReplicationOriginProgressLocked()
	} else {
		c.in.ReplicationSlots = e.replicationSlotsLocked()
	}
	e.Mu.Unlock()
	src, err = catalogrt.CaptureRows(c.in, c.produce)
	return src, true, err
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureStatRecoveryPrefetchLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	auth, err := e.AuthorizationLocked(c.scope.Op)
	if err != nil {
		e.Mu.Unlock()
		return nil, true, err
	}
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	// Engine.Mu serializes reset/replacement before the leaf provider lock.
	// Copy the current fact without constructing a cumulative snapshot.
	c.in.RecoveryPrefetch = e.Statistics.ReadShared(statistics.RecoveryPrefetch)
	e.Mu.Unlock()
	src, err = catalogrt.CaptureRows(c.in, c.produce)
	return src, true, err
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureStatGSSAPILocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	auth, err := e.AuthorizationLocked(c.scope.Op)
	if err != nil {
		e.Mu.Unlock()
		return nil, true, err
	}
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	c.in.GSSAPISessions, err = e.captureGSSAPISessionsLocked(c.scope, auth)
	if err != nil {
		e.Mu.Unlock()
		return nil, true, err
	}
	e.Mu.Unlock()
	src, err = catalogrt.CaptureRows(c.in, c.produce)
	return src, true, err
}
