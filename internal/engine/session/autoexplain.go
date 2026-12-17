package session

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/sqlstate"
)

// moduleAutoExplainMark is a savepoint's auto_explain original-setter map; the
// module's base mark lives in SettingsMark.modules[moduleAutoExplain].
type moduleAutoExplainMark struct {
	setters map[string]autoExplainSetter
}

func (m *moduleAutoExplainMark) capture(s *SettingsStore) {
	m.setters = s.autoExplain.setters
}

func (m moduleAutoExplainMark) restore(s *SettingsStore) {
	s.autoExplain.setters = m.setters
}

func (m moduleAutoExplainMark) clone() moduleAutoExplainMark {
	return moduleAutoExplainMark{setters: maps.Clone(m.setters)}
}

func autoExplainCaptureMark(s *SettingsStore, m *SettingsMark) {
	m.autoExplain.capture(s)
}

func autoExplainRestoreMark(s *SettingsStore, m SettingsMark) {
	m.autoExplain.restore(s)
}

func (s *SettingsStore) AutoExplainLoaded() bool {
	return !s.Ended && s.moduleLoaded(moduleAutoExplain)
}
func autoExplainDefinition(name string) (settings.Definition, bool) {
	if !strings.HasPrefix(name, "auto_explain.") {
		return settings.Definition{}, false
	}
	for _, d := range settings.AutoExplainDefinitions() {
		if d.Name == name {
			return d, true
		}
	}
	return settings.Definition{}, false
}
func (m *autoExplainModuleState) install(s *SettingsStore, candidate *SettingsStore) {
	s.Defaults, s.DefaultTyped = candidate.Defaults, candidate.DefaultTyped
	s.DefaultSources, s.ProviderDefaults = candidate.DefaultSources, candidate.ProviderDefaults
	s.Values, s.Typed, s.Actions = candidate.Values, candidate.Typed, candidate.Actions
	s.Placeholders, m.setters = candidate.Placeholders, candidate.autoExplain.setters
	s.defaultsShared, s.modules[moduleAutoExplain].promoted = false, true
}

func (m *autoExplainModuleState) override(name string, v *settingOverride) {
	if setter, ok := m.setters[name]; ok {
		v.Setter, v.Assignment, v.SuperuserContext = setter.principal, setter.assignment, setter.superuser
	}
}

func (m *autoExplainModuleState) afterRestore(promoted bool, name string, v settingOverride) {
	if _, selected := autoExplainDefinition(name); selected {
		if !v.Present || promoted {
			delete(m.setters, name)
		} else {
			if m.setters == nil {
				m.setters = make(map[string]autoExplainSetter)
			}
			m.setters[name] = autoExplainSetter{v.Setter, v.Assignment, v.SuperuserContext}
		}
	}
}

func (m *autoExplainModuleState) reset() {
	m.setters = nil
	m.replay.mu.Lock()
	m.replay.setters, m.replay.permissions = nil, nil
	m.replay.mu.Unlock()
}

func autoExplainOverride(s *SettingsStore, name string, v *settingOverride) {
	s.autoExplain.override(name, v)
}

func autoExplainAfterRestore(s *SettingsStore, name string, v settingOverride) {
	s.autoExplain.afterRestore(s.modules[moduleAutoExplain].promoted, name, v)
}

func autoExplainReset(s *SettingsStore) {
	s.autoExplain.reset()
}

func (s *SettingsStore) reconcileAutoExplainLocked() {
	if s.modules[moduleAutoExplain].promoted || !s.AutoExplainLoaded() {
		return
	}
	s.autoExplain.install(s, prepareAutoExplain(s, nil))
}

// ActivateAutoExplainLocked requires Transaction -> Engine -> physical settings
// -> effective settings -> Session locks. allow is an internal pure query over
// one captured role/catalog root, never an application callback. Old marks are
// replaced by owned promoted images; their retained originals stay untouched.
func (s *SettingsStore) ActivateAutoExplainLocked(
	op *Operation,
	registry settings.Registry,
	allow func(string, authorization.PrincipalRef) (bool, error),
) ([]*sqlstate.Error, error) {
	if s.Ended {
		return nil, errors.New("stuntgres: settings attachment ended")
	}
	owner := s.moduleAuthority(moduleAutoExplain)
	if owner.modules[moduleAutoExplain].loaded.Load() {
		s.reconcileAutoExplainLocked()
		return nil, nil
	}
	for _, d := range settings.AutoExplainDefinitions() {
		if _, exists := registry.Definitions()[d.Name]; exists {
			return nil, sqlstate.New("XX000", fmt.Sprintf(`attempt to redefine parameter "%s"`, d.Name))
		}
	}
	m := &owner.autoExplain.replay
	m.mu.Lock()
	defer m.mu.Unlock()
	permissions := make(map[autoExplainSetterKey]bool, len(m.setters))
	for key := range m.setters {
		allowed, err := allow(key.name, key.principal)
		if err != nil {
			return nil, err
		}
		permissions[key] = allowed
	}
	for _, d := range settings.AutoExplainDefinitions() {
		setter := owner.clientPlaceholders.setterOf(d.Name)
		key := autoExplainSetterKey{d.Name, setter}
		if _, checked := permissions[key]; setter != (authorization.PrincipalRef{}) && !checked {
			allowed, err := allow(d.Name, setter)
			if err != nil {
				return nil, err
			}
			permissions[key] = allowed
		}
	}
	if op != nil {
		if err := op.Context().Err(); err != nil {
			return nil, err
		}
	}
	// All remaining transformations are pure/infallible. Publishing immutable
	// replay authority first permits ordinary lazy reconciliation of old marks.
	m.permissions, m.setters = permissions, nil
	owner.modules[moduleAutoExplain].loaded.Store(true)
	type loadWarning struct {
		name       string
		diagnostic sqlstate.Error
	}
	var pending []loadWarning
	seen := make(map[pgcryptoReplayKey]bool)
	emit := func(d sqlstate.Error, key pgcryptoReplayKey) {
		if seen[key] {
			return
		}
		seen[key] = true
		d.Severity, d.SeverityUnlocalized = "WARNING", "WARNING"
		pending = append(pending, loadWarning{key.name, d})
	}
	if op != nil {
		marks := slices.Clone(op.Session.Transactions.Savepoints)
		for i := range marks {
			marks[i].Settings = marks[i].Settings.promoteAutoExplain(emit)
			if original := marks[i].Invocation; original != nil {
				next := *original
				next.image = cloneInvocationSettingsLocked(original.image)
				// Clone's lazy promotion is silent; replay original once with
				// shared assignment identities to preserve warning multiplicity.
				if !original.image.modules[moduleAutoExplain].promoted {
					next.image.autoExplain.install(next.image, prepareAutoExplain(original.image, emit))
				}
				marks[i].Invocation = &next
			}
		}
		op.Session.Transactions.Savepoints = marks
	}
	for parent := s.modules[moduleAutoExplain].parent; parent != nil && parent != owner; parent = parent.modules[moduleAutoExplain].parent {
		if !parent.modules[moduleAutoExplain].promoted {
			parent.autoExplain.install(parent, prepareAutoExplain(parent, emit))
		}
	}
	if owner != s && !owner.modules[moduleAutoExplain].promoted {
		owner.autoExplain.install(owner, prepareAutoExplain(owner, emit))
	}
	s.autoExplain.install(s, prepareAutoExplain(s, emit))
	// Definitions are installed in release order, before prefix reservation.
	// Active image traversal must not reorder their original-assignment warnings.
	slices.SortStableFunc(pending, func(a, b loadWarning) int {
		difference := autoExplainLoadRank(a.name) - autoExplainLoadRank(b.name)
		if difference != 0 {
			return difference
		}
		if autoExplainLoadRank(a.name) == 12 {
			return strings.Compare(a.name, b.name)
		}
		return 0
	})
	var warnings []*sqlstate.Error
	if len(pending) != 0 {
		warnings = make([]*sqlstate.Error, len(pending))
		for i := range pending {
			warnings[i] = &pending[i].diagnostic
		}
	}
	return warnings, nil
}

func (m SettingsMark) promoteAutoExplain(emit autoExplainWarning) SettingsMark {
	module := m.modules[moduleAutoExplain]
	if module.owner == nil || module.promoted || !module.owner.modules[moduleAutoExplain].loaded.Load() {
		return m
	}
	source := &SettingsStore{
		Defaults:           module.defaults,
		Values:             m.Values,
		Typed:              m.Typed,
		Actions:            m.Actions,
		Placeholders:       module.placeholders,
		autoExplain:        autoExplainModuleState{setters: m.autoExplain.setters},
		clientPlaceholders: m.clientPlaceholders,
		NestLevel:          m.NestLevel,
	}
	source.modules[moduleAutoExplain].owner = module.owner
	candidate := prepareAutoExplain(source, emit)
	m.Values, m.Typed, m.Actions = candidate.Values, candidate.Typed, candidate.Actions
	m.autoExplain.setters = nil
	m.modules[moduleAutoExplain].promoted = true
	return m
}

func (m SettingsMark) cloneAutoExplainMark() SettingsMark {
	m = m.promoteAutoExplain(nil)
	m.autoExplain = m.autoExplain.clone()
	return m
}

func autoExplainLoadRank(name string) int {
	switch name {
	case "auto_explain.log_min_duration":
		return 0
	case "auto_explain.log_parameter_max_length":
		return 1
	case "auto_explain.log_analyze":
		return 2
	case "auto_explain.log_verbose":
		return 3
	case "auto_explain.log_buffers":
		return 4
	case "auto_explain.log_wal":
		return 5
	case "auto_explain.log_triggers":
		return 6
	case "auto_explain.log_format":
		return 7
	case "auto_explain.log_level":
		return 8
	case "auto_explain.log_nested_statements":
		return 9
	case "auto_explain.log_timing":
		return 10
	case "auto_explain.sample_rate":
		return 11
	}
	return 12
}
