package index

import (
	"fmt"
	"math"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

const defaultIntarrayGiSTNumranges = 100

type classOptionRule struct {
	name                   string
	min, max, defaultValue int64
}

func resolveIntarrayClassOption(view catalog.Read, class sqltype.IndexClass) classOptionRule {
	if !class.IsGiST() {
		return classOptionRule{}
	}
	switch extension.IntarrayGiSTSupportKind(view, class, 10) {
	case extension.IntarrayGiSTRange:
		return classOptionRule{"numranges", 1, 252, defaultIntarrayGiSTNumranges}
	case extension.IntarrayGiSTSignature:
		return classOptionRule{"siglen", 1, 2024, 252}
	}
	return classOptionRule{}
}

func (r classOptionRule) parse(name, text string) (catalog.IndexClassOptions, error) {
	if name != r.name {
		return catalog.IndexClassOptions{}, sqlstate.New("22023", fmt.Sprintf(`unrecognized parameter "%s"`, name))
	}
	n, suffix, ok := settings.ParseNumber(text, true)
	n = math.RoundToEven(n)
	if !ok || suffix != "" || math.IsNaN(n) || n < math.MinInt32 || n > math.MaxInt32 {
		return catalog.IndexClassOptions{}, sqlstate.New("22023", fmt.Sprintf(`invalid value for integer option "%s": %s`, name, text))
	}
	value := int64(n)
	if value < r.min || value > r.max {
		return catalog.IndexClassOptions{}, &sqlstate.Error{
			Severity:            "ERROR",
			SeverityUnlocalized: "ERROR",
			Code:                "22023",
			Message:             fmt.Sprintf(`value %s out of bounds for option "%s"`, text, name),
			Detail:              fmt.Sprintf(`Valid values are between "%d" and "%d".`, r.min, r.max),
		}
	}
	return catalog.IndexClassOptions{Name: name, Value: value, Text: text}, nil
}

func noClassOptions(view catalog.Read, class sqltype.IndexClass) error {
	name := catalog.Identifier(class.Name)
	if fact, ok := view.OperatorClass(ids.OID(class.OID())); ok {
		name = catalog.Identifier(fact.Name())
		if fact.Namespace().ObjectID != ids.PGCatalogNamespaceOID {
			name = catalog.Identifier(view.MustNamespace(fact.Namespace()).Name()) + "." + name
		}
	}
	return sqlstate.New("22023", fmt.Sprintf("operator class %s has no options", name))
}

func trigramOptionsClass(view catalog.Read, class sqltype.IndexClass) bool {
	if !class.IsGiST() {
		return false
	}
	fact, ok := view.OperatorClass(ids.OID(class.OID()))
	return ok && fact.Origin != nil && fact.Origin.Installation != nil && fact.Origin.Installation.Implementation == extension.StockPgTrgm
}

func hstoreGistOptionsClass(view catalog.Read, class sqltype.IndexClass) bool {
	if !class.IsGiST() {
		return false
	}
	fact, ok := view.OperatorClass(ids.OID(class.OID()))
	return ok && fact.Origin != nil && fact.Origin.Installation != nil &&
		fact.Origin.Installation.Implementation == extension.StockHstore &&
		fact.Origin.Declaration == extension.HstoreGistClassSlot
}

type siglenRule struct {
	defaultValue, min, max, alignment int64
}

func classSiglenRule(view catalog.Read, class sqltype.IndexClass) (siglenRule, bool) {
	if !class.IsGiST() {
		return siglenRule{}, false
	}
	if extension.LtreeGiSTHasOptions(view, class) {
		return siglenRule{defaultValue: 8, min: 4, max: 2024, alignment: 4}, true
	}
	if extension.LtreeArrayGiSTHasOptions(view, class) {
		return siglenRule{defaultValue: 28, min: 1, max: 2024, alignment: 1}, true
	}
	def, hasOptions, err := routine.ClassSiglenDefault(view, class)
	if err != nil || !hasOptions {
		return siglenRule{}, false
	}
	return siglenRule{defaultValue: def, min: 1, max: 2024, alignment: 1}, true
}

// EffectiveClassSiglen interprets a captured key's signature length using its
// current options provider. Defaults are not stored as explicit options.
func EffectiveClassSiglen(view catalog.Read, key catalog.IndexKey) (int64, bool) {
	rule, ok := classSiglenRule(view, key.Class)
	if !ok {
		return 0, false
	}
	if key.ClassOptions.Explicit {
		return key.ClassOptions.Siglen, true
	}
	return rule.defaultValue, true
}

func BindClassOptions(view catalog.Read, class sqltype.IndexClass, options []parser.ViewOption) (catalog.IndexClassOptions, error) {
	trigram := trigramOptionsClass(view, class)
	if !trigram && len(options) == 0 {
		return catalog.IndexClassOptions{}, nil
	}
	// Validate the full name list before interpreting any provider options.
	for _, option := range options {
		if name := option.Name.Text; strings.Contains(name, "=") {
			return catalog.IndexClassOptions{}, sqlstate.New("22023", fmt.Sprintf(`invalid option name "%s": must not contain "="`, name))
		}
	}
	// For trigram GiST, authenticate the class and require slot 10 for explicit options.
	bound, err := routine.BindClassSupport(view, class)
	if err != nil {
		return catalog.IndexClassOptions{}, err
	}
	if intarrayRule := resolveIntarrayClassOption(view, bound); intarrayRule.name != "" {
		var captured catalog.IndexClassOptions
		for _, option := range options {
			name := option.Name.Text
			if captured.Name != "" && captured.Name == name {
				return catalog.IndexClassOptions{}, sqlstate.New("22023", fmt.Sprintf(`parameter "%s" specified more than once`, name))
			}
			captured, err = intarrayRule.parse(name, option.Value)
			if err != nil {
				return captured, err
			}
		}
		return captured, nil
	}
	if trigram && len(options) > 0 {
		fact, ok := view.OperatorClass(ids.OID(bound.OID()))
		if !ok {
			return catalog.IndexClassOptions{}, fmt.Errorf("stuntgres: missing index operator class")
		}
		bindings, err := extension.PgTrgmClassBindings(view, fact)
		if err != nil {
			return catalog.IndexClassOptions{}, err
		}
		if bindings.Support[10] == nil {
			trigram = false
		}
	}
	return bindAuthenticatedClassOptions(view, bound, options, trigram, trigram)
}

func bindAuthenticatedClassOptions(view catalog.Read, class sqltype.IndexClass, options []parser.ViewOption, trigram, allowCaptured bool) (catalog.IndexClassOptions, error) {
	var captured catalog.IndexClassOptions
	if len(options) == 0 {
		if trigram {
			captured.Siglen = 12
		}
		return captured, nil
	}
	// PostgreSQL first flattens every option name/value before parsing any
	// option or invoking the provider's validator.
	for _, option := range options {
		if name := option.Name.Text; strings.Contains(name, "=") {
			return captured, sqlstate.New("22023", fmt.Sprintf(`invalid option name "%s": must not contain "="`, name))
		}
	}
	rule := siglenRule{min: 1, max: 2024, alignment: 1}
	hasOptions := allowCaptured
	if extension.LtreeGiSTHasOptions(view, class) {
		rule = siglenRule{defaultValue: 8, min: 4, max: 2024, alignment: 4}
		hasOptions = true
	} else if extension.LtreeArrayGiSTHasOptions(view, class) {
		rule = siglenRule{defaultValue: 28, min: 1, max: 2024, alignment: 1}
		hasOptions = true
	} else if !hasOptions {
		var err error
		_, hasOptions, err = routine.ClassSiglenDefault(view, class)
		if err != nil {
			return captured, err
		}
	}
	if !hasOptions {
		return captured, noClassOptions(view, class)
	}
	for _, option := range options {
		name := option.Name.Text
		if name != "siglen" {
			return catalog.IndexClassOptions{}, sqlstate.New("22023", fmt.Sprintf(`unrecognized parameter "%s"`, name))
		}
		if captured.Explicit {
			return catalog.IndexClassOptions{}, sqlstate.New("22023", `parameter "siglen" specified more than once`)
		}
		n, suffix, ok := settings.ParseNumber(option.Value, true)
		n = math.RoundToEven(n)
		if !ok || suffix != "" || math.IsNaN(n) || n < math.MinInt32 || n > math.MaxInt32 {
			return catalog.IndexClassOptions{}, sqlstate.New("22023", fmt.Sprintf(`invalid value for integer option "siglen": %s`, option.Value))
		}
		siglen := int64(n)
		if siglen < rule.min || siglen > rule.max {
			return catalog.IndexClassOptions{}, &sqlstate.Error{
				Severity:            "ERROR",
				SeverityUnlocalized: "ERROR",
				Code:                "22023",
				Message:             fmt.Sprintf(`value %s out of bounds for option "siglen"`, option.Value),
				Detail:              fmt.Sprintf(`Valid values are between "%d" and "%d".`, rule.min, rule.max),
			}
		}
		captured = catalog.IndexClassOptions{Siglen: siglen, Text: option.Value, Explicit: true}
	}
	// Alignment is a cross-option validator, after all lexical/range checks.
	if rule.alignment > 1 && captured.Siglen%rule.alignment != 0 {
		return catalog.IndexClassOptions{}, sqlstate.New("22023", fmt.Sprintf("siglen value must be a multiple of %d", rule.alignment))
	}
	return captured, nil
}

func bindDefinitionClassOptions(view catalog.Read, d *catalog.IndexDefinition, i int, options []parser.ViewOption) error {
	key := &d.Keys[i]
	captured, err := BindClassOptions(view, key.Class, options)
	if err != nil {
		return err
	}
	key.ClassOptions = captured
	// A loose support member can disappear independently of the class.
	if !d.CheckedGiSTLeaf && d.Method == catalog.GistMethod {
		d.CheckedGiSTLeaf = extension.IntarrayGiSTClassKind(view, key.Class) != 0
	}
	return nil
}

// The logical key binders already authenticated this class in the same catalog
// view. Reuse that proof rather than traversing the family again on every write.
// Returns the effective value of the bound rule, or zero when neither an option
// rule nor an explicit capture is present.
func validateClassOptions(view catalog.Read, key catalog.IndexKey) (int64, error) {
	o := key.ClassOptions
	if intarrayRule := resolveIntarrayClassOption(view, key.Class); intarrayRule.name != "" || o.Name != "" {
		if o.Name == "" {
			if o != (catalog.IndexClassOptions{}) {
				return 0, fmt.Errorf("stuntgres: invalid absent index class options")
			}
			return intarrayRule.defaultValue, nil
		}
		if intarrayRule.name == "" {
			return 0, noClassOptions(view, key.Class)
		}
		next, err := intarrayRule.parse(o.Name, o.Text)
		if err != nil {
			return 0, err
		}
		if next != o {
			return 0, fmt.Errorf("stuntgres: inconsistent index class options")
		}
		return o.Value, nil
	}
	var options []parser.ViewOption
	if o.Explicit {
		options = []parser.ViewOption{{Name: parser.Identifier{Text: "siglen"}, Value: o.Text, HasValue: true}}
	}
	trigram := trigramOptionsClass(view, key.Class)
	allowCaptured := trigram || (o.Explicit && hstoreGistOptionsClass(view, key.Class))
	next, err := bindAuthenticatedClassOptions(view, key.Class, options, trigram, allowCaptured)
	if err != nil {
		return 0, err
	}
	if next != o {
		return 0, fmt.Errorf("stuntgres: inconsistent index class options")
	}
	if effective, ok := EffectiveClassSiglen(view, key); ok {
		return effective, nil
	}
	return 0, nil
}
