package pgserver

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/serverref"
)

// ClusterConfig enables a single cluster which admits SQL-created roles and databases.
// A nil HBA uses SCRAM on all transports; an explicitly empty HBA denies all.
type ClusterConfig struct {
	BootstrapUser     string // empty: postgres
	BootstrapPassword string // empty: no password
	BootstrapDatabase string // empty: only the postgres database is created
	SocketDir         string // empty: no Unix socket unless selected by a startup setting
	Reference         string // optional PostgreSQL authority, with no database path
	HBA               []HBARule
	Settings          []string // ordered name=value assignments
	FileSettings      []FileSetting
	DataDir           string // Configured data directory and default state directory.
	StateDir          string // Optional override for physical state I/O only.
	ConfigFile        string // Selected configuration path; does not parse the file.
}

type cluster struct {
	engine            *core.Engine
	hba               []hbaRule
	mockKey           [32]byte
	port              int
	listenAddresses   string
	dataDir           string
	socketDir         string
	socketMode        os.FileMode
	bootstrapDatabase string
	reference         *serverref.Config
}

func prepareCluster(ctx context.Context, cfg Config) (*cluster, string, error) {
	if cfg.DumpDir != "" || cfg.Restore {
		return nil, "", errors.New("cluster mode does not support dump or restore")
	}
	if cfg.UserFile != "" || cfg.Accounts != nil {
		return nil, "", errors.New("cluster mode does not support userfile or accounts")
	}
	if len(cfg.References) != 0 {
		return nil, "", errors.New("cluster mode does not support per-database references")
	}
	if cfg.ReferenceTimeout < 0 {
		return nil, "", errors.New("reference timeout must be positive")
	}
	input := cfg.Cluster
	c := new(cluster)
	var err error
	if input.Reference != "" {
		if !cfg.QueryLog {
			return nil, "", errors.New("reference requires querylog")
		}
		ref, err := serverref.ParseCluster(input.Reference)
		if err != nil {
			return nil, "", err
		}
		c.reference = &ref
	}
	c.hba, err = parseHBA(input.HBA)
	if err != nil {
		return nil, "", err
	}
	if _, err = rand.Read(c.mockKey[:]); err != nil {
		return nil, "", err
	}

	var host, bindPort string
	var fixedPort int
	if !cfg.Postgres && cfg.Listen != "" {
		host, bindPort, err = net.SplitHostPort(cfg.Listen)
		if err != nil {
			return nil, "", err
		}
		if bindPort != "" {
			fixedPort, err = net.LookupPort("tcp", bindPort)
			if err != nil {
				return nil, "", err
			}
		}
	}
	startup, err := c.clusterStartup(cfg, fixedPort, host)
	if err != nil {
		return nil, "", err
	}
	if c.dataDir != "" {
		c.engine, err = loadClusterState(ctx, c.dataDir, startup)
		if err != nil {
			return nil, "", err
		}
	}
	fresh := c.engine == nil
	if fresh {
		c.bootstrapDatabase, err = bootstrapDatabaseName(input.BootstrapDatabase)
		if err != nil {
			return nil, "", err
		}
		startup.BootstrapUser = input.BootstrapUser
		startup.BootstrapPassword = input.BootstrapPassword
		c.engine, err = engine.NewConfiguredCluster(ctx, startup)
		if err != nil {
			return nil, "", err
		}
	}

	hasSocketDir := hasStartupSetting(input, "unix_socket_directories")
	listen, err := c.configureClusterListeners(cfg, fixedPort, host, bindPort, hasSocketDir)
	if err != nil {
		return nil, "", err
	}
	if fresh {
		if c.bootstrapDatabase != "" && c.bootstrapDatabase != "postgres" {
			if err := createBootstrapDatabase(ctx, c.engine, c.bootstrapDatabase); err != nil {
				return nil, "", err
			}
		}
		if c.dataDir != "" {
			if err := saveClusterState(ctx, c.dataDir, c.engine, nil); err != nil {
				return nil, "", err
			}
		}
	}
	return c, listen, nil
}

func (c *cluster) configureClusterListeners(cfg Config, fixedPort int, host, bindPort string, hasSocketDir bool) (string, error) {
	// Listener and authentication setup consume validated, typed values.
	defs := c.engine.Settings.Definitions()
	c.port = int(defs["port"].DefaultValue().Number)
	c.listenAddresses = defs["listen_addresses"].DefaultValue().Text
	c.socketMode = os.FileMode(defs["unix_socket_permissions"].DefaultValue().Number)
	if fixedPort != 0 && fixedPort != c.port {
		return "", errors.New("TCP listen port conflicts with startup setting port")
	}
	listen := cfg.Listen
	if cfg.Postgres {
		listen = ""
	} else if listen != "" && bindPort == "" {
		listen = net.JoinHostPort(host, strconv.Itoa(c.port))
	}
	var err error
	socket := defs["unix_socket_directories"]
	if cfg.Postgres || hasSocketDir {
		c.socketDir, err = parseSocketDir(socket.DefaultValue().Text)
		if err != nil {
			return "", socketSettingError(socket, err)
		}
	} else {
		c.socketDir = cfg.Cluster.SocketDir
	}
	var socketBase string
	if cfg.Postgres {
		socketBase = cfg.Cluster.DataDir
	}
	if c.socketDir != "" {
		c.socketDir, err = absoluteSocketDir(c.socketDir, socketBase)
		if err != nil {
			return "", socketSettingError(socket, err)
		}
	}
	if !cfg.Postgres && hasSocketDir && cfg.Cluster.SocketDir != "" {
		dir, err := absoluteSocketDir(cfg.Cluster.SocketDir, "")
		if err != nil {
			return "", err
		}
		if dir != c.socketDir {
			return "", errors.New("socket directory conflicts with startup setting unix_socket_directories")
		}
	}
	return listen, nil
}

func bootstrapDatabaseName(name string) (string, error) {
	if strings.ContainsRune(name, 0) || !utf8.ValidString(name) {
		return "", errors.New("invalid bootstrap database name")
	}
	if len(name) > 63 {
		end := 63
		for !utf8.RuneStart(name[end]) {
			end--
		}
		name = name[:end]
	}
	return name, nil
}

func formatSocketDir(dir string) string {
	if strings.TrimSpace(dir) != dir || strings.ContainsAny(dir, ",\"") {
		return quoteIdentifier(dir)
	}
	return dir
}

func parseSocketDir(value string) (string, error) {
	dir := strings.TrimSpace(value)
	if len(dir) >= 2 && dir[0] == '"' && dir[len(dir)-1] == '"' {
		decoded := strings.ReplaceAll(dir[1:len(dir)-1], `""`, `"`)
		if quoteIdentifier(decoded) == dir && decoded != "" {
			return decoded, nil
		}
	} else if !strings.ContainsAny(dir, ",\"") {
		return dir, nil
	}
	return "", errors.New("unix_socket_directories must name one filesystem directory")
}

func absoluteSocketDir(dir, relativeTo string) (string, error) {
	if strings.HasPrefix(dir, "@") {
		return "", errors.New("Unix sockets require a filesystem directory, not an abstract socket")
	}
	if relativeTo != "" && !filepath.IsAbs(dir) {
		dir = filepath.Join(relativeTo, dir)
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", &os.PathError{Op: "use Unix socket directory", Path: dir, Err: errors.New("not a directory")}
	}
	return dir, nil
}
