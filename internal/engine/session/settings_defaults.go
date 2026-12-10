package session

import (
	"context"
	"errors"
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/sqlstate"
)

// DefaultSource is frozen with the physical session's typed reset image.
type DefaultSource uint8

const (
	DefaultSourceDefault DefaultSource = iota
	DefaultSourceGlobal
	DefaultSourceDatabase
	DefaultSourceUser
	DefaultSourceDatabaseUser
	DefaultSourceClient
	DefaultSourceCommandLine
	DefaultSourceConfigurationFile
)

func (s DefaultSource) String() string {
	return [...]string{"default", "global", "database", "user", "database user", "client", settings.SourceCommandLine, settings.SourceFile}[s]
}

// A client placeholder can change type and access when a module loads. This
// startup image is immutable after capture and shared with invocation and
// savepoint images, independently of their current overrides.
type clientPlaceholderDefaults struct {
	setter authorization.PrincipalRef
	values map[string]clientPlaceholder
}

type clientPlaceholder struct {
	text          string
	lower, server CapturedDefault
}

func (p *clientPlaceholderDefaults) contains(name string) bool {
	if p == nil {
		return false
	}
	_, ok := p.values[name]
	return ok
}

func (p *clientPlaceholderDefaults) setterOf(name string) authorization.PrincipalRef {
	if p.contains(name) {
		return p.setter
	}
	return authorization.PrincipalRef{}
}

// promote replays the original client assignment in startup context, not as
// the current role or a trusted administrator assignment. Denial or invalid
// input reveals the next valid baseline rather than overriding administrator
// policy with the module's compiled default.
func (p *clientPlaceholderDefaults) promote(d settings.Definition, allowed bool, emit func(sqlstate.Error, pgcryptoReplayKey)) (settings.Value, DefaultSource, bool) {
	if p == nil {
		return settings.Value{}, DefaultSourceDefault, false
	}
	entry, ok := p.values[d.Name]
	if !ok {
		return settings.Value{}, DefaultSourceDefault, false
	}
	err := StartupSettingAccess(d, func(string) (bool, error) { return allowed, nil })
	if err == nil {
		v, parseErr := d.Parse(entry.text)
		if parseErr == nil {
			return v, DefaultSourceClient, true
		}
		err = parseErr
	}
	var diagnostic *sqlstate.Error
	if emit != nil && errors.As(err, &diagnostic) {
		emit(*diagnostic, pgcryptoReplayKey{name: d.Name, value: entry.text, setter: p.setter, level: -1, action: SettingSet})
	}
	for _, lower := range [...]CapturedDefault{entry.lower, entry.server} {
		if lower.Source != DefaultSourceDefault {
			if v, err := d.Parse(lower.Input); err == nil {
				return v, lower.Source, true
			}
		}
	}
	return d.DefaultValue(), DefaultSourceDefault, true
}

func (s *SettingsStore) setDefaultSource(name string, source DefaultSource) {
	if source == DefaultSourceDefault {
		delete(s.DefaultSources, name)
		return
	}
	if s.DefaultSources == nil {
		s.DefaultSources = make(map[string]DefaultSource)
	}
	s.DefaultSources[name] = source
}

func (s *SettingsStore) setPromotedClientDefaultSource(name string, source DefaultSource) {
	if source == DefaultSourceClient {
		s.markProviderDefault(name)
	} else {
		delete(s.ProviderDefaults, name)
		s.setDefaultSource(name, source)
	}
}

func (s *SettingsStore) markProviderDefault(name string) {
	if s.ProviderDefaults == nil {
		s.ProviderDefaults = make(map[string]bool)
	}
	s.ProviderDefaults[name] = true
	s.setDefaultSource(name, DefaultSourceClient)
}

// CaptureClientPlaceholders runs after Initialize and trusted default capture,
// before publishing the session. It retains the exact admitted principal for
// the access check deferred until a module supplies a real definition.
func (s *SettingsStore) CaptureClientPlaceholders(ctx context.Context, registry settings.Registry, provider settings.SessionDefaultProvider, setter authorization.PrincipalRef) error {
	custom, ok := provider.(settings.SessionDefaultPlaceholderProvider)
	if !ok {
		return nil
	}
	values := custom.SessionDefaultPlaceholders()
	if len(values) == 0 {
		return nil
	}
	if setter == (authorization.PrincipalRef{}) {
		return fmt.Errorf("stuntgres: missing client startup principal")
	}
	image := &clientPlaceholderDefaults{setter: setter, values: make(map[string]clientPlaceholder, len(values))}
	for name, input := range values {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !settings.CustomName(name) {
			return settings.InvalidCustomName(name)
		}
		key := settings.FoldName(name)
		if _, registered := registry.Definitions()[key]; registered {
			return fmt.Errorf("stuntgres: default provider cannot supply registered parameter %q as a custom placeholder", name)
		}
		v, err := (settings.Definition{Name: key, Type: settings.String}).Parse(input)
		if err != nil {
			return err
		}
		entry := clientPlaceholder{text: v.Text, server: startupPlaceholderDefault(registry, key)}
		if lower := s.Defaults[key]; s.persistedDefault(key) {
			entry.lower = CapturedDefault{Input: lower, Source: s.DefaultSources[key]}
		}
		image.values[key] = entry
		s.Placeholders[key] = true
		s.Defaults[key], s.DefaultTyped[key] = v.Text, v
		s.markProviderDefault(key)
	}
	s.clientPlaceholders = image
	return nil
}

type CapturedDefault struct {
	Input  string
	Source DefaultSource
}

func startupPlaceholderDefault(registry settings.Registry, name string) CapturedDefault {
	origin := registry.StartupPlaceholderSource(name)
	switch origin.Source {
	case settings.SourceCommandLine:
		return CapturedDefault{Input: origin.Value, Source: DefaultSourceCommandLine}
	case settings.SourceFile:
		return CapturedDefault{Input: origin.Value, Source: DefaultSourceConfigurationFile}
	default:
		return CapturedDefault{}
	}
}

// CapturePersistedDefaults consumes an already selected immutable startup image.
// Initialize has captured providers first: a present response wins even if equal
// to the registry default. No callbacks, authorization checks or live installs
// occur here; administrator-authored defaults do not require the login's SET ACL.
func (s *SettingsStore) CapturePersistedDefaults(ctx context.Context, registry settings.Registry, captured map[string]CapturedDefault) error {
	// Provider-less stores already share the server reset values. Other stores
	// initialized from registered definitions; add their server placeholders.
	for name, value := range registry.StartupPlaceholders() {
		if s.ProviderDefaults[name] {
			continue
		}
		s.Placeholders[name] = true
		if !s.defaultsShared {
			s.Defaults[name], s.DefaultTyped[name] = value.Text, value
		}
		s.setDefaultSource(name, startupPlaceholderDefault(registry, name).Source)
	}
	for name, entry := range captured {
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == "role" || s.ProviderDefaults[name] {
			continue
		}
		d, err := s.LookupDefinition(registry, name, true)
		if err != nil {
			return err
		}
		v, _, err := s.ParseValue(d, entry.Input)
		if err != nil {
			return err
		}
		s.detachSharedDefaults()
		if _, registered := s.EffectiveDefinitionLocked(registry, name); !registered {
			s.Placeholders[name] = true
		}
		s.Defaults[name], s.DefaultTyped[name] = d.Format(v), v
		s.setDefaultSource(name, entry.Source)
	}
	return ctx.Err()
}
