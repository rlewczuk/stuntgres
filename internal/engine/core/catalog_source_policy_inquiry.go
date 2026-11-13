package core

import (
	"fmt"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/stored"
)

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureShdependLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	c.in.Catalog, c.in.Roles = c.scope.Inquiry.CommentCatalog, c.scope.Inquiry.deparseAuth.Roles
	databases := c.scope.Inquiry.sharedDependencyDatabases
	if databases == nil {
		databases = c.scope.Inquiry.sharedDependencySingle[:]
	}
	e.Mu.Unlock()
	c.in.SharedDependencies, err = catalogrt.ClassifySharedDependencies(c.in.Context, c.in.Catalog, c.in.Roles, databases)
	if err != nil {
		return nil, true, err
	}
	src, err = catalogrt.CaptureRows(c.in, c.produce)
	return src, true, err
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) capturePolicyDefinitionsLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	// Pair definition and principal roots with the statement's admitted
	// inquiry authority, including transaction-private definitions.
	c.in.Catalog, c.in.Roles = c.scope.Inquiry.CommentCatalog, c.scope.Inquiry.deparseAuth.Roles
	c.runtime.Auth = c.scope.Inquiry.deparseAuth
	if c.oid == pgcatalog.SeclabelsOID {
		c.in.TypeNamePath = c.scope.Inquiry.DeparsePath
	}
	c.unlockBefore = true
	return nil, false, nil
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) capturePoliciesLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	c.in.Catalog, c.in.Roles = c.scope.Inquiry.CommentCatalog, c.scope.Inquiry.deparseAuth.Roles
	c.runtime.Auth = c.scope.Inquiry.deparseAuth
	c.runtime.Presentation = stored.Presentation{Deparse: true, Path: c.scope.Inquiry.DeparsePath, Output: c.scope.Output, NonstandardStrings: c.scope.Op.NonstandardStrings}
	c.unlockBefore = true
	return nil, false, nil
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureInfoReferentialConstraintsLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	c.in.Catalog, c.in.Roles = c.scope.Inquiry.CommentCatalog, c.scope.Inquiry.deparseAuth.Roles
	c.runtime.Auth, c.runtime.Database = c.scope.Inquiry.deparseAuth, c.scope.Op.Session.DatabaseName
	c.unlockBefore = true
	return nil, false, nil
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureInfoTriggersLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	c.in.Catalog, c.in.Roles = c.scope.Inquiry.CommentCatalog, c.scope.Inquiry.deparseAuth.Roles
	c.runtime.Auth, c.runtime.Database = c.scope.Inquiry.deparseAuth, c.scope.Op.Session.DatabaseName
	c.runtime.Temporary = CatalogSourceTemporaryOwner(c.scope.Inquiry.deparseAuth)
	c.runtime.Presentation = stored.Presentation{Deparse: true, Path: c.scope.Inquiry.DeparsePath, Output: c.scope.Output, NonstandardStrings: c.scope.Op.NonstandardStrings}
	c.unlockBefore = true
	return nil, false, nil
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureInfoTransformsLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	c.in.Catalog, c.in.Roles = c.scope.Inquiry.CommentCatalog, c.scope.Inquiry.deparseAuth.Roles
	c.runtime.Auth, c.runtime.Database = c.scope.Inquiry.deparseAuth, c.scope.Op.Session.DatabaseName
	c.runtime.Temporary = CatalogSourceTemporaryOwner(c.scope.Inquiry.deparseAuth)
	c.unlockBefore = true
	return nil, false, nil
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureInfoForeignObjectsLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	c.in.Catalog, c.in.Roles = c.scope.Inquiry.CommentCatalog, c.scope.Inquiry.deparseAuth.Roles
	c.runtime.Auth, c.runtime.Database = c.scope.Inquiry.deparseAuth, c.scope.Op.Session.DatabaseName
	c.runtime.Temporary = CatalogSourceTemporaryOwner(c.scope.Inquiry.deparseAuth)
	return nil, false, nil
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureInformationSchemaLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	c.in.Catalog, c.in.Roles = c.scope.Inquiry.CommentCatalog, c.scope.Inquiry.deparseAuth.Roles
	if c.oid == pgcatalog.InfoColumnUdtUsageOID || c.oid == pgcatalog.InfoAttributesOID || c.oid == pgcatalog.InfoElementTypesOID || c.oid == pgcatalog.InfoInformationSchemaCatalogNameOID || c.oid == pgcatalog.InfoViewRoutineUsageOID {
		// Relation opening initially resolves the live descriptor. This
		// inquiry's source and column generation belong to its captured root.
		var exists bool
		c.in.Source, exists = c.in.Catalog.Relation(c.in.Ref.Address)
		if !exists {
			e.Mu.Unlock()
			return nil, true, fmt.Errorf("stuntgres: missing captured %s source", c.source.Name())
		}
	}
	c.runtime.Auth = c.scope.Inquiry.deparseAuth
	if c.oid == pgcatalog.InfoColumnUdtUsageOID || c.oid == pgcatalog.InfoAttributesOID || c.oid == pgcatalog.InfoElementTypesOID || c.oid == pgcatalog.InfoDomainUdtUsageOID || c.oid == pgcatalog.InfoInformationSchemaCatalogNameOID || c.oid == pgcatalog.InfoViewRoutineUsageOID {
		c.runtime.Database = c.scope.Inquiry.databaseName
	} else {
		c.runtime.Database = c.scope.Op.Session.DatabaseName
	}
	c.runtime.Temporary = CatalogSourceTemporaryOwner(c.scope.Inquiry.deparseAuth)
	if c.oid == pgcatalog.InfoAttributesOID || c.oid == pgcatalog.InfoColumnsOID || c.oid == pgcatalog.InfoViewsOID || c.oid == pgcatalog.InfoParametersOID || c.oid == pgcatalog.InfoCheckConstraintsOID {
		c.runtime.Presentation = stored.Presentation{Deparse: true, Path: c.scope.Inquiry.DeparsePath, Output: c.scope.Output, NonstandardStrings: c.scope.Op.NonstandardStrings}
	}
	if c.oid == pgcatalog.InfoElementTypesOID || c.oid == pgcatalog.InfoDomainsOID || c.oid == pgcatalog.InfoRoutinesOID || c.oid == pgcatalog.InfoParametersOID {
		c.in.TypeNamePath = c.scope.Inquiry.DeparsePath
	}
	return nil, false, nil
}
