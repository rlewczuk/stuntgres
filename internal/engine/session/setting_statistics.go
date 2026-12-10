package session

import "stuntgres/internal/engine/settings"

// checkStatistics is a bool check hook, not a global state invariant. Only
// explicit assignments run it; cached resets and journal restoration bypass it.
// Caller owns Settings.Mu. Effective peers include captured provider defaults.
func (s *SettingsStore) checkStatistics(name string, value *settings.Value) error {
	return settings.CheckStatistics(name, value, s.TypedValue)
}
