package stored

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func (v *View) ValidateCompositeSource(captured analyze.TypeOccurrence, read ...catalog.Read) error {
	source := captured.Source
	if captured.WholeRowValue && captured.WholeOccurrence == 0 {
		return fmt.Errorf("stuntgres: missing checked whole-row occurrence")
	}
	if captured.WholeOccurrence != 0 && (v.parts.ActionSyntax == nil || source.Namespace == 0 ||
		source.Target != (ids.ObjectRef{}) || captured.RuleSide != 0) {
		return fmt.Errorf("stuntgres: invalid checked whole-row occurrence")
	}
	if captured.RuleSide != 0 {
		if captured.RuleSide > 2 || captured.Kind != analyze.CompositeWholeRow || source != (plan.WholeRowSource{}) {
			return fmt.Errorf("stuntgres: invalid frozen pseudo whole-row source")
		}
		return nil
	}
	if source.Target != (ids.ObjectRef{}) {
		if !parser.ModifyingStatement(v.parts.ActionSyntax) || source.Frame != 1 ||
			source.Namespace != 0 || source.Qualifier != 0 || source.TargetName == "" {
			return fmt.Errorf("stuntgres: invalid frozen mutation whole-row namespace")
		}
		return nil
	}
	if source.TargetName != "" || source.Transition {
		return fmt.Errorf("stuntgres: missing frozen mutation whole-row owner")
	}
	if source.Namespace == 0 {
		if source.Qualifier != 0 || source.Frame != 0 || captured.Kind == analyze.CompositeWholeRow {
			return fmt.Errorf("stuntgres: missing frozen whole-row source")
		}
		return nil
	}
	if source.Namespace < 1 || source.Namespace > len(v.parts.Capture.Namespaces) {
		return fmt.Errorf("stuntgres: invalid frozen whole-row namespace")
	}
	namespace := v.parts.Capture.Namespaces[source.Namespace-1]
	if source.Frame != namespace.Frame || v.parts.Frames[source.Frame] == nil || source.Qualifier < 0 || source.Qualifier >= len(namespace.Qualifiers) {
		return fmt.Errorf("stuntgres: invalid frozen whole-row source frame")
	}
	root := v.namespaceRoot(namespace)
	if root == nil {
		return fmt.Errorf("stuntgres: missing frozen whole-row source node")
	}
	columns := namespace.Qualifiers[source.Qualifier].Columns
	shape := captured.Base.Type.BaseType()
	if !shape.IsComposite() {
		return fmt.Errorf("stuntgres: incompatible frozen whole-row shape")
	}
	if captured.WholeOccurrence != 0 {
		if len(read) != 1 {
			return fmt.Errorf("stuntgres: missing checked whole-row catalog")
		}
		return v.validateRoutineWholeRowLayout(captured, read[0], root, columns, shape)
	}
	if len(columns) != shape.CompositeLen() {
		return fmt.Errorf("stuntgres: incompatible frozen whole-row shape")
	}
	for i, column := range columns {
		member := shape.CompositeMember(i)
		if column.Slot < 0 || column.Slot >= len(root.Schema()) || !sqltype.SameRecordUsage(member.Usage, root.Schema()[column.Slot].Usage) {
			return fmt.Errorf("stuntgres: incompatible frozen whole-row member")
		}
		if shape.ID() != sqltype.Record && column.Leaf >= 0 && member.Attribute != column.Attribute {
			return fmt.Errorf("stuntgres: incompatible frozen whole-row attribute")
		}
	}
	return nil
}

// A checked FROM row has two layouts: its frozen expressions still prove
// the original slots, while the exact current source authorizes new members.
func (v *View) validateRoutineWholeRowLayout(captured analyze.TypeOccurrence, read catalog.Read, root plan.Node, columns []analyze.ViewNamespaceColumn, shape *sqltype.Descriptor) error {
	occurrence := captured.WholeOccurrence - 1
	if occurrence < 0 || occurrence >= len(v.parts.Sources) || shape.ID() == 2249 {
		return fmt.Errorf("stuntgres: invalid checked whole-row source")
	}
	node := viewSourceAt(root, occurrence)
	leaf := v.parts.Sources[occurrence]
	if node == nil || node.Ref != leaf.Ref || captured.WholeRowValue && !leaf.WholeRowRead {
		return fmt.Errorf("stuntgres: invalid checked whole-row source identity")
	}
	relation, ok := read.Relation(leaf.Ref.Address)
	if !ok || !ViewReferenceValid(read, nil, leaf.Ref) || relation.RowType != shape.ID() || len(relation.Attributes) != shape.CompositeLen() {
		return ids.ErrCatalogReplaced
	}
	slot := 0
	for i := range shape.CompositeLen() {
		member := shape.CompositeMember(i)
		if relation.Attributes[i] != member.Attribute || relation.Columns[i].Usage != member.Usage {
			return fmt.Errorf("stuntgres: incompatible current whole-row member")
		}
		if slot == len(columns) || columns[slot].Attribute != member.Attribute {
			if slices.Contains(leaf.Attributes, member.Attribute) || captured.WholeRowValue && !slices.Contains(leaf.Reads, member.Attribute) {
				return fmt.Errorf("stuntgres: missing checked whole-row attribute")
			}
			continue
		}
		column := columns[slot]
		if column.Leaf != occurrence || column.Slot < 0 || column.Slot >= len(root.Schema()) ||
			!sqltype.SameRecordUsage(member.Usage, root.Schema()[column.Slot].Usage) {
			return fmt.Errorf("stuntgres: incompatible frozen whole-row member")
		}
		slot++
	}
	if slot != len(columns) {
		return fmt.Errorf("stuntgres: incompatible frozen whole-row shape")
	}
	return nil
}

// The caller has validated the source lane and qualifier bounds.
func (v *View) wholeRowQualifier(source plan.WholeRowSource) string {
	if source.Target != (ids.ObjectRef{}) {
		return source.TargetName
	}
	if source.Namespace == 0 {
		return ""
	}
	return v.parts.Capture.Namespaces[source.Namespace-1].Qualifiers[source.Qualifier].Name
}

func ValidateCompositeOccurrence(captured analyze.TypeOccurrence, catalog catalog.Read) error {
	if captured.RuleSide != 0 {
		if captured.RuleSide > 2 ||
			captured.Kind != analyze.CompositeWholeRow ||
			len(captured.Attributes) != 0 ||
			captured.Source != (plan.WholeRowSource{}) ||
			len(captured.Names) != 0 ||
			captured.Function != 0 ||
			!ValidExpressionUsage(catalog, captured.Base) ||
			!captured.Base.Type.BaseType().IsComposite() {
			return fmt.Errorf("stuntgres: invalid frozen pseudo whole-row authority")
		}
		return nil
	}
	if captured.Kind != analyze.CompositeSelection &&
		captured.Kind != analyze.CompositeExpansion &&
		captured.Kind != analyze.CompositeDotBuiltin &&
		captured.Kind != analyze.CompositeWholeRow &&
		captured.Kind != analyze.CompositeSourceExpansion &&
		captured.Kind != analyze.CompositeRecordArgument ||
		captured.Kind == analyze.CompositeSelection && len(captured.Attributes) != 1 ||
		captured.Kind == analyze.CompositeRecordArgument && len(captured.Attributes) != 0 ||
		captured.Kind == analyze.CompositeWholeRow && (len(captured.Attributes) != 0 || captured.Source.Namespace == 0 && captured.Source.Target == (ids.ObjectRef{})) ||
		captured.Kind == analyze.CompositeDotBuiltin &&
			(len(captured.Attributes) != 0 || captured.Function != functions.CountNulls && captured.Function != functions.CountNonnulls) ||
		captured.Kind != analyze.CompositeDotBuiltin && captured.Function != 0 ||
		!ValidExpressionUsage(catalog, captured.Base) ||
		captured.Kind != analyze.CompositeDotBuiltin && !captured.Base.Type.BaseType().IsComposite() {
		return fmt.Errorf("stuntgres: invalid frozen composite authority")
	}
	if target := captured.Source.Target; target != (ids.ObjectRef{}) {
		relation, ok := catalog.Relation(target.Address)
		if !ok || target.Address != relation.Address() || !ViewReferenceValid(catalog, nil, target) ||
			relation.RowType != captured.Base.Type.BaseType().ID() {
			return ids.ErrCatalogReplaced
		}
	}
	if captured.Kind == analyze.CompositeSourceExpansion && len(captured.Names) != len(captured.Attributes) ||
		captured.Kind != analyze.CompositeSourceExpansion && len(captured.Names) != 0 {
		return fmt.Errorf("stuntgres: invalid frozen source labels")
	}
	for i, attribute := range captured.Attributes {
		if _, ok := captured.Base.Type.BaseType().CompositeAttributeIndex(attribute); !ok {
			return fmt.Errorf("stuntgres: retired frozen composite attribute")
		}
		for _, previous := range captured.Attributes[:i] {
			if previous == attribute {
				return fmt.Errorf("stuntgres: repeated frozen composite attribute")
			}
		}
	}
	return nil
}
