package settings

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"sync/atomic"
	"time"

	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

const (
	SourceFile        = "configuration file"
	SourceCommandLine = "command line"
)

// FileSetting is one parsed configuration assignment and its source location.
type FileSetting struct {
	Name, Value, File string
	Line              int
}

// FileSettingError retains the parsed assignment's location for process diagnostics.
type FileSettingError struct {
	File string
	Line int
	Err  error
}

func (e *FileSettingError) Error() string {
	message := e.Err.Error()
	var diagnostic *sqlstate.Error
	if errors.As(e.Err, &diagnostic) {
		message = diagnostic.Message
	}
	if e.File == "" {
		return message
	}
	return fmt.Sprintf("%s in file %q line %d", message, e.File, e.Line)
}

func (e *FileSettingError) Unwrap() error { return e.Err }

func (f FileSetting) diagnostic(err error) error {
	return &FileSettingError{File: f.File, Line: f.Line, Err: err}
}

// StartupOption supplies a server-selected default or resolved path.
type StartupOption struct{ Name, Value, Source string }

// ClusterOptions adds configuration-file values around the existing argv layer.
type ClusterOptions struct {
	File      []FileSetting
	Fallback  []StartupOption // Lower than the file (for example, PGPORT).
	Overrides []StartupOption // Resolved paths fixed after config discovery.
	Reload    bool
}

type startupPlaceholder struct {
	value  Value
	origin StartupDefault
}

// clusterSettings owns the file-independent baseline and the parsed higher
// priority argv/path layer. All configured engines and their templates share
// this holder; each reader borrows one immutable image from it at a time.
type clusterSettings struct {
	baseline Registry
	fixed    map[string]bool
	current  atomic.Pointer[Registry]
}

// WithClusterOptions validates and combines startup settings before publication.
func (r Registry) WithClusterOptions(argv []string, options ClusterOptions) (Registry, error) {
	if len(options.File) == 0 && len(options.Fallback) == 0 && len(options.Overrides) == 0 && !options.Reload {
		return r.WithStartupOptions(argv)
	}
	image := newStartupImage(r)
	for _, v := range options.Fallback {
		if err := image.apply(v.Name, v.Value, StartupDefault{Source: v.Source}); err != nil {
			return Registry{}, err
		}
	}
	base, err := image.registry.WithStartupOptions(argv)
	if err != nil {
		return Registry{}, err
	}
	image = newStartupImage(base)
	fixed := make(map[string]bool, len(argv)+len(options.Overrides))
	for _, assignment := range argv {
		name, _, _ := strings.Cut(assignment, "=")
		fixed[FoldName(name)] = true
	}
	for _, v := range options.Overrides {
		if err := image.apply(v.Name, v.Value, StartupDefault{Source: v.Source}); err != nil {
			return Registry{}, err
		}
		fixed[FoldName(v.Name)] = true
	}
	live := &clusterSettings{baseline: image.registry, fixed: fixed}
	current, err, _ := live.fileImage(nil, options.File)
	if err != nil {
		return Registry{}, err
	}
	if options.Reload {
		current.loadTime = time.Now()
		live.current.Store(&current)
		registry := current
		registry.live = live
		return registry, nil
	}
	return current, nil
}

// Current returns one immutable image for an entire session settings operation.
func (r Registry) Current() Registry {
	if r.live != nil {
		return *r.live.current.Load()
	}
	return r
}

// Reloadable reports whether a registry owns a live cluster publication.
func (r Registry) Reloadable() bool { return r.live != nil }

// SameImage compares the identity of the definitions and reset defaults.
func (r Registry) SameImage(other Registry) bool { return r.defaults == other.defaults }

// LoadTime reports when this image was accepted, including value-identical reloads.
func (r Registry) LoadTime() time.Time { return r.loadTime }

// DateStyleInput is the unexpanded text of this image's DateStyle file assignment.
func (r Registry) DateStyleInput() string { return r.dateStyleInput }

// Reload replaces the file layer, preserving argv and the previous values of
// independently rejected entries. A CAS keeps concurrent calls linearizable.
func (r Registry) Reload(ctx context.Context, file []FileSetting) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		old := r.live.current.Load()
		next, diagnostic, publish := r.live.fileImage(old, file)
		if !publish {
			return diagnostic
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		next.loadTime = time.Now()
		if r.live.current.CompareAndSwap(old, &next) {
			return diagnostic
		}
	}
}

func (c *clusterSettings) fileImage(old *Registry, file []FileSetting) (Registry, error, bool) {
	last := make(map[string]int, len(file))
	var diagnostics []error
	for i, f := range file {
		key := FoldName(f.Name)
		if _, ok := c.baseline.definitions[key]; !ok && !CustomName(f.Name) {
			_, err := c.baseline.Lookup(f.Name)
			diagnostics = append(diagnostics, f.diagnostic(err))
			continue
		}
		last[key] = i
	}
	if len(diagnostics) != 0 {
		return Registry{}, errors.Join(diagnostics...), false
	}

	image := newStartupImage(c.baseline)
	if old != nil {
		// Deletions fall back before assignments are processed. Entries still
		// present take part in ordered checks with their previous values until
		// their own assignments succeed.
		for _, key := range [...]string{"log_statement_stats", "log_parser_stats", "log_planner_stats", "log_executor_stats"} {
			if _, present := last[key]; present {
				image.retain(*old, key)
			}
		}
	}
	for i, f := range file {
		key := FoldName(f.Name)
		if last[key] != i {
			continue
		}
		d, known := c.baseline.definitions[key]
		if key == "config_file" {
			diagnostics = append(diagnostics, f.diagnostic(sqlstate.New("55P02", `parameter "config_file" cannot be set in the configuration file`)))
			continue
		}
		var style sqltype.DateStyle
		if key == "datestyle" {
			style = d.DefaultValue().DateStyle
			if old != nil {
				style = old.definitions[key].DefaultValue().DateStyle
			}
		}
		v, err := image.parse(d, known, f.Name, f.Value, style)
		if err != nil {
			if old != nil {
				image.retain(*old, key)
				if key == "datestyle" {
					image.registry.dateStyleInput = old.dateStyleInput
				}
			}
			diagnostics = append(diagnostics, f.diagnostic(err))
			continue
		}
		origin := StartupDefault{Source: SourceFile, File: f.File, Line: f.Line}
		if old != nil && known && d.Access == StartupOnly {
			before := old.definitions[key]
			if !reflect.DeepEqual(before.DefaultValue(), v) {
				before.PendingRestart = true
				image.setDefinition(before)
				diagnostics = append(diagnostics, f.diagnostic(restartRequired(d)))
				continue
			}
			// A reload can relocate an existing file assignment but cannot
			// change a postmaster parameter's effective source.
			if before.NativeStartup != nil && before.NativeStartup.Source == SourceFile {
				image.install(key, d, known, v, origin)
			}
			continue
		}
		if !c.fixed[key] {
			image.install(key, d, known, v, origin)
			if key == "datestyle" {
				image.registry.dateStyleInput = f.Value
			}
		}
	}
	if old != nil {
		for _, key := range old.order {
			before := old.definitions[key]
			if _, inFile := last[key]; inFile || before.Access != StartupOnly || before.NativeStartup == nil || before.NativeStartup.Source != SourceFile {
				continue
			}
			before.PendingRestart = true
			image.setDefinition(before)
			diagnostics = append(diagnostics, restartRequired(before))
		}
	}
	return image.registry, errors.Join(diagnostics...), true
}

func restartRequired(d Definition) error {
	return sqlstate.New("55P02", fmt.Sprintf(`parameter "%s" cannot be changed without restarting the server`, DisplayName(d.Name)))
}

// A startupImage lazily detaches the existing registry maps. No typed value
// or registry metadata is kept in a parallel SHOW or session registry.
type startupImage struct {
	registry                            Registry
	definitionsOwned, placeholdersOwned bool
}

func newStartupImage(base Registry) startupImage { return startupImage{registry: base} }

func (s *startupImage) defaultValue(name string) Value {
	return s.registry.definitions[name].DefaultValue()
}

func (s *startupImage) apply(name, input string, origin StartupDefault) error {
	key := FoldName(name)
	d, known := s.registry.definitions[key]
	v, err := s.parse(d, known, name, input, d.DefaultValue().DateStyle)
	if err != nil {
		return err
	}
	s.install(key, d, known, v, origin)
	return nil
}

func (s *startupImage) parse(d Definition, known bool, name, input string, style sqltype.DateStyle) (Value, error) {
	if d.Name == "datestyle" {
		return ParseDateStyle(input, style, style)
	}
	v, err := parseStartup(d, known, name, input)
	if err == nil {
		err = CheckStatistics(d.Name, &v, s.defaultValue)
	}
	return v, err
}

func parseStartup(d Definition, known bool, name, input string) (Value, error) {
	if !known {
		if !strings.Contains(name, ".") {
			return Value{}, sqlstate.New("42704", fmt.Sprintf(`unrecognized configuration parameter "%s"`, name))
		}
		if !CustomName(name) {
			return Value{}, InvalidCustomName(name)
		}
		d = Definition{Name: FoldName(name), Type: String}
	}
	if d.Access == ReadOnly {
		return Value{}, sqlstate.New("55P02", fmt.Sprintf(`parameter "%s" cannot be changed`, DisplayName(d.Name)))
	}
	if d.Name == "temp_tablespaces" {
		if _, err := ParseIdentifierList(d.Name, input); err != nil {
			return Value{}, err
		}
	}
	return d.Parse(input)
}

func (s *startupImage) install(key string, d Definition, known bool, value Value, origin StartupDefault) {
	if !known {
		origin.Value = value.Text
		s.setPlaceholder(key, startupPlaceholder{value: value, origin: origin})
		return
	}
	origin.Value = d.Format(value)
	d.NativeStartup, d.startupValue = &origin, value
	s.setDefinition(d)
}

func (s *startupImage) setDefinition(d Definition) {
	if !s.definitionsOwned {
		if !s.placeholdersOwned {
			s.registry.defaults = &sessionDefaults{}
		}
		s.registry.definitions = maps.Clone(s.registry.definitions)
		s.definitionsOwned = true
	}
	s.registry.definitions[d.Name] = d
}

func (s *startupImage) setPlaceholder(name string, v startupPlaceholder) {
	if !s.placeholdersOwned {
		if !s.definitionsOwned {
			s.registry.defaults = &sessionDefaults{}
		}
		s.registry.placeholders = maps.Clone(s.registry.placeholders)
		if s.registry.placeholders == nil {
			s.registry.placeholders = make(map[string]startupPlaceholder)
		}
		s.placeholdersOwned = true
	}
	s.registry.placeholders[name] = v
}

func (s *startupImage) retain(old Registry, key string) {
	if d, ok := old.definitions[key]; ok {
		if previous := s.registry.definitions[key]; previous.NativeStartup != d.NativeStartup || previous.PendingRestart != d.PendingRestart {
			s.setDefinition(d)
		}
	} else if v, ok := old.placeholders[key]; ok && v.origin.Source == SourceFile {
		s.setPlaceholder(key, v)
	}
}
