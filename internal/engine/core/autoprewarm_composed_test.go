package core_test

import (
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
)

func newAutoprewarmOwnerEngine() *core.Engine {
	return engine.NewWithSettings(nil, "apw_owner", false)
}

func TestAutoprewarmCapture(t *testing.T) {
	core.RunAutoprewarmCapture(t, newAutoprewarmOwnerEngine)
}

func TestAutoprewarmInterval(t *testing.T) {
	core.RunAutoprewarmInterval(t, newAutoprewarmOwnerEngine)
}

func TestAutoprewarmOwnership(t *testing.T) {
	core.RunAutoprewarmOwnership(t, newAutoprewarmOwnerEngine, engine.Reset, engine.Restore)
}

func TestAutoprewarmCollection(t *testing.T) {
	core.RunAutoprewarmCollection(t, newAutoprewarmOwnerEngine)
}
