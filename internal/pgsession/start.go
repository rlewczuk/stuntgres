package pgsession

import (
	"context"
	"fmt"
	"net/netip"

	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/sqlstate"
)

type startupDefaults map[string]string

func (d startupDefaults) SessionDefault(_ context.Context, definition settings.Definition) (string, bool, error) {
	v, ok := d[definition.Name]
	return v, ok, nil
}

type startupDefaultValues struct {
	startupDefaults
	applicationName settings.Value
	applicationSet  bool
}

func (d startupDefaultValues) SessionDefaultValue(_ context.Context, definition settings.Definition) (settings.Value, bool, error) {
	if definition.Name == "application_name" {
		return d.applicationName, d.applicationSet, nil
	}
	return settings.Value{}, false, nil
}

// SettingNames is a session default provider that supplies no default and
// records the name of every setting definition it is asked about.
type SettingNames map[string]struct{}

func (n SettingNames) SessionDefault(_ context.Context, d settings.Definition) (string, bool, error) {
	n[d.Name] = struct{}{}
	return "", false, nil
}

type StartConfig struct {
	Engine   *core.Engine
	ID       ids.SessionID         // allocated by the caller, non-zero, unique per engine
	Role     string                // login role; no authentication here
	Database core.DatabaseSelector // zero selects the engine's default database
	Defaults map[string]string     // startup settings, names already lower-cased
	Known    map[string]struct{}   // definition names; an unknown default is FATAL 42704

	// The zero value means no TCP endpoint on that side.
	ClientEndpoint netip.AddrPort
	ServerEndpoint netip.AddrPort
}

// Start admits and starts one engine session without protocol output. The
// notice (application_name truncation) may be non-nil even when err is non-nil.
func Start(ctx context.Context, cfg StartConfig) (*session.Session, *sqlstate.Error, error) {
	defaults := startupDefaults(cfg.Defaults)
	for name := range defaults {
		if _, ok := cfg.Known[name]; !ok {
			return nil, nil, &sqlstate.Error{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: "42704", Message: fmt.Sprintf(`unrecognized configuration parameter "%s"`, name)}
		}
	}
	principal, err := cfg.Engine.ResolveLogin(cfg.Role)
	if err != nil {
		return nil, nil, err
	}
	admission, err := cfg.Engine.AdmitDatabase(ctx, principal, cfg.ID, cfg.Database)
	if err != nil {
		return nil, nil, err
	}
	defer admission.Release()
	values := startupDefaultValues{startupDefaults: defaults}
	var notice *sqlstate.Error
	if raw, present := defaults["application_name"]; present {
		values.applicationName, notice, err = settings.StartupApplicationName(raw)
		if err != nil {
			return nil, notice, err
		}
		values.applicationSet = true
	}
	s, err := admission.Target().StartSession(ctx, admission, session.SessionStart{
		ID:             cfg.ID,
		Defaults:       values,
		ClientEndpoint: cfg.ClientEndpoint,
		ServerEndpoint: cfg.ServerEndpoint,
	})
	return s, notice, err
}
