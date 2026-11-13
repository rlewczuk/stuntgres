package core

import (
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/session"
)

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureShmemAllocationsLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	auth, err := e.AuthorizationLocked(c.scope.Op)
	if err != nil {
		e.Mu.Unlock()
		return nil, true, err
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
		e.Mu.Unlock()
		return nil, true, err
	}
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	if c.oid == pgcatalog.BackendMemoryContextsOID {
		c.in.Runtime = newCatalogRuntime(c.runtime)
		e.Mu.Unlock()
		// Operation validation may take Session.Mu. Admission to the view
		// and backing routine is complete; never nest it under Engine.Mu.
		if err := session.ValidateOperation(DomainOf(e), c.scope.Op); err != nil {
			return nil, true, err
		}
		c.in.BackendMemory, err = captureBackendMemory(c.in.Context, c.scope.Op.Session)
		if err != nil {
			return nil, true, err
		}
		src, err = catalogrt.CaptureRows(c.in, c.produce)
		return src, true, err
	}
	if c.oid == pgcatalog.IdentFileMappingsOID {
		c.in.IdentFile = e.IdentFile
		c.unlockBefore = true
	}
	if c.oid == pgcatalog.HBAFileRulesOID {
		c.in.HBARules = e.HBARules.Capture()
		c.unlockBefore = true
	}
	return nil, false, nil
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureCursorsLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	c.runtime.Cursors = PayloadOf(c.scope.Op.Session).Cursors
	c.unlockBefore = true
	return nil, false, nil
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) capturePreparedStatementsLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	c.runtime.PreparedStatements = PayloadOf(c.scope.Op.Session).PreparedSQL
	c.unlockBefore = true
	return nil, false, nil
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureAvailableExtensionsLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	c.in.Catalog = c.scope.Inquiry.CommentCatalog
	c.unlockBefore = true
	return nil, false, nil
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureTimezoneNamesLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	c.runtime.Input = c.scope.Input
	c.unlockBefore = true
	return nil, false, nil
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureRolesLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	c.in.Catalog, c.in.Roles = c.scope.Inquiry.CommentCatalog, c.scope.Inquiry.commentRoles
	c.in.RoleSettings = catalogRoleSettings{settings: c.scope.Inquiry.deparseAuth.RoleRecord.Settings}
	c.unlockBefore = true
	return nil, false, nil
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureDBRoleSettingLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	c.in.Catalog, c.in.Roles = c.scope.Inquiry.CommentCatalog, c.scope.Inquiry.commentRoles
	c.in.RoleSettings = catalogRoleSettings{settings: c.scope.Inquiry.deparseAuth.RoleRecord.Settings}
	c.unlockBefore = true
	return nil, false, nil
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureShdescriptionLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	c.in.Roles = c.scope.Inquiry.commentRoles
	return nil, false, nil
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureSequenceLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	c.runtime.SequenceBase = e.Catalog.State
	if c.scope.Owner.SequenceCatalog != nil {
		c.runtime.SequenceBase = c.scope.Owner.SequenceCatalog
	}
	c.runtime.SequenceOwn = c.scope.PendingCatalog()
	return nil, false, nil
}
