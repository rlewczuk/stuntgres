package session

import (
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/settings"
)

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
	override      func(s *SettingsStore, name string, v *settingOverride)
	beforeRestore func(s *SettingsStore, name string, v *settingOverride)
	afterRestore  func(s *SettingsStore, name string, v settingOverride)
	reset         func(s *SettingsStore)
}

var contribModules = [contribModuleCount]contribModuleSpec{
	moduleIsn: {
		beforeRestore: isnBeforeRestore,
	},
	moduleOverexplain: {},
	modulePgTrgm: {
		trackParent: true,
	},
	moduleAutoExplain: {
		trackParent:  true,
		override:     autoExplainOverride,
		afterRestore: autoExplainAfterRestore,
		reset:        autoExplainReset,
	},
	modulePgcrypto: {
		override:     pgcryptoOverride,
		afterRestore: pgcryptoAfterRestore,
		reset:        pgcryptoReset,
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

func isnBeforeRestore(s *SettingsStore, name string, v *settingOverride) {
	if name == "isn.weak" && s.IsnLoaded() && v.Present {
		parsed, err := IsnDefinition().Parse(v.Text)
		if err != nil {
			*v = settingOverride{}
		} else {
			v.Typed, v.Text = parsed, IsnDefinition().Format(parsed)
		}
	}
}

func autoExplainOverride(s *SettingsStore, name string, v *settingOverride) {
	if setter, ok := s.autoExplainSetters[name]; ok {
		v.Setter, v.Assignment, v.SuperuserContext = setter.principal, setter.assignment, setter.superuser
	}
}

func autoExplainAfterRestore(s *SettingsStore, name string, v settingOverride) {
	if _, selected := autoExplainDefinition(name); selected {
		if !v.Present || s.modules[moduleAutoExplain].promoted {
			delete(s.autoExplainSetters, name)
		} else {
			if s.autoExplainSetters == nil {
				s.autoExplainSetters = make(map[string]autoExplainSetter)
			}
			s.autoExplainSetters[name] = autoExplainSetter{v.Setter, v.Assignment, v.SuperuserContext}
		}
	}
}

func autoExplainReset(s *SettingsStore) {
	s.autoExplainSetters = nil
	s.autoExplainReplay.mu.Lock()
	s.autoExplainReplay.setters, s.autoExplainReplay.permissions = nil, nil
	s.autoExplainReplay.mu.Unlock()
}

func pgcryptoOverride(s *SettingsStore, name string, v *settingOverride) {
	if name == settings.PgcryptoBuiltinCrypto {
		v.Setter, v.Assignment = s.pgcryptoSetter, s.pgcryptoAssignment
	}
}

func pgcryptoAfterRestore(s *SettingsStore, name string, v settingOverride) {
	if name == settings.PgcryptoBuiltinCrypto {
		s.pgcryptoSetter, s.pgcryptoAssignment = v.Setter, v.Assignment
		if !v.Present {
			s.pgcryptoSetter, s.pgcryptoAssignment = authorization.PrincipalRef{}, 0
		}
	}
}

func pgcryptoReset(s *SettingsStore) {
	s.pgcryptoSetter = authorization.PrincipalRef{}
	s.pgcryptoAssignment = 0
	s.pgcryptoReplay.mu.Lock()
	s.pgcryptoReplay.setters, s.pgcryptoReplay.permissions = nil, nil
	s.pgcryptoReplay.registeredPrefix = nil
	s.pgcryptoReplay.definition = settings.Definition{}
	s.pgcryptoReplay.assignment = 0
	s.modules[modulePgcrypto].loaded.Store(false)
	s.pgcryptoReplay.mu.Unlock()
}
