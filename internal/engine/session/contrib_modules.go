package session

import "stuntgres/internal/engine/settings"

type contribModule uint8

const (
	moduleIsn contribModule = iota
	moduleOverexplain
	modulePgTrgm
	moduleAutoExplain
	modulePgcrypto
	contribModuleCount
)

type contribModuleSpec struct {
	trackParent   bool
	definitions   []settings.Definition
	prefix        string
	override      func(s *SettingsStore, name string, v *settingOverride)
	beforeRestore func(s *SettingsStore, name string, v *settingOverride)
	afterRestore  func(s *SettingsStore, name string, v settingOverride)
	reset         func(s *SettingsStore)
	captureMark   func(s *SettingsStore, m *SettingsMark)
	restoreMark   func(s *SettingsStore, m SettingsMark)
}

var contribModules = [contribModuleCount]contribModuleSpec{
	moduleIsn: {
		beforeRestore: isnBeforeRestore,
	},
	moduleOverexplain: {},
	modulePgTrgm: {
		trackParent: true,
		definitions: settings.PgTrgmDefinitions(),
		prefix:      "pg_trgm.",
	},
	moduleAutoExplain: {
		trackParent:  true,
		definitions:  settings.AutoExplainDefinitions(),
		prefix:       "auto_explain.",
		override:     autoExplainOverride,
		afterRestore: autoExplainAfterRestore,
		reset:        autoExplainReset,
		captureMark:  autoExplainCaptureMark,
		restoreMark:  autoExplainRestoreMark,
	},
	modulePgcrypto: {
		override:     pgcryptoOverride,
		afterRestore: pgcryptoAfterRestore,
		reset:        pgcryptoReset,
		captureMark:  pgcryptoCaptureMark,
		restoreMark:  pgcryptoRestoreMark,
	},
}

func (s *SettingsStore) moduleAuthority(id contribModule) *SettingsStore {
	if owner := s.modules[id].owner; owner != nil {
		return owner
	}
	return s
}

func (s *SettingsStore) moduleLoaded(id contribModule) bool {
	return s.moduleAuthority(id).modules[id].loaded.Load()
}
