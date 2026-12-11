package core

import (
	"fmt"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/stored"
)

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (c *catalogCapture) captureShdependLocked() (captureFinish, error) {
	c.in.Catalog, c.in.Roles = c.scope.Inquiry.CommentCatalog, c.scope.Inquiry.deparseAuth.Roles
	databases := c.scope.Inquiry.sharedDependencyDatabases
	if databases == nil {
		databases = c.scope.Inquiry.sharedDependencySingle[:]
	}
	c.sharedDatabases = databases
	return captureSharedDependencies, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (c *catalogCapture) capturePolicyDefinitionsLocked() (captureFinish, error) {
	// Pair definition and principal roots with the statement's admitted
	// inquiry authority, including transaction-private definitions.
	c.in.Catalog, c.in.Roles = c.scope.Inquiry.CommentCatalog, c.scope.Inquiry.deparseAuth.Roles
	c.runtime.Auth = c.scope.Inquiry.deparseAuth
	if c.oid == pgcatalog.SeclabelsOID {
		c.in.TypeNamePath = c.scope.Inquiry.DeparsePath
	}
	c.unlockBefore = true
	return captureFallThrough, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (c *catalogCapture) capturePoliciesLocked() (captureFinish, error) {
	c.in.Catalog, c.in.Roles = c.scope.Inquiry.CommentCatalog, c.scope.Inquiry.deparseAuth.Roles
	c.runtime.Auth = c.scope.Inquiry.deparseAuth
	c.runtime.Presentation = stored.Presentation{
		Deparse:            true,
		Path:               c.scope.Inquiry.DeparsePath,
		Output:             c.scope.Output,
		NonstandardStrings: c.scope.Op.NonstandardStrings,
	}
	c.unlockBefore = true
	return captureFallThrough, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (c *catalogCapture) captureInfoReferentialConstraintsLocked() (captureFinish, error) {
	c.in.Catalog, c.in.Roles = c.scope.Inquiry.CommentCatalog, c.scope.Inquiry.deparseAuth.Roles
	c.runtime.Auth, c.runtime.Database = c.scope.Inquiry.deparseAuth, c.scope.Op.Session.DatabaseName
	c.unlockBefore = true
	return captureFallThrough, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (c *catalogCapture) captureInfoTriggersLocked() (captureFinish, error) {
	c.in.Catalog, c.in.Roles = c.scope.Inquiry.CommentCatalog, c.scope.Inquiry.deparseAuth.Roles
	c.runtime.Auth, c.runtime.Database = c.scope.Inquiry.deparseAuth, c.scope.Op.Session.DatabaseName
	c.runtime.Temporary = CatalogSourceTemporaryOwner(c.scope.Inquiry.deparseAuth)
	c.runtime.Presentation = stored.Presentation{
		Deparse:            true,
		Path:               c.scope.Inquiry.DeparsePath,
		Output:             c.scope.Output,
		NonstandardStrings: c.scope.Op.NonstandardStrings,
	}
	c.unlockBefore = true
	return captureFallThrough, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (c *catalogCapture) captureInfoTransformsLocked() (captureFinish, error) {
	c.in.Catalog, c.in.Roles = c.scope.Inquiry.CommentCatalog, c.scope.Inquiry.deparseAuth.Roles
	c.runtime.Auth, c.runtime.Database = c.scope.Inquiry.deparseAuth, c.scope.Op.Session.DatabaseName
	c.runtime.Temporary = CatalogSourceTemporaryOwner(c.scope.Inquiry.deparseAuth)
	c.unlockBefore = true
	return captureFallThrough, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (c *catalogCapture) captureInfoForeignObjectsLocked() (captureFinish, error) {
	c.in.Catalog, c.in.Roles = c.scope.Inquiry.CommentCatalog, c.scope.Inquiry.deparseAuth.Roles
	c.runtime.Auth, c.runtime.Database = c.scope.Inquiry.deparseAuth, c.scope.Op.Session.DatabaseName
	c.runtime.Temporary = CatalogSourceTemporaryOwner(c.scope.Inquiry.deparseAuth)
	return captureFallThrough, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (c *catalogCapture) captureInformationSchemaLocked() (captureFinish, error) {
	c.in.Catalog, c.in.Roles = c.scope.Inquiry.CommentCatalog, c.scope.Inquiry.deparseAuth.Roles
	if c.oid == pgcatalog.InfoColumnUdtUsageOID ||
		c.oid == pgcatalog.InfoTriggeredUpdateColumnsOID ||
		c.oid == pgcatalog.InfoRoutineColumnUsageOID ||
		c.oid == pgcatalog.InfoAttributesOID ||
		c.oid == pgcatalog.InfoElementTypesOID ||
		c.oid == pgcatalog.InfoInformationSchemaCatalogNameOID ||
		c.oid == pgcatalog.InfoRoutineTableUsageOID ||
		c.oid == pgcatalog.InfoViewRoutineUsageOID {
		// Relation opening initially resolves the live descriptor. This
		// inquiry's source and column generation belong to its captured root.
		var exists bool
		c.in.Source, exists = c.in.Catalog.Relation(c.in.Ref.Address)
		if !exists {
			return 0, fmt.Errorf("stuntgres: missing captured %s source", c.source.Name())
		}
	}
	c.runtime.Auth = c.scope.Inquiry.deparseAuth
	if c.oid == pgcatalog.InfoColumnUdtUsageOID ||
		c.oid == pgcatalog.InfoTriggeredUpdateColumnsOID ||
		c.oid == pgcatalog.InfoRoutineColumnUsageOID ||
		c.oid == pgcatalog.InfoAttributesOID ||
		c.oid == pgcatalog.InfoElementTypesOID ||
		c.oid == pgcatalog.InfoDomainUdtUsageOID ||
		c.oid == pgcatalog.InfoInformationSchemaCatalogNameOID ||
		c.oid == pgcatalog.InfoViewRoutineUsageOID {
		c.runtime.Database = c.scope.Inquiry.databaseName
	} else {
		c.runtime.Database = c.scope.Op.Session.DatabaseName
	}
	c.runtime.Temporary = CatalogSourceTemporaryOwner(c.scope.Inquiry.deparseAuth)
	if c.oid == pgcatalog.InfoTriggeredUpdateColumnsOID || c.oid == pgcatalog.InfoRoutineColumnUsageOID {
		c.unlockBefore = true
	}
	if c.oid == pgcatalog.InfoAttributesOID ||
		c.oid == pgcatalog.InfoColumnsOID ||
		c.oid == pgcatalog.InfoViewsOID ||
		c.oid == pgcatalog.InfoParametersOID ||
		c.oid == pgcatalog.InfoCheckConstraintsOID {
		c.runtime.Presentation = stored.Presentation{
			Deparse:            true,
			Path:               c.scope.Inquiry.DeparsePath,
			Output:             c.scope.Output,
			NonstandardStrings: c.scope.Op.NonstandardStrings,
		}
	}
	if c.oid == pgcatalog.InfoElementTypesOID || c.oid == pgcatalog.InfoDomainsOID || c.oid == pgcatalog.InfoRoutinesOID || c.oid == pgcatalog.InfoParametersOID {
		c.in.TypeNamePath = c.scope.Inquiry.DeparsePath
	}
	return captureFallThrough, nil
}
