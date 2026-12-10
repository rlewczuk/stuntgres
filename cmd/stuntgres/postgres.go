package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"stuntgres/internal/engine/settings"
	"stuntgres/internal/sqlstate"
	"stuntgres/pgserver"
)

const postgresUsage = `Usage: stuntgres postgres [-D DATADIR] [OPTIONS]

  -c NAME=VALUE, --NAME=VALUE   set a server parameter
  -p PORT, -h ADDRESS, -k DIR   select TCP and Unix socket listeners
  -N CONNECTIONS, -B BUFFERS, -S MEMORY
                               set max_connections, shared_buffers, work_mem
  -F                           disable fsync
  -i                           listen on all TCP addresses
  -d LEVEL                     set startup logging options
  -L LOGDIR                    also write stuntgres JSONL logs
  --username USER, --pwfile FILE
                               bootstrap an uninitialized data directory
  --bootstrap-user USER, --bootstrap-password PASSWORD, --bootstrap-database DB
  --hba RULE                   replace the default auth rules (repeatable)
  -V, --version                print the native server version and exit
  --help                       show this help and exit
`

// A value can be explicitly empty and still win over an environment default.
type postgresValue struct {
	text string
	set  bool
}

func (v postgresValue) or(fallback string) string {
	if v.set {
		return v.text
	}
	return fallback
}

type postgresOptions struct {
	started             time.Time
	directory, user, db postgresValue
	password            postgresValue
	passwordIsFile      bool
	probe, logDir       string
	settings, hba       []string
}

// Keep one ordered stream of GUC assignments, irrespective of how each was spelled.
func parsePostgresOptions(args []string, started time.Time) (postgresOptions, error) {
	opts := postgresOptions{started: started}
	for len(args) != 0 {
		arg := args[0]
		args = args[1:]
		switch arg {
		case "--help", "-V", "--version":
			opts.probe = arg
			return opts, nil
		}
		if long, ok := strings.CutPrefix(arg, "--"); ok && long != "" {
			name, value, assigned := strings.Cut(long, "=")
			switch name {
			case "username", "pwfile", keyBootstrapUser, keyBootstrapPassword, keyBootstrapDatabase, keyHBA:
				if !assigned {
					if len(args) == 0 {
						return opts, fmt.Errorf("option --%s requires a value", name)
					}
					value, args = args[0], args[1:]
				}
				switch name {
				case "username", keyBootstrapUser:
					opts.user = postgresValue{value, true}
				case "pwfile", keyBootstrapPassword:
					opts.password = postgresValue{value, true}
					opts.passwordIsFile = name == "pwfile"
				case keyBootstrapDatabase:
					opts.db = postgresValue{value, true}
				case keyHBA:
					opts.hba = append(opts.hba, value)
				}
			default:
				if !assigned || name == "" {
					return opts, fmt.Errorf("option %q requires a name and value", arg)
				}
				opts.addSetting(name, value)
			}
			continue
		}
		if len(arg) < 2 || arg[0] != '-' || arg == "--" {
			return opts, fmt.Errorf("invalid command-line argument %q", arg)
		}
		for flags := arg[1:]; len(flags) != 0; flags = flags[1:] {
			flag := flags[0]
			switch flag {
			case 'F':
				opts.addSetting("fsync", "off")
				continue
			case 'i':
				opts.addSetting("listen_addresses", "*")
				continue
			case 'V':
				opts.probe = "-V"
				return opts, nil
			case 'c', 'D', 'd', 'p', 'k', 'h', 'N', 'B', 'S', 'L':
			default:
				return opts, fmt.Errorf("invalid option -%c", flag)
			}
			value := flags[1:]
			if value == "" {
				if len(args) == 0 {
					return opts, fmt.Errorf("option -%c requires a value", flag)
				}
				value, args = args[0], args[1:]
			}
			if err := opts.setShortOption(flag, value); err != nil {
				return opts, err
			}
			break
		}
	}
	return opts, nil
}

func (o *postgresOptions) setShortOption(flag byte, value string) error {
	switch flag {
	case 'D':
		o.directory = postgresValue{value, true}
	case 'L':
		o.logDir = value
	case 'c':
		name, setting, ok := strings.Cut(value, "=")
		if !ok || name == "" {
			return errors.New("option -c requires NAME=VALUE")
		}
		o.addSetting(name, setting)
	case 'd':
		level, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("invalid debug level %q", value)
		}
		if level <= 0 {
			o.addSetting("log_min_messages", "notice")
			break
		}
		o.addSetting("log_min_messages", "debug"+strconv.Itoa(level))
		o.settings = append(o.settings, "log_connections=all", "log_disconnections=on")
		for i, assignment := range [...]string{"log_statement=all", "debug_print_parse=on", "debug_print_plan=on", "debug_print_rewritten=on"} {
			if level >= i+2 {
				o.settings = append(o.settings, assignment)
			}
		}
	case 'p':
		o.addSetting("port", value)
	case 'k':
		o.addSetting("unix_socket_directories", value)
	case 'h':
		o.addSetting("listen_addresses", value)
	case 'N':
		o.addSetting("max_connections", value)
	case 'B':
		o.addSetting("shared_buffers", value)
	case 'S':
		o.addSetting("work_mem", value)
	}
	return nil
}

func (o *postgresOptions) addSetting(name, value string) {
	o.settings = append(o.settings, strings.ReplaceAll(name, "-", "_")+"="+value)
}

func (o postgresOptions) hbaRules() ([]pgserver.HBARule, error) {
	rules := o.hba
	if rules == nil {
		if value := os.Getenv(configVariable(keyHBA)); value != "" {
			rules = []string{value}
		} else {
			return []pgserver.HBARule{
				{Type: "local", Method: "trust"},
				{Type: "host", Address: "127.0.0.1/32", Method: "trust"},
				{Type: "host", Address: "::1/128", Method: "trust"},
				{Type: "host", Address: "all", Method: "scram-sha-256"},
			}, nil
		}
	}
	if len(rules) == 1 && rules[0] == "" {
		return []pgserver.HBARule{}, nil
	}
	return parseHBARules(rules)
}

func (o postgresOptions) bootstrap(cfg *pgserver.ClusterConfig) error {
	cfg.BootstrapUser = o.user.or(postgresEnv(keyBootstrapUser, "POSTGRES_USER"))
	if cfg.BootstrapUser == "" {
		cfg.BootstrapUser = "postgres"
	}
	cfg.BootstrapDatabase = o.db.or(postgresEnv(keyBootstrapDatabase, "POSTGRES_DB"))
	if cfg.BootstrapDatabase == "" {
		cfg.BootstrapDatabase = cfg.BootstrapUser
	}
	password := o.password.text
	file := o.passwordIsFile
	if !o.password.set {
		password = os.Getenv(configVariable(keyBootstrapPassword))
		if password == "" {
			password = os.Getenv("POSTGRES_PASSWORD")
			if path := os.Getenv("POSTGRES_PASSWORD_FILE"); path != "" {
				if password != "" {
					return errors.New("POSTGRES_PASSWORD and POSTGRES_PASSWORD_FILE are mutually exclusive")
				}
				password, file = path, true
			}
		}
	}
	if file {
		var err error
		password, err = readPostgresPassword(password)
		if err != nil {
			return err
		}
	}
	cfg.BootstrapPassword = password
	return nil
}

func postgresEnv(key, fallback string) string {
	if value := os.Getenv(configVariable(key)); value != "" {
		return value
	}
	return os.Getenv(fallback)
}

func readPostgresPassword(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open bootstrap password file: %w", err)
	}
	defer f.Close()
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil && err != io.EOF {
		return "", fmt.Errorf("read bootstrap password file: %w", err)
	}
	if len(line) == 0 {
		return "", errors.New("bootstrap password file contains no password")
	}
	return strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"), nil
}

// postgres reports its own diagnostics; main only supplies the exit status.
type postgresExitError struct{ error }

func runPostgres(args []string, out, stderr io.Writer) error {
	log := postgresLog{stderr, os.Getpid()}
	opts, err := parsePostgresOptions(args, time.Now())
	if err == nil {
		switch opts.probe {
		case "--help":
			_, err = io.WriteString(out, postgresUsage)
		case "-V", "--version":
			version := settings.NewRegistry(nil, false).Definitions()["server_version"].DefaultValue().Text
			_, err = fmt.Fprintln(out, "postgres (PostgreSQL)", version)
		default:
			var conf postgresConfig
			conf, err = opts.configuration()
			if err == nil {
				err = runPostgresServer(opts, conf, log)
			}
		}
	}
	if err == nil {
		return nil
	}
	if err == errPostgresConfigPath || err == errPostgresDataPath {
		fmt.Fprintln(stderr, err)
	} else {
		log.startupErrors(err)
	}
	return postgresExitError{err}
}

type postgresLog struct {
	out io.Writer
	pid int
}

func (l postgresLog) print(severity, message string) {
	fmt.Fprintf(l.out, "%s [%d] %s:  %s\n", time.Now().Format("2006-01-02 15:04:05.000 MST"), l.pid, severity, message)
}

func (l postgresLog) startupErrors(err error) {
	var conf *postgresConfigError
	if errors.As(err, &conf) {
		l.diagnostics("LOG", conf.err)
		l.print("FATAL", fmt.Sprintf("configuration file %q contains errors", conf.file))
		return
	}
	var setting *pgserver.FileSettingError
	if errors.As(err, &setting) {
		l.diagnostics("LOG", err)
		l.print("FATAL", fmt.Sprintf("configuration file %q contains errors", setting.File))
		return
	}
	l.diagnostics("FATAL", err)
}

func (l postgresLog) diagnostics(severity string, err error) {
	if many, ok := err.(interface{ Unwrap() []error }); ok {
		for _, cause := range many.Unwrap() {
			l.diagnostics(severity, cause)
		}
		return
	}
	var file *pgserver.FileSettingError
	if errors.As(err, &file) {
		l.print(severity, file.Error())
		return
	}
	l.print(severity, postgresMessage(err))
}

func postgresMessage(err error) string {
	var diag *sqlstate.Error
	if errors.As(err, &diag) {
		return diag.Message
	}
	return err.Error()
}
