package stored

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/sqlstate"
)

// Policies share analyzed expression/query presentation without inheriting a
// view's temporary-source restriction. An empty message permits those sources.
// The session token is the consumer's TEMP owner, or zero without a session;
// rule is passed as is, never allocated.
func FreezeQueryPresentation(
	view catalog.Read,
	session ids.SessionToken,
	syntax *parser.Select,
	b analyze.Binding,
	barrier, invoker bool,
	rule ids.OID,
	temporaryMessage string,
	temporaryConsumer bool,
) (*View, error) {
	var namedRelationError error
	plan.VisitCTEQuery(b.Query.Root, func(node plan.Node) {
		if namedRelationError == nil {
			if relation, ok := node.(*plan.NamedRelationScanNode); ok {
				namedRelationError = sqlstate.New("0A000", fmt.Sprintf("transition table %q cannot be referenced in a persistent object", relation.Name))
			}
		}
	}, func(expr.Expr) {}, true)
	if namedRelationError != nil {
		return nil, namedRelationError
	}
	dependencies, err := frozenQueryDependencies(view, b)
	if err != nil {
		return nil, err
	}
	definition := &View{parts: ViewParts{Query: b.Query, Syntax: syntax, Dependencies: dependencies, Barrier: barrier, Invoker: invoker, Rule: rule}}
	definition.parts.Literals, definition.parts.CastUsages = b.Capture.Literals, b.Capture.CastUsages
	definition.parts.RoutineRefs = b.Capture.RoutineRefs
	definition.parts.OperatorRefs = b.Capture.OperatorRefs
	definition.parts.Composites = b.Capture.Composites
	definition.parts.SimilarSubstrings = b.Capture.SimilarSubstrings
	definition.parts.PosixSubstrings = b.Capture.PosixSubstrings
	definition.parts.Collations = b.Capture.Collations
	definition.parts.Columns, definition.parts.Stars = b.Capture.Columns, b.Capture.Stars
	definition.parts.Frames, definition.parts.Queries = analyze.CollectQueryFrames(b.Query.Root)
	definition.parts.Namespaces = b.Capture.Namespaces
	definition.parts.SequenceRefs = make(map[int]ids.ObjectRef, len(b.Prepared.SequenceConstants))
	for _, constant := range b.Prepared.SequenceConstants {
		if constant.Temporary != (ids.SessionToken{}) && temporaryMessage != "" && (!temporaryConsumer || constant.Temporary != session) {
			return nil, sqlstate.New("0A000", temporaryMessage)
		}
		definition.parts.SequenceRefs[constant.Offset] = constant.Ref
		if _, exists := view.Find(constant.Ref.Address); exists {
			definition.parts.Dependencies = append(
				definition.parts.Dependencies,
				catalog.ExpressionDependency{Ref: constant.Ref, Revision: constant.Stamp, Purpose: catalog.OperandDependency},
			)
		}
	}
	for _, constant := range b.Prepared.RegtypeConstants {
		if constant.Value.Type() != nil {
			var references []ids.ObjectRef
			if err := (ScalarRenderer{Dependencies: &references}).RecordCatalogAliasDependencies(view, constant.Value); err != nil {
				return nil, err
			}
			if err := (ScalarRenderer{Dependencies: &references}).RecordRoutineReferences(view, constant.Value); err != nil {
				return nil, err
			}
			for _, ref := range references {
				definition.parts.Dependencies = append(
					definition.parts.Dependencies,
					catalog.ExpressionDependency{Ref: ref, Revision: view.Get(ref.Address).Revision(), Purpose: catalog.OperandDependency},
				)
			}
		}
		address := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(constant.ID)}
		if constant.Operator != 0 {
			address.ClassID = ids.OperatorClassID
		}
		if d, exists := view.Find(address); exists {
			definition.parts.Dependencies = append(
				definition.parts.Dependencies,
				catalog.ExpressionDependency{Ref: view.CatalogOwner().Domain.Ref(view.Epoch(), address), Revision: d.Revision(), Purpose: catalog.OperandDependency},
			)
		}
	}
	definition.parts.Sources = make([]ViewLeaf, len(b.QuerySources))
	for occurrence, source := range b.QuerySources {
		leaf := &definition.parts.Sources[occurrence]
		leaf.Ref, leaf.Mark, leaf.Only = source.Ref, source.Mark, source.Only
		leaf.AnalysisOnly = source.AnalysisOnly
		leaf.SystemAttributeRead = source.SystemAttributeRead
		leaf.SystemColumns = append([]int32(nil), source.SystemColumns...)
		leaf.WholeRowRead = source.WholeRowRead
		leaf.Attributes = append([]int32(nil), source.Relation.Attributes...)
		for _, slot := range source.Uses {
			leaf.Reads = append(leaf.Reads, source.Relation.Attributes[slot])
		}
		if ns := view.MustNamespace(source.Relation.Namespace()); ns.Temporary != (ids.SessionToken{}) &&
			temporaryMessage != "" &&
			(!temporaryConsumer || ns.Temporary != session) {
			return nil, sqlstate.New("0A000", temporaryMessage)
		}
	}
	if temporaryConsumer {
		definition.parts.Temporary = session
		definition.parts.References = make(map[ids.ObjectRef]catalog.Descriptor, len(definition.parts.Sources)+len(definition.parts.Dependencies))
		capture := func(ref ids.ObjectRef) {
			address := ref.Address
			address.SubID = 0
			definition.parts.References[ref] = view.Get(address)
		}
		for _, leaf := range definition.parts.Sources {
			capture(leaf.Ref)
		}
		for _, dependency := range definition.parts.Dependencies {
			capture(dependency.Ref)
		}
	}
	return definition, nil
}

// Preserve the prepared source manifest. Only frozen presentation loses a
// constructor's erased outer identity, and only when no executable occurrence
// still needs that identity. The ordinary pg_depend expression owner decides.
func frozenQueryDependencies(view catalog.Read, b analyze.Binding) ([]catalog.ExpressionDependency, error) {
	var erased map[sqltype.ID]bool
	plan.VisitCTEQuery(b.Query.Root, func(plan.Node) {}, func(bound expr.Expr) {
		plan.WalkExpression(bound, func(node expr.Expr) {
			if n, ok := node.(plan.SubqueryExpr); ok && n.ErasedLeftType != 0 {
				if erased == nil {
					erased = make(map[sqltype.ID]bool)
				}
				erased[n.ErasedLeftType] = true
			}
		})
	}, true)
	if len(erased) == 0 {
		return b.Dependencies, nil
	}
	refs := DependRefs{Context: context.Background(), Catalog: view}
	refs.Query(b.Query.Root)
	if refs.Err != nil {
		return nil, refs.Err
	}
	dependencies := make([]catalog.ExpressionDependency, 0, len(b.Dependencies))
	for _, dependency := range b.Dependencies {
		address := dependency.Ref.Address
		if address.ClassID == ids.TypeClassID && erased[sqltype.ID(address.ObjectID)] {
			if _, retained := refs.Addresses[address]; !retained {
				continue
			}
		}
		dependencies = append(dependencies, dependency)
	}
	return dependencies, nil
}
