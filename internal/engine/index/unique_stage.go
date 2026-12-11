package index

import (
	"fmt"
	"slices"
	"strings"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ddl"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/stored"

	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// CREATE and ALTER share index/provider/ownership construction. ALTER appends
// only new groups and replaces the existing parent instead of creating it.
//
// The caller records each declaration's LIKE source first.
func StageUniqueDefinitions(h Host, auth ddl.Authority, d *catalog.Relation, declarations []analyze.UniqueConstraint, altering bool) error {
	if len(declarations) != 0 && d.Persistence != "temporary" {
		if err := h.CheckCreationTablespace(auth, d.Persistence, d.Partition != nil); err != nil {
			return err
		}
	}
	for _, declaration := range declarations {
		for _, attribute := range declaration.Attributes {
			if definition, ok := d.ColumnMeta.Generations[attribute]; ok && definition.Kind == catalog.GenerationVirtual {
				message := "unique constraints on virtual generated columns are not supported"
				if declaration.Primary {
					message = "primary keys on virtual generated columns are not supported"
				}
				return sqlstate.New("0A000", message)
			}
		}
	}
	start := len(d.Constraints.Unique)
	constraints := make([]catalog.UniqueConstraint, start+len(declarations))
	copy(constraints, d.Constraints.Unique)
	d.Constraints.Unique = constraints
	for i := range declarations {
		d.Constraints.Unique[start+i] = declarations[i].UniqueConstraint
		d.Constraints.Unique[start+i].IsLocal = true
	}
	local := make(map[string]bool)
	for _, c := range d.Constraints.NotNull {
		local[c.Name] = true
	}
	for _, c := range d.Constraints.Check {
		local[c.Name] = true
	}
	for _, c := range d.Constraints.Unique[:start] {
		local[c.Name] = true
	}
	for _, c := range d.Constraints.Exclusion {
		local[c.Name] = true
	}
	for _, c := range d.Constraints.ForeignKeys {
		local[c.Name] = true
	}
	if d.Triggers != nil {
		for i := range d.Triggers.Len() {
			if d.Triggers.ConstraintOID(i) != 0 {
				local[d.Triggers.ConstraintName(i)] = true
			}
		}
	}
	view := h.StageRead()
	used := catalog.ConstraintNames(view, d.Namespace(), nil)
	for name := range local {
		used[name] = true
	}
	for key := range view.Names() {
		if key.ClassID == ids.RelationClassID && key.Namespace == d.Namespace() {
			used[key.Name] = true
		}
	}
	used[d.Name()] = true
	indices := make([]*catalog.Relation, 0, len(declarations))
	for i := start; i < len(d.Constraints.Unique); i++ {
		if d.Persistence == "temporary" {
			if err := h.CheckCreationTablespace(auth, d.Persistence, d.Partition != nil); err != nil {
				return err
			}
		}
		c := &d.Constraints.Unique[i]
		if c.Name == d.Name() {
			return sqlstate.New("42P07", fmt.Sprintf(`relation "%s" already exists`, c.Name))
		}
		if c.Name == "" {
			if c.Primary {
				c.Name = catalog.GeneratedConstraintName(d.Name(), "", "pkey", used)
			} else {
				labels := make([]string, len(c.Attributes))
				for j, a := range c.Attributes {
					labels[j] = d.Columns[slices.Index(d.Attributes, a)].Name
				}
				c.Name = catalog.GeneratedConstraintName(d.Name(), strings.Join(labels, "_"), "key", used)
			}
		}
		// An existing backing relation wins over a same-named local NN/CHECK
		// for PK. Ordinary UNIQUE retains its existing collision precedence.
		if c.Primary || altering {
			key := ids.NameKey{ClassID: ids.RelationClassID, Namespace: d.Namespace(), Name: c.Name}
			if h.Stage().LookupName(key) != (ids.ObjectAddress{}) {
				return sqlstate.New("42P07", fmt.Sprintf(`relation "%s" already exists`, c.Name))
			}
		}
		if local[c.Name] {
			return sqlstate.New("42710", fmt.Sprintf(`constraint "%s" for relation "%s" already exists`, c.Name, d.Name()))
		}
		// Two distinct UNIQUE definitions with the same name collide as relations.
		key := ids.NameKey{ClassID: ids.RelationClassID, Namespace: d.Namespace(), Name: c.Name}
		if h.Stage().LookupName(key) != (ids.ObjectAddress{}) {
			return sqlstate.New("42P07", fmt.Sprintf(`relation "%s" already exists`, c.Name))
		}
		for _, staged := range indices {
			if staged.Name() == c.Name {
				return sqlstate.New("42P07", fmt.Sprintf(`relation "%s" already exists`, c.Name))
			}
		}
		used[c.Name] = true
		var err error
		c.OID, err = h.AllocateOID()
		if err != nil {
			return err
		}
		id, err := h.AllocateOID()
		if err != nil {
			return err
		}
		c.Index = ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: id}
		revision, err := h.Revision()
		if err != nil {
			return err
		}
		definition := &catalog.IndexDefinition{
			Method:           catalog.BtreeMethod,
			MethodOID:        403,
			Parent:           d.Address(),
			Unique:           true,
			NullsNotDistinct: c.NullsNotDistinct,
			Constraint:       UniqueBacking(c),
			Ready:            true,
			Valid:            true,
			Live:             true,
		}
		idx := &catalog.Relation{
			ObjectAddress:   c.Index,
			ObjectNamespace: d.Namespace(),
			ObjectName:      c.Name,
			ObjectRevision:  revision,
			Owner:           d.Owner,
			RelationKind:    catalog.IndexRelation,
			SQLIndex:        definition,
		}
		if source := declarations[i-start].Source; source != nil {
			// LIKE clones the actual key providers and presentation, not a
			// freshly defaulted approximation or any source storage/root.
			*definition = *source.SQLIndex
			definition.Parent, definition.Constraint = d.Address(), UniqueBacking(c)
			definition.PartitionParent = ids.ObjectAddress{}
			definition.ReplicaIdentity = false // LIKE creates an index on a new parent.
			definition.Ready, definition.Valid, definition.Live = true, true, true
			definition.Keys = slices.Clone(source.SQLIndex.Keys)
			for j := range definition.Keys {
				key := &definition.Keys[j]
				if key.Derived == nil {
					key.Attribute = c.Attributes[j]
				} else {
					node, err := stored.RemapLikeExpression(declarations[i-start].Like, key.Derived.Definition, d, h.StageBase())
					if err != nil {
						return err
					}
					execution, err := stored.RemapLikeExpression(declarations[i-start].Like, key.Derived.Execution, d, h.StageBase())
					if err != nil {
						return err
					}
					derived := &catalog.DerivedIndexKey{Definition: node, Execution: execution, Attributes: d.Attributes}
					if _, err := (stored.ScalarRenderer{ACLOutput: h.ACLOutput(h.StageBase()), Owner: d, Dependencies: &derived.Dependencies}).SQL(
						h.Context(),
						h.StageBase(),
						node,
					); err != nil {
						return err
					}
					key.Derived = derived
				}
			}
			definition.Include = make([]int32, len(source.SQLIndex.Include))
			for j, attribute := range source.SQLIndex.Include {
				definition.Include[j], err = declarations[i-start].Like.Attribute(d, attribute)
				if err != nil {
					return err
				}
			}
			if source.SQLIndex.IsWithoutOverlaps() {
				operators, err := RebindExclusionOperators(h.StageBase(), d, definition)
				if err != nil {
					return err
				}
				definition.Exclusion = operators
				c.Operators = operators
			}
			idx.Columns = slices.Clone(source.Columns)
			idx.Attributes = slices.Clone(source.Attributes)
			idx.ColumnMeta.HighWater = source.ColumnMeta.HighWater
			if declarations[i-start].CopyComments {
				idx.Comment = source.Comment
			}
		} else {
			if c.WithoutOverlaps {
				lastCol := d.Columns[slices.Index(d.Attributes, c.Attributes[len(c.Attributes)-1])]
				if !sqltype.IsRangeInspectType(lastCol.Usage.Type) {
					return sqlstate.NewAt("42804", fmt.Sprintf(`column "%s" in WITHOUT OVERLAPS is not a range or multirange type`, lastCol.Name), declarations[i-start].Pos)
				}
				definition.Method = catalog.GistMethod
				definition.MethodOID = 783
			}
			definition.Keys = make([]catalog.IndexKey, len(c.Attributes))
			idx.Columns = make([]catalog.Column, len(c.Attributes))
			idx.Attributes = make([]int32, len(c.Attributes))
			idx.ColumnMeta.HighWater = int32(len(c.Attributes))
			var operators []sqltype.ExclusionOperator
			if c.WithoutOverlaps {
				operators = make([]sqltype.ExclusionOperator, len(c.Attributes))
			}
			for j, a := range c.Attributes {
				column := d.Columns[slices.Index(d.Attributes, a)]
				class, err := defaultUniqueKeyClass(h.StageBase(), definition.MethodIdentity(), column.Usage.Type)
				if err != nil {
					return err
				}
				if c.WithoutOverlaps {
					op, err := routine.BindTemporalKeyOperator(h.StageBase(), column.Usage, class, j == len(c.Attributes)-1)
					if err != nil {
						return err
					}
					operators[j] = op
				}
				definition.Keys[j] = catalog.IndexKey{Attribute: a, Class: class}
				column.Nullable, column.NullabilityKnown = true, true
				idx.Columns[j] = column
				idx.Attributes[j] = int32(j + 1)
			}
			if c.WithoutOverlaps {
				definition.Exclusion = operators
				c.Operators = operators
			}
		}
		if err := ValidateIndexDeclaration(definition); err != nil {
			return err
		}
		if err := CopyColumnStorage(h.StageRead(), d, idx); err != nil {
			return err
		}
		idx.Index = make(map[string]int, len(idx.Columns))
		for j := range idx.Columns {
			column := &idx.Columns[j]
			column.OriginTable = uint32(id)
			column.OriginAttribute = int16(j + 1)
			idx.Index[column.Name] = j
		}
		indices = append(indices, idx)
	}
	var err error
	if altering {
		err = h.Stage().Replace(d)
	} else {
		err = h.Stage().Create(d)
	}
	if err != nil {
		return err
	}
	for _, staged := range indices {
		// ALTER TABLE collects this as a subcommand of its one parent;
		// CREATE TABLE executes a separate generated CREATE INDEX command.
		if err := h.Stage().Create(staged); err != nil {
			return err
		}
		if !altering {
			ddl.RecordCommand(h.Stage(), "CREATE INDEX", staged.Address())
		}
	}
	return nil
}

// StageCreateUniques stages the UNIQUE and PRIMARY KEY constraints of a new
// table d with their backing indexes.
func StageCreateUniques(h Host, auth ddl.Authority, d *catalog.Relation, declarations []analyze.UniqueConstraint) error {
	return StageUniqueDefinitions(h, auth, d, declarations, false)
}

func defaultUniqueKeyClass(view catalog.Read, method ids.OID, typ *sqltype.Descriptor) (sqltype.IndexClass, error) {
	if typ.BaseType().IsBuiltinTextStorageCompanion() {
		return sqltype.IndexClass{}, unsupportedIndexOperatorClass()
	}
	class, ok, err := view.DefaultIndexClass(method, typ)
	if err != nil {
		return sqltype.IndexClass{}, err
	}
	if !ok {
		return sqltype.IndexClass{}, defaultClassError(typ.DiagnosticName(), familyMethodName(view, method))
	}
	return class, nil
}
