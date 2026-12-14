package partition

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dump"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/parser"
)

// Plain members must join before their parent inherits identity. Inheriting
// siblings can only join afterwards.
func dumpIdentityBefore(member, sibling *catalog.Relation) bool {
	return len(member.ColumnMeta.Identities) == 0 && len(sibling.ColumnMeta.Identities) != 0
}

func dumpDefaultBefore(view catalog.Read, gap, sibling *catalog.Relation) bool {
	return dumpIdentityBefore(gap, sibling) || exclusionDefaultBefore(view, gap, sibling)
}

func DumpPredecessors(r dump.Resolver, view catalog.Read, d *catalog.Relation, predecessors []ids.OID) ([]ids.OID, error) {
	add := func(address ids.ObjectAddress) error {
		id, err := r.Predecessor(view, address, d.Address())
		if err != nil {
			return err
		}
		if id != 0 && !slices.Contains(predecessors, id) {
			predecessors = append(predecessors, id)
		}
		return nil
	}
	if d.Membership != nil {
		if err := add(d.Membership.Parent); err != nil {
			return nil, err
		}
		if d.Membership.DefaultBound {
			parent := view.MustRelation(d.Membership.Parent)
			for _, address := range parent.Partition.Children {
				if address != d.Address() && !dumpDefaultBefore(view, d, view.MustRelation(address)) {
					if err := add(address); err != nil {
						return nil, err
					}
				}
			}
		}
		if !d.Membership.DefaultBound {
			for _, tuple := range [3][]catalog.PartitionDatum{d.Membership.Lower, d.Membership.Upper, d.Membership.Values} {
				for _, datum := range tuple {
					if datum.Kind != 0 {
						continue
					}
					literal := plan.LiteralExpr{Info: expr.Info{Usage: datum.Value.Type().Usage()}, Value: datum.Value}
					if err := regobj.ClassReplayReferences(view, literal, add); err != nil {
						return nil, err
					}
					var buffer [1]ids.ObjectRef
					references := buffer[:0]
					if err := (stored.ScalarRenderer{Dependencies: &references}).RecordCatalogAliasReferences(view, datum.Value); err != nil {
						return nil, err
					}
					if err := (stored.ScalarRenderer{Dependencies: &references}).RecordRoutineReferences(view, datum.Value); err != nil {
						return nil, err
					}
					for _, ref := range references {
						if err := add(ref.Address); err != nil {
							return nil, err
						}
					}
				}
			}
		}
	}
	if d.Partition != nil {
		for _, key := range d.Partition.Keys {
			if key.Class.OID() != 0 {
				if err := add(ids.ObjectAddress{ClassID: ids.OperatorClassCatalogID, ObjectID: ids.OID(key.Class.OID())}); err != nil {
					return nil, err
				}
			}
			if key.Derived != nil {
				for _, ref := range key.Derived.Dependencies {
					if err := add(ref.Address); err != nil {
						return nil, err
					}
				}
			}
		}
	}
	return predecessors, nil
}

func KeySQL(ctx context.Context, catalogView catalog.Read, d *catalog.Relation) (string, error) {
	if d.Partition == nil {
		return "", nil
	}
	var text strings.Builder
	if d.Partition.Strategy == parser.PartitionHash {
		text.WriteString(" PARTITION BY HASH (")
	} else if d.Partition.Strategy == parser.PartitionList {
		text.WriteString(" PARTITION BY LIST (")
	} else {
		text.WriteString(" PARTITION BY RANGE (")
	}
	for i, key := range d.Partition.Keys {
		if i != 0 {
			text.WriteString(", ")
		}
		if key.Derived != nil {
			expression, err := (stored.ScalarRenderer{Owner: d}).SQL(ctx, catalogView, key.Derived.Definition)
			if err != nil {
				return "", err
			}
			text.WriteString("(" + expression + ")")
		} else {
			slot := slices.Index(d.Attributes, key.Attribute)
			if slot < 0 {
				return "", fmt.Errorf("stuntgres: missing partition key attribute")
			}
			text.WriteString(catalog.QuoteIdentifier(d.Columns[slot].Name))
		}
		if key.Collation != 0 {
			name := typedef.CollationSQLName(catalogView, key.Collation)
			if name == "" {
				return "", fmt.Errorf("stuntgres: unsupported stored collation")
			}
			text.WriteString(" COLLATE " + name)
		}
		if key.ExplicitClass {
			class, ok := catalogView.OperatorClass(ids.OID(key.Class.OID()))
			if !ok {
				return "", fmt.Errorf("stuntgres: missing partition operator class")
			}
			namespace, ok := catalogView.Namespace(class.Namespace())
			if !ok {
				return "", fmt.Errorf("stuntgres: missing partition operator class namespace")
			}
			text.WriteString(" " + catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(class.Name()))
		}
	}
	text.WriteString(")")
	return text.String(), nil
}

func dumpOrdinaryIndexReplay(idx *catalog.Relation) bool {
	d := idx.SQLIndex
	return d != nil && d.Valid && !d.Unique && d.Constraint == nil && !d.IsExclusion()
}

func dumpForeignIndexReplay(idx *catalog.Relation) bool {
	d := idx.SQLIndex
	return dumpOrdinaryIndexReplay(idx) && (d.Method == catalog.BtreeMethod || d.Method == catalog.HashMethod)
}

func dumpForeignIndexTable(view catalog.Read, parent *catalog.Relation) bool {
	if parent.Partition == nil {
		return false
	}
	for _, child := range parent.Partition.Children {
		if view.MustRelation(child).RelationKind != catalog.ForeignRelation {
			continue
		}
		for _, descriptor := range view.Descriptors() {
			idx, ok := descriptor.(*catalog.Relation)
			if ok && dumpForeignIndexReplay(idx) && idx.SQLIndex.Parent == parent.Address() {
				return true
			}
		}
		break
	}
	return false
}

// PARTITION OF copies rank zero and inherits order, defaults and NOT NULL names.
// Existing-table attachment need not have any of those properties. Decide from
// captured definitions, not a historical CREATE/ATTACH flag, so logical replay
// remains canonical after stable attribute numbers have been reminted.
func DumpNeedsAttach(view catalog.Read, d *catalog.Relation) bool {
	if d.Membership == nil {
		return false
	}
	// ATTACH gives the branch its identity without changing existing
	// partitions. PARTITION OF would give every later child that identity.
	if d.Partition != nil && len(d.ColumnMeta.Identities) != 0 {
		for _, address := range d.Partition.Children {
			if len(view.MustRelation(address).ColumnMeta.Identities) == 0 {
				return true
			}
		}
	}
	for _, c := range d.Constraints.Exclusion {
		if c.Parent != 0 && c.NoInherit && !freshAdoptedAfterMembership(view, view.MustRelation(c.Index)) || c.Parent == 0 && !c.NoInherit {
			return true
		}
		idx := view.MustRelation(c.Index)
		if origin := index.PartitionReplayFreshOrigin(view, idx); origin != nil && origin.Address() == idx.Address() {
			return true
		}
	}
	parent := view.MustRelation(d.Membership.Parent)
	// An attached identity branch must precede its inheriting children.
	// Declare all child indexes independently so ATTACH can adopt them.
	// Otherwise PARTITION OF would defer the branch index until after
	// child membership, while branch attachment already needs that index.
	if len(parent.ColumnMeta.Identities) != 0 && DumpNeedsAttach(view, parent) {
		for _, idx := range index.PartitionIndexDeclarationOrder(view, parent) {
			if idx.SQLIndex.Constraint == nil && idx.SQLIndex.Valid {
				return true
			}
		}
	}
	if (d.RelationKind == catalog.ForeignRelation || d.Membership.DefaultBound) && dumpForeignIndexTable(view, parent) {
		return true
	}
	if len(d.ColumnMeta.Dropped) != 0 || !slices.Equal(d.Attributes, parent.Attributes) || d.ColumnMeta.HighWater != parent.ColumnMeta.HighWater {
		return true
	}
	// Other declaration differences still require the incumbent attach path.
	for i, column := range d.Columns {
		if column.DeclaredDimensions != 0 || column.Name != parent.Columns[i].Name {
			return true
		}
		attribute, parentAttribute := d.Attributes[i], parent.Attributes[i]
		if _, exists := parent.ColumnMeta.Defaults[parentAttribute]; exists {
			if _, exists := d.ColumnMeta.Defaults[attribute]; !exists {
				return true
			}
		}
		for _, child := range d.Constraints.NotNull {
			if child.Attribute != attribute {
				continue
			}
			if child.NotValid {
				return true
			}
			for _, inherited := range parent.Constraints.NotNull {
				if inherited.Attribute == parentAttribute && child.Name != inherited.Name && !catalog.ConstraintOrigin(child.PartitionOrigin).Local {
					return true
				}
			}
		}
	}
	for _, check := range d.Constraints.Check {
		if check.NotValid || check.NoInherit {
			return true
		}
	}
	return false
}

func AttachDumpSQL(ctx context.Context, view catalog.Read, d *catalog.Relation) (string, error) {
	parent := view.MustRelation(d.Membership.Parent)
	qualified := func(table *catalog.Relation) string {
		return catalog.QuoteIdentifier(view.Get(table.Namespace()).Name()) + "." + catalog.QuoteIdentifier(table.Name())
	}
	text := "ALTER TABLE " + qualified(parent) + " ATTACH PARTITION " + qualified(d)
	if d.Membership.DefaultBound {
		return text + " DEFAULT;\n", nil
	}
	if d.Membership.Strategy == parser.PartitionHash {
		return text + hashBoundSQL(d.Membership) + ";\n", nil
	}
	if d.Membership.Strategy == parser.PartitionList {
		bound, err := listBoundSQL(ctx, view, &parent.Partition.Keys[0], d.Membership)
		if err != nil {
			return "", err
		}
		return text + bound + ";\n", nil
	}
	lower, err := tupleDumpSQL(ctx, view, parent.Partition.Keys, d.Membership.Lower)
	if err != nil {
		return "", err
	}
	upper, err := tupleDumpSQL(ctx, view, parent.Partition.Keys, d.Membership.Upper)
	if err != nil {
		return "", err
	}
	return text + " FOR VALUES FROM (" + lower + ") TO (" + upper + ");\n", nil
}

// PARTITION OF names no new column types. Inherited definitions are supplied
// by the parent; only local default/nullability/check differences are emitted.
func ChildSQL(ctx context.Context, catalogView catalog.Read, d *catalog.Relation, qualified string, deferred map[int32]bool) (string, error) {
	parent, ok := catalogView.Relation(d.Membership.Parent)
	if !ok || parent.Partition == nil {
		return "", fmt.Errorf("stuntgres: missing partition dump parent")
	}
	var text strings.Builder
	prefix := "CREATE TABLE "
	if d.Persistence == "unlogged" {
		prefix = "CREATE UNLOGGED TABLE "
	}
	text.WriteString(
		prefix + qualified + " PARTITION OF " + catalog.QuoteIdentifier(catalogView.Get(parent.Namespace()).Name()) + "." + catalog.QuoteIdentifier(parent.Name()),
	)
	var options strings.Builder
	appendOption := func(option string) {
		if options.Len() != 0 {
			options.WriteString(", ")
		}
		options.WriteString(option)
	}
	for i, column := range d.Columns {
		var option strings.Builder
		option.WriteString(catalog.QuoteIdentifier(column.Name))
		changed := false
		childDefault, childHasDefault := d.ColumnMeta.Defaults[d.Attributes[i]]
		parentDefault, parentHasDefault := parent.ColumnMeta.Defaults[parent.Attributes[i]]
		childSQL, parentSQL := "NULL", "NULL"
		var err error
		if childHasDefault {
			childSQL, err = stored.DefaultSQL(ctx, catalogView, childDefault.Expression)
			if err != nil {
				return "", err
			}
		}
		if parentHasDefault {
			parentSQL, err = stored.DefaultSQL(ctx, catalogView, parentDefault.Expression)
			if err != nil {
				return "", err
			}
		}
		if !deferred[d.Attributes[i]] && (childHasDefault != parentHasDefault || childSQL != parentSQL) {
			option.WriteString(" DEFAULT " + childSQL)
			changed = true
		}
		if !column.Nullable {
			for _, constraint := range d.Constraints.NotNull {
				if constraint.Attribute == d.Attributes[i] && (parent.Columns[i].Nullable || catalog.ConstraintOrigin(constraint.PartitionOrigin).Local) {
					option.WriteString(" CONSTRAINT " + catalog.QuoteIdentifier(constraint.Name) + " NOT NULL")
					changed = true
					break
				}
			}
		}
		if changed {
			appendOption(option.String())
		}
	}
	for _, constraint := range table.OrderedChecks(d) {
		expression, err := (stored.ScalarRenderer{Owner: d, CheckReplayPrecision: true}).SQL(ctx, catalogView, constraint.Expression)
		if err != nil {
			return "", err
		}
		inherited := false
		for _, ancestor := range parent.Constraints.Check {
			if ancestor.Name != constraint.Name {
				continue
			}
			parentSQL, err := (stored.ScalarRenderer{Owner: parent, CheckReplayPrecision: true}).SQL(ctx, catalogView, ancestor.Expression)
			if err != nil {
				return "", err
			}
			inherited = parentSQL == expression && ancestor.NoInherit == constraint.NoInherit
		}
		if inherited {
			continue
		}
		option := "CONSTRAINT " + catalog.QuoteIdentifier(constraint.Name) + " CHECK (" + expression + ")"
		if constraint.NoInherit {
			option += " NO INHERIT"
		}
		appendOption(option)
	}
	for _, constraint := range d.Constraints.Unique {
		if constraint.Parent != 0 {
			continue
		}
		idx := catalogView.MustRelation(constraint.Index)
		if index.PartitionReplaySeparateConstraint(catalogView, idx) {
			continue
		}
		definition, err := (stored.Deparser{Catalog: catalogView}).UniqueConstraintSQL(d, &constraint)
		if err != nil {
			return "", err
		}
		appendOption("CONSTRAINT " + catalog.QuoteIdentifier(constraint.Name) + " " + definition)
	}
	for _, constraint := range d.Constraints.Exclusion {
		if constraint.Parent != 0 {
			continue
		}
		idx, ok := catalogView.Relation(constraint.Index)
		if !ok {
			return "", fmt.Errorf("stuntgres: missing exclusion dump index")
		}
		if index.PartitionReplaySeparateConstraint(catalogView, idx) {
			continue
		}
		definition, err := index.DefinitionSQL(ctx, catalogView, idx, index.Presentation{Dump: true, Exclusion: true})
		if err != nil {
			return "", err
		}
		appendOption("CONSTRAINT " + catalog.QuoteIdentifier(constraint.Name) + " " + definition)
	}
	if options.Len() != 0 {
		text.WriteString(" (" + options.String() + ")")
	}
	if d.Membership.DefaultBound {
		text.WriteString(" DEFAULT")
	} else if d.Membership.Strategy == parser.PartitionHash {
		text.WriteString(hashBoundSQL(d.Membership))
	} else if d.Membership.Strategy == parser.PartitionList {
		bound, err := listBoundSQL(ctx, catalogView, &parent.Partition.Keys[0], d.Membership)
		if err != nil {
			return "", err
		}
		text.WriteString(bound)
	} else {
		lower, err := tupleDumpSQL(ctx, catalogView, parent.Partition.Keys, d.Membership.Lower)
		if err != nil {
			return "", err
		}
		upper, err := tupleDumpSQL(ctx, catalogView, parent.Partition.Keys, d.Membership.Upper)
		if err != nil {
			return "", err
		}
		text.WriteString(" FOR VALUES FROM (" + lower + ") TO (" + upper + ")")
	}
	return text.String(), nil
}

// Bounds are evaluated datums, not saved SQL expressions. The ordinary Dump
// literal authority preserves owned type declarations and reference names.
func tupleDumpSQL(ctx context.Context, catalog catalog.Read, keys []catalog.PartitionKeyEntry, tuple []catalog.PartitionDatum) (string, error) {
	var text strings.Builder
	for i, datum := range tuple {
		if i != 0 {
			text.WriteString(", ")
		}
		switch datum.Kind {
		case -1:
			text.WriteString("MINVALUE")
		case 1:
			text.WriteString("MAXVALUE")
		default:
			literal := plan.LiteralExpr{Info: expr.Info{Usage: keys[i].Usage}, Value: datum.Value}
			value, err := regobj.Literal(ctx, catalog, literal)
			if err != nil {
				return "", err
			}
			text.WriteString(value)
		}
	}
	return text.String(), nil
}

func hashBoundSQL(bound *catalog.PartitionMembership) string {
	return fmt.Sprintf(" FOR VALUES WITH (MODULUS %d, REMAINDER %d)", bound.Modulus, bound.Remainder)
}

func listBoundSQL(ctx context.Context, view catalog.Read, key *catalog.PartitionKeyEntry, bound *catalog.PartitionMembership) (string, error) {
	var text strings.Builder
	text.WriteString(" FOR VALUES IN (")
	for i, datum := range bound.Values {
		if i != 0 {
			text.WriteString(", ")
		}
		literal := plan.LiteralExpr{Info: expr.Info{Usage: key.Usage}, Value: datum.Value}
		value, err := regobj.Literal(ctx, view, literal)
		if err != nil {
			return "", err
		}
		text.WriteString(value)
	}
	text.WriteByte(')')
	return text.String(), nil
}
