package index

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func KeyCollation(u sqltype.Usage, key catalog.IndexKey) sqltype.Usage {
	if key.Collation != 0 {
		u.Collation = sqltype.CollationRef{ID: key.Collation, Derivation: sqltype.Default}
		if key.CollationRef.Valid() && key.CollationRef.ID == key.Collation {
			u.Collation = key.CollationRef
		}
	}
	return u
}

func ReconstructIndexKey(view catalog.Read, key catalog.IndexKey, oldUsage, newUsage sqltype.Usage, methodOID ids.OID) (catalog.IndexKey, error) {
	if newUsage.Type.BaseType().IsBuiltinTextStorageCompanion() {
		return key, unsupportedIndexOperatorClass()
	}
	oldDefault, _ := view.UniqueDefaultIndexClass(methodOID, oldUsage.Type)
	if key.Class.Name == "" || key.Class.SameIdentity(oldDefault) {
		class, found, err := view.DefaultIndexClass(methodOID, newUsage.Type)
		if err != nil {
			return key, err
		}
		if !found {
			return key, defaultClassError(newUsage.Type.DiagnosticName(), familyMethodName(view, methodOID))
		}
		key.Class, key.ExplicitClass = class, false
	}
	if key.Collation == oldUsage.Collation.ID {
		key.Collation = 0
		key.CollationRef = sqltype.CollationRef{}
	}
	return key, nil
}

// Release18 utility semantic errors have no expression/parser location. Keep
// shared namespace lookup's authority but not its expression attribution.
func SemanticError(err error) error {
	if d, ok := err.(*sqlstate.Error); ok && d.Position != "" {
		copy := *d
		copy.Position = ""
		return &copy
	}
	return err
}

func defaultClassError(name, method string) error {
	return &sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42704",
		Message: fmt.Sprintf(`data type %s has no default operator class for access method "%s"`, name, method),
		Hint:    "You must specify an operator class for the index or define a default operator class for the data type."}
}

func unsupportedIndexOperatorClass() error {
	return sqlstate.New("0A000", "index operator class is unsupported")
}

func validateIndexInclude(raw parser.IndexKey) error {
	switch {
	case raw.Collation != nil:
		return sqlstate.New("42P17", "including column does not support a collation")
	case raw.Opclass != nil:
		return sqlstate.New("42P17", "including column does not support an operator class")
	case raw.DirectionExplicit:
		return sqlstate.New("42P17", "including column does not support ASC/DESC options")
	case raw.Nulls != parser.NullsDefault:
		return sqlstate.New("42P17", "including column does not support NULLS FIRST/LAST options")
	}
	return nil
}

func validateUnorderedKeyDirection(key parser.IndexKey, methodName string) error {
	if key.DirectionExplicit {
		return sqlstate.New("0A000", fmt.Sprintf(`access method "%s" does not support ASC/DESC options`, methodName))
	}
	if key.Nulls != parser.NullsDefault {
		return sqlstate.New("0A000", fmt.Sprintf(`access method "%s" does not support NULLS FIRST/LAST options`, methodName))
	}
	return nil
}

// Resolve once from the captured catalog, retaining SQL identity separately
// from physical validation. No unknown method defaults to B-tree.
func resolveIndexMethod(view catalog.Read, s *parser.CreateIndex) (*catalog.AccessMethod, error) {
	method, exists := view.LookupAccessMethod(s.Method)
	if !exists {
		return nil, unresolvedIndexMethod(s)
	}
	_, ok := method.IndexImplementation()
	if !ok {
		return nil, sqlstate.New("55000", fmt.Sprintf(`access method "%s" is not of type INDEX`, method.Name()))
	}
	return method, nil
}
func validateIndexMethod(s *parser.CreateIndex, physical catalog.IndexMethod, methodName string) error {
	switch physical {
	case catalog.BtreeMethod:
		return nil
	case catalog.HashMethod:
		if s.Unique {
			return sqlstate.New("0A000", fmt.Sprintf(`access method "%s" does not support unique indexes`, methodName))
		}
		if len(s.Include) > 0 {
			return sqlstate.New("0A000", fmt.Sprintf(`access method "%s" does not support included columns`, methodName))
		}
		if len(s.Keys) > 1 {
			return sqlstate.New("0A000", fmt.Sprintf(`access method "%s" does not support multicolumn indexes`, methodName))
		}
		if s.Predicate != nil {
			return sqlstate.New("0A000", "partial indexes are unsupported")
		}
		return nil
	case catalog.BrinMethod, catalog.BloomMethod, catalog.GinMethod:
		if s.Unique {
			return sqlstate.New("0A000", fmt.Sprintf(`access method "%s" does not support unique indexes`, methodName))
		}
		if len(s.Include) > 0 {
			return sqlstate.New("0A000", fmt.Sprintf(`access method "%s" does not support included columns`, methodName))
		}
		return nil
	case catalog.GistMethod, catalog.SpgistMethod:
		if s.Unique {
			return sqlstate.New("0A000", fmt.Sprintf(`access method "%s" does not support unique indexes`, methodName))
		}
		if physical == catalog.GistMethod {
			return nil // GiST checks ordering during each key's binding.
		}
		if len(s.Keys) > 1 {
			return sqlstate.New("0A000", fmt.Sprintf(`access method "%s" does not support multicolumn indexes`, methodName))
		}
		for _, key := range s.Keys {
			if key.DirectionExplicit {
				return sqlstate.New("0A000", fmt.Sprintf(`access method "%s" does not support ASC/DESC options`, methodName))
			}
			if key.Nulls != parser.NullsDefault {
				return sqlstate.New("0A000", fmt.Sprintf(`access method "%s" does not support NULLS FIRST/LAST options`, methodName))
			}
		}
		return nil
	default:
		return sqlstate.New("42704", fmt.Sprintf(`access method "%s" does not exist`, methodName))
	}
}

// Missing methods retain the released undefined-object diagnostic.
func unresolvedIndexMethod(s *parser.CreateIndex) error {
	return sqlstate.New("42704", fmt.Sprintf(`access method "%s" does not exist`, s.Method))
}

// RejectVirtualUses rejects an index that reads a virtual generated column
// through any of slots.
func RejectVirtualUses(parent *catalog.Relation, slots []int) error {
	for _, slot := range slots {
		if definition, ok := parent.ColumnMeta.Generations[parent.Attributes[slot]]; ok && definition.Kind == catalog.GenerationVirtual {
			return sqlstate.New("0A000", "indexes on virtual generated columns are not supported")
		}
	}
	return nil
}
