package core

import (
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/sqltype"
)

// captureFinish says how the dispatcher completes a catalog capture after an
// arm has filled it.
type captureFinish uint8

const (
	captureFallThrough         captureFinish = iota // not decided by the arm: the common tail chooses
	captureUnderLock                                // CaptureLocked before the unlock
	captureUnlocked                                 // catalogrt.CaptureRows after the unlock
	captureResult                                   // c.result is the source
	captureSharedDependencies                       // classify shared dependencies unlocked, then CaptureRows
	captureBackendMemoryFinish                      // validate the operation and capture backend memory unlocked, then CaptureRows
)

// catalogCapture carries one system-catalog source request through policy selection.
type catalogCapture struct {
	// engine is the engine whose Mu openCatalogSourceAndUnlock holds while the arms run.
	engine                  *Engine
	scope                   *StatementScope
	ref                     ids.ObjectRef
	source                  *catalog.Relation
	keep                    pgcatalog.Keep
	outputUses              []int
	suppressScalarStatsRead bool
	functionStats           *catalogrt.FunctionStatsDemand
	oid                     ids.OID
	produce                 pgcatalog.Producer
	in                      pgcatalog.Input
	runtime                 CatalogRuntimeFields
	unlockBefore            bool
	privateCatalog          bool
	sharedRoles             *access.RoleRecord // Set only where in.Roles derives from it alone.
	result                  *exec.Source
	sharedDatabases         []catalogrt.SharedDependencyDatabase
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (c *catalogCapture) captureClassLocked() (captureFinish, error) {
	auth, err := c.engine.AuthorizationLocked(c.scope.Op)
	if err != nil {
		return 0, err
	}
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	c.runtime.Auth = auth
	return captureFallThrough, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (c *catalogCapture) captureStatDatabaseLocked() (captureFinish, error) {
	auth, err := c.engine.AuthorizationLocked(c.scope.Op)
	if err != nil {
		return 0, err
	}
	if c.oid == pgcatalog.StatUserFunctionsOID {
		demand := catalogrt.FunctionStatsOrdinary(nil)
		if c.functionStats != nil {
			demand = *c.functionStats
		}
		if err := admitFunctionStatsGetters(auth, demand.Getters); err != nil {
			return 0, err
		}
		if !demand.ReadInput {
			c.result = &exec.Source{Ref: c.ref, Kind: exec.SourceMaterialized, Flat: exec.FlatRows{Width: len(c.source.Columns)}, Anonymous: [][]sqltype.Value{}}
			return captureResult, nil
		}
	}
	if c.oid == pgcatalog.StatReplicationSlotsOID {
		c.in.ReplicationSlots = c.engine.Cluster.replicationSlotsLocked()
	}
	if c.oid == pgcatalog.StatXactUserFunctionsOID && !c.suppressScalarStatsRead {
		if err := admitScalarStatsGetters(auth, c.oid, nil); err != nil {
			return 0, err
		}
	}
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	c.runtime.Auth = auth
	c.runtime.Settings = c.scope.Op.EffectiveSettings()
	if c.oid == pgcatalog.StatsExtOID || c.oid == pgcatalog.StatsExtExprsOID {
		c.runtime.Presentation = stored.Presentation{
			Deparse:            true,
			Path:               c.scope.Inquiry.DeparsePath,
			Output:             c.scope.Output,
			NonstandardStrings: c.scope.Op.NonstandardStrings,
		}
		c.runtime.Temporary = CatalogSourceTemporaryOwner(auth)
	}
	return captureFallThrough, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (c *catalogCapture) captureStatIOLocked() (captureFinish, error) {
	auth, err := c.engine.AuthorizationLocked(c.scope.Op)
	if err != nil {
		return 0, err
	}
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	c.runtime.Auth = auth
	c.runtime.Settings = c.scope.Op.EffectiveSettings()
	c.unlockBefore = true
	return captureFallThrough, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (c *catalogCapture) captureSettingsLocked() (captureFinish, error) {
	auth, err := c.engine.AuthorizationLocked(c.scope.Op)
	if err != nil {
		return 0, err
	}
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	c.runtime.Auth = auth
	c.runtime.Settings = c.scope.Op.EffectiveSettings()
	c.runtime.Registry = c.engine.Settings
	c.unlockBefore = true
	return captureFallThrough, nil
}
