package fdw

import (
	"stuntgres/internal/engine/ddl"
	"stuntgres/internal/engine/table"
)

// Host is what SQL/MED staging needs from the engine for one statement:
// the table host (and through it the shared DDL host and the stage's observed
// dependencies), so CREATE FOREIGN TABLE stages through
// table.StageCreateTable, plus object removal and utility relation
// resolution. Like ddl.Host, every method runs with Engine.mu held, never
// waits and never runs a provider callback.
type Host interface {
	table.Host
	ddl.RelationResolver
	ddl.DropRootSelector
}
