package analyze

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func rebaseQueryColumns(columns []QueryColumn, offset int) []QueryColumn {
	out := append([]QueryColumn(nil), columns...)
	for i := range out {
		out[i].Slot += offset
	}
	return out
}
func rebaseQueryNamespace(ns QueryNamespace, offset int) QueryNamespace {
	ns.Columns = rebaseQueryColumns(ns.Columns, offset)
	ns.Qualifiers = append([]QueryQualifier(nil), ns.Qualifiers...)
	for i := range ns.Qualifiers {
		ns.Qualifiers[i].Columns = rebaseQueryColumns(ns.Qualifiers[i].Columns, offset)
	}
	return ns
}
func combineQueryNamespace(left, right QueryNamespace) (QueryNamespace, error) {
	for _, l := range left.Qualifiers {
		for _, r := range right.Qualifiers {
			if l.Name == r.Name && (l.Alias != "" || r.Alias != "" || l.Ref == r.Ref || l.Ref == (ids.ObjectRef{}) || r.Ref == (ids.ObjectRef{})) {
				return QueryNamespace{}, sqlstate.New("42712", fmt.Sprintf(`table name "%s" specified more than once`, l.Name))
			}
		}
	}
	return QueryNamespace{
		Columns:    append(append([]QueryColumn(nil), left.Columns...), right.Columns...),
		Qualifiers: append(append([]QueryQualifier(nil), left.Qualifiers...), right.Qualifiers...),
		Frame:      append(append([]catalog.Column(nil), left.Frame...), right.Frame...),
	}, nil
}

func (b *Binder) QueryColumnAt(c QueryColumn, pos parser.Position) expr.Expr {
	return b.queryColumnAtFrame(c, pos, b.Query.FrameID(), b.dependencyPurpose)
}

func (b *Binder) queryColumnAtFrame(c QueryColumn, pos parser.Position, frame uint32, purpose catalog.DependencyPurpose) expr.Expr {
	var origin ids.ObjectRef
	var relation *catalog.Relation
	if c.Scan != nil {
		c.Scan.Demand[c.Physical] = true
	}
	if c.Leaf == QueryTargetLeaf {
		origin = b.useColumnOf(b.queryTargetRelation(), c.Physical, purpose)
		relation = b.queryTargetRelation()
	} else if c.Leaf >= 0 {
		leaf := &b.Query.Sources[c.Leaf]
		relation = leaf.Relation
		origin = leaf.Ref
		origin.Address.SubID = leaf.Relation.Attributes[c.Physical]
		b.captureDependency(origin, leaf.Relation.Revision(), purpose)
		found := false
		for _, slot := range leaf.Uses {
			if slot == c.Physical {
				found = true
				break
			}
		}
		if !found {
			leaf.Uses = append(leaf.Uses, c.Physical)
		}
	} else if c.rangeOwner != nil {
		b.captureRangeColumn(c, purpose)
	}
	column := plan.ColumnExpr{
		Info:   b.Info(c.Descriptor.Usage, pos, expr.Properties{RowDependent: true}),
		Origin: origin,
		Scope:  1,
		Frame:  frame,
		Slot:   c.Slot,
	}
	b.queryColumnRelease(c, frame, &column.Info)
	column.MergeSource = c.Leaf != QueryTargetLeaf && b.mergeReturningFrame(frame)
	if b.Target.GeneratedOwner == nil && !b.Consumer.CopyWhere {
		column = column.WithGeneration(relation, c.Physical, c.Slot-c.Physical)
		if column.Virtual != nil && c.Leaf >= 0 {
			column.QueryOccurrence = c.Leaf + 1
		}
	}
	return column
}

func (b *Binder) captureRangeColumn(c QueryColumn, purpose catalog.DependencyPurpose) {
	// A function frame supplies the value. Its declared row type supplies
	// only the stable column dependency, not a scan origin.
	address := c.rangeOwner.Address()
	address.SubID = c.rangeAttribute
	view := b.BindingCatalog()
	b.captureDependency(view.CatalogOwner().Domain.Ref(view.Epoch(), address), c.rangeOwner.Revision(), purpose)
}

// Parenthesized projections of an anonymous range row select one of the same
// bound slots as a qualified column reference, not every member of the row.
func (b *Binder) captureRangeRowMember(index int, bound plan.ColumnExpr) {
	var ns *QueryNamespace
	if bound.Frame == b.Query.FrameID() {
		ns = b.Query.Namespace
	} else {
		for i := len(b.Query.Scopes) - 1; i >= 0; i-- {
			scope := &b.Query.Scopes[i]
			if scope.frame == bound.Frame {
				ns = scope.namespace
				break
			}
		}
	}
	if ns != nil {
		for _, q := range ns.Qualifiers {
			if index < len(q.Columns) {
				c := q.Columns[index]
				if c.Slot == bound.Slot && c.rangeOwner != nil {
					b.captureRangeColumn(c, b.dependencyPurpose)
					return
				}
			}
		}
	}
}

func (b *Binder) queryQualifier(name parser.ObjectName, pos parser.Position) (*QueryQualifier, error) {
	label := name.Parts[len(name.Parts)-1].Text
	var match *QueryQualifier
	var qualifiers []QueryQualifier
	if b.Query.Namespace != nil {
		qualifiers = b.Query.Namespace.Qualifiers
	}
	for i := range qualifiers {
		q := &qualifiers[i]
		if q.Name != label || len(name.Parts) == 2 && (q.Alias != "" || q.Schema != name.Parts[0].Text) {
			continue
		}
		if match != nil {
			return nil, expr.ErrorAt("42P09", fmt.Sprintf(`table reference "%s" is ambiguous`, label), pos)
		}
		match = q
	}
	if match != nil {
		if b.Clause.AggregateClause == "FROM" && b.Clause.stringFromForbidden {
			return nil, stringLateralError(*match, pos, false)
		}
		b.Query.resolvedQueryFrame = b.Query.FrameID()
		return match, nil
	}
	for i := len(b.Query.Scopes) - 1; i >= 0; i-- {
		scope := &b.Query.Scopes[i]
		if !scope.allowed || scope.namespace == nil {
			continue
		}
		for j := range scope.namespace.Qualifiers {
			q := &scope.namespace.Qualifiers[j]
			if q.Name != label || len(name.Parts) == 2 && (q.Alias != "" || q.Schema != name.Parts[0].Text) {
				continue
			}
			if match != nil {
				return nil, expr.ErrorAt("42P09", fmt.Sprintf(`table reference "%s" is ambiguous`, label), pos)
			}
			match = q
		}
		if match != nil {
			if scope.stringFromForbidden {
				return nil, stringLateralError(*match, pos, false)
			}
			b.Query.resolvedQueryFrame = scope.frame
			return match, nil
		}
	}
	hidden := append(append([]QueryQualifier(nil), b.Query.Hidden...), b.Query.outerQualifiers()...)
	for _, q := range hidden {
		if q.Original != label && q.Name != label {
			continue
		}
		if b.stringFromContext() && q.LateralForbidden {
			return nil, stringLateralError(q, pos, true)
		}
		err := expr.ErrorAt("42P01", fmt.Sprintf(`invalid reference to FROM-clause entry for table "%s"`, label), pos).(*sqlstate.Error)
		visibleAlias := false
		if q.Original == label && q.Alias != "" && q.Alias != label {
			visibleAlias = b.Query.queryAliasVisible(q.Alias, q.Ref)
		}
		if visibleAlias {
			err.Hint = fmt.Sprintf(`Perhaps you meant to reference the table alias "%s".`, q.Alias)
		} else {
			err.Detail = fmt.Sprintf(`There is an entry for table "%s", but it cannot be referenced from this part of the query.`, q.Name)
			if b.Query.queryQualifierNeedsLateral(q) && !q.ExcludeColumnDiagnostics && !q.LateralForbidden && (q.Ref != (ids.ObjectRef{}) || q.Alias != "") {
				err.Hint = "To reference that table, you must mark this subquery with LATERAL."
			}
		}
		return nil, err
	}
	return nil, expr.ErrorAt("42P01", fmt.Sprintf(`missing FROM-clause entry for table "%s"`, label), pos)
}
func (b *Binder) queryColumn(raw parser.ColumnExpr) (expr.Expr, error) {
	parts := raw.Name.Parts
	if len(parts) == 0 || len(parts) > 3 {
		return nil, fmt.Errorf("stuntgres: invalid query column name")
	}
	if len(parts) == 2 {
		if scope, newValues := b.Query.outerReturningScope(parser.ObjectName{Parts: parts[:1]}); scope != nil {
			relation := scope.relation
			if subID, typeID := catalog.SystemAttribute(parts[1].Text); subID != 0 && relation.HasSystemAttributes() {
				n := b.targetSystemAttribute(parts[1].Text, scope.frame, raw.Pos, releaseReturningSide(newValues, true))
				tree := n.Info.ReleaseTree
				n.Info = b.Info(b.Type(typeID).Usage(), raw.Pos, expr.Properties{RowDependent: true})
				n.Info.ReleaseTree = tree
				mode := scope.returning.mode
				n.Old = !newValues && mode != ReturningDelete
				n.Absent = !newValues && mode == returningInsert || newValues && mode == ReturningDelete
				if mode == returningMerge {
					n.Merge = true
					n.Side = plan.MergeOldSide
					if newValues {
						n.Side = plan.MergeNewSide
					}
				}
				return n, nil
			}
			slot, ok := relation.Index[parts[1].Text]
			if !ok {
				return nil, expr.ErrorAt("42703", fmt.Sprintf("column %s.%s does not exist", parts[0].Text, parts[1].Text), raw.Pos)
			}
			return b.outerReturningColumnAt(scope, slot, raw.Pos, newValues, b.dependencyPurpose), nil
		}
	}
	name := parts[len(parts)-1].Text
	// An absent namespace has no local rows, even when target metadata is retained.
	namespace := b.Query.Namespace
	if namespace == nil {
		namespace = &QueryNamespace{}
	}
	columns := namespace.Columns
	frame := b.Query.FrameID()
	var qualified *QueryQualifier
	if len(parts) > 1 {
		q, err := b.queryQualifier(parser.ObjectName{Parts: parts[:len(parts)-1]}, raw.Pos)
		if err != nil {
			return nil, err
		}
		columns = q.Columns
		frame = b.Query.resolvedQueryFrame
		qualified = q
	}
	var match *QueryColumn
	for i := range columns {
		if columns[i].Descriptor.Name != name {
			continue
		}
		if match != nil {
			return nil, expr.ErrorAt("42702", fmt.Sprintf(`column reference "%s" is ambiguous`, name), raw.Pos)
		}
		match = &columns[i]
		if b.Clause.AggregateClause == "FROM" && b.Clause.stringFromForbidden {
			return nil, stringForbiddenColumn(*namespace, match.Slot, raw.Pos)
		}
	}
	if catalog.IsSystemColumn(name) {
		if system, err := b.querySystemAttribute(name, namespace, qualified, match, frame, raw.Pos); system != nil || err != nil {
			return system, err
		}
	}
	if match != nil {
		if demand := namespace.IdentityValuesOrderDemand; len(demand) != 0 {
			demand[match.Slot] = true
		}
		return b.queryColumnInFrame(*match, raw.Pos, frame, b.dependencyPurpose), nil
	}
	if len(parts) == 1 {
		for i := len(b.Query.Scopes) - 1; i >= 0; i-- {
			scope := &b.Query.Scopes[i]
			if !scope.allowed || scope.namespace == nil {
				continue
			}
			for j := range scope.namespace.Columns {
				c := &scope.namespace.Columns[j]
				if c.Descriptor.Name != name {
					continue
				}
				if match != nil {
					return nil, expr.ErrorAt("42702", fmt.Sprintf(`column reference "%s" is ambiguous`, name), raw.Pos)
				}
				match = c
			}
			if catalog.IsSystemColumn(name) {
				if system, err := b.querySystemAttribute(name, scope.namespace, nil, match, scope.frame, raw.Pos); system != nil || err != nil {
					return system, err
				}
			}
			if match != nil {
				if scope.stringFromForbidden {
					return nil, stringForbiddenColumn(*scope.namespace, match.Slot, raw.Pos)
				}
				return b.queryColumnInFrame(*match, raw.Pos, scope.frame, b.dependencyPurpose), nil
			}
		}
		// Only after all visible column scopes fail may an unqualified name
		// denote a relation's whole row. Ambiguity never reaches this fallback.
		if scope, newValues := b.Query.outerReturningScope(raw.Name); scope != nil {
			return b.outerReturningWholeRow(scope, raw.Pos, newValues, true)
		}
		for _, q := range namespace.Qualifiers {
			if q.Name == name {
				return b.wholeRow(raw.Name, raw.Pos, true)
			}
		}
		for i := len(b.Query.Scopes) - 1; i >= 0; i-- {
			scope := b.Query.Scopes[i]
			if !scope.allowed || scope.namespace == nil {
				continue
			}
			if expr, found, err := b.returningWholeRow(name, scope.relation, scope.frame, scope.returning, raw.Pos, true); found {
				return expr, err
			}
			for _, q := range scope.namespace.Qualifiers {
				if q.Name == name {
					return b.wholeRow(raw.Name, raw.Pos, true)
				}
			}
		}
	}
	if namespace.Values && len(parts) == 1 {
		return nil, valuesOrderColumnError(namespace.Frame, name, raw.Pos)
	}
	qualifier := ""
	if len(parts) > 1 {
		qualifier = parts[len(parts)-2].Text
	}
	hidden := append(append([]QueryQualifier(nil), b.Query.Hidden...), b.Query.outerQualifiers()...)
	if b.stringFromContext() {
		for _, q := range hidden {
			if !q.LateralForbidden {
				continue
			}
			for _, column := range q.Columns {
				if column.Descriptor.Name == name && (qualifier == "" || qualifier == q.Name) {
					return nil, stringLateralError(q, raw.Pos, true)
				}
			}
		}
	}
	detail, hint, err := QueryColumnDiagnostic(hidden, qualifier, name, raw.Pos, b.Query.NonLateral)
	if err != nil {
		return nil, err
	}
	var message string
	if len(parts) > 1 {
		message = fmt.Sprintf("column %s.%s does not exist", qualifier, name)
	} else {
		message = fmt.Sprintf(`column "%s" does not exist`, name)
	}
	missing := expr.ErrorAt("42703", message, raw.Pos).(*sqlstate.Error)
	missing.Detail, missing.Hint = detail, hint
	return nil, missing
}

func (b *Binder) BindFrom(item parser.FromItem) (plan.Node, QueryNamespace, error) {
	return b.bindFromWithDefinitions(item, nil)
}

func (b *Binder) bindFromWithDefinitions(
	item parser.FromItem,
	definitions []parser.FunctionColumnDefinition,
) (root plan.Node, namespace QueryNamespace, failure error) {
	defer func() {
		if failure == nil {
			failure = b.captureReleaseFrom(item, root, &namespace, definitions)
		}
	}()
	// FROM preorder is shared with the renderer. Capture the namespace after
	// aliases and USING have been applied, before a parent rebases its slots.
	defer func() {
		if failure == nil {
			for i := range namespace.Qualifiers {
				if namespace.Qualifiers[i].SourceRoot == nil {
					namespace.Qualifiers[i].SourceRoot = root
				}
			}
		}
	}()
	ordinal := -1
	if (b.Params.NoParameters || b.Consumer.frozenDefinition) && item != nil {
		ordinal = len(b.Capture.Namespaces)
		b.Capture.Namespaces = append(b.Capture.Namespaces, ViewNamespace{})
		defer func() {
			if failure == nil {
				b.Capture.Namespaces[ordinal].Frame = b.Query.FrameID()
				b.Capture.Namespaces[ordinal].Node, b.Capture.Namespaces[ordinal].Ordinal = FrozenNamespaceNode(root)
				b.Capture.Namespaces[ordinal].Columns = b.Query.freezeViewColumns(namespace.Columns)
				for _, q := range namespace.Qualifiers {
					b.Capture.Namespaces[ordinal].Qualifiers = append(
						b.Capture.Namespaces[ordinal].Qualifiers,
						ViewNamespaceQualifier{Name: q.Name, Columns: b.Query.freezeViewColumns(q.Columns)},
					)
				}
			}
		}()
	}
	if err := b.Ctx.Err(); err != nil {
		return nil, QueryNamespace{}, err
	}
	switch n := item.(type) {
	case *parser.XMLTable:
		return b.bindXMLTable(n, ordinal)
	case *parser.JSONTable:
		return b.bindJSONTable(n, ordinal)
	case nil:
		return &plan.SingletonNode{}, QueryNamespace{}, nil
	case *parser.FunctionTable:
		normalized := parser.NormalizedFunctionCalls(n)
		for _, raw := range normalized {
			if len(definitions) != 0 || mixedFunctionSourceName(raw.Name.Parts[len(raw.Name.Parts)-1].Text) {
				return b.BindMixedFunctionTable(normalized, n.Ordinality, ordinal, definitions, !n.RowsFrom && len(normalized) > 1)
			}
		}
		return b.bindStringTable(n)
	case *parser.FunctionFrom:
		return b.BindMixedFunctionTable(n.Calls, n.Ordinality, ordinal, definitions, false)
	case *parser.DerivedQuery:
		query, err := b.bindFromQuery(n)
		if err != nil {
			return nil, QueryNamespace{}, err
		}
		schema := query.Root.Schema()
		root := &plan.DerivedNode{QuerySchema: schema, Query: query, ScanFrame: b.Query.FrameID(), Lateral: n.Lateral, Demand: make([]bool, len(schema))}
		columns := make([]QueryColumn, len(schema))
		for i, column := range schema {
			columns[i] = QueryColumn{Descriptor: column, Slot: i, Leaf: -1, Physical: i, Scan: root}
		}
		b.Query.Hidden = append(b.Query.Hidden, QueryQualifier{Name: "unnamed_subquery", Columns: columns})
		if n.Lateral {
			root.Correlations = b.Query.derivedCorrelations(query.Root)
		}
		return root, QueryNamespace{Columns: columns, Frame: schema}, nil
	case *parser.ValuesQuery:
		return b.bindValuesQueryFrom(n)
	case *parser.TableReference:
		return b.bindTableReferenceFrom(n)
	case *parser.AliasReference:
		return b.bindAliasReferenceFrom(n)
	case *parser.JoinReference:
		return b.bindJoinReferenceFrom(n, ordinal)
	}
	return nil, QueryNamespace{}, fmt.Errorf("stuntgres: invalid FROM item")
}

// bindValuesQueryFrom is the *parser.ValuesQuery case of Binder.bindFromWithDefinitions.
func (b *Binder) bindValuesQueryFrom(n *parser.ValuesQuery) (plan.Node, QueryNamespace, error) {
	var query *plan.Query
	var err error
	if n.Lateral {
		oldClause, oldForbidden := b.Clause.AggregateClause, b.Clause.stringFromForbidden
		b.Clause.AggregateClause, b.Clause.stringFromForbidden = "FROM", false
		query, err = b.bindLateralValues(n)
		b.Clause.AggregateClause, b.Clause.stringFromForbidden = oldClause, oldForbidden
	} else {
		query, err = b.bindValues(n, false, false, true, nil, nil)
	}
	if err != nil {
		return nil, QueryNamespace{}, err
	}
	if b.capturesReleaseQuery() {
		state := b.releaseState()
		if state.valuesQueries == nil {
			state.valuesQueries = make(map[*parser.ValuesQuery]*sqltype.NodeTreePayload)
		}
		state.valuesQueries[n] = query.ReleaseTree
	}
	schema := query.Root.Schema()
	columns := make([]QueryColumn, len(schema))
	for i, column := range schema {
		columns[i] = QueryColumn{Descriptor: column, Slot: i, Leaf: -1, Physical: -1}
	}
	b.Query.Hidden = append(b.Query.Hidden, QueryQualifier{Name: "unnamed_subquery", Columns: columns})
	if n.Lateral {
		return &plan.DerivedNode{
			QuerySchema:  schema,
			Query:        query,
			ScanFrame:    b.Query.FrameID(),
			Lateral:      true,
			Correlations: b.Query.derivedCorrelations(query.Root),
		}, QueryNamespace{
			Columns: columns,
			Frame:   schema,
		}, nil
	}
	return query.Root, QueryNamespace{Columns: columns, Frame: schema}, nil
}

// bindTableReferenceFrom is the *parser.TableReference case of Binder.bindFromWithDefinitions.
func (b *Binder) bindTableReferenceFrom(n *parser.TableReference) (plan.Node, QueryNamespace, error) {
	if len(n.Name.Parts) == 1 {
		for i := len(b.cte.bindings) - 1; i >= 0; i-- {
			binding := b.cte.bindings[i]
			if binding.name == n.Name.Parts[0].Text {
				if n.Sample != nil {
					return nil, QueryNamespace{}, sampleRelationError(n.Name)
				}
				return b.bindCTEScan(n, binding)
			}
		}
		if named, ok := b.Host.LookupNamedRelation(n.Name.Parts[0].Text); ok {
			if n.Sample != nil {
				return nil, QueryNamespace{}, sampleRelationError(n.Name)
			}
			columns := make([]QueryColumn, len(named.Schema))
			for i, column := range named.Schema {
				columns[i] = QueryColumn{Descriptor: column, Slot: i, Leaf: -1, Physical: -1}
			}
			q := QueryQualifier{Name: named.Name, Original: named.Name, Columns: columns}
			b.Query.Hidden = append(b.Query.Hidden, q)
			scan := &plan.NamedRelationScanNode{QuerySchema: named.Schema, Name: named.Name, RangeName: named.Name}
			return scan, QueryNamespace{Columns: columns, Qualifiers: []QueryQualifier{q}, Frame: named.Schema}, nil
		}
	}
	ref, err := b.Host.AdmittedReference(b.Query.Auth, n.Name, b.Query.lockAdmission.TableQueries[n].Ref)
	if err != nil {
		return nil, QueryNamespace{}, FutureCTEError(err, b.Query.lockAdmission.FutureCTE[n])
	}
	relation, _ := b.authorityRelation(b.Query.Auth, ref.Address)
	if n.Sample != nil &&
		relation.RelationKind != catalog.TableRelation &&
		relation.RelationKind != catalog.MaterializedViewRelation &&
		relation.RelationKind != catalog.PartitionedRelation {
		return nil, QueryNamespace{}, sampleRelationError(n.Name)
	}
	if relation.RelationKind == catalog.CompositeRelation {
		return nil, QueryNamespace{}, typedef.CompositeOpenError(relation, n.Name.Parts[0].Pos)
	}
	if relation.RelationKind == catalog.IndexRelation {
		if b.Target.deleteUsingSources {
			err := expr.ErrorAt("42809", fmt.Sprintf(`cannot open relation "%s"`, relation.Name()), n.Name.Parts[0].Pos).(*sqlstate.Error)
			err.Detail = "This operation is not supported for indexes."
			return nil, QueryNamespace{}, err
		}
		return nil, QueryNamespace{}, sqlstate.New("42809", fmt.Sprintf(`cannot read from index "%s"`, relation.Name()))
	}
	if relation.RelationKind == catalog.ViewRelation {
		if err := b.captureRetainedViewInput(relation); err != nil {
			return nil, QueryNamespace{}, err
		}
	}
	leaf := len(b.Query.Sources)
	sample, err := b.bindTableSample(n.Sample, leaf)
	if err != nil {
		return nil, QueryNamespace{}, err
	}
	b.Query.Sources = append(
		b.Query.Sources,
		exec.Leaf{
			Ref:             ref,
			Relation:        relation,
			Only:            n.Only,
			Storage:         b.Host.AuthorizationStorage(b.Query.Auth, ref.Address),
			Mark:            b.Query.lockAdmission.TableMark(n),
			Table:           n,
			Query:           b.Query.lockAdmission.TableQueries[n].Query,
			DeleteReference: b.Target.deleteUsingSources && len(b.Query.Scopes) == 0,
		},
	)
	columns := make([]QueryColumn, len(relation.Columns))
	for i, c := range relation.Columns {
		columns[i] = QueryColumn{Descriptor: c, Slot: i, Leaf: leaf, Physical: i}
	}
	namespace, _ := b.authorityDescriptor(b.Query.Auth, relation.Namespace())
	q := QueryQualifier{Name: relation.Name(), Original: relation.Name(), Schema: namespace.Name(), Ref: ref, Columns: columns, relationOccurrence: leaf + 1}
	if relation.HasSystemAttributes() {
		q.SystemOccurrence = leaf + 1
	}
	b.Query.Hidden = append(b.Query.Hidden, q)
	return &plan.SourceNode{QuerySchema: relation.Columns, Ref: ref, Occurrence: leaf, RangeName: relation.Name(), Sample: sample}, QueryNamespace{
		Columns:    columns,
		Qualifiers: []QueryQualifier{q},
		Frame:      relation.Columns,
	}, nil
}

// bindAliasReferenceFrom is the *parser.AliasReference case of Binder.bindFromWithDefinitions.
func (b *Binder) bindAliasReferenceFrom(n *parser.AliasReference) (plan.Node, QueryNamespace, error) {
	root, ns, err := b.bindFromWithDefinitions(n.Input, n.ColumnDefinitions)
	if err != nil {
		return nil, QueryNamespace{}, err
	}
	if n.Name.Text == "" {
		return root, ns, nil
	}
	aliasWidth := len(ns.Columns)
	switch scan := root.(type) {
	case *plan.WorktableScanNode:
		if scan.CTE.Search != nil || scan.CTE.Cycle != nil {
			aliasWidth = scan.CTE.UserWidth
		}
	case *plan.DerivedNode:
		if scan.CTE != nil && (scan.CTE.Search != nil || scan.CTE.Cycle != nil) {
			aliasWidth = scan.CTE.UserWidth
		}
	}
	if len(n.Columns) > aliasWidth {
		if _, ok := n.Input.(*parser.JSONTable); ok {
			return nil, QueryNamespace{}, sqlstate.New(
				"42P10",
				fmt.Sprintf("JSON_TABLE function has %d columns available but %d columns specified", aliasWidth, len(n.Columns)),
			)
		}
		if _, ok := n.Input.(*parser.XMLTable); ok {
			return nil, QueryNamespace{}, sqlstate.New(
				"42P10",
				fmt.Sprintf("XMLTABLE function has %d columns available but %d columns specified", aliasWidth, len(n.Columns)),
			)
		}
		kind := "join expression"
		switch n.Input.(type) {
		case *parser.TableReference, *parser.ValuesQuery, *parser.DerivedQuery, *parser.FunctionTable, *parser.FunctionFrom:
			kind = "table"
		}
		return nil, QueryNamespace{}, sqlstate.New(
			"42P10",
			fmt.Sprintf(`%s "%s" has %d columns available but %d columns specified`, kind, n.Name.Text, aliasWidth, len(n.Columns)),
		)
	}
	ns.Columns = append([]QueryColumn(nil), ns.Columns...)
	for i, name := range n.Columns {
		ns.Columns[i].Descriptor.Name = name.Text
	}
	if source, ok := root.(*plan.SourceNode); ok {
		source.RangeName = n.Name.Text
		if len(n.Columns) != 0 {
			source.ColumnAliases = make([]string, len(n.Columns))
			for i, column := range n.Columns {
				source.ColumnAliases[i] = column.Text
			}
		}
	}
	if len(n.Columns) == 0 {
		calls := 0
		switch function := n.Input.(type) {
		case *parser.FunctionTable:
			calls = len(parser.NormalizedFunctionCalls(function))
		case *parser.FunctionFrom:
			calls = len(function.Calls)
		}
		function, composite := root.(*plan.FunctionFromNode)
		composite = composite && len(function.Calls) == 1 && function.Calls[0].ResultUsage().Type.BaseType().IsComposite()
		// A selected scalar OUT name controls the column label, not the range alias.
		hasScalarOut := function != nil && len(function.Calls) == 1 && expr.SourceOutName(function.Calls[0]) != ""
		if calls == 1 && !composite && !hasScalarOut {
			ns.Columns[0].Descriptor.Name = n.Name.Text
		}
	}
	// Retain the accepted range occurrence and final namespace labels for
	// nonexecuting presentation. No output schema or frame is rewritten.
	aliases := func() []string {
		names := make([]string, len(ns.Columns))
		for i, column := range ns.Columns {
			names[i] = column.Descriptor.Name
		}
		return names
	}
	switch source := root.(type) {
	case *plan.JoinNode:
		source.RangeName, source.ColumnAliases = n.Name.Text, aliases()
	case *plan.NamedRelationScanNode:
		source.RangeName, source.ColumnAliases = n.Name.Text, aliases()
	case *plan.DerivedNode:
		source.RangeName, source.ColumnAliases = n.Name.Text, aliases()
	case *plan.WorktableScanNode:
		source.RangeName, source.ColumnAliases = n.Name.Text, aliases()
	case *plan.FunctionFromNode:
		source.RangeName, source.ColumnAliases = n.Name.Text, aliases()
	case *plan.ProjectNode:
		source.RangeName, source.ColumnAliases = n.Name.Text, aliases()
	}
	q := QueryQualifier{Name: n.Name.Text, Alias: n.Name.Text, Columns: ns.Columns}
	if _, table := n.Input.(*parser.TableReference); table {
		q.Ref, q.Schema, q.Original = ns.Qualifiers[0].Ref, ns.Qualifiers[0].Schema, ns.Qualifiers[0].Original
		q.SystemOccurrence = ns.Qualifiers[0].SystemOccurrence
		q.relationOccurrence = ns.Qualifiers[0].relationOccurrence
		b.Query.Hidden[len(b.Query.Hidden)-1] = q
	} else if _, values := n.Input.(*parser.ValuesQuery); values {
		b.Query.Hidden[len(b.Query.Hidden)-1] = q
	} else if _, derived := n.Input.(*parser.DerivedQuery); derived {
		b.Query.Hidden[len(b.Query.Hidden)-1] = q
	} else if _, function := n.Input.(*parser.FunctionTable); function {
		q.ScalarAlias = ns.Qualifiers[0].ScalarAlias
		q.RowType = ns.Qualifiers[0].RowType
		b.Query.Hidden[len(b.Query.Hidden)-1] = q
	} else if _, function := n.Input.(*parser.FunctionFrom); function {
		q.ScalarAlias = ns.Qualifiers[0].ScalarAlias
		q.RowType = ns.Qualifiers[0].RowType
		b.Query.Hidden[len(b.Query.Hidden)-1] = q
	} else if _, table := n.Input.(*parser.JSONTable); table {
		b.Query.Hidden[len(b.Query.Hidden)-1] = q
	} else if _, table := n.Input.(*parser.XMLTable); table {
		b.Query.Hidden[len(b.Query.Hidden)-1] = q
	} else {
		q.ExcludeColumnDiagnostics = true
		b.Query.Hidden = append(b.Query.Hidden, q)
	}
	ns.Qualifiers = []QueryQualifier{q}
	return root, ns, nil
}

// bindJoinReferenceFrom is the *parser.JoinReference case of Binder.bindFromWithDefinitions.
func (b *Binder) bindJoinReferenceFrom(n *parser.JoinReference, ordinal int) (plan.Node, QueryNamespace, error) {
	joinOrdinal := b.Stored.joinCount
	inherited := b.Query.Namespace
	b.Stored.joinCount++
	left, lns, err := b.BindFrom(n.Left)
	if err != nil {
		return nil, QueryNamespace{}, err
	}
	oldStringForbidden := b.Clause.stringFromForbidden
	oldNamespace := b.Query.Namespace
	rightNamespace := lns
	prefix := 0
	if inherited != nil {
		prefix = len(inherited.Frame)
		rightNamespace, err = combineQueryNamespace(*inherited, rebaseQueryNamespace(lns, prefix))
		if err != nil {
			return nil, QueryNamespace{}, err
		}
	}
	b.Clause.stringFromForbidden = oldStringForbidden || n.Kind == parser.JoinRight || n.Kind == parser.JoinFull
	b.Query.Namespace = &rightNamespace
	right, rns, err := b.BindFrom(n.Right)
	b.Query.Namespace = oldNamespace
	b.Clause.stringFromForbidden = oldStringForbidden
	if err != nil {
		return nil, QueryNamespace{}, err
	}
	rns = rebaseQueryNamespace(rns, len(lns.Frame))
	ns, err := combineQueryNamespace(lns, rns)
	if err != nil {
		return nil, QueryNamespace{}, err
	}
	// Only captures of this join's local left operand forbid RIGHT/FULL.
	// Ancestor-prefix captures remain free for an enclosing boundary; a
	// descendant's internally satisfied correlation is not exported here.
	dependent, inheritedDemand, inheritedIdentity := false, false, false
	var forbidden plan.FunctionCorrelation
	captures := append([]plan.FunctionCorrelation(nil), fromCorrelations(left)...)
	for _, capture := range fromCorrelations(right) {
		if (capture.QueryOccurrence != 0 || capture.PresenceSlot != 0) && capture.Frame == b.Query.FrameID() {
			if !fromCorrelationInNamespace(&lns, capture) {
				if !fromCorrelationInNamespace(inherited, capture) {
					return nil, QueryNamespace{}, fmt.Errorf("stuntgres: invalid FROM correlation occurrence")
				}
				captures = append(captures, capture)
				inheritedDemand, inheritedIdentity = true, true
				continue
			}
			if !dependent || capture.Pos.Offset < forbidden.Pos.Offset {
				forbidden = capture
			}
			dependent = true
			continue
		}
		if capture.Frame != b.Query.FrameID() || capture.Slot < prefix {
			captures = append(captures, capture)
			inheritedDemand = inheritedDemand || capture.Frame == b.Query.FrameID()
			continue
		}
		if capture.Slot >= prefix+len(lns.Frame) {
			return nil, QueryNamespace{}, fmt.Errorf("stuntgres: invalid FROM correlation slot")
		}
		if !dependent || capture.Pos.Offset < forbidden.Pos.Offset {
			forbidden = capture
		}
		dependent = true
	}
	if dependent && (n.Kind == parser.JoinRight || n.Kind == parser.JoinFull) {
		e := expr.ErrorAt("42P10", "invalid reference to FROM-clause entry for table "+catalog.QuoteIdentifier(forbidden.Name), forbidden.Pos).(*sqlstate.Error)
		e.Detail = "The combining JOIN type must be INNER or LEFT for a LATERAL reference."
		return nil, QueryNamespace{}, e
	}
	if prefix != 0 && !inheritedDemand {
		previous := right
		right, err = RebaseFromCorrelation(b.Host, b.BindingCatalog(), right, b.Query.FrameID(), prefix)
		if err != nil {
			return nil, QueryNamespace{}, err
		}
		rebindFromNamespace(&ns, previous, right)
		prefix = 0
	}
	join := &plan.JoinNode{
		QuerySchema:               ns.Frame,
		Kind:                      n.Kind,
		Comma:                     n.Comma,
		Left:                      left,
		Right:                     right,
		LeftWidth:                 len(lns.Frame),
		RightWidth:                len(rns.Frame),
		ViewOrdinal:               joinOrdinal,
		CorrelatedRight:           dependent,
		Frame:                     b.Query.FrameID(),
		CorrelationPrefix:         prefix,
		CorrelationIdentityPrefix: inheritedIdentity,
		Correlations:              captures,
	}
	old := b.Query.Namespace
	b.Query.Namespace = &ns
	defer func() { b.Query.Namespace = old }()
	if n.On != nil {
		b.Clause.AggregateClause = "JOIN conditions"
		join.Predicate, err = b.BindBoolean(n.On, FilterContext, "JOIN/ON")
		if err != nil {
			return nil, QueryNamespace{}, err
		}
		if b.Params.NoParameters || b.Consumer.frozenDefinition {
			if err := b.CaptureViewLiterals(n.On, join.Predicate, ViewJoinLiteral, joinOrdinal); err != nil {
				return nil, QueryNamespace{}, err
			}
		}
	}
	keys := n.Using
	if n.Natural {
		for _, l := range lns.Columns {
			for _, r := range rns.Columns {
				if l.Descriptor.Name == r.Descriptor.Name {
					keys = append(keys, parser.Identifier{Text: l.Descriptor.Name})
					break
				}
			}
		}
	}
	var releaseEqualities []expr.Expr
	if ordinal >= 0 {
		for _, key := range keys {
			b.Capture.Namespaces[ordinal].Keys = append(b.Capture.Namespaces[ordinal].Keys, key.Text)
		}
	}
	if len(keys) > 0 {
		merged := make([]QueryColumn, 0, len(ns.Columns))
		for i, key := range keys {
			for _, prior := range keys[:i] {
				if prior.Text == key.Text {
					return nil, QueryNamespace{}, sqlstate.New("42701", fmt.Sprintf(`column name "%s" appears more than once in USING clause`, key.Text))
				}
			}
			l, err := usingQueryColumn(lns.Columns, key.Text, "left")
			if err != nil {
				return nil, QueryNamespace{}, err
			}
			r, err := usingQueryColumn(rns.Columns, key.Text, "right")
			if err != nil {
				return nil, QueryNamespace{}, err
			}
			pos := parser.Position{Offset: -1}
			le, re := b.QueryColumnAt(l, pos), b.QueryColumnAt(r, pos)
			raw := parser.OperatorExpr{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: "="}}}, Pos: pos}
			eq, err := b.BindComparisonOperands(raw, sqltype.CompareEqual, ComparisonOperand{Node: le}, ComparisonOperand{Node: re})
			if err != nil {
				return nil, QueryNamespace{}, err
			}
			if join.Predicate == nil {
				join.Predicate = eq
			} else {
				join.Predicate = plan.LogicalExpr{
					Info:  b.Info(b.Type(sqltype.Bool).Usage(), pos, expr.Properties{RowDependent: true}),
					Op:    parser.LogicalAnd,
					Left:  join.Predicate,
					Right: eq,
				}
			}
			operands := []ComparisonOperand{{Node: le}, {Node: re}}
			view := b.BindingCatalog()
			usage, err := CommonExpressionUsage(view, operands, b.Type(sqltype.Text).Usage(), "JOIN/USING")
			if err != nil {
				return nil, QueryNamespace{}, err
			}
			// Equality can compare the keys at a different type. Both inputs
			// must convert to the merged type even if only one is retained.
			for _, operand := range operands {
				source := operand.Node.ResultUsage()
				if source.Type != usage.Type && catalog.CanCoerce(view, source, usage, sqltype.Implicit) != nil {
					return nil, QueryNamespace{}, sqlstate.New("XX000", fmt.Sprintf(
						"failed to find conversion function from %s to %s",
						b.DiagnosticTypeName(source.Type), b.DiagnosticTypeName(usage.Type),
					))
				}
			}
			column := l
			if n.Kind == parser.JoinRight || n.Kind == parser.JoinInner && l.Descriptor.Usage != usage && r.Descriptor.Usage == usage {
				column = r
			}
			chosen := le
			if column.Slot == r.Slot {
				chosen = re
			}
			if b.capturesReleaseQuery() {
				releaseEqualities = append(releaseEqualities, eq)
			}
			if n.Kind == parser.JoinFull || column.Descriptor.Usage != usage {
				var value expr.Expr
				if n.Kind == parser.JoinFull {
					lv, err := b.CoerceConditional(ComparisonOperand{Node: le}, usage, "JOIN/USING")
					if err != nil {
						return nil, QueryNamespace{}, err
					}
					rv, err := b.CoerceConditional(ComparisonOperand{Node: re}, usage, "JOIN/USING")
					if err != nil {
						return nil, QueryNamespace{}, err
					}
					value = plan.ConditionalExpr{Info: b.Info(usage, pos, expr.Properties{RowDependent: true}), Kind: parser.Coalesce, Args: []expr.Expr{lv, rv}}
				} else {
					value, err = b.CoerceConditional(ComparisonOperand{Node: chosen}, usage, "JOIN/USING")
					if err != nil {
						return nil, QueryNamespace{}, err
					}
				}
				if value.ResultUsage() != usage {
					// A same-type common key can still lose its typmod.
					// Publish that relabel in the recipe as well as the slot.
					input, annotations := DomainCoercionInput(value, usage)
					info, err := b.coercionInfo(b.Info(usage, pos, input.Properties()), input)
					if err != nil {
						return nil, QueryNamespace{}, err
					}
					coercionPlan, err := sqltype.PlanCoercion(input.ResultUsage(), info.Usage, sqltype.Implicit)
					if err != nil {
						return nil, QueryNamespace{}, err
					}
					info.Property = CoercionProperties(input, coercionPlan)
					value = RestoreDomainCastCollations(annotations, plan.CoercionExpr{Info: info, Child: input, Plan: coercionPlan, Mode: sqltype.Implicit})
				}
				column = QueryColumn{Descriptor: catalog.Column{Name: key.Text, Usage: usage}, Slot: len(ns.Frame), Leaf: -1, Physical: -1, HideStar: column.HideStar}
				join.Merges = append(join.Merges, value)
				ns.Frame = append(ns.Frame, column.Descriptor)
			}
			column.Descriptor.Name = key.Text
			merged = append(merged, column)
		}
		if n.UsingAlias != nil {
			q := QueryQualifier{Name: n.UsingAlias.Text, Alias: n.UsingAlias.Text, Columns: append([]QueryColumn(nil), merged...), ExcludeColumnDiagnostics: true}
			for _, prior := range ns.Qualifiers {
				if prior.Name == q.Name {
					return nil, QueryNamespace{}, sqlstate.New("42712", fmt.Sprintf(`table name "%s" specified more than once`, q.Name))
				}
			}
			ns.Qualifiers = append(ns.Qualifiers, q)
		}
		for _, c := range ns.Columns {
			key := false
			for _, k := range keys {
				if k.Text == c.Descriptor.Name {
					key = true
					break
				}
			}
			if !key {
				merged = append(merged, c)
			}
		}
		ns.Columns = merged
	}
	if n.Kind != parser.JoinInner {
		// ON and USING bind against the original operands. Only the outward
		// namespace acquires nullable proofs; child/catalog descriptors stay immutable.
		nullable := func(slot int) bool {
			return n.Kind == parser.JoinFull && slot < join.LeftWidth+join.RightWidth ||
				n.Kind == parser.JoinLeft && slot >= join.LeftWidth && slot < join.LeftWidth+join.RightWidth ||
				n.Kind == parser.JoinRight && slot < join.LeftWidth
		}
		for i := range ns.Frame {
			if nullable(i) {
				ns.Frame[i].Nullable, ns.Frame[i].NullabilityKnown = true, true
			}
		}
		for i := range ns.Columns {
			c := &ns.Columns[i]
			if nullable(c.Slot) {
				c.Descriptor.Nullable, c.Descriptor.NullabilityKnown = true, true
			}
		}
		for i := range ns.Qualifiers {
			if i < len(lns.Qualifiers) && (n.Kind == parser.JoinRight || n.Kind == parser.JoinFull) ||
				i >= len(lns.Qualifiers) && i < len(lns.Qualifiers)+len(rns.Qualifiers) && (n.Kind == parser.JoinLeft || n.Kind == parser.JoinFull) {
				ns.Qualifiers[i].NullExtended = true
			}
			copied := false
			for j, column := range ns.Qualifiers[i].Columns {
				if !nullable(column.Slot) {
					continue
				}
				if !copied {
					ns.Qualifiers[i].Columns = append([]QueryColumn(nil), ns.Qualifiers[i].Columns...)
					copied = true
				}
				c := &ns.Qualifiers[i].Columns[j]
				c.Descriptor.Nullable, c.Descriptor.NullabilityKnown = true, true
			}
		}
	}
	if !n.Comma {
		for i := range ns.Qualifiers {
			ns.Qualifiers[i].SystemColumnsHidden = true
		}
	}
	join.QuerySchema = ns.Frame
	if b.capturesReleaseQuery() {
		if err := b.captureReleaseJoin(n, join, &ns, [2][]QueryColumn{lns.Columns, rns.Columns}, keys, releaseEqualities); err != nil {
			return nil, QueryNamespace{}, err
		}
	}
	return join, ns, nil
}

func usingQueryColumn(columns []QueryColumn, name, side string) (QueryColumn, error) {
	var result QueryColumn
	count := 0
	for _, c := range columns {
		if c.Descriptor.Name == name {
			result = c
			count++
		}
	}
	if count == 0 {
		return result, sqlstate.New("42703", fmt.Sprintf(`column "%s" specified in USING clause does not exist in %s table`, name, side))
	}
	if count > 1 {
		return result, sqlstate.New("42702", fmt.Sprintf(`common column name "%s" appears more than once in %s table`, name, side))
	}
	return result, nil
}

func (level *QueryScopeState) queryAliasVisible(name string, ref ids.ObjectRef) bool {
	if level.Namespace != nil {
		for _, q := range level.Namespace.Qualifiers {
			if q.Name == name && q.Ref == ref {
				return true
			}
		}
	}
	for i := len(level.Scopes) - 1; i >= 0; i-- {
		scope := &level.Scopes[i]
		if !scope.allowed || scope.namespace == nil {
			continue
		}
		for _, q := range scope.namespace.Qualifiers {
			if q.Name == name && q.Ref == ref {
				return true
			}
		}
	}
	return false
}

func (level *QueryScopeState) queryQualifierNeedsLateral(q QueryQualifier) bool {
	if level.NonLateral {
		return true
	}
	for i := len(level.Scopes) - 1; i >= 0; i-- {
		scope := &level.Scopes[i]
		if scope.allowed && !scope.nonLateral {
			continue
		}
		qualifiers := scope.hidden
		if len(qualifiers) == 0 && scope.namespace != nil {
			qualifiers = scope.namespace.Qualifiers
		}
		for _, candidate := range qualifiers {
			if candidate.Name == q.Name && candidate.Ref == q.Ref {
				return true
			}
		}
	}
	return false
}

func (b *Binder) bindFromQuery(source *parser.DerivedQuery) (*plan.Query, error) {
	if !source.Lateral {
		return b.bindSelectScoped(source.Query, false, true)
	}
	// Actual free captures, not a blanket namespace guard, decide whether a
	// RIGHT/FULL boundary consumes forbidden local-left references.
	oldClause, oldForbidden := b.Clause.AggregateClause, b.Clause.stringFromForbidden
	b.Clause.AggregateClause, b.Clause.stringFromForbidden = "FROM", false
	defer func() {
		b.Clause.AggregateClause, b.Clause.stringFromForbidden = oldClause, oldForbidden
	}()
	return b.bindSelectScoped(source.Query, false, false)
}

func (b *Binder) BindMixedFunctionTable(
	rawCalls []parser.FunctionExpr,
	ordinality bool,
	ordinal int,
	definitions []parser.FunctionColumnDefinition,
	multiUnnest bool,
) (plan.Node, QueryNamespace, error) {
	calls := make([]expr.Expr, len(rawCalls))
	oldClause := b.Clause.AggregateClause
	b.Clause.AggregateClause = "FROM"
	defer func() { b.Clause.AggregateClause = oldClause }()
	// Selected calls diagnose actual P/L captures after binding, rather
	// than inheriting the string family's blanket FROM lookup guard.
	oldForbidden := b.Clause.stringFromForbidden
	b.Clause.stringFromForbidden = false
	defer func() { b.Clause.stringFromForbidden = oldForbidden }()
	// FROM arguments are query expressions even before a local FROM
	// namespace exists. An empty local frame still permits lexical outer
	// references through queryScopes, including nested correlated SRFs.
	if b.Query.Namespace == nil {
		b.Query.Namespace = &QueryNamespace{}
		defer func() { b.Query.Namespace = nil }()
	}
	for i, raw := range rawCalls {
		name := raw.Name.Parts[len(raw.Name.Parts)-1].Text
		if name == "string_to_table" {
			b.Clause.stringFromForbidden = oldForbidden
		}
		expr, err := b.BindFunctionSource(raw)
		b.Clause.stringFromForbidden = false
		if err != nil {
			return nil, QueryNamespace{}, err
		}
		calls[i] = expr
	}
	if len(definitions) != 0 {
		pos := definitions[0].Name.Pos
		switch {
		case multiUnnest:
			return nil, QueryNamespace{}, functionDefinitionError(
				"UNNEST() with multiple arguments cannot have a column definition list",
				"Use separate UNNEST() calls inside ROWS FROM(), and attach a column definition list to each one.",
				pos,
			)
		case len(calls) > 1:
			return nil, QueryNamespace{}, functionDefinitionError(
				"ROWS FROM() with multiple functions cannot have a column definition list",
				"Put a separate column definition list for each function inside ROWS FROM().",
				pos,
			)
		case ordinality:
			return nil, QueryNamespace{}, functionDefinitionError(
				"WITH ORDINALITY cannot be used with a column definition list",
				"Put the column definition list inside ROWS FROM().",
				pos,
			)
		}
	}
	width := 0
	for i, raw := range rawCalls {
		columns := raw.ColumnDefinitions
		if len(definitions) != 0 {
			if len(columns) != 0 {
				return nil, QueryNamespace{}, expr.ErrorAt("42601", "multiple column definition lists are not allowed for the same function", definitions[0].Name.Pos)
			}
			columns = definitions
		}
		node, err := b.CompleteFunctionDefinitions(raw, calls[i], columns)
		if err != nil {
			return nil, QueryNamespace{}, err
		}
		if !expr.AllowsSource(node) {
			return nil, QueryNamespace{}, expr.ErrorAt("0A000", "function table source is unsupported", raw.Pos)
		}
		calls[i] = node
		width += plan.FunctionFromCallWidth(node)
	}
	if ordinality {
		width++
	}
	columns := make([]QueryColumn, 0, width)
	for i, node := range calls {
		if shape := node.ResultUsage().Type.BaseType(); shape.IsComposite() {
			owner := b.rangeFunctionResultOwner(shape)
			source, declares := node.(expr.SourceResultDeclaration)
			declares = declares && source.SourceResultDeclaration()
			if declares && owner == nil {
				return nil, QueryNamespace{}, fmt.Errorf("stuntgres: invalid function result declaration")
			}
			for j := range shape.CompositeLen() {
				member := shape.CompositeMember(j)
				column := QueryColumn{
					Descriptor: catalog.Column{Name: member.Name, Usage: member.Usage},
					Slot:       len(columns), Leaf: -1, Physical: -1,
				}
				if owner != nil {
					// The nominal shape and declaration share their ordered live
					// members, including gaps in stable attribute numbers.
					if j >= len(owner.Attributes) || j >= len(owner.Columns) || owner.Attributes[j] != member.Attribute || owner.Columns[j].Usage != member.Usage {
						return nil, QueryNamespace{}, fmt.Errorf("stuntgres: invalid function result declaration")
					}
					column.rangeOwner, column.rangeAttribute = owner, member.Attribute
					if declares {
						declared := owner.Columns[j]
						column.Descriptor.Nullable, column.Descriptor.NullabilityKnown = declared.Nullable, declared.NullabilityKnown
					}
				}
				columns = append(columns, column)
			}
		} else {
			name := expr.SourceOutName(node)
			if name == "" {
				parts := rawCalls[i].Name.Parts
				name = parts[len(parts)-1].Text
			}
			columns = append(columns, QueryColumn{
				Descriptor: catalog.Column{Name: name, Usage: node.ResultUsage()},
				Slot:       len(columns), Leaf: -1, Physical: -1,
			})
		}
	}
	if ordinality {
		columns = append(columns, QueryColumn{
			Descriptor: catalog.Column{Name: "ordinality", Usage: b.Type(sqltype.Int8).Usage()},
			Slot:       len(columns), Leaf: -1, Physical: -1,
		})
	}
	schema := make([]catalog.Column, len(columns))
	for i, column := range columns {
		schema[i] = column.Descriptor
	}
	name := rawCalls[0].Name.Parts[len(rawCalls[0].Name.Parts)-1].Text
	q := QueryQualifier{
		Name:        name,
		Original:    name,
		Columns:     columns,
		ScalarAlias: len(calls) == 1 && !ordinality && !calls[0].ResultUsage().Type.BaseType().IsComposite(),
	}
	if len(calls) == 1 && !ordinality {
		shape := calls[0].ResultUsage().Type.BaseType()
		if shape.IsComposite() && !sqltype.IsPseudo(shape.ID()) {
			q.RowType = shape
		}
	}
	if ordinal >= 0 {
		for i, raw := range rawCalls {
			bound := calls[i]
			path := ViewLiteralPath{Query: b.Query.FrameID(), Clause: ViewFunctionLiteral, Source: ordinal, Target: i}
			at := 0
			if err := b.CaptureViewLiteralTree(raw, bound, path, &at); err != nil {
				return nil, QueryNamespace{}, err
			}
		}
	}
	captures := b.Query.functionCorrelations(calls)
	b.Query.Hidden = append(b.Query.Hidden, q)
	return &plan.FunctionFromNode{
		QuerySchema:     schema,
		Calls:           calls,
		Ordinality:      ordinality,
		Frame:           b.Query.FrameID(),
		Correlated:      len(captures) != 0,
		Correlations:    captures,
		RegexpNamespace: true,
		ViewOrdinal:     ordinal,
	}, QueryNamespace{
		Columns:    columns,
		Qualifiers: []QueryQualifier{q},
		Frame:      schema,
	}, nil
}

func (b *Binder) rangeFunctionResultOwner(shape *sqltype.Descriptor) *catalog.Relation {
	if sqltype.IsPseudo(shape.ID()) {
		return nil
	}
	descriptor, _ := b.definitionDescriptor(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(shape.ID())})
	typ, ok := descriptor.(*catalog.Type)
	if !ok || typ.SQLType != shape || typ.OwningRelation == (ids.ObjectAddress{}) {
		return nil
	}
	descriptor, _ = b.definitionDescriptor(typ.OwningRelation)
	owner, ok := descriptor.(*catalog.Relation)
	if !ok || owner.RowType != shape.ID() {
		return nil
	}
	return owner
}

func (level *QueryScopeState) freezeViewColumns(columns []QueryColumn) []ViewNamespaceColumn {
	out := make([]ViewNamespaceColumn, len(columns))
	for i, c := range columns {
		out[i] = ViewNamespaceColumn{Name: c.Descriptor.Name, Slot: c.Slot, Leaf: c.Leaf}
		if c.Leaf >= 0 {
			out[i].Attribute = level.Sources[c.Leaf].Relation.Attributes[c.Physical]
		}
	}
	return out
}
