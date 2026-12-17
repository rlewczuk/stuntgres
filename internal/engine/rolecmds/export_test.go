package rolecmds

import "stuntgres/internal/engine/core"

// Exported names of rolecmds internals for the external tests in this
// directory.

var (
	DefaultACLChangeLocked       = defaultACLChangeLocked
	NewDatabaseRuntime           = core.NewDatabaseRuntime
	PublishDatabaseTargetLocked  = publishDatabaseTargetLocked
	PublishDroppedRolesLocked    = publishDroppedRolesLocked
	SwitchSessionRoleLocked      = switchSessionRoleLocked
	TouchOperationIdentityLocked = touchOperationIdentityLocked
)
