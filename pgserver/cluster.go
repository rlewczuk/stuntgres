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
	"stuntgres/internal/engine/settings"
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
}

type cluster struct {
	engine             *core.Engine
	hba                []hbaRule
	mockKey            [32]byte
	passwordEncryption string
	scramIterations    int
	port               int
	socketDir          string
	socketMode         os.FileMode
	bootstrapDatabase  string
	reference          *serverref.Config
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
	c.bootstrapDatabase, err = bootstrapDatabaseName(input.BootstrapDatabase)
	if err != nil {
		return nil, "", err
	}

	var host, bindPort string
	var fixedPort int
	if cfg.Listen != "" {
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
	assignments := input.Settings
	var hasPort, hasListen, hasSocketDir bool
	for _, assignment := range assignments {
		name, _, _ := strings.Cut(assignment, "=")
		switch settings.FoldName(name) {
		case "port":
			hasPort = true
		case "listen_addresses":
			hasListen = true
		case "unix_socket_directories":
			hasSocketDir = true
		}
	}
	if !hasPort && fixedPort != 0 {
		assignments = append(assignments, "port="+strconv.Itoa(fixedPort))
	}
	if !hasListen {
		addresses := host
		if cfg.Listen != "" && addresses == "" {
			addresses = "*"
		}
		assignments = append(assignments, "listen_addresses="+addresses)
	}
	if !hasSocketDir && input.SocketDir != "" {
		assignments = append(assignments, "unix_socket_directories="+formatSocketDir(input.SocketDir))
	}
	c.engine, err = engine.NewConfiguredCluster(ctx, core.Startup{
		BootstrapUser: input.BootstrapUser, BootstrapPassword: input.BootstrapPassword, Settings: assignments,
	})
	if err != nil {
		return nil, "", err
	}
	// Use the typed engine values; the adapter never reparses a numeric setting.
	defs := c.engine.Settings.Definitions()
	c.port = int(defs["port"].DefaultValue().Number)
	c.socketMode = os.FileMode(defs["unix_socket_permissions"].DefaultValue().Number)
	c.passwordEncryption = defs["password_encryption"].DefaultValue().Text
	c.scramIterations = int(defs["scram_iterations"].DefaultValue().Number)
	if fixedPort != 0 && fixedPort != c.port {
		return nil, "", errors.New("TCP listen port conflicts with startup setting port")
	}
	listen := cfg.Listen
	if listen != "" && bindPort == "" {
		listen = net.JoinHostPort(host, strconv.Itoa(c.port))
	}
	if hasSocketDir {
		c.socketDir, err = parseSocketDir(defs["unix_socket_directories"].DefaultValue().Text)
		if err != nil {
			return nil, "", err
		}
	} else {
		c.socketDir = input.SocketDir
	}
	if c.socketDir != "" {
		c.socketDir, err = absoluteSocketDir(c.socketDir)
		if err != nil {
			return nil, "", err
		}
	}
	if hasSocketDir && input.SocketDir != "" {
		dir, err := absoluteSocketDir(input.SocketDir)
		if err != nil {
			return nil, "", err
		}
		if dir != c.socketDir {
			return nil, "", errors.New("socket directory conflicts with startup setting unix_socket_directories")
		}
	}
	if c.bootstrapDatabase != "" && c.bootstrapDatabase != "postgres" {
		if err := createBootstrapDatabase(ctx, c.engine, c.bootstrapDatabase); err != nil {
			return nil, "", err
		}
	}
	return c, listen, nil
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

func absoluteSocketDir(dir string) (string, error) {
	if strings.HasPrefix(dir, "@") {
		return "", errors.New("Unix sockets require a filesystem directory, not an abstract socket")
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
