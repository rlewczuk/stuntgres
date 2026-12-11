package stuntgres

import (
	"math"
	"strings"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/settings"
)

// SettingType selects the PostgreSQL configuration input and display rules.
type SettingType uint8

const (
	SettingBoolean SettingType = iota
	SettingString
	SettingInteger
	SettingFloating
	SettingEnum
)

// SettingAccess is fixed at registration; privileged settings are deny-only.
type SettingAccess uint8

const (
	SettingSession SettingAccess = iota
	SettingReadOnly
	SettingPrivileged
)

// SettingUnit is the underlying numeric unit, not the displayed unit.
type SettingUnit uint8

const (
	SettingUnitNone SettingUnit = iota
	SettingBytes
	SettingKilobytes
	SettingMegabytes
	SettingMilliseconds
	SettingSeconds
	SettingMinutes
)

// SettingDefinition registers typed session configuration. Bounds are inclusive;
// zero bounds mean exactly zero. Definitions must have dotted custom names.
type SettingDefinition struct {
	Name, Description      string
	Type                   SettingType
	Access                 SettingAccess
	Default                string
	Unit                   SettingUnit
	IntegerMin, IntegerMax int32
	FloatMin, FloatMax     float64
	EnumValues             []string
}

// RegisterSetting copies and validates a definition. Registration freezes when
// the first connector constructs an engine, even if no connection is opened.
func (d *Driver) RegisterSetting(def SettingDefinition) error {
	v, err := settings.Validate(settings.Definition{Name: def.Name, Description: def.Description, Type: settings.Type(def.Type), Access: settings.Access(def.Access), BootDefault: def.Default, Unit: settings.Unit(def.Unit), IntegerMin: def.IntegerMin, IntegerMax: def.IntegerMax, FloatMin: def.FloatMin, FloatMax: def.FloatMax, EnumValues: def.EnumValues})
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.settingsFrozen {
		return core.RegistrationError("setting registry is frozen")
	}
	if d.sepgsql != nil && strings.HasPrefix(v.Name, "sepgsql.") {
		return core.RegistrationError("sepgsql is a reserved setting prefix")
	}
	for _, old := range d.settings {
		if old.Name == v.Name {
			return core.RegistrationError("duplicate setting " + v.Name)
		}
	}
	d.settings = append(d.settings, v)
	return nil
}

// RegisterPasswordCheck enables the stock password-strength hook for every
// cluster and logical database on d. It must precede the first connector.
// Activation is startup configuration, not a SQL extension or dump object.
func (d *Driver) RegisterPasswordCheck() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.settingsFrozen {
		return core.RegistrationError("setting registry is frozen")
	}
	for _, old := range d.settings {
		if old.Name == settings.PasswordCheckMinimum {
			return core.RegistrationError("passwordcheck is already registered")
		}
	}
	d.settings = append(d.settings, settings.PasswordCheckDefinition())
	return nil
}

// PgPrewarmConfig configures the cluster-owned logical cache collector.
// Preload starts it before SQL installation unless Disabled is also set.
// IntervalSeconds is the collection period; zero disables periodic collection.
type PgPrewarmConfig struct {
	Preload, Disabled bool
	IntervalSeconds   int
}

// ConfigurePgPrewarm fixes startup behavior for every cluster on the Driver.
// Call once before the first connector. If omitted, SQL may start the collector
// manually and its interval is 300 seconds.
func (d *Driver) ConfigurePgPrewarm(config PgPrewarmConfig) error {
	if config.IntervalSeconds < 0 || config.IntervalSeconds > math.MaxInt32/1000 {
		return core.RegistrationError("pg_prewarm interval is out of range (0 to 2147483 seconds)")
	}
	if config.Disabled && !config.Preload {
		return core.RegistrationError("disabling autoprewarm requires pg_prewarm preload")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.settingsFrozen {
		return core.RegistrationError("pg_prewarm configuration is frozen")
	}
	if d.pgPrewarmConfigured {
		return core.RegistrationError("pg_prewarm is already configured")
	}
	d.pgPrewarm, d.pgPrewarmConfigured = config, true
	return nil
}
