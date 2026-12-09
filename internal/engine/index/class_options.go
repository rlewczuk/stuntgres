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

// Class options follow the captured family's options callback, never a class
// spelling. Physical callbacks remain metadata; this provider owns configuration.
func hasSiglenOptions(view catalog.Read, class sqltype.IndexClass) bool {
	if !class.IsGiST() || class.InputOID() != uint32(sqltype.TSVector) {
		return false
	}
	member, ok := view.FamilySupport(ids.OID(class.FamilyOID()), ids.OID(class.InputOID()), ids.OID(class.InputOID()), 10)
	if !ok || member.Function != 3434 {
		return false
	}
	identity, ok := catalog.BuiltinRoutineIdentityByOID(member.Function)
	result, exists := catalog.BuiltinRoutineResultByOID(member.Function)
	if !ok || !exists || identity.Namespace != ids.PGCatalogNamespaceOID || identity.Signature != "2281" || result != 2278 {
		return false
	}
	if proc, exists := view.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: member.Function}); exists {
		return proc.Builtin != nil && proc.Builtin.Identity == identity && proc.Result == result && proc.Signature == identity.Signature
	}
	return true
}

func trigramOptionsClass(view catalog.Read, class sqltype.IndexClass) bool {
	if !class.IsGiST() {
		return false
	}
	fact, ok := view.OperatorClass(ids.OID(class.OID()))
	return ok && fact.Origin != nil && fact.Origin.Installation != nil && fact.Origin.Installation.Implementation == extension.StockPgTrgm
}

func BindClassOptions(view catalog.Read, class sqltype.IndexClass, options []parser.ViewOption) (catalog.IndexClassOptions, error) {
	trigram := trigramOptionsClass(view, class)
	if !trigram && len(options) == 0 {
		return catalog.IndexClassOptions{}, nil
	}
	// For trigram GiST, authenticate the class and require slot 10 for explicit options.
	bound, err := routine.BindClassSupport(view, class)
	if err != nil {
		return catalog.IndexClassOptions{}, err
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
	return bindAuthenticatedClassOptions(view, bound, options, trigram)
}

func bindAuthenticatedClassOptions(view catalog.Read, class sqltype.IndexClass, options []parser.ViewOption, trigram bool) (catalog.IndexClassOptions, error) {
	var captured catalog.IndexClassOptions
	if len(options) == 0 {
		if trigram {
			captured.Siglen = 12
		}
		return captured, nil
	}
	if !trigram && !hasSiglenOptions(view, class) {
		name := catalog.Identifier(class.Name)
		if fact, ok := view.OperatorClass(ids.OID(class.OID())); ok && fact.Namespace().ObjectID != ids.PGCatalogNamespaceOID {
			name = catalog.Identifier(view.MustNamespace(fact.Namespace()).Name()) + "." + name
		}
		return captured, sqlstate.New("22023", fmt.Sprintf("operator class %s has no options", name))
	}
	for _, option := range options {
		name := option.Name.Text
		if strings.Contains(name, "=") {
			return catalog.IndexClassOptions{}, sqlstate.New("22023", fmt.Sprintf(`invalid option name "%s": must not contain "="`, name))
		}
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
		if n < 1 || n > 2024 {
			return catalog.IndexClassOptions{}, &sqlstate.Error{
				Severity:            "ERROR",
				SeverityUnlocalized: "ERROR",
				Code:                "22023",
				Message:             fmt.Sprintf(`value %s out of bounds for option "siglen"`, option.Value),
				Detail:              `Valid values are between "1" and "2024".`,
			}
		}
		captured = catalog.IndexClassOptions{Siglen: int64(n), Text: option.Value, Explicit: true}
	}
	return captured, nil
}

// The logical key binders already authenticated this class in the same catalog
// view. Reuse that proof rather than traversing the family again on every write.
func validateClassOptions(view catalog.Read, key catalog.IndexKey) error {
	o := key.ClassOptions
	var options []parser.ViewOption
	if o.Explicit {
		options = []parser.ViewOption{{Name: parser.Identifier{Text: "siglen"}, Value: o.Text, HasValue: true}}
	}
	next, err := bindAuthenticatedClassOptions(view, key.Class, options, trigramOptionsClass(view, key.Class))
	if err != nil {
		return err
	}
	if next != o {
		return fmt.Errorf("stuntgres: inconsistent index class options")
	}
	return nil
}
