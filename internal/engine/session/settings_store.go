package session

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/settings"
)

// moduleState is the load state of one LOAD-able library for a settings store.
// loaded is physical recognition, sticky until terminal cleanup. owner holds
// physical authority (nil means this store); parent is serial invoking ancestry.
// promoted records that this logical image's module values were promoted.
// A moduleState contains an atomic and must not be copied after first use.
type moduleState struct {
	loaded        atomic.Bool
	promoted      bool
	owner, parent *SettingsStore
}

type SettingsStore struct {
	Mu               sync.Mutex
	Session          *Session
	Defaults, Values map[string]string
	defaultsShared   bool             // Registry-owned reset maps; detach before persisted writes.
	startup          *startupSettings // Command-boundary file baseline; immutable per image.
	Invocation       bool             // Detached image: never publish session lifetime timers.
	// typed contains only overrides; captured defaults never require reparsing.
	Typed, DefaultTyped map[string]settings.Value
	Placeholders        map[string]bool
	isn                 moduleState
	overexplain         moduleState
	Ended               bool
	ProviderDefaults    map[string]bool          // Captured present responses, even when equal to boot.
	DefaultSources      map[string]DefaultSource // Captured non-registry reset provenance.
	clientPlaceholders  *clientPlaceholderDefaults
	Actions             map[string]settingAction
	RoleAction          roleSettingAction
	NestLevel           int           // Zero outside explicit SAVE frames; transaction base is level one.
	StatsGeneration     atomic.Uint64 // Physical-session effective consistency authority.
	// physical is the physical session's store that detached invocation images
	// share for StatsGeneration, temporaryBuffers and clientEncoding; nil means
	// this store. Set once when an image is cloned, never cleared.
	physical *SettingsStore
	// Physical-session sticky simulated TEMP initialization; not journaled.
	// Atomic access avoids taking the live store mutex under a detached store's
	// publication locks.
	temporaryBuffers int64
	clientEncoding   clientEncodingState
	// Physical recognition is sticky until terminal cleanup; logical images
	// reconcile their values under their own mutex before use.
	pgTrgm             moduleState
	autoExplainModule  moduleState
	autoExplainReplay  autoExplainReplay
	autoExplainSetters map[string]autoExplainSetter
	pgcrypto           moduleState
	pgcryptoReplay     pgcryptoReplay
	pgcryptoSetter     authorization.PrincipalRef
	pgcryptoAssignment uint64
	TempTablespaces    *TempTablespaceAssignment // Immutable setting-specific check-hook identity.
	// Read-only projections of the transaction owner, published owner-first
	// under this mutex. These are never session overrides or journal actions.
	CurrentIsolation  string
	CurrentReadOnly   bool
	CurrentDeferrable bool
}

// Setting returns the current effective value of a recognized session setting.
// It reads only settings-protected state, including transaction projections.
func (s *Session) Setting(name string) (string, bool) {
	name = settings.FoldName(name)
	store := s.Settings
	store.Mu.Lock()
	defer store.Mu.Unlock()
	if store.Ended {
		return "", false
	}
	store.syncPgcryptoLocked(nil)
	store.reconcileAutoExplainLocked()
	_, hasDefault := store.Defaults[name]
	_, hasValue := store.Values[name]
	if name == "isn.weak" && store.IsnLoaded() {
		return store.Value(name), true
	}
	if !hasDefault && !hasValue && !store.Placeholders[name] {
		return "", false
	}
	return store.Value(name), true
}

type settingOverride struct {
	Present          bool
	Text             string
	Typed            settings.Value
	TempTablespaces  *TempTablespaceAssignment
	Setter           authorization.PrincipalRef
	Assignment       uint64
	SuperuserContext bool // Original assignment context, not today's role attribute.
}
type settingAction struct {
	original  settingOverride
	candidate settingOverride
	kind      uint8
	level     int
	previous  *settingAction // Immutable tail; savepoint map copies may share it.
}

const (
	settingSession uint8 = iota
	settingLocal
	settingSessionLocal
	settingSave
)

// roleSetting is the complete physical role GUC value, independent of effective
// invocation authority and of the selected principal's live descriptor name.
type roleSetting struct {
	CurrentUser authorization.PrincipalRef
	ActiveRole  bool
	RoleText    string
}

func captureRole(state authorization.RoleState) roleSetting {
	return roleSetting{state.CurrentUser, state.ActiveRole, state.RoleText}
}

func (r roleSetting) restore(state *authorization.RoleState) {
	state.CurrentUser, state.ActiveRole, state.RoleText = r.CurrentUser, r.ActiveRole, r.RoleText
}

// A role has one typed journal entry, not a generic string-setting override.
type roleSettingAction struct {
	Present             bool
	original, candidate roleSetting
	kind                uint8
}

func RoleRevisionHeadroom(a *AuthorizationState, needed uint64) error {
	if ^uint64(0)-a.Revision < needed {
		return fmt.Errorf("stuntgres: session authorization revision exhausted")
	}
	return nil
}

// Called with settings and Session locked. Role refs were validated before
// publication; restoration must not repeat membership eligibility checks.
func (s *SettingsStore) TouchRole(current authorization.RoleState, local bool) {
	a := s.RoleAction
	if !a.Present {
		a.Present = true
		a.original = captureRole(current)
	}
	if !local {
		a.kind = settingSession
		a.candidate = roleSetting{}
	} else if !s.RoleAction.Present {
		a.kind = settingLocal
	} else if a.kind == settingSession {
		a.kind = settingSessionLocal
		a.candidate = captureRole(current)
	}
	s.RoleAction = a
}

// Install a complete boundary state once; admission reserves revision capacity.
func (s *SettingsStore) RestoreIdentityLocked(target authorization.RoleState) {
	a := s.Session.Authorization
	if a != nil && a.State != target {
		a.State = target
		a.Revision++
	}
}

func (s *SettingsStore) override(name string) settingOverride {
	text, present := s.Values[name]
	v := settingOverride{Present: present, Text: text, Typed: s.Typed[name]}
	if name == settings.PgcryptoBuiltinCrypto {
		v.Setter, v.Assignment = s.pgcryptoSetter, s.pgcryptoAssignment
	}
	if setter, ok := s.autoExplainSetters[name]; ok {
		v.Setter, v.Assignment, v.SuperuserContext = setter.principal, setter.assignment, setter.superuser
	}
	if name == "temp_tablespaces" {
		v.TempTablespaces = s.TempTablespaces
	}
	return v
}
func (s *SettingsStore) Restore(name string, v settingOverride) {
	beforeStats := s.Value("stats_fetch_consistency")
	beforeRole := ""
	if name == "session_replication_role" {
		beforeRole = s.TypedValue(name).Text
	}
	if name == "isn.weak" && s.IsnLoaded() && v.Present {
		parsed, err := IsnDefinition().Parse(v.Text)
		if err != nil {
			v = settingOverride{}
		} else {
			v.Typed, v.Text = parsed, IsnDefinition().Format(parsed)
		}
	}
	if v.Present {
		s.Values[name] = v.Text
		s.Typed[name] = v.Typed
	} else {
		delete(s.Values, name)
		delete(s.Typed, name)
	}
	if name == settings.PgcryptoBuiltinCrypto {
		s.pgcryptoSetter, s.pgcryptoAssignment = v.Setter, v.Assignment
		if !v.Present {
			s.pgcryptoSetter, s.pgcryptoAssignment = authorization.PrincipalRef{}, 0
		}
	}
	if _, selected := autoExplainDefinition(name); selected {
		if !v.Present || s.autoExplainModule.promoted {
			delete(s.autoExplainSetters, name)
		} else {
			if s.autoExplainSetters == nil {
				s.autoExplainSetters = make(map[string]autoExplainSetter)
			}
			s.autoExplainSetters[name] = autoExplainSetter{v.Setter, v.Assignment, v.SuperuserContext}
		}
	}
	if name == "session_replication_role" {
		s.RuleRoleChanged(beforeRole)
	}
	if name == "temp_tablespaces" {
		s.restoreTempTablespaces(v.TempTablespaces)
	}
	s.StatsChanged(beforeStats)
}

// SettingAction distinguishes ordinary assignment, transaction-local assignment
// and a routine's save/restore assignment. All three share one journal.
type SettingAction uint8

const (
	SettingSet SettingAction = iota
	SettingLocal
	SettingSave
)

func SettingAssignment(local bool) SettingAction {
	if local {
		return SettingLocal
	}
	return SettingSet
}

func (s *SettingsStore) Touch(name string, action SettingAction) {
	if s.Actions == nil {
		s.Actions = make(map[string]settingAction)
	}
	level := s.NestLevel
	if level < 1 {
		level = 1
	}
	a, exists := s.Actions[name]
	if !exists || a.level < level {
		var previous *settingAction
		if exists {
			copy := a
			previous = &copy
		}
		a = settingAction{original: s.override(name), level: level, previous: previous}
		switch action {
		case SettingSet:
			a.kind = settingSession
		case SettingLocal:
			a.kind = settingLocal
		case SettingSave:
			a.kind = settingSave
		}
	} else if action == SettingSet {
		a.kind, a.candidate = settingSession, settingOverride{}
	} else if action == SettingLocal && a.kind == settingSession {
		a.kind = settingSessionLocal
		a.candidate = s.override(name)
		// An absent client-placeholder override denotes RESET to its baseline,
		// which registration may reject and replace. Don't promote a raw copy
		// of the untrusted reset value as if it were a trusted assignment.
		if !a.candidate.Present && !s.clientPlaceholders.contains(name) {
			a.candidate.Present, a.candidate.Text, a.candidate.Typed = true, s.Value(name), s.TypedValue(name)
		}
	}
	s.Actions[name] = a
}

// finishTransaction runs under transaction admission. Typed timer restoration
// follows settings -> Session ordering, without providers or external callbacks.
func (s *SettingsStore) FinishTransaction(commit bool) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if !s.Ended {
		for name, a := range s.Actions {
			if !commit || a.kind == settingLocal {
				s.Restore(name, a.original)
			} else if a.kind == settingSessionLocal {
				s.Restore(name, a.candidate)
			}
		}
	}
	if s.Session != nil {
		s.Session.Mu.Lock()
		t := s.Session.Transactions
		target := s.Session.Authorization.State
		if !commit && t.IdentityCaptured {
			target.Authenticated = t.IdentityEntry.Authenticated
			target.SessionUser = t.IdentityEntry.SessionUser
			target.ResetRole = t.IdentityEntry.ResetRole
			target.ResetRoleText = t.IdentityEntry.ResetRoleText
		}
		if a := s.RoleAction; a.Present {
			if !commit || a.kind == settingLocal {
				a.original.restore(&target)
			} else if a.kind == settingSessionLocal {
				a.candidate.restore(&target)
			}
		}
		s.RestoreIdentityLocked(target)
		t.IdentityEntry = authorization.RoleState{}
		t.IdentityCaptured = false
		s.Session.PublishTimeoutSettingsLocked(s, false, time.Now())
		s.Session.Mu.Unlock()
	}
	s.Actions = nil
	s.RoleAction = roleSettingAction{}
	s.NestLevel = 0
}

// InitializeShared starts the store with the shared defaults of a session
// without a SessionDefaultProvider (settings.Registry.SessionDefaults). Persisted
// ordinary defaults detach these maps on first write; otherwise they stay shared.
func (s *SettingsStore) InitializeShared(defaults settings.SessionDefaults) {
	s.Typed = make(map[string]settings.Value)
	s.Placeholders = make(map[string]bool)
	s.Defaults, s.DefaultTyped = defaults.Text, defaults.Typed
	s.defaultsShared = true
}

func (s *SettingsStore) Initialize(
	ctx context.Context,
	definitions map[string]settings.Definition,
	names []string,
	provider settings.SessionDefaultProvider,
) error {
	s.Typed = make(map[string]settings.Value)
	s.DefaultTyped = make(map[string]settings.Value)
	s.Placeholders = make(map[string]bool)
	if s.Defaults == nil || s.defaultsShared {
		s.Defaults = make(map[string]string, len(names))
	}
	s.defaultsShared = false
	for _, name := range names {
		d := definitions[name]
		v := d.DefaultValue()
		initial := d.Format(v)
		normalized := initial
		if provider != nil {
			copy := d
			copy.EnumValues = append([]string(nil), d.EnumValues...)
			if d.NativeStartup != nil {
				startup := *d.NativeStartup
				copy.NativeStartup = &startup
			}
			var input string
			var present, typed bool
			var err error
			if values, ok := provider.(settings.SessionDefaultValueProvider); ok {
				var captured settings.Value
				captured, present, err = values.SessionDefaultValue(ctx, copy)
				if present {
					v, typed = captured, true
				}
			}
			if err == nil && !present {
				input, present, err = provider.SessionDefault(ctx, copy)
			}
			if err != nil {
				return err
			}
			if present {
				s.markProviderDefault(name)
				if !typed {
					v, err = d.Parse(input)
					if err != nil {
						return err
					}
				}
				normalized = d.Format(v)
			}
		}
		if (d.FixedDefault || d.Access == settings.StartupOnly || d.Access == settings.Sighup) && normalized != initial {
			return errors.New("stuntgres: default provider cannot change " + d.Name)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		s.Defaults[d.Name] = normalized
		s.DefaultTyped[d.Name] = v
	}
	return nil
}
func (s *SettingsStore) EndSession(_ ids.SessionToken, _ EndReason) error {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	s.Ended = true
	s.Defaults = nil
	s.Values = nil
	s.Typed = nil
	s.DefaultTyped = nil
	s.defaultsShared = false
	s.pgTrgm.loaded.Store(false)
	s.pgTrgm.owner = nil
	s.pgTrgm.parent = nil
	s.pgTrgm.promoted = false
	s.autoExplainModule.loaded.Store(false)
	s.autoExplainModule.owner = nil
	s.autoExplainModule.parent = nil
	s.autoExplainModule.promoted = false
	s.autoExplainSetters = nil
	s.autoExplainReplay.mu.Lock()
	s.autoExplainReplay.setters, s.autoExplainReplay.permissions = nil, nil
	s.autoExplainReplay.mu.Unlock()
	s.overexplain.loaded.Store(false)
	s.overexplain.owner = nil
	s.Placeholders = nil
	s.ProviderDefaults = nil
	s.DefaultSources = nil
	s.clientPlaceholders = nil
	s.Actions = nil
	s.pgcryptoSetter = authorization.PrincipalRef{}
	s.pgcryptoAssignment = 0
	s.pgcryptoReplay.mu.Lock()
	s.pgcryptoReplay.setters, s.pgcryptoReplay.permissions = nil, nil
	s.pgcryptoReplay.registeredPrefix = nil
	s.pgcryptoReplay.definition = settings.Definition{}
	s.pgcryptoReplay.assignment = 0
	s.pgcrypto.loaded.Store(false)
	s.pgcryptoReplay.mu.Unlock()
	s.pgcrypto.owner = nil
	s.pgcrypto.promoted = false
	s.RoleAction = roleSettingAction{}
	s.NestLevel = 0
	s.isn.loaded.Store(false)
	s.isn.promoted = false
	atomic.StoreInt64(&s.temporaryBuffers, 0)
	s.clientEncoding.mu.Lock()
	s.clientEncoding.cache = nil
	s.clientEncoding.mu.Unlock()
	return nil
}
func (s *SettingsStore) Value(name string) string {
	s.syncPgcryptoLocked(nil)
	// No startup API can activate archive_mode in this fixed native profile.
	// Keep the stored command empty so provider and reset metadata stay exact.
	if name == "archive_command" {
		return "(disabled)"
	}
	if name == "transaction_isolation" && s.CurrentIsolation != "" {
		return s.CurrentIsolation
	}
	if name == "transaction_read_only" {
		if s.CurrentReadOnly {
			return "on"
		}
		return "off"
	}
	if name == "transaction_deferrable" {
		if s.CurrentDeferrable {
			return "on"
		}
		return "off"
	}
	if name == "isn.weak" && s.IsnLoaded() && !s.isn.promoted {
		if text, ok := s.Values[name]; ok {
			value, err := IsnDefinition().Parse(text)
			if err == nil {
				return IsnDefinition().Format(value)
			}
		}
		return "off"
	}
	if v, ok := s.Values[name]; ok {
		return v
	}
	if name == "isn.weak" && s.IsnLoaded() {
		return "off"
	}
	return s.Defaults[name]
}
func (s *SettingsStore) TypedValue(name string) settings.Value {
	s.syncPgcryptoLocked(nil)
	if name == "isn.weak" && s.IsnLoaded() && !s.isn.promoted {
		return settings.Value{Boolean: s.Value(name) == "on"}
	}
	if v, ok := s.Typed[name]; ok {
		return v
	}
	if name == "isn.weak" && s.IsnLoaded() {
		return settings.Value{}
	}
	return s.DefaultTyped[name]
}

// physicalStore returns the store that owns the physical-session state.
func (s *SettingsStore) physicalStore() *SettingsStore {
	if s.physical != nil {
		return s.physical
	}
	return s
}

// InitializeTemporaryBuffers captures the effective configured count at the first
// owned logical TEMP table data access, even from a detached invocation image.
// Transaction, invocation and exception restoration never clear this authority.
func (s *SettingsStore) InitializeTemporaryBuffers() {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if !s.Ended {
		atomic.CompareAndSwapInt64(&s.physicalStore().temporaryBuffers, 0, int64(s.TypedValue("temp_buffers").Number))
	}
}
