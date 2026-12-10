package pgserver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/settings"
)

// FileSetting is a parsed configuration assignment and its source location.
type FileSetting struct {
	Name, Value, File string
	Line              int
}

// FileSettingError reports a rejected file assignment with its location.
type FileSettingError = settings.FileSettingError

func clusterFileSettings(file []FileSetting) []settings.FileSetting {
	if len(file) == 0 {
		return nil
	}
	settingsFile := make([]settings.FileSetting, len(file))
	for i, line := range file {
		settingsFile[i] = settings.FileSetting(line)
	}
	return settingsFile
}

func hasStartupSetting(cfg *ClusterConfig, name string) bool {
	for _, option := range cfg.Settings {
		key, _, _ := strings.Cut(option, "=")
		if settings.FoldName(key) == name {
			return true
		}
	}
	for _, option := range cfg.FileSettings {
		if settings.FoldName(option.Name) == name {
			return true
		}
	}
	return false
}

func (c *cluster) clusterStartup(cfg Config, fixedPort int, host string) (core.Startup, error) {
	input := cfg.Cluster
	argv := input.Settings
	options := settings.ClusterOptions{File: clusterFileSettings(input.FileSettings), Reload: true}
	if cfg.Postgres {
		if port := os.Getenv("PGPORT"); port != "" {
			options.Fallback = append(options.Fallback, settings.StartupOption{Name: "port", Value: port, Source: "environment variable"})
		}
		if input.SocketDir != "" {
			options.Fallback = append(options.Fallback, settings.StartupOption{Name: "unix_socket_directories", Value: formatSocketDir(input.SocketDir), Source: "override"})
		}
	} else {
		if fixedPort != 0 && !hasStartupSetting(input, "port") {
			argv = append(argv, "port="+strconv.Itoa(fixedPort))
		}
		if !hasStartupSetting(input, "listen_addresses") {
			addresses := host
			if cfg.Listen != "" && addresses == "" {
				addresses = "*"
			}
			argv = append(argv, "listen_addresses="+addresses)
		}
		if input.SocketDir != "" && !hasStartupSetting(input, "unix_socket_directories") {
			argv = append(argv, "unix_socket_directories="+formatSocketDir(input.SocketDir))
		}
	}
	if input.DataDir != "" {
		dir, err := filepath.Abs(input.DataDir)
		if err != nil {
			return core.Startup{}, err
		}
		c.dataDir = dir
		options.Overrides = append(options.Overrides, settings.StartupOption{Name: "data_directory", Value: dir, Source: "override"})
	}
	if input.StateDir != "" {
		dir, err := filepath.Abs(input.StateDir)
		if err != nil {
			return core.Startup{}, err
		}
		c.dataDir = dir
	}
	if input.ConfigFile != "" {
		path, err := filepath.Abs(input.ConfigFile)
		if err != nil {
			return core.Startup{}, err
		}
		options.Overrides = append(options.Overrides, settings.StartupOption{Name: "config_file", Value: path, Source: "override"})
	}
	return core.Startup{Settings: argv, SettingOptions: options}, nil
}

func socketSettingError(socket settings.Definition, err error) error {
	if source := socket.NativeStartup; source != nil && source.Source == settings.SourceFile {
		return &FileSettingError{File: source.File, Line: source.Line, Err: err}
	}
	return err
}

// Reload replaces the parsed configuration file of a running cluster. Invalid
// names reject the whole image. Invalid values and postmaster-only changes are
// reported without dropping independent valid changes or displacing argv.
func (s *Server) Reload(ctx context.Context, file []FileSetting) error {
	s.mu.Lock()
	if s.stage != stageRunning || s.terminal != terminalNone || s.cluster == nil {
		s.mu.Unlock()
		return errors.New("server Reload requires a running cluster")
	}
	registry := s.cluster.engine.Settings
	s.mu.Unlock()
	return registry.Reload(ctx, clusterFileSettings(file))
}
