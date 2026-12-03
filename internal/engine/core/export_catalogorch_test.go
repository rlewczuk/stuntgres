package core

import (
	"context"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
)

// CatalogRoleReadFence names catalogRoleReadFence.
type CatalogRoleReadFence = catalogRoleReadFence

// FenceCatalogRoleRead is fenceCatalogRoleRead.
const FenceCatalogRoleRead = fenceCatalogRoleRead

// SetStageInitialTables sets x.Initial.tables.
func SetStageInitialTables(x *CatalogStage, v map[ids.ObjectAddress]*storage.Relation) {
	x.Initial.tables = v
}

// SetStageTerminalCleanup sets x.Drop.terminalCleanup.
func SetStageTerminalCleanup(x *CatalogStage, v bool) { x.Drop.terminalCleanup = v }

// EngineCatalogAuthorityPreflightLocked calls x.catalogAuthorityPreflightLocked.
func EngineCatalogAuthorityPreflightLocked(x *Engine, a *session.CatalogAuthority, c *session.Journal) error {
	return x.catalogAuthorityPreflightLocked(a, c)
}

// EngineInstallForeignCatalogLocked calls x.installForeignCatalogLocked.
func EngineInstallForeignCatalogLocked(x *Engine, ctx context.Context, next *catalog.State, relations map[ids.ObjectAddress]*storage.Relation, sequences map[ids.ObjectAddress]*storage.SequenceGenerator, nextRevision ids.DefinitionRevision, prepared index.RemintedIndexStorage, oids catalog.OIDReservation) error {
	return x.installForeignCatalogLocked(ctx, installForeignCatalogLockedInput{
		Next:                next,
		Relations:           relations,
		Sequences:           sequences,
		NextRevision:        nextRevision,
		Prepared:            prepared,
		Oids:                oids,
		ExtendedStatistics:  nil,
		AttributeStatistics: nil,
		RelationStatistics:  nil,
		OriginPredecessor:   x.originProgressPredecessorLocked(),
		OriginProgress:      nil,
		ControlAuthority:    nil,
	})
}

// EnginePrepareCatalogOverlayIndexes calls x.prepareCatalogOverlayIndexes.
func EnginePrepareCatalogOverlayIndexes(x *Engine, scope *StatementScope, stage *CatalogStage, c *session.Journal) error {
	return x.prepareCatalogOverlayIndexes(scope, stage, c)
}

// CatalogRoleReadFenceRoles returns x.roles.
func CatalogRoleReadFenceRoles(x *catalogRoleReadFence) *access.RoleRecord { return x.roles }

// StageInitialTables returns x.Initial.tables.
func StageInitialTables(x *CatalogStage) map[ids.ObjectAddress]*storage.Relation {
	return x.Initial.tables
}

// ValidatePublishedCatalog runs the pre-publication checks of next, the stage
// s applied to current.
func ValidatePublishedCatalog(e *Engine, current, next *catalog.State, s *CatalogStage) error {
	return validatePublishedCatalog(e.Catalog.Read(next), current, next, s)
}
