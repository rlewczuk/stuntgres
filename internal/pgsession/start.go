package pgsession

import (
	"context"
	"errors"
	"fmt"
	"net/netip"

	"stuntgres/internal/engine/authorization"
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
	placeholders    map[string]string
	applicationName settings.Value
	applicationSet  bool
}

func (d startupDefaultValues) SessionDefaultPlaceholders() map[string]string {
	return d.placeholders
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
	Role     string                // login role, or diagnostic name with Principal
	Database core.DatabaseSelector // zero selects the engine's default database
	Defaults map[string]string     // startup settings, names already lower-cased
	Known    map[string]struct{}   // definition names; an unknown default is FATAL 42704
	// Principal admits the exact identity captured by an authentication proof.
	// LoadDefaults runs only on this route, after role and database admission.
	Principal    authorization.PrincipalRef
	LoadDefaults func() (map[string]string, error)

	// The zero value means no TCP endpoint on that side.
	ClientEndpoint netip.AddrPort
	ServerEndpoint netip.AddrPort
}

// Start admits and starts one engine session without protocol output. The
// notice (application_name truncation) may be non-nil even when err is non-nil.
func Start(ctx context.Context, cfg StartConfig) (*session.Session, *sqlstate.Error, error) {
	defaults := startupDefaults(cfg.Defaults)
	principal := cfg.Principal
	authenticated := principal != (authorization.PrincipalRef{})
	if !authenticated {
		for name := range defaults {
			if _, ok := cfg.Known[name]; !ok {
				return nil, nil, unknownStartupSetting(name)
			}
		}
		var err error
		principal, err = cfg.Engine.ResolveLogin(cfg.Role)
		if err != nil {
			return nil, nil, err
		}
	}
	admission, err := cfg.Engine.AdmitDatabase(ctx, principal, cfg.ID, cfg.Database)
	if err != nil {
		return nil, nil, startupLoginDiagnostic(authenticated, cfg.Role, err)
	}
	defer admission.Release()
	var placeholders map[string]string
	if authenticated {
		if cfg.LoadDefaults != nil {
			defaults, err = cfg.LoadDefaults()
			if err != nil {
				return nil, nil, err
			}
		}
		placeholders, err = admission.AdmitClientSettings(defaults)
		if err != nil {
			return nil, nil, startupLoginDiagnostic(true, cfg.Role, err)
		}
	}
	values := startupDefaultValues{startupDefaults: defaults, placeholders: placeholders}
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
	return s, notice, startupLoginDiagnostic(authenticated, cfg.Role, err)
}

func startupLoginDiagnostic(authenticated bool, name string, err error) error {
	if authenticated && errors.Is(err, core.ErrStaleLogin) {
		return startupDiagnostic("28000", fmt.Sprintf(`role "%s" does not exist`, name))
	}
	return err
}

func unknownStartupSetting(name string) error {
	return startupDiagnostic("42704", fmt.Sprintf(`unrecognized configuration parameter "%s"`, name))
}

func startupDiagnostic(code, message string) error {
	return &sqlstate.Error{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: code, Message: message}
}
