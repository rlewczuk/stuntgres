package settings

import (
	"errors"
	"fmt"
	"sync"

	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// settingBehavior holds one setting's definition-owned callbacks and metadata.
// The zero value is generic: nil callbacks and empty fields take the ordinary
// type/unit/metadata path. Lookup uses exact folded names; no callback takes a
// lock or does I/O.
type settingBehavior struct {
	Parse               func(d Definition, input string) (Value, error)
	ParseString         func(d Definition, input string) (Value, error)
	AfterNormalize      func(v *Value)
	BooleanCheck        func(d Definition, v Value) error
	Number              func(d Definition, number float64) (float64, error)
	Format              func(d Definition, v Value) string
	CurrentRaw          func(d Definition, v Value) string
	DisplayName         string
	EnumAliases         map[string]string
	AliasOf             string
	Locale              bool
	RejectEmptyLocale   bool
	WritableMaintenance bool
	Flags               Flags
	StatisticsCheck     func(name string, current func(string) Value) error
	StartupOverride     func(d *Definition, startup Startup)
	StartupParse        func(d Definition, input string, old *Registry) (Value, error)
	StartupValidate     func(d Definition, input string) error
	FileForbidden       func() error
	RestoreFileInput    func(r, old *Registry)
	RecordFileInput     func(r *Registry, input string)
}

func octalFormat(_ Definition, v Value) string {
	return fmt.Sprintf("%04o", int64(v.Number))
}

func rawFormat(d Definition, v Value) string {
	return d.Raw(v)
}

func formatCurrent(d Definition, v Value) string {
	return d.Format(v)
}

func localeAfterNormalize(v *Value) {
	v.Locale, _ = sqltype.ParseCLocale(v.Text)
}

func clientEncodingAfterNormalize(v *Value) {
	v.ClientEncoding = sqltype.EncodingID(v.Text)
}

func disabledCurrentRaw(Definition, Value) string {
	return "(disabled)"
}

func boolEnumAliases() map[string]string {
	return map[string]string{
		"true": "on", "yes": "on", "1": "on",
		"false": "off", "no": "off", "0": "off",
	}
}

func autovacuumWorkMemNumber(_ Definition, number float64) (float64, error) {
	if number >= 0 && number < 64 {
		number = 64
	}
	return number, nil
}

func numberDetailError(d Definition, number float64, detail, hint string) (float64, error) {
	return 0, &sqlstate.Error{
		Severity:            "ERROR",
		SeverityUnlocalized: "ERROR",
		Code:                "22023",
		Message:             fmt.Sprintf(`invalid value for parameter "%s": %d`, d.Name, int64(number)),
		Detail:              detail,
		Hint:                hint,
	}
}

func vacuumBufferUsageLimitNumber(d Definition, number float64) (float64, error) {
	if number > 0 && number < 128 {
		return numberDetailError(d, number, `"vacuum_buffer_usage_limit" must be 0 or between 128 kB and 16777216 kB.`, "")
	}
	return number, nil
}

func maxStackDepthNumber(d Definition, number float64) (float64, error) {
	if number > 7680 {
		return numberDetailError(d, number, `"max_stack_depth" must not exceed 7680kB.`, `Increase the platform's stack depth limit via "ulimit -s" or local equivalent.`)
	}
	return number, nil
}

func ioMaxConcurrencyNumber(d Definition, number float64) (float64, error) {
	if number == 0 {
		return numberDetailError(d, number, "Only -1 or values bigger than 0 are valid.", "")
	}
	return number, nil
}

func multipleOf16Number(d Definition, number float64) (float64, error) {
	if int64(number)%16 != 0 {
		return numberDetailError(d, number, fmt.Sprintf(`"%s" must be a multiple of 16.`, d.Name), "")
	}
	return number, nil
}

func statisticsError(name, detail string) error {
	return &sqlstate.Error{
		Severity:            "ERROR",
		SeverityUnlocalized: "ERROR",
		Code:                "22023",
		Message:             `invalid value for parameter "` + name + `": 1`,
		Detail:              detail,
	}
}

func statementStatisticsCheck(name string, current func(string) Value) error {
	if !current("log_parser_stats").Boolean && !current("log_planner_stats").Boolean && !current("log_executor_stats").Boolean {
		return nil
	}
	return statisticsError(name, `Cannot enable "log_statement_stats" when "log_parser_stats", "log_planner_stats", or "log_executor_stats" is true.`)
}

func peerStatisticsCheck(name string, current func(string) Value) error {
	if !current("log_statement_stats").Boolean {
		return nil
	}
	return statisticsError(name, `Cannot enable parameter when "log_statement_stats" is true.`)
}

func parseDateStyleStartup(d Definition, input string, old *Registry) (Value, error) {
	style := d.DefaultValue().DateStyle
	if old != nil {
		style = old.definitions["datestyle"].DefaultValue().DateStyle
	}
	return ParseDateStyle(input, style, style)
}

func restoreDateStyleInput(r, old *Registry) {
	r.dateStyleInput = old.dateStyleInput
}

func recordDateStyleInput(r *Registry, input string) {
	r.dateStyleInput = input
}

func configFileForbidden() error {
	return sqlstate.New("55P02", `parameter "config_file" cannot be set in the configuration file`)
}

var statisticsRetentionNames = [...]string{
	"log_statement_stats",
	"log_parser_stats",
	"log_planner_stats",
	"log_executor_stats",
}

var reservedSettingNames = [...]struct{ name, message string }{
	{PgcryptoBuiltinCrypto, "setting name is reserved for pgcrypto"},
}

var reservedSettingPrefixes = [...]struct{ prefix, message string }{
	{"pg_stat_statements.", "setting name is reserved for pg_stat_statements"},
	{"passwordcheck.", "setting name is reserved for passwordcheck"},
}

var (
	settingBehaviorsOnce sync.Once
	settingBehaviors     map[string]settingBehavior
)

// lookupBehavior returns the behavior record for an exact folded name. The
// table is initialized lazily so package-level Parse calls during definition
// initialization can consult it before init functions run.
func lookupBehavior(name string) settingBehavior {
	settingBehaviorsOnce.Do(func() {
		settingBehaviors = map[string]settingBehavior{
			"timezone_abbreviations": {
				Parse: func(d Definition, input string) (Value, error) {
					v := Value{}
					set, ok := sqltype.ParseTimezoneAbbreviations(input)
					if !ok {
						return v, d.invalid(input, "")
					}
					v.TimezoneAbbreviations, v.Text = set, set.String()
					return v, nil
				},
			},
			"timezone": {
				Parse: func(d Definition, input string) (Value, error) {
					v := Value{}
					zone, detail, err := sqltype.ParseSessionZone(input)
					if err != nil {
						// check_timezone invokes interval_in directly. Its input errors
						// escape unchanged, unlike ordinary GUC-hook rejections.
						var diagnostic *sqlstate.Error
						if errors.As(err, &diagnostic) {
							switch diagnostic.Code {
							case "22007", "22008", "22015":
								return v, err
							}
						}
						return v, &sqlstate.Error{
							Severity:            "ERROR",
							SeverityUnlocalized: "ERROR",
							Code:                "22023",
							Message:             fmt.Sprintf(`invalid value for parameter "TimeZone": "%s"`, input),
							Detail:              detail,
						}
					}
					v.Zone, v.Text = zone, zone.Name()
					return v, nil
				},
				DisplayName: "TimeZone",
			},
			"datestyle": {
				Parse: func(d Definition, input string) (Value, error) {
					return ParseDateStyle(input, sqltype.DateStyle{}, sqltype.DateStyle{})
				},
				DisplayName:      "DateStyle",
				StartupParse:     parseDateStyleStartup,
				RestoreFileInput: restoreDateStyleInput,
				RecordFileInput:  recordDateStyleInput,
			},
			"intervalstyle": {
				DisplayName: "IntervalStyle",
			},
			"createrole_self_grant": {
				ParseString: func(d Definition, input string) (Value, error) {
					return parseCreateroleSelfGrant(input)
				},
			},
			"restrict_nonsystem_relation_kind": {
				ParseString: func(d Definition, input string) (Value, error) {
					return parseRestrictedRelationKinds(input)
				},
			},
			"search_path": {
				ParseString: func(d Definition, input string) (Value, error) {
					v := Value{Text: input}
					var err error
					v.Path, err = ParseIdentifierList(d.Name, input)
					if err != nil {
						return Value{}, err
					}
					return v, nil
				},
			},
			"client_encoding": {
				AfterNormalize: clientEncodingAfterNormalize,
			},
			"lc_messages": {
				Locale:            true,
				RejectEmptyLocale: true,
				AfterNormalize:    localeAfterNormalize,
			},
			"lc_monetary": {
				Locale:         true,
				AfterNormalize: localeAfterNormalize,
			},
			"lc_numeric": {
				Locale:         true,
				AfterNormalize: localeAfterNormalize,
			},
			"lc_time": {
				Locale:         true,
				AfterNormalize: localeAfterNormalize,
			},
			"default_with_oids": {
				BooleanCheck: func(d Definition, v Value) error {
					if v.Boolean {
						return sqlstate.New("0A000", "tables declared WITH OIDS are not supported")
					}
					return nil
				},
			},
			"auto_explain.log_level": {
				EnumAliases: map[string]string{"debug": "debug2"},
			},
			"unix_socket_permissions": {
				Format:     octalFormat,
				CurrentRaw: formatCurrent,
			},
			"log_file_mode": {
				Format:     octalFormat,
				CurrentRaw: formatCurrent,
			},
			"data_directory_mode": {
				Format:     octalFormat,
				CurrentRaw: formatCurrent,
			},
			"tcp_keepalives_count": {
				Format: rawFormat,
			},
			"tcp_keepalives_idle": {
				Format: rawFormat,
			},
			"tcp_keepalives_interval": {
				Format: rawFormat,
			},
			"tcp_user_timeout": {
				Format: rawFormat,
			},
			"archive_command": {
				CurrentRaw: disabledCurrentRaw,
			},
			"sort_mem": {
				AliasOf: "work_mem",
			},
			"vacuum_mem": {
				AliasOf: "maintenance_work_mem",
			},
			"ssl_ecdh_curve": {
				AliasOf: "ssl_groups",
			},
			"archive_mode": {
				EnumAliases: boolEnumAliases(),
			},
			"recovery_prefetch": {
				EnumAliases: boolEnumAliases(),
			},
			"synchronous_commit": {
				EnumAliases: boolEnumAliases(),
			},
			"wal_compression": {
				EnumAliases: map[string]string{
					"true": "pglz", "yes": "pglz", "1": "pglz", "on": "pglz",
					"false": "off", "no": "off", "0": "off",
				},
			},
			"wal_level": {
				EnumAliases: map[string]string{"archive": "replica", "hot_standby": "replica"},
				StartupOverride: func(d *Definition, startup Startup) {
					if startup.LogicalWAL {
						d.NativeStartup = &StartupDefault{Value: "logical", Source: "command line"}
					}
				},
			},
			"backslash_quote": {
				EnumAliases: map[string]string{
					"safe_encoding": "safe_encoding",
					"on":            "on", "true": "on", "yes": "on", "1": "on",
					"off": "off", "false": "off", "no": "off", "0": "off",
				},
			},
			"constraint_exclusion": {
				EnumAliases: map[string]string{
					"partition": "partition",
					"on":        "on", "true": "on", "yes": "on", "1": "on",
					"off": "off", "false": "off", "no": "off", "0": "off",
				},
			},
			"client_min_messages": {
				EnumAliases: map[string]string{"debug": "debug2"},
			},
			"autovacuum_work_mem": {
				Number: autovacuumWorkMemNumber,
			},
			"vacuum_buffer_usage_limit": {
				Number: vacuumBufferUsageLimitNumber,
			},
			"max_stack_depth": {
				Number: maxStackDepthNumber,
			},
			"io_max_concurrency": {
				Number: ioMaxConcurrencyNumber,
			},
			"commit_timestamp_buffers": {
				Number: multipleOf16Number,
			},
			"multixact_member_buffers": {
				Number: multipleOf16Number,
			},
			"multixact_offset_buffers": {
				Number: multipleOf16Number,
			},
			"notify_buffers": {
				Number: multipleOf16Number,
			},
			"serializable_buffers": {
				Number: multipleOf16Number,
			},
			"subtransaction_buffers": {
				Number: multipleOf16Number,
			},
			"transaction_buffers": {
				Number: multipleOf16Number,
			},
			"role": {
				Flags: flagNoResetAll | flagNoShowAll | flagNotInSample,
			},
			"session_authorization": {
				Flags: flagNoResetAll | flagNoShowAll | flagNotInSample,
			},
			"seed": {
				Flags: flagNoReset | flagNoResetAll | flagNoShowAll | flagNotInSample,
			},
			"default_transaction_read_only": {
				WritableMaintenance: true,
			},
			"log_statement_stats": {
				StatisticsCheck: statementStatisticsCheck,
			},
			"log_parser_stats": {
				StatisticsCheck: peerStatisticsCheck,
			},
			"log_planner_stats": {
				StatisticsCheck: peerStatisticsCheck,
			},
			"log_executor_stats": {
				StatisticsCheck: peerStatisticsCheck,
			},
			"config_file": {
				FileForbidden: configFileForbidden,
			},
			"temp_tablespaces": {
				StartupValidate: func(d Definition, input string) error {
					_, err := ParseIdentifierList(d.Name, input)
					return err
				},
			},
			"track_commit_timestamp": {
				StartupOverride: func(d *Definition, startup Startup) {
					if startup.TrackCommitTimestamps {
						d.BootDefault = "on"
					}
				},
			},
		}
	})
	return settingBehaviors[name]
}
