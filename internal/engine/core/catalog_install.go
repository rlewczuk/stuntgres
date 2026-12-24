package core

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/remote"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
)

// catalogInstall is the candidate catalog state for a publish. Everything
// in it was validated and built before the final lock window.
type catalogInstall struct {
	next      *catalog.State
	relations map[ids.ObjectAddress]*storage.Relation
	metadata  map[ids.ObjectAddress]*storage.RelationMetadata
	database  DatabasePublish
	noter     *lock.Outcome    // of the publishing transaction; nil for a replacement
	postgres  bool             // invalidate cached postgres_fdw connections
	locked    *session.Session // the session whose Mu the caller holds, or nil
}

// installCatalogLocked installs candidate rows, relation metadata and catalog
// roots at one publish boundary. Nothing here can fail.
// The caller holds Engine.Mu and installs its sequences, index roots, revision
// frontier and role record itself.
func (e *Engine) installCatalogLocked(in catalogInstall) []remote.PostgresCleanup {
	previous := e.Catalog.State
	if in.next.Epoch() != previous.Epoch() {
		e.rowRecords.clearLocked()
		e.Storage.ReplaceRelationsLocked(in.relations)
	} else {
		e.replaceRelationsLocked(in.relations, in.noter)
	}
	e.Storage.ReplaceRelationMetadataLocked(in.metadata)
	e.Catalog.PublishLocked(in.next)
	var cleanup []remote.PostgresCleanup
	if in.postgres {
		cleanup = e.invalidatePostgresLocked(e.Catalog.Read(in.next), false, in.locked)
	}
	e.reconcileLogicalBuffersSinceLocked(previous)
	in.database.InstallLocked(e)
	return cleanup
}
