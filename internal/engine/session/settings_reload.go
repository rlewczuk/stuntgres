package session

import (
	"maps"
	"time"

	"stuntgres/internal/engine/settings"
)

// startupSettings records the boot-time backend contexts and the coherent
// server image used by this session's default maps. An invocation may borrow
// it; a physical refresh replaces it rather than changing the borrowed image.
type startupSettings struct {
	live             *settings.LiveRegistry
	initial, applied settings.Registry
	retainedOrigins  map[string]startupOrigin
}

type startupOrigin struct {
	value   settings.StartupDefault
	present bool
}

// BindStartupSettings records the exact registry used during session startup.
func (s *SettingsStore) BindStartupSettings(live *settings.LiveRegistry, initial settings.Registry) {
	if live != nil {
		s.startup = &startupSettings{live: live, initial: initial, applied: initial}
	}
}

func fixedBackendDefault(d settings.Definition) bool {
	return d.Access == settings.Backend || d.Access == settings.SuperuserBackend
}

// StartupDefinitionLocked supplies metadata from the same file image as the
// reset maps. Active module definitions still come from the session overlay.
func (s *SettingsStore) StartupDefinitionLocked(d settings.Definition) settings.Definition {
	image := s.startup
	if image == nil {
		return d
	}
	registry := image.applied
	if fixedBackendDefault(d) {
		registry = image.initial
	}
	if next, ok := registry.Definitions()[d.Name]; ok {
		return next
	}
	return d
}

// StartupOriginLocked reports the origin attached to the accepted reset value,
// including custom assignments that have since acquired a module definition.
func (s *SettingsStore) StartupOriginLocked(registry settings.Registry, d settings.Definition) (settings.StartupDefault, bool) {
	origin := s.startupOriginLocked(registry, d)
	return origin.value, origin.present
}

func (s *SettingsStore) startupOriginLocked(registry settings.Registry, d settings.Definition) startupOrigin {
	if image := s.startup; image != nil {
		if origin, ok := image.retainedOrigins[d.Name]; ok {
			return origin
		}
		registry = image.applied
	}
	if d.NativeStartup != nil {
		return startupOrigin{value: *d.NativeStartup, present: true}
	}
	if source := s.DefaultSources[d.Name]; source == DefaultSourceConfigurationFile || source == DefaultSourceCommandLine {
		origin := registry.StartupPlaceholderSource(d.Name)
		return startupOrigin{value: origin, present: origin.Source != ""}
	}
	return startupOrigin{}
}

// ConfigLoadTime reports the last accepted configuration seen by this session.
func (s *SettingsStore) ConfigLoadTime() time.Time {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if s.startup != nil {
		return s.startup.applied.LoadTime()
	}
	return time.Time{}
}

func (s *SettingsStore) persistedDefault(name string) bool {
	source := s.DefaultSources[name]
	return source >= DefaultSourceGlobal && source <= DefaultSourceDatabaseUser
}

func (s *SettingsStore) detachSharedDefaults() {
	if s.defaultsShared {
		s.Defaults = maps.Clone(s.Defaults)
		s.DefaultTyped = maps.Clone(s.DefaultTyped)
		s.defaultsShared = false
	}
}

// refreshStartupSettingsLocked changes reset defaults at command admission,
// never the session's explicit override or GUC transaction journal. A SET or
// rollback can subsequently reveal the latest lower baseline as usual.
func (s *SettingsStore) refreshStartupSettingsLocked(op *Operation) (bool, error) {
	images := s.startup
	if images == nil {
		return false, nil
	}
	next := images.live.Current()
	old := images.applied
	update := *images
	update.applied = next
	if next.SameImage(old) {
		if next.LoadTime() != old.LoadTime() {
			s.startup = &update
		}
		return false, nil
	}
	beforeRole := s.TypedValue("session_replication_role").Text
	beforeStats := s.Value("stats_fetch_consistency")
	beforeTempTablespaces := s.Value("temp_tablespaces")
	if key := "session_replication_role"; !s.ProviderDefaults[key] && !s.persistedDefault(key) {
		if _, overridden := s.Values[key]; !overridden && next.Definitions()[key].DefaultValue().Text != beforeRole {
			if err := s.Session.PlanGenerationHeadroom(op, 1); err != nil {
				return false, err
			}
		}
	}
	originsOwned := false
	setOrigin := func(key string, origin startupOrigin, retained bool) {
		before, present := update.retainedOrigins[key]
		if present == retained && before == origin {
			return
		}
		if !originsOwned {
			update.retainedOrigins = maps.Clone(update.retainedOrigins)
			if update.retainedOrigins == nil {
				update.retainedOrigins = make(map[string]startupOrigin)
			}
			originsOwned = true
		}
		if retained {
			update.retainedOrigins[key] = origin
		} else {
			delete(update.retainedOrigins, key)
		}
	}
	// A peer that turns off in the same reload cannot conflict. Unchanged
	// defaults and explicitly selected session values keep their authority.
	statsPeer := func(key string) settings.Value {
		if _, overridden := s.Values[key]; !overridden && !s.ProviderDefaults[key] && !s.persistedDefault(key) {
			d := next.Definitions()[key]
			if d.NativeStartup != old.Definitions()[key].NativeStartup && !d.DefaultValue().Boolean {
				return d.DefaultValue()
			}
		}
		return s.TypedValue(key)
	}
	timeoutsChanged := false
	for _, key := range next.Order() {
		d := next.Definitions()[key]
		previous := old.Definitions()[key]
		if d.NativeStartup == previous.NativeStartup || fixedBackendDefault(d) || s.ProviderDefaults[key] || s.persistedDefault(key) {
			continue
		}
		v := d.DefaultValue()
		switch key {
		case "log_statement_stats", "log_parser_stats", "log_planner_stats", "log_executor_stats":
			if settings.CheckStatistics(key, &v, statsPeer) != nil {
				setOrigin(key, s.startupOriginLocked(old, previous), true)
				continue
			}
		case "temp_buffers":
			if !s.canChangeTempBuffers(v) {
				setOrigin(key, s.startupOriginLocked(old, previous), true)
				continue
			}
		case "client_encoding":
			if !s.canReloadClientEncoding(v.ClientEncoding) {
				setOrigin(key, s.startupOriginLocked(old, previous), true)
				continue
			}
		case "datestyle":
			if d.NativeStartup != nil && d.NativeStartup.Source == settings.SourceFile {
				current, reset := s.TypedValue(key).DateStyle, s.DefaultTyped[key].DateStyle
				prior := previous.DefaultValue().DateStyle
				if current != prior || reset != prior {
					var err error
					v, err = settings.ParseDateStyle(next.DateStyleInput(), current, reset)
					if err != nil {
						continue
					}
				}
			}
		}
		setOrigin(key, startupOrigin{}, false)
		s.detachSharedDefaults()
		s.Defaults[key], s.DefaultTyped[key] = d.Format(v), v
		switch key {
		case "transaction_timeout", "idle_session_timeout", "idle_in_transaction_session_timeout":
			_, overridden := s.Values[key]
			timeoutsChanged = timeoutsChanged || !overridden
		}
	}
	refreshPlaceholder := func(key string, origin settings.StartupDefault) {
		if s.ProviderDefaults[key] || s.persistedDefault(key) {
			return
		}
		if d, known := s.EffectiveDefinitionLocked(next, key); known {
			v := d.DefaultValue()
			if origin.Source != "" {
				var err error
				v, err = d.Parse(origin.Value)
				if err != nil {
					setOrigin(key, s.startupOriginLocked(old, d), true)
					return
				}
			}
			s.detachSharedDefaults()
			s.Defaults[key], s.DefaultTyped[key] = d.Format(v), v
		} else if origin.Source != "" {
			s.detachSharedDefaults()
			s.Placeholders[key] = true
			s.Defaults[key], s.DefaultTyped[key] = origin.Value, settings.Value{Text: origin.Value}
		} else {
			s.detachSharedDefaults()
			delete(s.Defaults, key)
			delete(s.DefaultTyped, key)
		}
		s.setDefaultSource(key, startupPlaceholderDefault(next, key).Source)
		setOrigin(key, startupOrigin{}, false)
	}
	for key := range old.StartupPlaceholders() {
		if _, present := next.StartupPlaceholder(key); !present {
			refreshPlaceholder(key, settings.StartupDefault{})
		}
	}
	for key := range next.StartupPlaceholders() {
		if origin := next.StartupPlaceholderSource(key); origin != old.StartupPlaceholderSource(key) {
			refreshPlaceholder(key, origin)
		}
	}
	if before := s.clientPlaceholders; before != nil {
		client := *before
		for key, entry := range before.values {
			if lower := startupPlaceholderDefault(next, key); lower != entry.server {
				if s.clientPlaceholders == before {
					client.values = maps.Clone(client.values)
					s.clientPlaceholders = &client
				}
				entry.server = lower
				client.values[key] = entry
			}
		}
	}
	s.startup = &update
	if s.Value("temp_tablespaces") != beforeTempTablespaces {
		s.Session.Mu.Lock()
		s.AcceptTempTablespacesLocked(nil)
		s.Session.Mu.Unlock()
	}
	s.RuleRoleChanged(beforeRole)
	s.StatsChanged(beforeStats)
	return timeoutsChanged, nil
}
