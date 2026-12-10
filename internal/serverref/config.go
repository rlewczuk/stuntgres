package serverref

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"stuntgres/internal/serverauth"
	"time"
)

const DefaultTimeout = 30 * time.Second

// Config is one --reference DB=URL entry: the stuntgres database that
// runs in dual-backend mode and the PostgreSQL connection it is compared with.
// It is immutable after parsing.
type Config struct {
	Spec        string // the original DB=URL argument, reproduced for the daemon child
	Database    string // stuntgres database
	Host, Port  string
	User        string
	Password    string
	PasswordSet bool
	DBName      string
	SSLMode     string
}

// Parse parses DB=postgres://user[:password]@host[:port][/dbname][?sslmode=MODE].
func Parse(spec string) (Config, error) {
	database, raw, ok := strings.Cut(spec, "=")
	if !ok || database == "" || raw == "" {
		return Config{}, errors.New("invalid reference: expected DB=URL")
	}
	if err := serverauth.ValidName(database, true); err != nil {
		return Config{}, fmt.Errorf("invalid reference database: %w", err)
	}
	c, err := parseURL(raw, database)
	if err != nil {
		return Config{}, err
	}
	c.Spec = spec
	return c, nil
}

// ParseCluster parses a reference authority shared by every logical database.
// The original URL and any database name are intentionally not retained.
func ParseCluster(raw string) (Config, error) {
	return parseURL(raw, "")
}

func parseURL(raw, database string) (Config, error) {
	invalid := func(message string) error {
		if database == "" {
			return fmt.Errorf("invalid cluster reference: %s", message)
		}
		return fmt.Errorf("invalid reference for database %q: %s", database, message)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return Config{}, invalid("malformed URL")
	}
	if u.Scheme != "postgres" && u.Scheme != "postgresql" {
		return Config{}, invalid("URL scheme must be postgres or postgresql")
	}
	if u.Opaque != "" || u.Fragment != "" {
		return Config{}, invalid("malformed URL")
	}
	c := Config{Database: database, Host: u.Hostname(), Port: u.Port(), SSLMode: "disable"}
	if c.Host == "" {
		return Config{}, invalid("host is required")
	}
	if c.Port == "" {
		c.Port = "5432"
	}
	if n, err := strconv.Atoi(c.Port); err != nil || n < 1 || n > 65535 {
		return Config{}, invalid("port must be between 1 and 65535")
	}
	if u.User == nil || u.User.Username() == "" {
		return Config{}, invalid("user is required")
	}
	c.User = u.User.Username()
	c.Password, c.PasswordSet = u.User.Password()
	c.DBName = strings.TrimPrefix(u.Path, "/")
	if database == "" && c.DBName != "" {
		return Config{}, invalid("URL must not name a database")
	}
	if c.DBName == "" {
		c.DBName = database
	}
	if strings.Contains(c.DBName, "/") {
		return Config{}, invalid("malformed database name")
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return Config{}, invalid("malformed query")
	}
	for key, values := range query {
		if key != "sslmode" {
			if database != "" {
				return Config{}, invalid(fmt.Sprintf("unsupported parameter %q", key))
			}
			return Config{}, invalid("unsupported parameter")
		}
		if len(values) != 1 {
			return Config{}, invalid("sslmode must be given once")
		}
		c.SSLMode = values[0]
	}
	switch c.SSLMode {
	case "disable", "require", "verify-full":
	default:
		return Config{}, invalid("sslmode must be disable, require or verify-full")
	}
	return c, nil
}

// ParseAll parses every --reference entry; each database may appear once.
func ParseAll(specs []string) (map[string]Config, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	references := make(map[string]Config, len(specs))
	for _, spec := range specs {
		c, err := Parse(spec)
		if err != nil {
			return nil, err
		}
		if _, exists := references[c.Database]; exists {
			return nil, fmt.Errorf("duplicate reference for database %q", c.Database)
		}
		references[c.Database] = c
	}
	return references, nil
}

// Specs returns the original entries in database order.
func Specs(references map[string]Config) []string {
	specs := make([]string, 0, len(references))
	for _, c := range references {
		specs = append(specs, c.Spec)
	}
	slices.Sort(specs)
	return specs
}

// Address is the reference host and port for dialing.
func (c *Config) Address() string { return net.JoinHostPort(c.Host, c.Port) }

// Display is the reference URL without its password, for operational logs.
func (c *Config) Display() string {
	u := url.URL{Scheme: "postgres", User: url.User(c.User), Host: c.Address(), Path: "/" + c.DBName}
	return u.String()
}

// ForDatabase derives a connection configuration from a cluster reference.
func (c Config) ForDatabase(name string) Config {
	c.Database, c.DBName = name, name
	return c
}

func ValidateTimeout(timeout time.Duration) error {
	if timeout <= 0 {
		return errors.New("reference timeout must be positive")
	}
	return nil
}
