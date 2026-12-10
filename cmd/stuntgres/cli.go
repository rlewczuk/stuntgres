package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"stuntgres/internal/serverauth"
	"stuntgres/internal/serverref"
	"stuntgres/pgserver"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

type serveOptions struct {
	listen, dumpdir, logdir, userfile, pidfile string
	restore, verbose, background, querylog     bool
	references                                 map[string]serverref.Config // nil unless dual-backend mode is configured
	referenceTimeout                           time.Duration
	cluster                                    *pgserver.ClusterConfig
}
type cliCommand struct {
	command      string
	options      serveOptions
	username     string
	databases    []string
	grantsSet    bool
	postgresArgs []string
}

// errHelp reports that help was printed and no command should run.
var errHelp = errors.New("help requested")

const rootDescription = `stuntgres serves the embedded SQL engine over the PostgreSQL wire protocol:
protocol 3.0/3.2 simple and extended queries, prepared statements, portals and
streaming COPY over the bounded in-memory engine, with native SQL dumps.

Most commands resolve options in this order: command-line flag, STUNTGRES_<OPTION>
environment variable (for example STUNTGRES_LISTEN or STUNTGRES_USERFILE),
--config FILE (YAML, TOML or JSON keyed by long option names), default.
Filesystem paths resolve before daemonizing.
The postgres command uses PostgreSQL arguments and configuration instead.

WARNING: cleartext password authentication is used in userfile mode.
Neither mode offers TLS. Use loopback or a trusted protected network.`

const serveDescription = `serve runs in the foreground; start (or serve -b) reexecutes in the background.
Userfile mode (-u) defaults to 127.0.0.1:5434; -r requires -d.
Cluster mode (--cluster) uses SQL roles and databases and does not dump or restore.
It defaults to 127.0.0.1: using the effective port setting. Use --listen= and
--socket-dir for Unix-only operation. A bare port binds loopback in either mode.
-q requires -L and writes exact command-cycle responses to query.log.
--reference DB=URL (userfile, repeatable) and --reference-cluster URL (cluster)
require -q and compare responses to PostgreSQL. The cluster URL omits the
database path so each connection uses its selected database on the reference.
Without a URL password, PGPASSFILE or ~/.pgpass supplies it.`

// parseCLI resolves args, environment and the optional config file into a
// command without running it. Help output returns errHelp.
func parseCLI(args []string, out io.Writer) (cliCommand, error) {
	var command cliCommand
	cwd, err := os.Getwd()
	if err != nil {
		return command, err
	}
	root := newRootCommand(&command, filepath.Join(cwd, "stuntgres.pid"))
	root.SetArgs(args)
	root.SetOut(out)
	root.SetErr(out)
	if len(args) == 0 {
		_ = root.Help()
		return command, errors.New("a command is required")
	}
	if err := root.Execute(); err != nil {
		return command, err
	}
	if command.command == "" {
		return command, errHelp
	}
	return command, nil
}

func newRootCommand(command *cliCommand, pidfile string) *cobra.Command {
	root := &cobra.Command{
		Use:           "stuntgres",
		Short:         "PostgreSQL wire-protocol server for the stuntgres engine",
		Long:          rootDescription,
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.CompletionOptions.DisableDefaultCmd = true
	root.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return fmt.Errorf("%w (see %q)", err, cmd.CommandPath()+" --help")
	})
	for _, name := range []string{"serve", "start"} {
		root.AddCommand(newServeCommand(name, command, pidfile))
	}
	root.AddCommand(&cobra.Command{
		Use:                "postgres",
		Short:              "Run a PostgreSQL-style foreground server with persistent PGDATA",
		DisableFlagParsing: true,
		Run: func(_ *cobra.Command, args []string) {
			command.command, command.postgresArgs = "postgres", args
		},
	})
	root.AddCommand(newControlCommand("dump", "Request an asynchronous userfile database dump (SIGUSR1)", command, pidfile))
	root.AddCommand(newControlCommand("stop", "Stop the running server and wait for shutdown", command, pidfile))
	root.AddCommand(newPasswdCommand(command))
	return root
}

func newServeCommand(name string, command *cliCommand, pidfile string) *cobra.Command {
	short := "Serve in the foreground"
	if name == "start" {
		short = "Serve in the background and wait for readiness"
	}
	cmd := &cobra.Command{
		Use:   name + " (-u USERFILE | --cluster)",
		Short: short,
		Long:  serveDescription,
		Args:  cobra.NoArgs,
	}
	flags := cmd.Flags()
	flags.StringP(keyListen, "l", "127.0.0.1:5434", "listen address")
	flags.StringP(keyDumpdir, "d", "", "native SQL dump directory")
	flags.StringP(keyLogdir, "L", "", "JSONL log directory")
	flags.StringP(keyUserfile, "u", "", "password and database grant file")
	flags.StringP(keyPidfile, "p", pidfile, "PID ownership file")
	flags.BoolP(keyRestore, "r", false, "restore newest dumps")
	flags.BoolP(keyVerbose, "v", false, "enable DEBUG logs")
	flags.BoolP(keyBackground, "b", false, "run in background")
	flags.BoolP(keyQuerylog, "q", false, "log queries with exact responses")
	flags.StringArray(keyReference, nil, "compare database DB with PostgreSQL at URL (DB=URL, repeatable)")
	flags.String(keyReferenceTimeout, serverref.DefaultTimeout.String(), "longest wait for a reference response")
	flags.Bool(keyCluster, false, "serve one logical cluster with SQL role authentication")
	flags.String(keyBootstrapUser, "", "cluster bootstrap superuser (default postgres)")
	flags.String(keyBootstrapPassword, "", "cluster bootstrap password (prefer STUNTGRES_BOOTSTRAP_PASSWORD)")
	flags.String(keyBootstrapDatabase, "", "additional cluster bootstrap database")
	flags.String(keySocketDir, "", "directory for the cluster's Unix socket")
	flags.StringArray(keyHBA, nil, "ordered cluster authentication rule (repeatable; --hba= alone denies all)")
	flags.StringArrayP(keySetting, "c", nil, "cluster startup setting, name=value (repeatable)")
	flags.String(keyReferenceCluster, "", "compare each logical database on the reference server at URL")
	addConfigFlag(flags)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		options, err := resolveServeOptions(cmd.Flags())
		if err != nil {
			return err
		}
		options.background = options.background || name == "start"
		command.command, command.options = name, options
		return nil
	}
	return cmd
}

func newControlCommand(name, short string, command *cliCommand, pidfile string) *cobra.Command {
	cmd := &cobra.Command{Use: name, Short: short, Args: cobra.NoArgs}
	cmd.Flags().StringP(keyPidfile, "p", pidfile, "PID ownership file")
	addConfigFlag(cmd.Flags())
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		config, err := newConfig(cmd.Flags(), keyPidfile)
		if err != nil {
			return err
		}
		path, err := config.path(keyPidfile)
		if err != nil {
			return err
		}
		command.command, command.options.pidfile = name, path
		return nil
	}
	return cmd
}

func newPasswdCommand(command *cliCommand) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "passwd -u USERFILE [--databases DB1,DB2] USER",
		Short: "Set an account password and database grants",
		Long: `passwd prompts twice; existing grants are preserved unless --databases is given.
New accounts require --databases.`,
		Args: cobra.ExactArgs(1),
	}
	cmd.Flags().StringP(keyUserfile, "u", "", "password and database grant file")
	cmd.Flags().String("databases", "", "exact comma-separated database grants")
	addConfigFlag(cmd.Flags())
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		config, err := newConfig(cmd.Flags(), keyUserfile)
		if err != nil {
			return err
		}
		userfile, err := config.path(keyUserfile)
		if err != nil {
			return err
		}
		if userfile == "" {
			return errors.New("passwd requires -u USERFILE")
		}
		if err := serverauth.ValidName(args[0], false); err != nil {
			return err
		}
		command.grantsSet = cmd.Flags().Changed("databases")
		if command.grantsSet {
			list, _ := cmd.Flags().GetString("databases")
			command.databases = strings.Split(list, ",")
			if err := serverauth.ValidateGrants(command.databases); err != nil {
				return err
			}
		}
		command.command, command.username, command.options.userfile = "passwd", args[0], userfile
		return nil
	}
	return cmd
}

func addConfigFlag(flags *pflag.FlagSet) {
	flags.String(configFlag, "", "configuration file (YAML, TOML or JSON)")
}

func resolveServeOptions(flags *pflag.FlagSet) (serveOptions, error) {
	var options serveOptions
	config, err := newConfig(flags, serveKeys...)
	if err != nil {
		return options, err
	}
	for _, field := range []struct {
		key    string
		target *bool
	}{{keyRestore, &options.restore}, {keyVerbose, &options.verbose}, {keyBackground, &options.background}, {keyQuerylog, &options.querylog}} {
		if *field.target, err = config.boolean(field.key); err != nil {
			return options, err
		}
	}
	if options.listen, err = config.text(keyListen); err != nil {
		return options, err
	}
	for _, field := range []struct {
		key    string
		target *string
	}{{keyDumpdir, &options.dumpdir}, {keyLogdir, &options.logdir}, {keyUserfile, &options.userfile}, {keyPidfile, &options.pidfile}} {
		if *field.target, err = config.path(field.key); err != nil {
			return options, err
		}
	}
	clusterMode, err := config.boolean(keyCluster)
	if err != nil {
		return options, err
	}
	if clusterMode {
		if options.dumpdir != "" || options.restore {
			return options, errors.New("cluster mode does not support dump or restore")
		}
		if options.userfile != "" {
			return options, errors.New("cluster mode does not support a userfile")
		}
		if !config.values.IsSet(keyListen) {
			options.listen = "127.0.0.1:"
		}
		options.cluster, err = resolveClusterOptions(config)
		if err != nil {
			return options, err
		}
		if options.listen == "" && options.cluster.SocketDir == "" && !hasSocketDirectory(options.cluster.Settings) {
			return options, errors.New("cluster mode requires a TCP or Unix listen address")
		}
	} else {
		for _, key := range clusterKeys {
			if config.values.IsSet(key) {
				return options, fmt.Errorf("%s requires --cluster", key)
			}
		}
		if options.userfile == "" {
			return options, errors.New("serve/start requires -u USERFILE")
		}
		if options.restore && options.dumpdir == "" {
			return options, errors.New("restore requires a dump directory")
		}
	}
	if options.querylog && options.logdir == "" {
		return options, errors.New("querylog requires a log directory")
	}
	specs, err := config.list(keyReference)
	if err != nil {
		return options, err
	}
	if clusterMode {
		if len(specs) != 0 {
			return options, errors.New("cluster mode does not support --reference; use --reference-cluster")
		}
		if options.cluster.Reference != "" && !options.querylog {
			return options, errors.New("reference-cluster requires querylog")
		}
	} else {
		if options.references, err = serverref.ParseAll(specs); err != nil {
			return options, err
		}
		if options.references != nil && !options.querylog {
			return options, errors.New("reference requires querylog")
		}
	}
	timeout, err := config.text(keyReferenceTimeout)
	if err != nil {
		return options, err
	}
	if options.referenceTimeout, err = time.ParseDuration(timeout); err != nil {
		return options, fmt.Errorf("invalid %s value %q", keyReferenceTimeout, timeout)
	}
	if err := serverref.ValidateTimeout(options.referenceTimeout); err != nil {
		return options, err
	}
	options.listen, err = normalizeListen(options.listen, clusterMode)
	return options, err
}

func resolveClusterOptions(config commandConfig) (*pgserver.ClusterConfig, error) {
	cluster := &pgserver.ClusterConfig{}
	for _, field := range []struct {
		key    string
		target *string
	}{
		{keyBootstrapUser, &cluster.BootstrapUser},
		{keyBootstrapPassword, &cluster.BootstrapPassword},
		{keyBootstrapDatabase, &cluster.BootstrapDatabase},
		{keyReferenceCluster, &cluster.Reference},
	} {
		value, err := config.text(field.key)
		if err != nil {
			return nil, err
		}
		*field.target = value
	}
	var err error
	if cluster.SocketDir, err = config.path(keySocketDir); err != nil {
		return nil, err
	}
	if cluster.Settings, err = config.list(keySetting); err != nil {
		return nil, err
	}
	rules, err := config.list(keyHBA)
	if err != nil {
		return nil, err
	}
	if cluster.HBA, err = parseHBARules(rules); err != nil {
		return nil, err
	}
	return cluster, nil
}

func parseHBARules(rules []string) ([]pgserver.HBARule, error) {
	if rules == nil {
		return nil, nil
	}
	hba := make([]pgserver.HBARule, len(rules))
	for i, rule := range rules {
		fields := strings.Fields(rule)
		switch {
		case len(fields) == 4 && fields[0] == "local" && fields[1] == "all" && fields[2] == "all":
			hba[i] = pgserver.HBARule{Type: fields[0], Method: fields[3]}
		case len(fields) == 5 && fields[0] == "host" && fields[1] == "all" && fields[2] == "all":
			hba[i] = pgserver.HBARule{Type: fields[0], Address: fields[3], Method: fields[4]}
		default:
			return nil, fmt.Errorf("invalid hba rule %d: expected 'local all all METHOD' or 'host all all ADDRESS METHOD'", i+1)
		}
	}
	return hba, nil
}

// Only detect whether a Unix transport was requested; the server parses its
// directory GUC and checks it against SocketDir.
func hasSocketDirectory(settings []string) bool {
	for i := len(settings) - 1; i >= 0; i-- {
		name, value, ok := strings.Cut(settings[i], "=")
		if ok && strings.EqualFold(name, "unix_socket_directories") {
			return strings.TrimSpace(value) != ""
		}
	}
	return false
}

func normalizeListen(address string, cluster bool) (string, error) {
	if cluster && address == "" {
		return "", nil
	}
	if !strings.Contains(address, ":") {
		address = net.JoinHostPort("127.0.0.1", address)
	}
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		return "", fmt.Errorf("invalid listen address: %w", err)
	}
	if port == "" {
		if cluster {
			return address, nil
		}
		return "", errors.New("listen port is required")
	}
	for _, c := range port {
		if c < '0' || c > '9' {
			return "", errors.New("listen port must be numeric")
		}
	}
	n, err := strconv.Atoi(port)
	if err != nil || n > 65535 {
		return "", errors.New("listen port must be between 0 and 65535")
	}
	return address, nil
}

// serveArguments reconstructs the resolved configuration for the daemon.
// The bootstrap password and cluster reference URL travel only in its environment.
func serveArguments(options serveOptions) []string {
	args := []string{"serve", "--listen", options.listen, "--pidfile", options.pidfile}
	if options.cluster == nil {
		args = append(args, "--userfile", options.userfile)
	} else {
		cluster := options.cluster
		args = append(args, "--cluster")
		for _, field := range []struct{ key, value string }{
			{keyBootstrapUser, cluster.BootstrapUser},
			{keyBootstrapDatabase, cluster.BootstrapDatabase},
			{keySocketDir, cluster.SocketDir},
		} {
			if field.value != "" {
				args = append(args, "--"+field.key, field.value)
			}
		}
		if cluster.HBA != nil && len(cluster.HBA) == 0 {
			args = append(args, "--hba=")
		}
		for _, rule := range cluster.HBA {
			switch rule.Type {
			case "local":
				args = append(args, "--hba", "local all all "+rule.Method)
			case "host":
				args = append(args, "--hba", "host all all "+rule.Address+" "+rule.Method)
			}
		}
		for _, setting := range cluster.Settings {
			args = append(args, "--setting", setting)
		}
	}
	if options.dumpdir != "" {
		args = append(args, "--dumpdir", options.dumpdir)
	}
	if options.logdir != "" {
		args = append(args, "--logdir", options.logdir)
	}
	if options.restore {
		args = append(args, "--restore")
	}
	if options.verbose {
		args = append(args, "--verbose")
	}
	if options.querylog {
		args = append(args, "--querylog")
	}
	for _, spec := range serverref.Specs(options.references) {
		args = append(args, "--reference", spec)
	}
	return append(args, "--reference-timeout", options.referenceTimeout.String())
}

func runCLI(args []string) error {
	command, err := parseCLI(args, os.Stderr)
	if errors.Is(err, errHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	switch command.command {
	case "postgres":
		return runPostgres(command.postgresArgs, os.Stdout, os.Stderr)
	case "passwd":
		password, err := readPasswordPair(os.Stdin, os.Stderr)
		if err != nil {
			return err
		}
		return serverauth.UpdateAccount(command.options.userfile, command.username, password, command.databases, command.grantsSet)
	case "dump", "stop":
		return controlProcess(command.command, command.options.pidfile)
	case "serve", "start":
		if command.options.background {
			return background(command.options)
		}
		return runServe(command.options)
	}
	return errors.New("unreachable command")
}
