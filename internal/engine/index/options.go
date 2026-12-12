package index

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

func capability(message string, pos parser.Position) error {
	d := sqlstate.New("0A000", message)
	if pos.Character > 0 {
		d.Position = strconv.Itoa(pos.Character)
	}
	return d
}

// validateIndexOptions preserves transform-before-AM validation and RESET's
// permissive unknown/repeated-name contract.
func validateIndexOptions(s *parser.AlterIndex, method catalog.IndexMethod) error {
	for _, o := range s.Options {
		if s.Action == parser.AlterIndexActionReset && o.HasValue {
			return sqlstate.New("42601", "RESET must not include values for parameters")
		}
		if s.Action == parser.AlterIndexActionReset || o.Namespace == "toast" {
			continue
		}
		if strings.Contains(o.Name.Text, "=") {
			return sqlstate.New("22023", fmt.Sprintf(`invalid option name "%s": must not contain "="`, o.Name.Text))
		}
		if o.Namespace != "" && o.Namespace != "toast" {
			return sqlstate.New("22023", fmt.Sprintf(`unrecognized parameter namespace "%s"`, o.Namespace))
		}
	}
	if s.Action == parser.AlterIndexActionReset {
		return nil
	}
	return validateIndexReloptions(s.Options, method, true)
}

// transformIndexOptions returns owned immutable slices; untouched keys retain
// their order and SET appends the supplied lexical values in request order.
func transformIndexOptions(old catalog.RelationOptions, s *parser.AlterIndex, method catalog.IndexMethod) (catalog.RelationOptions, error) {
	if err := validateIndexOptions(s, method); err != nil {
		return catalog.RelationOptions{}, err
	}
	next := catalog.RelationOptions{Toast: old.Toast}
	for _, option := range old.Base {
		touched := false
		for _, request := range s.Options {
			if request.Namespace == "" && request.Name.Text == option.Name {
				touched = true
				break
			}
		}
		if !touched {
			next.Base = append(next.Base, option)
		}
	}
	if s.Action == parser.AlterIndexActionSet {
		for _, request := range s.Options {
			if request.Namespace != "" {
				continue
			}
			option := catalog.RelationOption{Name: request.Name.Text, Text: indexOptionText(request.Value)}
			if option.Name == "fillfactor" || option.Name == "pages_per_range" || option.Name == "gin_pending_list_limit" || method == catalog.BloomMethod {
				option.Kind = catalog.RelationOptionInteger
				n := float64(request.Value.Integer)
				if request.Value.Kind != parser.IntegerValue {
					n, _, _ = settings.ParseNumber(request.Value.Text, true)
				}
				option.Integer = int64(math.RoundToEven(n))
			} else if option.Name == "buffering" {
				option.Kind = catalog.RelationOptionEnum
				option.Enum = strings.ToLower(option.Text)
			} else {
				option.Kind = catalog.RelationOptionBoolean
				switch request.Value.Kind {
				case parser.BooleanValue:
					option.Boolean = request.Value.Boolean
				case parser.IntegerValue:
					option.Boolean = request.Value.Integer == 1
				default:
					value, _ := (settings.Definition{Name: option.Name, Type: settings.Boolean}).Parse(request.Value.Text)
					option.Boolean = value.Boolean
				}
			}
			next.Base = append(next.Base, option)
		}
	}
	return next, nil
}

// CREATE rejects namespaces; ALTER retains PostgreSQL's toast-ignore policy.
// This validates the complete list, without accepting physical options as no-ops.
func validateIndexReloptions(options []parser.IndexOption, method catalog.IndexMethod, alter bool) error {
	seen := make(map[string]bool, len(options))
	for _, o := range options {
		if alter && o.Namespace == "toast" {
			continue
		}
		name := o.Name.Text
		if strings.Contains(name, "=") {
			return sqlstate.New("22023", fmt.Sprintf(`invalid option name "%s": must not contain "="`, name))
		}
		if o.Namespace != "" {
			return sqlstate.New("22023", fmt.Sprintf(`unrecognized parameter namespace "%s"`, o.Namespace))
		}
		recognized := name == "fillfactor" || name == "deduplicate_items" && method == catalog.BtreeMethod || name == "buffering" && method == catalog.GistMethod
		if method == catalog.BrinMethod {
			recognized = name == "pages_per_range" || name == "autosummarize"
		}
		if method == catalog.BloomMethod {
			recognized = bloomOption(name)
		}
		if method == catalog.GinMethod {
			recognized = name == "fastupdate" || name == "gin_pending_list_limit"
		}
		if !recognized {
			return sqlstate.New("22023", fmt.Sprintf(`unrecognized parameter "%s"`, name))
		}
		if seen[name] {
			return sqlstate.New("22023", fmt.Sprintf(`parameter "%s" specified more than once`, name))
		}
		seen[name] = true
		if name == "fillfactor" || name == "pages_per_range" || name == "gin_pending_list_limit" || method == catalog.BloomMethod {
			n, suffix, ok := float64(o.Value.Integer), "", true
			if o.Value.Kind != parser.IntegerValue {
				n, suffix, ok = settings.ParseNumber(o.Value.Text, true)
			}
			n = math.RoundToEven(n)
			if !ok || suffix != "" || math.IsNaN(n) || n < math.MinInt32 || n > math.MaxInt32 {
				return sqlstate.New("22023", fmt.Sprintf(`invalid value for integer option "%s": %s`, name, indexOptionText(o.Value)))
			}
			low, high := 10, 100
			if name == "pages_per_range" {
				low, high = 1, 131072
			}
			if method == catalog.BloomMethod {
				low, high = 1, 4095
				if name == "length" {
					high = 4096
				}
			}
			if name == "gin_pending_list_limit" {
				low, high = 64, math.MaxInt32
			}
			if n < float64(low) || n > float64(high) {
				return &sqlstate.Error{
					Severity:            "ERROR",
					SeverityUnlocalized: "ERROR",
					Code:                "22023",
					Message:             fmt.Sprintf(`value %s out of bounds for option "%s"`, indexOptionText(o.Value), name),
					Detail:              fmt.Sprintf(`Valid values are between "%d" and "%d".`, low, high),
				}
			}
		} else if name == "buffering" {
			value := strings.ToLower(indexOptionText(o.Value))
			if value != "on" && value != "off" && value != "auto" {
				return &sqlstate.Error{
					Severity:            "ERROR",
					SeverityUnlocalized: "ERROR",
					Code:                "22023",
					Message:             fmt.Sprintf(`invalid value for enum option "buffering": %s`, indexOptionText(o.Value)),
					Detail:              `Valid values are "on", "off", and "auto".`,
				}
			}
		} else {
			valid := o.Value.Kind == parser.BooleanValue
			if o.Value.Kind == parser.IntegerValue {
				valid = o.Value.Integer == 0 || o.Value.Integer == 1
			} else if !valid {
				_, err := (settings.Definition{Name: name, Type: settings.Boolean}).Parse(o.Value.Text)
				valid = err == nil
			}
			if !valid {
				return sqlstate.New("22023", fmt.Sprintf(`invalid value for boolean option "%s": %s`, name, indexOptionText(o.Value)))
			}
		}
	}
	return nil
}

// ReindexParams holds decoded REINDEX options after full input-order
// validation. Duplicate options are last-wins; post-target CONCURRENTLY is
// logically last and overrides an earlier (concurrently false).
type ReindexParams struct {
	Verbose       bool
	Concurrent    bool
	Tablespace    string
	HasTablespace bool
	ConcurrentPos parser.Position
	TablespacePos parser.Position
}

// DecodeReindexOptions validates the complete REINDEX option list in input
// order so earlier valid options never mask later unknown or malformed ones.
func DecodeReindexOptions(s *parser.Reindex) (ReindexParams, error) {
	var params ReindexParams
	for _, o := range s.Options {
		switch o.Name.Text {
		case "verbose":
			v, ok := reindexBoolean(o.Value)
			if !ok {
				return ReindexParams{}, sqlstate.New("42601", "verbose requires a Boolean value")
			}
			params.Verbose = v
		case "concurrently":
			v, ok := reindexBoolean(o.Value)
			if !ok {
				return ReindexParams{}, sqlstate.New("42601", "concurrently requires a Boolean value")
			}
			params.Concurrent = v
			params.ConcurrentPos = o.Name.Pos
		case "tablespace":
			if !o.HasValue {
				return ReindexParams{}, sqlstate.New("42601", "tablespace requires a parameter")
			}
			params.Tablespace = indexOptionText(o.Value)
			params.HasTablespace = true
			params.TablespacePos = o.Name.Pos
		default:
			d := sqlstate.New("42601", fmt.Sprintf(`unrecognized REINDEX option "%s"`, o.Name.Text))
			d.Position = strconv.Itoa(o.Name.Pos.Character)
			return ReindexParams{}, d
		}
	}
	if s.Concurrent.Character != 0 {
		params.Concurrent = true
		params.ConcurrentPos = s.Concurrent
	}
	return params, nil
}

// ValidateReindexOptions validates malformed controls in input order before
// target/schema/ACL admission.
func ValidateReindexOptions(s *parser.Reindex) error {
	_, err := DecodeReindexOptions(s)
	return err
}

// defGetBoolean is narrower than reloption parse_bool: only integer 0/1 or
// Boolean true/false/on/off (including exact case-insensitive string spellings)
// are accepted.
func reindexBoolean(v parser.Value) (bool, bool) {
	switch v.Kind {
	case parser.BooleanValue:
		return v.Boolean, true
	case parser.IntegerValue:
		if v.Integer == 0 || v.Integer == 1 {
			return v.Integer == 1, true
		}
	case parser.StringValue:
		if strings.EqualFold(v.Text, "true") || strings.EqualFold(v.Text, "on") {
			return true, true
		}
		if strings.EqualFold(v.Text, "false") || strings.EqualFold(v.Text, "off") {
			return false, true
		}
	}
	return false, false
}

// Integer DefElem arguments stringify their decoded int4 value; quoted and
// numeric arguments retain spelling. Avoid normalizing successful requests.
func indexOptionText(v parser.Value) string {
	if v.Kind == parser.IntegerValue && v.Integer >= math.MinInt32 && v.Integer <= math.MaxInt32 {
		return strconv.FormatInt(v.Integer, 10)
	}
	return v.Text
}
