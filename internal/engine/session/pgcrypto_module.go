package session

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/sqlstate"
)

// The physical owner publishes this attachment once. Detached invocation and
// savepoint images share the attachment, never its transaction-local values.
// mu protects pre-load setter collection; the module state's loaded flag
// publishes immutable recipe and replay authority. No operation, catalog view,
// callback or provider is retained.
type pgcryptoReplay struct {
	mu               sync.Mutex
	definition       settings.Definition
	setters          map[authorization.PrincipalRef]struct{}
	permissions      map[authorization.PrincipalRef]bool
	registeredPrefix map[string]bool // Immutable genuine definitions, never placeholders.
	assignment       uint64
}

// pgcryptoModuleState owns one store's pgcrypto state: the local original
// setter/assignment and its (possibly shared) replay authority.
type pgcryptoModuleState struct {
	replay     pgcryptoReplay
	setter     authorization.PrincipalRef
	assignment uint64
}

func (m *pgcryptoModuleState) cloneInto(target *pgcryptoModuleState) {
	target.setter, target.assignment = m.setter, m.assignment
}

func (m *pgcryptoModuleState) headroom(physical *pgcryptoModuleState, loaded bool, name string, present bool) error {
	if name != settings.PgcryptoBuiltinCrypto || !present {
		return nil
	}
	if loaded {
		return nil
	}
	replay := &physical.replay
	replay.mu.Lock()
	defer replay.mu.Unlock()
	if replay.assignment == ^uint64(0) {
		return fmt.Errorf("stuntgres: pgcrypto setting assignment identity exhausted")
	}
	return nil
}

func (m *pgcryptoModuleState) captureSetter(physical *pgcryptoModuleState, loaded bool, name string, setter authorization.PrincipalRef, present bool) {
	if name != settings.PgcryptoBuiltinCrypto {
		return
	}
	if !present {
		m.setter, m.assignment = authorization.PrincipalRef{}, 0
		return
	}
	if loaded {
		m.setter, m.assignment = authorization.PrincipalRef{}, 0
		return
	}
	replay := &physical.replay
	replay.mu.Lock()
	replay.assignment++
	m.assignment = replay.assignment
	if replay.setters == nil {
		replay.setters = make(map[authorization.PrincipalRef]struct{})
	}
	replay.setters[setter] = struct{}{}
	replay.mu.Unlock()
	m.setter = setter
}

func (m *pgcryptoModuleState) override(name string, v *settingOverride) {
	if name == settings.PgcryptoBuiltinCrypto {
		v.Setter, v.Assignment = m.setter, m.assignment
	}
}

func (m *pgcryptoModuleState) afterRestore(name string, v settingOverride) {
	if name == settings.PgcryptoBuiltinCrypto {
		m.setter, m.assignment = v.Setter, v.Assignment
		if !v.Present {
			m.setter, m.assignment = authorization.PrincipalRef{}, 0
		}
	}
}

func (m *pgcryptoModuleState) reset(s *SettingsStore) {
	m.setter = authorization.PrincipalRef{}
	m.assignment = 0
	m.replay.mu.Lock()
	m.replay.setters, m.replay.permissions = nil, nil
	m.replay.registeredPrefix = nil
	m.replay.definition = settings.Definition{}
	m.replay.assignment = 0
	s.modules[modulePgcrypto].loaded.Store(false)
	m.replay.mu.Unlock()
}

func (m *pgcryptoModuleState) definition(loaded bool) (settings.Definition, bool) {
	if !loaded {
		return settings.Definition{}, false
	}
	return m.replay.definition, true
}

func pgcryptoOverride(s *SettingsStore, name string, v *settingOverride) {
	s.pgcrypto.override(name, v)
}

func pgcryptoAfterRestore(s *SettingsStore, name string, v settingOverride) {
	s.pgcrypto.afterRestore(name, v)
}

func pgcryptoReset(s *SettingsStore) {
	s.pgcrypto.reset(s)
}

// modulePgcryptoMark is a savepoint's pgcrypto original setter/assignment; the
// module's base mark lives in SettingsMark.modules[modulePgcrypto].
type modulePgcryptoMark struct {
	setter     authorization.PrincipalRef
	assignment uint64
}

func (m *modulePgcryptoMark) capture(s *SettingsStore) {
	m.setter, m.assignment = s.pgcrypto.setter, s.pgcrypto.assignment
}

func (m modulePgcryptoMark) restore(s *SettingsStore, promoted bool) {
	s.modules[modulePgcrypto].promoted = promoted
	s.pgcrypto.setter, s.pgcrypto.assignment = m.setter, m.assignment
}

func pgcryptoCaptureMark(s *SettingsStore, m *SettingsMark) {
	m.pgcrypto.capture(s)
}

func pgcryptoRestoreMark(s *SettingsStore, m SettingsMark) {
	m.pgcrypto.restore(s, m.modules[modulePgcrypto].promoted)
}

// PgcryptoInitialized is the runtime's cheap idempotence check. It exposes no
// descriptor, values, replay principals or live authority.
func (s *SettingsStore) PgcryptoInitialized() bool {
	return s.moduleLoaded(modulePgcrypto)
}

// PgcryptoAssignmentHeadroomLocked precedes successful setting publication.
// The physical Session lock serializes every effective invocation image.
func (s *SettingsStore) PgcryptoAssignmentHeadroomLocked(name string, present bool) error {
	physical := s.moduleAuthority(modulePgcrypto)
	return s.pgcrypto.headroom(&physical.pgcrypto, physical.modules[modulePgcrypto].loaded.Load(), name, present)
}

// CapturePgcryptoSetterLocked captures the actual successful original setter,
// not CREATE EXTENSION's later bootstrap member owner. Caller holds the setting
// and Session publication locks. This is inert for ordinary registry settings.
func (s *SettingsStore) CapturePgcryptoSetterLocked(name string, setter authorization.PrincipalRef, present bool) {
	physical := s.moduleAuthority(modulePgcrypto)
	s.pgcrypto.captureSetter(&physical.pgcrypto, physical.modules[modulePgcrypto].loaded.Load(), name, setter, present)
}

// InitializePgcrypto owns the one physical transition. The caller holds the
// transaction owner's Mu, then Engine.Mu; allow is an internal pure query over
// that captured catalog/role root. No user callback or notice handler is called
// here. Owned diagnostics return through the ordinary operation filter.
func (s *SettingsStore) InitializePgcrypto(
	op *Operation,
	domain *ids.Domain,
	registry settings.Registry,
	allow func(authorization.PrincipalRef) (bool, error),
	scriptContext string,
) ([]sqlstate.Error, error) {
	effective := op.EffectiveSettings()
	physical := s.moduleAuthority(modulePgcrypto)
	m := &physical.pgcrypto.replay
	var marks []SavepointMark
	if !physical.modules[modulePgcrypto].loaded.Load() && len(op.Session.Transactions.Savepoints) != 0 {
		// Actual active savepoints retain distinct assignments even where the
		// ordinary flat journal coalesces LOCAL actions at the same level.
		marks = slices.Clone(op.Session.Transactions.Savepoints)
		for i := range marks {
			marks[i].Settings = marks[i].Settings.cloneRaw()
			if original := marks[i].Invocation; original != nil {
				next := *original
				original.image.Mu.Lock()
				next.image = cloneInvocationSettingsLocked(original.image)
				original.image.Mu.Unlock()
				marks[i].Invocation = &next
			}
		}
	}
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if effective != s {
		effective.Mu.Lock()
		defer effective.Mu.Unlock()
	}
	op.Session.Mu.Lock()
	defer op.Session.Mu.Unlock()
	if err := s.AdmitLocked(domain, op); err != nil {
		return nil, err
	}
	if physical.modules[modulePgcrypto].loaded.Load() {
		s.syncPgcryptoLocked(nil)
		if effective != s {
			effective.syncPgcryptoLocked(nil)
		}
		return nil, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	client := physical.clientPlaceholders.setterOf(settings.PgcryptoBuiltinCrypto)
	_, seenClient := m.setters[client]
	checkClient := client != (authorization.PrincipalRef{}) && !seenClient
	capacity := len(m.setters)
	if checkClient {
		capacity++
	}
	var permissions map[authorization.PrincipalRef]bool
	if capacity != 0 {
		permissions = make(map[authorization.PrincipalRef]bool, capacity)
	}
	for setter := range m.setters {
		allowed, err := allow(setter)
		if err != nil {
			return nil, err
		}
		permissions[setter] = allowed
	}
	if checkClient {
		allowed, err := allow(client)
		if err != nil {
			return nil, err
		}
		permissions[client] = allowed
	}
	var registeredPrefix map[string]bool
	for _, name := range registry.Order() {
		if strings.HasPrefix(name, "pgcrypto.") {
			if registeredPrefix == nil {
				registeredPrefix = make(map[string]bool)
			}
			registeredPrefix[name] = true
		}
	}
	if err := op.Context().Err(); err != nil {
		return nil, err
	}
	m.definition, m.permissions, m.registeredPrefix = settings.PgcryptoDefinition(), permissions, registeredPrefix
	m.setters = nil
	physical.modules[modulePgcrypto].loaded.Store(true)
	var notices, removals []sqlstate.Error
	seen := make(map[pgcryptoReplayKey]bool)
	emit := func(n sqlstate.Error, key pgcryptoReplayKey) {
		if seen[key] {
			return
		}
		seen[key] = true
		n.Severity, n.SeverityUnlocalized, n.Context = "WARNING", "WARNING", scriptContext
		if key.name == settings.PgcryptoBuiltinCrypto {
			notices = append(notices, n)
		} else {
			removals = append(removals, n)
		}
	}
	for i := range marks {
		marks[i].Settings = marks[i].Settings.promotePgcrypto(emit, s)
		if mark := marks[i].Invocation; mark != nil {
			mark.image.syncPgcryptoLocked(emit)
		}
	}
	s.syncPgcryptoLocked(emit)
	if effective != s {
		effective.syncPgcryptoLocked(emit)
	}
	if marks != nil {
		op.Session.Transactions.Savepoints = marks
	}
	return append(notices, removals...), nil
}

type pgcryptoReplayKey struct {
	name, value string
	setter      authorization.PrincipalRef
	assignment  uint64
	level       int
	action      SettingAction
}

// promotePgcrypto operates on an already owned mark, never its retained backing.
// Initialization supplies the raw reset entry so its diagnostic precedes every
// historical/current replay; ordinary later Clone needs only overrides/actions.
func (m SettingsMark) promotePgcrypto(emit func(sqlstate.Error, pgcryptoReplayKey), reset *SettingsStore) SettingsMark {
	module := m.modules[modulePgcrypto]
	if module.owner == nil || module.promoted || !module.owner.moduleLoaded(modulePgcrypto) {
		return m
	}
	image := &SettingsStore{
		Values:             m.Values,
		Typed:              m.Typed,
		Actions:            m.Actions,
		pgcrypto:           pgcryptoModuleState{setter: m.pgcrypto.setter, assignment: m.pgcrypto.assignment},
		clientPlaceholders: m.clientPlaceholders,
	}
	image.modules[modulePgcrypto].owner = module.owner
	if reset != nil {
		name := settings.PgcryptoBuiltinCrypto
		if text, present := reset.Defaults[name]; present {
			image.Defaults = map[string]string{name: text}
			image.DefaultTyped = map[string]settings.Value{name: reset.DefaultTyped[name]}
		}
	}
	image.syncPgcryptoLocked(emit)
	m.Values, m.Typed, m.Actions = image.Values, image.Typed, image.Actions
	m.pgcrypto.setter, m.pgcrypto.assignment = image.pgcrypto.setter, image.pgcrypto.assignment
	m.modules[modulePgcrypto].promoted = true
	return m
}

// Old savepoint/exception images may first become current after initialization.
// Conversion uses the original assignment and authority frozen at that physical
// transition, not today's caller/grants. It never unloads or emits notices twice.
func (s *SettingsStore) syncPgcryptoLocked(emit func(sqlstate.Error, pgcryptoReplayKey)) {
	physical := s.moduleAuthority(modulePgcrypto)
	if s.modules[modulePgcrypto].promoted || !physical.modules[modulePgcrypto].loaded.Load() || s.Ended {
		return
	}
	s.pgcrypto.sync(s, &physical.pgcrypto, emit)
}

func (m *pgcryptoModuleState) sync(s *SettingsStore, physical *pgcryptoModuleState, emit func(sqlstate.Error, pgcryptoReplayKey)) {
	frozen := &physical.replay
	d := frozen.definition
	if s.defaultsShared {
		s.Defaults, s.DefaultTyped = maps.Clone(s.Defaults), maps.Clone(s.DefaultTyped)
		s.defaultsShared = false
	}
	if s.Defaults == nil {
		s.Defaults = make(map[string]string)
	}
	if s.DefaultTyped == nil {
		s.DefaultTyped = make(map[string]settings.Value)
	}
	if s.Values == nil {
		s.Values = make(map[string]string)
	}
	if s.Typed == nil {
		s.Typed = make(map[string]settings.Value)
	}
	convert := func(v settingOverride, fallback settingOverride, level int, action SettingAction) (settingOverride, bool) {
		if !v.Present {
			return v, true
		}
		var failure error
		if v.Setter != (authorization.PrincipalRef{}) && !frozen.permissions[v.Setter] {
			failure = sqlstate.New("42501", `permission denied to set parameter "pgcrypto.builtin_crypto_enabled"`)
		} else {
			v.Typed, failure = d.Parse(v.Text)
		}
		if failure != nil {
			if emit != nil {
				var n *sqlstate.Error
				if errors.As(failure, &n) {
					emit(*n, pgcryptoReplayKey{name: d.Name, value: v.Text, setter: v.Setter, assignment: v.Assignment, level: level, action: action})
				}
			}
			return fallback, false
		}
		v.Text = d.Format(v.Typed)
		v.Setter = authorization.PrincipalRef{}
		v.Assignment = 0
		return v, true
	}
	reset := settingOverride{Present: true, Text: d.BootDefault, Typed: d.DefaultValue()}
	if value, source, client := s.clientPlaceholders.promote(d, frozen.permissions[s.clientPlaceholders.setterOf(d.Name)], emit); client {
		reset.Text, reset.Typed = d.Format(value), value
		s.setPromotedClientDefaultSource(d.Name, source)
	} else if text, ok := s.Defaults[d.Name]; ok {
		var valid bool
		reset, valid = convert(settingOverride{Present: true, Text: text, Typed: s.DefaultTyped[d.Name]}, reset, -1, SettingSet)
		if !valid {
			delete(s.DefaultSources, d.Name)
			delete(s.ProviderDefaults, d.Name)
		}
	}
	s.Defaults[d.Name], s.DefaultTyped[d.Name] = reset.Text, reset.Typed
	// Reapply logical actions bottom-to-top, just like define_custom_variable:
	// failed replay does not create a new stack node or overwrite prior state.
	// In particular SET_LOCAL replays its masked SET before its current LOCAL.
	rawCurrent := s.override(d.Name)
	rawAction, stacked := s.Actions[d.Name]
	delete(s.Actions, d.Name)
	delete(s.Values, d.Name)
	delete(s.Typed, d.Name)
	m.setter, m.assignment = authorization.PrincipalRef{}, 0
	s.modules[modulePgcrypto].promoted = true // Touch may read the already initialized default.
	nestLevel := s.NestLevel
	apply := func(raw settingOverride, level int, action SettingAction, journal bool) {
		value, valid := convert(raw, settingOverride{}, level, action)
		if !valid {
			return
		}
		if journal {
			s.NestLevel = level
			s.Touch(d.Name, action)
		}
		if value.Present {
			s.Values[d.Name], s.Typed[d.Name] = value.Text, value.Typed
		} else {
			delete(s.Values, d.Name)
			delete(s.Typed, d.Name)
		}
	}
	var replay func(*settingAction, settingOverride)
	replay = func(a *settingAction, current settingOverride) {
		if a == nil {
			if current.Present {
				apply(current, 0, SettingSet, false)
			}
			return
		}
		replay(a.previous, a.original)
		switch a.kind {
		case settingSave:
			apply(current, a.level, SettingSave, true)
		case settingSession:
			apply(current, a.level, SettingSet, true)
		case settingLocal:
			apply(current, a.level, SettingLocal, true)
		case settingSessionLocal:
			apply(a.candidate, a.level, SettingSet, true)
			apply(current, a.level, SettingLocal, true)
		}
	}
	if stacked {
		replay(&rawAction, rawCurrent)
	} else {
		replay(nil, rawCurrent)
	}
	s.NestLevel = nestLevel
	delete(s.Placeholders, d.Name)
	var removed []string
	for name := range s.Placeholders {
		if strings.HasPrefix(name, "pgcrypto.") && !frozen.registeredPrefix[name] {
			removed = append(removed, name)
		}
	}
	sort.Strings(removed)
	for _, name := range removed {
		delete(s.Placeholders, name)
		delete(s.Values, name)
		delete(s.Typed, name)
		delete(s.Defaults, name)
		delete(s.DefaultTyped, name)
		delete(s.DefaultSources, name)
		delete(s.ProviderDefaults, name)
		delete(s.Actions, name)
		if emit != nil {
			emit(
				sqlstate.Error{
					Code:    "42602",
					Message: fmt.Sprintf("invalid configuration parameter name %q, removing it", name),
					Detail:  `"pgcrypto" is now a reserved prefix.`,
				},
				pgcryptoReplayKey{name: name},
			)
		}
	}
	// A retained mark can contain a removed value even though recognition is
	// sticky and was already removed on the live image.
	for name := range s.Values {
		if name != d.Name && strings.HasPrefix(name, "pgcrypto.") && !frozen.registeredPrefix[name] {
			delete(s.Values, name)
			delete(s.Typed, name)
			delete(s.Actions, name)
		}
	}
	for name := range s.Actions {
		if name != d.Name && strings.HasPrefix(name, "pgcrypto.") && !frozen.registeredPrefix[name] {
			delete(s.Actions, name)
			delete(s.Values, name)
			delete(s.Typed, name)
		}
	}
	s.modules[modulePgcrypto].promoted = true
}

// CheckPgcryptoBuiltinCrypto borrows the current effective store for one actual
// password invocation. actualFIPS is the provider's real mode, not GODEBUG text.
func (s *SettingsStore) CheckPgcryptoBuiltinCrypto(actualFIPS bool) error {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if !s.moduleLoaded(modulePgcrypto) {
		return fmt.Errorf("stuntgres: pgcrypto provider is not initialized")
	}
	switch s.Value(settings.PgcryptoBuiltinCrypto) {
	case "on":
		return nil
	case "off":
		return sqlstate.New("XX000", "use of built-in crypto functions is disabled")
	case "fips":
		if actualFIPS {
			return sqlstate.New("XX000", "use of non-FIPS validated crypto not allowed when OpenSSL is in FIPS mode")
		}
		return nil
	default:
		return fmt.Errorf("stuntgres: invalid active pgcrypto policy")
	}
}
