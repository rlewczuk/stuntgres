package core

import (
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
)

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (e *Engine) captureShmemAllocationsLocked(c *catalogCapture) (captureFinish, error) {
	auth, err := e.AuthorizationLocked(c.scope.Op)
	if err != nil {
		return 0, err
	}
	procedure := ids.OID(procPgGetShmemAllocations)
	if c.oid == pgcatalog.ShmemAllocationsNUMAOID {
		procedure = procPgGetShmemAllocationsNuma
	} else if c.oid == pgcatalog.AIOSOID {
		procedure = procPgGetAios
	} else if c.oid == pgcatalog.BackendMemoryContextsOID {
		procedure = procPgGetBackendMemoryContexts
	} else if c.oid == pgcatalog.ConfigOID {
		procedure = procPgConfig
	} else if c.oid == pgcatalog.FileSettingsOID {
		procedure = procPgShowAllFileSettings
	} else if c.oid == pgcatalog.IdentFileMappingsOID {
		procedure = procPgIdentFileMappings
	} else if c.oid == pgcatalog.HBAFileRulesOID {
		procedure = procPgHbaFileRules
	}
	// The common query manifest has already admitted view SELECT. Its
	// backing routine has independent current EXECUTE authority; no
	// provider or simulated row is evaluated before this check.
	if err := auth.Check(access.Requirement{Object: auth.Ref(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: procedure}), Privileges: authorization.ExecutePrivilege}); err != nil {
		return 0, err
	}
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	if c.oid == pgcatalog.BackendMemoryContextsOID {
		c.in.Runtime = newCatalogRuntime(c.runtime)
		return captureBackendMemoryFinish, nil
	}
	if c.oid == pgcatalog.IdentFileMappingsOID {
		c.in.IdentFile = e.IdentFile
		c.unlockBefore = true
	}
	if c.oid == pgcatalog.HBAFileRulesOID {
		c.in.HBARules = e.HBARules.Capture()
		c.unlockBefore = true
	}
	return captureFallThrough, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (e *Engine) captureCursorsLocked(c *catalogCapture) (captureFinish, error) {
	c.runtime.Cursors = PayloadOf(c.scope.Op.Session).Cursors
	c.unlockBefore = true
	return captureFallThrough, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (e *Engine) capturePreparedStatementsLocked(c *catalogCapture) (captureFinish, error) {
	c.runtime.PreparedStatements = PayloadOf(c.scope.Op.Session).PreparedSQL
	c.unlockBefore = true
	return captureFallThrough, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (e *Engine) captureAvailableExtensionsLocked(c *catalogCapture) (captureFinish, error) {
	c.in.Catalog = c.scope.Inquiry.CommentCatalog
	c.unlockBefore = true
	return captureFallThrough, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (e *Engine) captureTimezoneNamesLocked(c *catalogCapture) (captureFinish, error) {
	c.runtime.Input = c.scope.Input
	c.unlockBefore = true
	return captureFallThrough, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (e *Engine) captureRolesLocked(c *catalogCapture) (captureFinish, error) {
	c.in.Catalog, c.in.Roles = c.scope.Inquiry.CommentCatalog, c.scope.Inquiry.commentRoles
	c.in.RoleSettings = catalogRoleSettings{settings: c.scope.Inquiry.deparseAuth.RoleRecord.Settings}
	c.unlockBefore = true
	return captureFallThrough, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (e *Engine) captureDBRoleSettingLocked(c *catalogCapture) (captureFinish, error) {
	c.in.Catalog, c.in.Roles = c.scope.Inquiry.CommentCatalog, c.scope.Inquiry.commentRoles
	c.in.RoleSettings = catalogRoleSettings{settings: c.scope.Inquiry.deparseAuth.RoleRecord.Settings}
	c.unlockBefore = true
	return captureFallThrough, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (e *Engine) captureShdescriptionLocked(c *catalogCapture) (captureFinish, error) {
	c.in.Roles = c.scope.Inquiry.commentRoles
	return captureFallThrough, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (e *Engine) captureSequenceLocked(c *catalogCapture) (captureFinish, error) {
	c.runtime.SequenceBase = e.Catalog.State
	if c.scope.Owner.SequenceCatalog != nil {
		c.runtime.SequenceBase = c.scope.Owner.SequenceCatalog
	}
	c.runtime.SequenceOwn = c.scope.PendingCatalog()
	return captureFallThrough, nil
}
