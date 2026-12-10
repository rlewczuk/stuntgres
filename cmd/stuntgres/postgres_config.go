package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"stuntgres/internal/engine/settings"
	"stuntgres/pgserver"
)

var (
	errPostgresConfigPath = errors.New("postgres does not know where to find the server configuration file.")
	errPostgresDataPath   = errors.New("postgres does not know where to find the database system data.")
)

type postgresConfig struct {
	dataDir, file string
	optional      bool
	settings      []pgserver.FileSetting
}

func (o postgresOptions) configuration() (postgresConfig, error) {
	dir := o.directory.or(os.Getenv("PGDATA"))
	file, explicit := lastPostgresOption(o.settings, "config_file")
	if !explicit {
		if dir == "" {
			return postgresConfig{}, errPostgresConfigPath
		}
		file = filepath.Join(dir, "postgresql.conf")
	} else if file == "" {
		return postgresConfig{}, errPostgresConfigPath
	}
	file, err := filepath.Abs(file)
	if err != nil {
		return postgresConfig{}, err
	}
	conf := postgresConfig{file: file, optional: !explicit}
	conf.settings, err = conf.read()
	if err != nil {
		return postgresConfig{}, err
	}
	if arg, ok := lastPostgresOption(o.settings, "data_directory"); ok {
		dir = arg
	} else {
		for i := len(conf.settings) - 1; i >= 0; i-- {
			if settings.FoldName(conf.settings[i].Name) == "data_directory" {
				dir = conf.settings[i].Value
				break
			}
		}
	}
	if dir == "" {
		return postgresConfig{}, errPostgresDataPath
	}
	conf.dataDir, err = filepath.Abs(dir)
	return conf, err
}

func lastPostgresOption(assignments []string, name string) (string, bool) {
	for i := len(assignments) - 1; i >= 0; i-- {
		key, value, _ := strings.Cut(assignments[i], "=")
		if settings.FoldName(key) == name {
			return value, true
		}
	}
	return "", false
}

type postgresConfigError struct {
	file string
	err  error
}

func (e *postgresConfigError) Error() string { return e.err.Error() }
func (e *postgresConfigError) Unwrap() error { return e.err }

func (c postgresConfig) read() ([]pgserver.FileSetting, error) {
	f, err := os.Open(c.file)
	if err != nil {
		if c.optional && errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("could not access the server configuration file %q: %w", c.file, err)
	}
	defer f.Close()
	var image []pgserver.FileSetting
	var diagnostics []error
	reader := bufio.NewReader(f)
	for number := 1; ; number++ {
		line, err := reader.ReadString('\n')
		if err != nil && err != io.EOF {
			return nil, fmt.Errorf("could not read the server configuration file %q: %w", c.file, err)
		}
		setting, syntax := parsePostgresConfigLine(c.file, number, strings.TrimSuffix(line, "\n"))
		if syntax != nil {
			diagnostics = append(diagnostics, syntax)
		} else if setting.Name != "" {
			image = append(image, setting)
		}
		if err == io.EOF {
			break
		}
	}
	if len(diagnostics) != 0 {
		return nil, &postgresConfigError{c.file, errors.Join(diagnostics...)}
	}
	return image, nil
}

const postgresConfigSpace = " \t\r"

func parsePostgresConfigLine(file string, number int, line string) (pgserver.FileSetting, error) {
	line = strings.TrimLeft(line, postgresConfigSpace)
	if line == "" || line[0] == '#' {
		return pgserver.FileSetting{}, nil
	}
	syntax := func(near string) (pgserver.FileSetting, error) {
		if near == "" || near[0] == '#' {
			return pgserver.FileSetting{}, fmt.Errorf("syntax error in file %q line %d, near end of line", file, number)
		}
		return pgserver.FileSetting{}, fmt.Errorf("syntax error in file %q line %d, near token %q", file, number, near)
	}
	end := postgresConfigNameEnd(line)
	if end == 0 {
		return syntax(line[:1])
	}
	name := line[:end]
	input := strings.TrimLeft(line[end:], postgresConfigSpace)
	if rest, assigned := strings.CutPrefix(input, "="); assigned {
		input = strings.TrimLeft(rest, postgresConfigSpace)
	}
	if input == "" || input[0] == '#' {
		return syntax(input)
	}
	var value string
	var rest string
	if input[0] == '\'' {
		var ok bool
		value, rest, ok = parsePostgresConfigQuote(input)
		if !ok || strings.ContainsRune(value, 0) {
			return syntax("'")
		}
	} else {
		end := strings.IndexAny(input, postgresConfigSpace+"#")
		if end == -1 {
			end = len(input)
		}
		value, rest = input[:end], input[end:]
		if !postgresUnquotedValue.MatchString(value) {
			return syntax(value)
		}
	}
	if rest = strings.TrimLeft(rest, postgresConfigSpace); rest != "" && rest[0] != '#' {
		end := strings.IndexAny(rest, postgresConfigSpace+"#")
		if end == -1 {
			end = len(rest)
		}
		return syntax(rest[:end])
	}
	switch settings.FoldName(name) {
	case "include", "include_if_exists", "include_dir":
		return pgserver.FileSetting{}, fmt.Errorf("unsupported configuration directive %q in file %q line %d", name, file, number)
	}
	return pgserver.FileSetting{Name: name, Value: value, File: file, Line: number}, nil
}

// Bare values are identifiers/paths beginning with a letter, or numeric
// tokens (with an optional integer unit). Quote lists, whitespace and #.
var postgresUnquotedValue = regexp.MustCompile(`^(?:[A-Za-z_\x{80}-\x{10FFFF}][A-Za-z0-9_\x{80}-\x{10FFFF}.:/-]*|[+-]?(?:(?:[0-9]+|0x[0-9a-fA-F]+)[A-Za-z]*|[0-9]*\.[0-9]*(?:[Ee][+-]?[0-9]+)?))$`)

func postgresConfigNameEnd(line string) int {
	start := func(c byte) bool { return c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= 128 }
	if !start(line[0]) {
		return 0
	}
	for i := 1; i < len(line); i++ {
		c := line[i]
		if start(c) || c >= '0' && c <= '9' {
			continue
		}
		if c == '.' && i+1 < len(line) && start(line[i+1]) {
			i++
			continue
		}
		return i
	}
	return len(line)
}

func parsePostgresConfigQuote(input string) (value, rest string, ok bool) {
	var decoded strings.Builder
	start := 1
	for i := 1; i < len(input); i++ {
		switch input[i] {
		case '\'':
			if i+1 == len(input) || input[i+1] != '\'' {
				if start == 1 {
					return input[start:i], input[i+1:], true
				}
				decoded.WriteString(input[start:i])
				return decoded.String(), input[i+1:], true
			}
			decoded.WriteString(input[start:i])
			decoded.WriteByte('\'')
			i++
			start = i + 1
		case '\\':
			if i+1 == len(input) {
				return "", "", false
			}
			decoded.WriteString(input[start:i])
			i++
			c := input[i]
			switch c {
			case 'b':
				c = '\b'
			case 'f':
				c = '\f'
			case 'n':
				c = '\n'
			case 'r':
				c = '\r'
			case 't':
				c = '\t'
			case '0', '1', '2', '3', '4', '5', '6', '7':
				c -= '0'
				for last := i + 2; i < last && i+1 < len(input) && input[i+1] >= '0' && input[i+1] <= '7'; {
					i++
					c = c*8 + input[i] - '0'
				}
			}
			decoded.WriteByte(c)
			start = i + 1
		}
	}
	return "", "", false
}
