package core

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/pgcatalog"
)

// EngineCapturePGPredicateLocksLocked calls x.capturePGPredicateLocksLocked.
func EngineCapturePGPredicateLocksLocked(x *Engine) ([]lock.Record, error) {
	return x.capturePGPredicateLocksLocked()
}

// EngineOpenCatalogSourceAndUnlock calls x.openCatalogSourceAndUnlock.
func EngineOpenCatalogSourceAndUnlock(x *Engine, scope *StatementScope, ref ids.ObjectRef, source *catalog.Relation, outputUses []int) (*exec.Source, error) {
	return x.openCatalogSourceAndUnlock(scope, ref, source, pgcatalog.Keep{}, outputUses, false, nil)
}
