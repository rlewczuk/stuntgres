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

// catalogCapture carries one system-catalog source request through policy selection.
type catalogCapture struct {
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
	sharedRoles             *access.RoleRecord // Set only where in.Roles derives from it alone.
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureClassLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	auth, err := e.AuthorizationLocked(c.scope.Op)
	if err != nil {
		e.Mu.Unlock()
		return nil, true, err
	}
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	c.runtime.Auth = auth
	return nil, false, nil
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureStatDatabaseLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	auth, err := e.AuthorizationLocked(c.scope.Op)
	if err != nil {
		e.Mu.Unlock()
		return nil, true, err
	}
	if c.oid == pgcatalog.StatUserFunctionsOID {
		demand := catalogrt.FunctionStatsOrdinary(nil)
		if c.functionStats != nil {
			demand = *c.functionStats
		}
		if err := admitFunctionStatsGetters(auth, demand.Getters); err != nil {
			e.Mu.Unlock()
			return nil, true, err
		}
		if !demand.ReadInput {
			e.Mu.Unlock()
			return &exec.Source{Ref: c.ref, Kind: exec.SourceMaterialized, FlatWidth: len(c.source.Columns), Anonymous: [][]sqltype.Value{}}, true, nil
		}
	}
	if c.oid == pgcatalog.StatReplicationSlotsOID {
		c.in.ReplicationSlots = e.replicationSlotsLocked()
	}
	if c.oid == pgcatalog.StatXactUserFunctionsOID && !c.suppressScalarStatsRead {
		if err := admitScalarStatsGetters(auth, c.oid, nil); err != nil {
			e.Mu.Unlock()
			return nil, true, err
		}
	}
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	c.runtime.Auth = auth
	c.runtime.Settings = c.scope.Op.EffectiveSettings()
	if c.oid == pgcatalog.StatsExtOID || c.oid == pgcatalog.StatsExtExprsOID {
		c.runtime.Presentation = stored.Presentation{Deparse: true, Path: c.scope.Inquiry.DeparsePath, Output: c.scope.Output, NonstandardStrings: c.scope.Op.NonstandardStrings}
		c.runtime.Temporary = CatalogSourceTemporaryOwner(auth)
	}
	return nil, false, nil
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureStatIOLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	auth, err := e.AuthorizationLocked(c.scope.Op)
	if err != nil {
		e.Mu.Unlock()
		return nil, true, err
	}
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	c.runtime.Auth = auth
	c.runtime.Settings = c.scope.Op.EffectiveSettings()
	c.unlockBefore = true
	return nil, false, nil
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureSettingsLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	auth, err := e.AuthorizationLocked(c.scope.Op)
	if err != nil {
		e.Mu.Unlock()
		return nil, true, err
	}
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	c.runtime.Auth = auth
	c.runtime.Settings = c.scope.Op.EffectiveSettings()
	c.runtime.Registry = e.Settings
	c.unlockBefore = true
	return nil, false, nil
}
