package session

import (
	"context"
	"errors"
)

// OverexplainLoaded reads original physical authority, not a journaled image.
func (s *SettingsStore) OverexplainLoaded() bool {
	return s.moduleLoaded(moduleOverexplain)
}

// LoadOverexplain is entered only after fresh LOAD authorization. The physical
// mutex serializes activation against terminal cleanup; no setting is installed.
func (s *SettingsStore) LoadOverexplain(ctx context.Context) error {
	owner := s.moduleAuthority(moduleOverexplain)
	owner.Mu.Lock()
	defer owner.Mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if owner.Ended {
		return errors.New("stuntgres: session has ended")
	}
	owner.modules[moduleOverexplain].loaded.Store(true)
	return nil
}
