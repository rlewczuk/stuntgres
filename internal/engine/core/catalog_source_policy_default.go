package core

import (
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/stored"
)

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureForeignObjectsLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	auth, err := e.AuthorizationLocked(c.scope.Op)
	if err != nil {
		e.Mu.Unlock()
		return nil, true, err
	}
	c.runtime.Auth = auth
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	return nil, false, nil
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Terminal done=true paths consume Engine.mu; done=false leaves it held.
func (e *Engine) captureDefaultLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	switch c.oid {
	case pgcatalog.DescriptionOID, pgcatalog.ExtensionOID, ids.ParameterClassID:
		src, done, err = e.captureCommentCatalogLocked(c)
	case pgcatalog.LargeObjectOID:
		src, done, err = e.captureLargeObjectLocked(c)
	default:
		src, done, err = e.capturePrivateCatalogLocked(c)
	}
	if done {
		return src, true, err
	}
	if c.oid == ids.ParameterClassID {
		c.in.Roles = c.scope.Inquiry.commentRoles
	} else {
		c.sharedRoles = c.scope.Inquiry.deparseAuth.RoleRecord
		c.in.Roles = e.RoleStore.Read(&e.Catalog.Owner, c.in.Catalog, c.sharedRoles)
	}
	if c.oid == pgcatalog.IndexesOID {
		auth, err := e.AuthorizationLocked(c.scope.Op)
		if err != nil {
			e.Mu.Unlock()
			return nil, true, err
		}
		auth.Catalog = c.in.Catalog
		auth.Recapture(auth.Catalog)
		c.runtime.Auth, c.in.Roles = auth, auth.Roles
	}
	if c.oid == pgcatalog.MatviewsOID || c.oid == pgcatalog.ViewsOID || c.oid == pgcatalog.RulesOID {
		c.runtime.Presentation = stored.Presentation{Deparse: true, Path: c.scope.Inquiry.DeparsePath, Output: c.scope.Output, NonstandardStrings: c.scope.Op.NonstandardStrings}
		c.runtime.Temporary = CatalogSourceTemporaryOwner(c.scope.Inquiry.deparseAuth)
	}
	return nil, false, nil
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Always returns done=false with Engine.mu held.
func (e *Engine) captureCommentCatalogLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	c.in.Catalog = c.scope.Inquiry.CommentCatalog
	return nil, false, nil
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Always returns done=false with Engine.mu held.
func (e *Engine) captureLargeObjectLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	// Page reads share the active LO query frontier. A fresh VOLATILE
	// body includes its argument effects; the outer inquiry stays frozen.
	c.in.Catalog = c.scope.largeObjectRead
	if c.in.Catalog.State() == nil {
		c.in.Catalog = c.scope.Inquiry.CommentCatalog
	}
	return nil, false, nil
}

// Consumes Engine.mu. These cases select capture policy, never producers: all
// eligible OIDs use the same immutable registry and common row wrapper.
// Always returns done=false with Engine.mu held.
func (e *Engine) capturePrivateCatalogLocked(c *catalogCapture) (src *exec.Source, done bool, err error) {
	c.in.Catalog = e.PrivateCatalogLocked(c.scope.PendingCatalog())
	return nil, false, nil
}
