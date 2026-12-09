package core

import (
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/stored"
)

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (c *catalogCapture) captureForeignObjectsLocked() (captureFinish, error) {
	auth, err := c.engine.AuthorizationLocked(c.scope.Op)
	if err != nil {
		return 0, err
	}
	c.runtime.Auth = auth
	c.in.Catalog, c.in.Roles = auth.Catalog, auth.Roles
	return captureFallThrough, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (c *catalogCapture) captureDefaultLocked() (captureFinish, error) {
	var finish captureFinish
	var err error
	switch c.oid {
	case pgcatalog.DescriptionOID, pgcatalog.ExtensionOID, ids.ParameterClassID:
		finish, err = c.captureCommentCatalogLocked()
	case pgcatalog.LargeObjectOID:
		finish, err = c.captureLargeObjectLocked()
	default:
		finish, err = c.capturePrivateCatalogLocked()
	}
	if err != nil || finish != captureFallThrough {
		return finish, err
	}
	if c.oid == ids.ParameterClassID {
		c.in.Roles = c.scope.Inquiry.commentRoles
	} else {
		c.sharedRoles = c.scope.Inquiry.deparseAuth.RoleRecord
		c.in.Roles = c.engine.RoleStore.Read(&c.engine.Catalog.Owner, c.in.Catalog, c.sharedRoles)
	}
	if c.oid == pgcatalog.IndexesOID {
		auth, err := c.engine.AuthorizationLocked(c.scope.Op)
		if err != nil {
			return 0, err
		}
		auth.Catalog = c.in.Catalog
		auth.Recapture(auth.Catalog)
		c.runtime.Auth, c.in.Roles = auth, auth.Roles
	}
	if c.oid == pgcatalog.MatviewsOID || c.oid == pgcatalog.ViewsOID || c.oid == pgcatalog.RulesOID {
		c.runtime.Presentation = stored.Presentation{
			Deparse:            true,
			Path:               c.scope.Inquiry.DeparsePath,
			Output:             c.scope.Output,
			NonstandardStrings: c.scope.Op.NonstandardStrings,
		}
		c.runtime.Temporary = CatalogSourceTemporaryOwner(c.scope.Inquiry.deparseAuth)
	}
	return captureFallThrough, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (c *catalogCapture) captureCommentCatalogLocked() (captureFinish, error) {
	c.in.Catalog = c.scope.Inquiry.CommentCatalog
	return captureFallThrough, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (c *catalogCapture) captureLargeObjectLocked() (captureFinish, error) {
	// Page reads share the active LO query frontier. A fresh VOLATILE
	// body includes its argument effects; the outer inquiry stays frozen.
	c.in.Catalog = c.scope.largeObjectRead
	if c.in.Catalog.State() == nil {
		c.in.Catalog = c.scope.Inquiry.CommentCatalog
	}
	return captureFallThrough, nil
}

// Engine.Mu is held on entry and every return, and is never released here.
// These cases select capture policy, never producers: all eligible OIDs use
// the same immutable registry and common row wrapper.
func (c *catalogCapture) capturePrivateCatalogLocked() (captureFinish, error) {
	c.privateCatalog = true
	c.in.Catalog = c.engine.PrivateCatalogLocked(c.scope.PendingCatalog())
	return captureFallThrough, nil
}
