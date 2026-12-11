package table

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
	"unicode/utf8"
)

type ForeignKeyComparison struct {
	Child, Parent int
	Period        bool
	Comparison    sqltype.IndexForeignKeyComparison
}

func ForeignKeyDeclarations(s *parser.CreateTable) []parser.ForeignKeyConstraint {
	var declarations []parser.ForeignKeyConstraint
	for _, element := range s.Elements {
		if element.ForeignKey != nil {
			declarations = append(declarations, *element.ForeignKey)
		}
		if element.Column != nil {
			for _, constraint := range element.Column.Constraints {
				if constraint.ForeignKey != nil {
					f := *constraint.ForeignKey
					f.Columns = []parser.Identifier{{Text: element.Column.Name, Pos: element.Column.Pos}}
					declarations = append(declarations, f)
				}
			}
		}
	}
	return declarations
}

func foreignKeyAttributes(d *catalog.Relation, columns []parser.Identifier) ([]int32, error) {
	attributes := make([]int32, len(columns))
	for i, column := range columns {
		slot, ok := d.Index[column.Text]
		if !ok {
			return nil, sqlstate.New("42703", fmt.Sprintf(`column "%s" referenced in foreign key constraint does not exist`, column.Text))
		}
		attributes[i] = d.Attributes[slot]
	}
	return attributes, nil
}

func foreignKeyIndex(view catalog.Read, parent *catalog.Relation, attributes []int32, withPeriod bool) (*catalog.Relation, error) {
	var found *catalog.Relation
	var deferred, temporal error
	for _, index := range catalog.OfKind[*catalog.Relation](view.Descriptors()) {
		if index.SQLIndex == nil {
			continue
		}
		eligible, err := foreignKeyIndexEligible(parent, index, attributes, withPeriod)
		if err != nil {
			if diagnostic, ok := err.(*sqlstate.Error); ok {
				if diagnostic.Code == "55000" {
					deferred = err
					continue
				}
				if diagnostic.Code == "42830" {
					temporal = err
					continue
				}
			}
			return nil, err
		}
		if eligible && (found == nil || index.Address().ObjectID < found.Address().ObjectID) {
			found = index
		}
	}
	if found == nil {
		if deferred != nil {
			return nil, deferred
		}
		if temporal != nil {
			return nil, temporal
		}
		return nil, sqlstate.New("42830", fmt.Sprintf(`there is no unique constraint matching given keys for referenced table "%s"`, parent.Name()))
	}
	return found, nil
}

func foreignKeyIndexEligible(parent, idx *catalog.Relation, attributes []int32, withPeriod bool) (bool, error) {
	d := idx.SQLIndex
	if d == nil || d.Parent != parent.Address() || !d.Ready || !d.Valid || !d.Live || d.Predicate != nil || len(d.Keys) != len(attributes) {
		return false, nil
	}
	if withPeriod {
		if !d.HasExclusion() || len(attributes) < 2 {
			return false, nil
		}
	} else {
		if !d.Unique || d.IsExclusion() {
			return false, nil
		}
	}
	var lastKeyAttr int32
	for _, attribute := range attributes {
		matches := 0
		for at, key := range d.Keys {
			a, node, err := index.CatalogKey(parent, key)
			if err != nil {
				return false, err
			}
			if node != nil {
				return false, nil
			}
			if at == len(d.Keys)-1 {
				lastKeyAttr = a
			}
			if a == attribute {
				matches++
			}
		}
		if matches != 1 {
			return false, nil
		}
	}
	if withPeriod {
		if lastKeyAttr != attributes[len(attributes)-1] {
			return false, nil
		}
	} else if d.IsWithoutOverlaps() {
		return false, sqlstate.New("42830", "foreign key must use PERIOD when referencing a primary key using WITHOUT OVERLAPS")
	}
	for _, constraint := range parent.Constraints.Unique {
		if constraint.Index == idx.Address() && constraint.Deferrable {
			return false, sqlstate.New("55000", fmt.Sprintf(`cannot use a deferrable unique constraint for referenced table "%s"`, parent.Name()))
		}
	}
	for _, constraint := range parent.Constraints.Exclusion {
		if constraint.Index == idx.Address() && constraint.Deferrable {
			return false, sqlstate.New("55000", fmt.Sprintf(`cannot use a deferrable unique constraint for referenced table "%s"`, parent.Name()))
		}
	}
	return true, nil
}

func BindForeignKeyComparison(view catalog.Read, child, parent, idx *catalog.Relation, f catalog.ForeignKeyConstraint) ([]ForeignKeyComparison, error) {
	comparisons := make([]ForeignKeyComparison, len(f.Attributes))
	for i, attribute := range f.Attributes {
		c, p := slices.Index(child.Attributes, attribute), slices.Index(parent.Attributes, f.Referenced[i])
		if c < 0 || p < 0 {
			return nil, fmt.Errorf("stuntgres: missing foreign-key attribute")
		}
		cu, pu := child.Columns[c].Usage, parent.Columns[p].Usage
		isPeriod := f.Period && i == len(f.Attributes)-1
		var err error
		bound := ForeignKeyComparison{Child: c, Parent: p, Period: isPeriod}
		matchedAt := -1
		for at, key := range idx.SQLIndex.Keys {
			a, node, keyErr := index.CatalogKey(parent, key)
			if keyErr != nil {
				return nil, keyErr
			}
			if node == nil && a == f.Referenced[i] {
				pu = index.KeyCollation(pu, key)
				bound.Comparison, err = routine.BindTemporalIndexForeignKey(view, pu, cu, key.Class, isPeriod)
				matchedAt = at
				break
			}
		}
		if matchedAt < 0 {
			return nil, fmt.Errorf("stuntgres: missing foreign-key comparison provider")
		}
		if err != nil {
			if d, ok := err.(*sqlstate.Error); ok && d.Code == "42704" {
				return nil, d
			}
			d := sqlstate.New("42804", fmt.Sprintf(`foreign key constraint "%s" cannot be implemented`, f.Name))
			d.Detail = fmt.Sprintf(
				`Key columns "%s" of the referencing table and "%s" of the referenced table are of incompatible types: %s and %s.`,
				child.Columns[c].Name,
				parent.Columns[p].Name,
				cu.Type.DiagnosticName(),
				pu.Type.DiagnosticName(),
			)
			return nil, d
		}
		comparisons[matchedAt] = bound
	}
	return comparisons, nil
}

func foreignKeyReferencesAllowed(view access.View, env access.Environment, parent *catalog.Relation, attributes []int32) error {
	ref := view.Ref(parent.Address())
	rights, err := view.Effective(env, ref, false)
	if err != nil {
		return err
	}
	if rights&authorization.ReferencesPrivilege != 0 {
		return nil
	}
	for _, attribute := range attributes {
		column := ref
		column.Address.SubID = attribute
		rights, err = view.Effective(env, column, false)
		if err != nil {
			return err
		}
		if rights&authorization.ReferencesPrivilege == 0 {
			return sqlstate.New("42501", "permission denied for table "+parent.Name())
		}
	}
	return nil
}

func ValidateForeignKeys(view catalog.Read, child *catalog.Relation, names map[string]bool) error {
	for _, f := range child.Constraints.ForeignKeys {
		if f.InitiallyDeferred && !f.Deferrable {
			return fmt.Errorf("stuntgres: invalid foreign-key timing")
		}
		if (child.RelationKind != catalog.TableRelation && !listForeignKeyRoot(child)) ||
			f.OID == 0 ||
			f.Name == "" ||
			len(f.Name) > 63 ||
			!utf8.ValidString(f.Name) ||
			strings.IndexByte(f.Name, 0) >= 0 ||
			names[f.Name] ||
			len(f.Attributes) == 0 ||
			len(f.Attributes) != len(f.Referenced) {
			return fmt.Errorf("stuntgres: invalid foreign-key definition")
		}
		if f.NotEnforced && !f.NotValid {
			return fmt.Errorf("stuntgres: unenforced foreign key is marked valid")
		}
		for slot, trigger := range f.TriggerOIDs {
			if !f.OwnsTriggerSlot(child, slot) {
				if trigger != 0 || f.TriggerModes[slot] != 0 {
					return fmt.Errorf("stuntgres: unowned foreign-key trigger state")
				}
				continue
			}
			if !f.TriggerMode(slot).Valid() {
				return fmt.Errorf("stuntgres: invalid foreign-key trigger mode")
			}
			if trigger == 0 || trigger == f.OID || slices.Contains(f.TriggerOIDs[:slot], trigger) {
				return fmt.Errorf("stuntgres: invalid foreign-key trigger identity")
			}
		}
		if f.UpdateAction > parser.ForeignKeySetDefault ||
			f.DeleteAction > parser.ForeignKeySetDefault ||
			len(f.DeleteAttributes) != 0 && f.DeleteAction != parser.ForeignKeySetNull && f.DeleteAction != parser.ForeignKeySetDefault {
			return fmt.Errorf("stuntgres: invalid foreign-key action")
		}
		for i, a := range f.DeleteAttributes {
			if !slices.Contains(child.Attributes, a) || !slices.Contains(f.Attributes, a) || slices.Contains(f.DeleteAttributes[:i], a) {
				return fmt.Errorf("stuntgres: invalid foreign-key action attribute")
			}
		}
		names[f.Name] = true
		parent, ok := view.Relation(f.Target)
		if !ok || (parent.RelationKind != catalog.TableRelation && !listForeignKeyRoot(parent)) {
			return fmt.Errorf("stuntgres: missing foreign-key target")
		}
		if err := validatePartitionForeignKey(view, child, parent, f); err != nil {
			return err
		}
		if f.Period && (len(f.Attributes) < 2 || f.UpdateAction != parser.ForeignKeyNoAction || f.DeleteAction != parser.ForeignKeyNoAction || len(f.DeleteAttributes) != 0) {
			return fmt.Errorf("stuntgres: invalid temporal foreign-key definition")
		}
		index, ok := view.Relation(f.Index)
		if !ok {
			return fmt.Errorf("stuntgres: missing foreign-key index")
		}
		eligible, err := foreignKeyIndexEligible(parent, index, f.Referenced, f.Period)
		if err != nil {
			return err
		}
		if !eligible {
			return fmt.Errorf("stuntgres: foreign-key index authority mismatch")
		}
		if view.MustNamespace(parent.Namespace()).Temporary != view.MustNamespace(child.Namespace()).Temporary {
			return fmt.Errorf("stuntgres: foreign-key temporary provenance mismatch")
		}
		if _, err := BindForeignKeyComparison(view, child, parent, index, f); err != nil {
			return err
		}
	}
	return nil
}

func ForeignKeyRowsMatch(ctx context.Context, comparisons []ForeignKeyComparison, child, parent []sqltype.Value, input sqltype.InputEnvironment) (bool, error) {
	for _, comparison := range comparisons {
		left, right := child[comparison.Child], parent[comparison.Parent]
		if left.IsNull() || right.IsNull() {
			return false, nil
		}
		cmp, err := comparison.Comparison.Compare(ctx, right, left, input)
		if err != nil || cmp != 0 {
			return false, err
		}
	}
	return true, nil
}

func ForeignKeyNullState(comparisons []ForeignKeyComparison, row []sqltype.Value) (any, all bool) {
	all = true
	for _, c := range comparisons {
		n := row[c.Child].IsNull()
		any = any || n
		all = all && n
	}
	return
}

// ForeignKeyDiagnosticInput carries the arguments of ForeignKeyDiagnostic.
type ForeignKeyDiagnosticInput struct {
	View                 access.View
	Env                  access.Environment
	Child                *catalog.Relation
	Parent               *catalog.Relation
	ForeignKeyConstraint catalog.ForeignKeyConstraint
	Values               []sqltype.Value
	ParentSide           bool
	Partial              bool
	Output               sqltype.OutputEnvironment
}

func ForeignKeyDiagnostic(ctx context.Context, in ForeignKeyDiagnosticInput) error {
	d := sqlstate.New("23503", fmt.Sprintf(`insert or update on table "%s" violates foreign key constraint "%s"`, in.Child.Name(), in.ForeignKeyConstraint.Name))
	d.Schema = in.View.Catalog.Get(in.Child.Namespace()).Name()
	d.Table, d.Constraint = in.Child.Name(), in.ForeignKeyConstraint.Name
	if in.Partial {
		d.Detail = "MATCH FULL does not allow mixing of null and nonnull key values."
		return d
	}
	violating, attributes, suffix := in.Child, in.ForeignKeyConstraint.Attributes, fmt.Sprintf(` is not present in table "%s".`, in.Parent.Name())
	if in.ParentSide {
		d.Message = fmt.Sprintf(
			`update or delete on table "%s" violates foreign key constraint "%s" on table "%s"`,
			in.Parent.Name(),
			in.ForeignKeyConstraint.Name,
			in.Child.Name(),
		)
		violating, attributes, suffix = in.Parent, in.ForeignKeyConstraint.Referenced, fmt.Sprintf(` is still referenced from table "%s".`, in.Child.Name())
	}
	applies, err := access.RowSecurityApplies(in.View.Roles, violating, in.View.State.CurrentUser)
	if err != nil {
		return err
	}
	if applies {
		d.Detail = "Key" + suffix
		return d
	}
	keys := make([]catalog.IndexKey, len(attributes))
	for i, a := range attributes {
		keys[i].Attribute = a
	}
	allowed, err := index.UniqueKeyDetailAllowed(in.View, in.Env, in.View.Ref(violating.Address()), keys)
	if err != nil {
		return err
	}
	if !allowed {
		d.Detail = "Key" + suffix
		return d
	}
	labels, text := make([]string, len(attributes)), make([]string, len(attributes))
	for i, a := range attributes {
		slot := slices.Index(violating.Attributes, a)
		labels[i] = violating.Columns[slot].Name
		text[i], err = in.Values[slot].Type().OutputWithEnvironment(ctx, in.Values[slot], in.Output)
		if err != nil {
			return err
		}
	}
	d.Detail = "Key (" + strings.Join(labels, ", ") + ")=(" + strings.Join(text, ", ") + ")" + suffix
	return d
}
