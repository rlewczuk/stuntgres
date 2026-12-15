package table

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/sequence"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// PartitionAlterActions admits whole action lists to the hierarchy ALTER path.
// A list of ordinary ADD COLUMN actions and/or DROP COLUMN actions is admitted
// when every ADD definition fits the single-column shape; mixed lists with
// other actions stay outside that boundary. Named DROP is limited to CHECK and
// NOT NULL constraints or a missing name.
func PartitionAlterActions(root *catalog.Relation, actions []parser.AlterTableAction) bool {
	if len(actions) == 0 {
		return false
	}
	if actions[0].Action == parser.AddColumn || actions[0].Action == parser.DropColumn {
		for _, a := range actions {
			switch a.Action {
			case parser.AddColumn:
				if !partitionAddColumnShape(root.RelationKind, a.Definition) {
					return false
				}
			case parser.DropColumn:
			default:
				return false
			}
		}
		return true
	}
	names := map[string]bool{}
	for _, c := range root.Constraints.Check {
		names[c.Name] = true
	}
	for _, c := range root.Constraints.NotNull {
		names[c.Name] = true
	}
	for _, a := range actions {
		switch a.Action {
		case parser.SetAccessMethod, parser.ClusterOn, parser.SetWithoutCluster, parser.SetWithoutOIDs, parser.SetReplicaIdentity:
			// These intents belong only to the selected root, never its leaves.
		case parser.SetStorage, parser.SetCompression, parser.SetColumnStatistics, parser.SetColumnOptions, parser.ResetColumnOptions:
		case parser.SetRelationOptions,
			parser.ResetRelationOptions,
			parser.EnableRule,
			parser.DisableRule,
			parser.EnableReplicaRule,
			parser.EnableAlwaysRule,
			parser.EnableTrigger,
			parser.DisableTrigger,
			parser.EnableReplicaTrigger,
			parser.EnableAlwaysTrigger:
			// Root-only metadata companions do not expand the shape whitelist.
		case parser.AddCheck:
			if a.Check == nil {
				return false
			}
		case parser.AddNotNull:
		case parser.SetNotNull, parser.DropNotNull:
		case parser.ValidateConstraint, parser.AlterConstraint, parser.AlterConstraintInherit, parser.AlterConstraintEnforcement, parser.AlterConstraintTiming:
			// Resolve kind and missing-name diagnostics at the actual misc phase.
		case parser.SetColumnDefault, parser.DropColumnDefault:
			if root.RelationKind == catalog.ForeignRelation {
				return false
			}
		case parser.DropConstraint:
			if catalog.RelationConstraintNameExists(root, a.Constraint.Text) && !names[a.Constraint.Text] {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// LeafUniqueAddActions admits a local key addition to a plain partition leaf.
// The leaf creates its own constraint and backing index through the ordinary
// ALTER TABLE pipeline; no parent constraint or descendant is touched.
func LeafUniqueAddActions(root *catalog.Relation, actions []parser.AlterTableAction) bool {
	if root == nil || len(actions) == 0 || root.RelationKind != catalog.TableRelation ||
		root.Membership == nil || root.Partition != nil || root.Inheritance != nil {
		return false
	}
	for _, action := range actions {
		switch action.Action {
		case parser.AddUnique:
			if action.Unique == nil {
				return false
			}
		case parser.AddUsingIndex:
			if action.UsingIndex == nil {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// partitionAddColumnShape admits local table and partitioned-table columns with
// any DEFAULT expression, nullable or NOT NULL, and nullable columns without a
// default. Foreign targets retain their narrow NOT NULL literal-DEFAULT
// admission; other constraint shapes keep their boundaries.
func partitionAddColumnShape(kind catalog.RelationKind, definition *parser.Column) bool {
	if definition == nil || definition.Collation != nil ||
		len(definition.ForeignOptions) != 0 || sequence.SerialTypeName(definition.TypeName) != "" {
		return false
	}
	var notNull, hasDefault, literalDefault bool
	for _, constraint := range definition.Constraints {
		if constraint.EnforcementSet || constraint.DeferrabilitySet || constraint.InitiallySet || constraint.TimingError != "" {
			return false
		}
		if constraint.Check != nil || constraint.Unique != nil || constraint.ForeignKey != nil ||
			constraint.Identity != nil || constraint.Generation != nil {
			return false
		}
		if constraint.NotNull {
			notNull = true
		}
		if constraint.Default != nil {
			hasDefault = true
			switch constraint.Default.(type) {
			case parser.LiteralExpr, parser.TypedLiteralExpr:
				literalDefault = true
			}
		}
	}
	if kind != catalog.TableRelation && kind != catalog.PartitionedRelation {
		return len(definition.Constraints) == 2 && notNull && literalDefault
	}
	// An explicit NULL declaration has no constraint kind or default.
	if hasDefault {
		return true
	}
	return !notNull
}

// AlterGraph is statement-owned constraint scratch, not partition topology.
// Only ordinary relations persist a TableInheritance; partitions persist exact
// provenance on the constraint itself.
func AlterGraph(d *catalog.Relation) *catalog.TableInheritance {
	if !catalog.HierarchyRelation(d) {
		return catalog.CloneInheritance(d.Inheritance)
	}
	g := &catalog.TableInheritance{Checks: map[string]catalog.InheritedConstraint{}, NotNull: map[int32]catalog.InheritedConstraint{}}
	if d.Membership != nil {
		g.Parents = []catalog.InheritanceParent{{Relation: d.Membership.Parent, Seqno: 1}}
	}
	for _, c := range d.Constraints.Check {
		g.Checks[c.Name] = catalog.ConstraintOrigin(c.PartitionOrigin)
	}
	for _, c := range d.Constraints.NotNull {
		g.NotNull[c.Attribute] = catalog.ConstraintOrigin(c.PartitionOrigin)
	}
	return g
}

// PartitionDropColumnDiagnostics reports the partition-specific DROP COLUMN
// diagnostics shared by consumer admission and planning. Absent names start the
// ordinary 42703/IF EXISTS notice path; an existing inherited column on a direct
// partition is rejected first, then a partition-key column, then ONLY with
// children.
func PartitionDropColumnDiagnostics(root *catalog.Relation, raw *parser.AlterTable) error {
	for _, a := range raw.Actions {
		if a.Action != parser.DropColumn {
			continue
		}
		slot, exists := root.Index[a.Column.Text]
		if !exists {
			continue
		}
		if root.Membership != nil {
			return sqlstate.New("42P16", fmt.Sprintf(`cannot drop inherited column "%s"`, a.Column.Text))
		}
		if err := partitionKeyDropDiagnostic(root, a.Column.Text, root.Attributes[slot]); err != nil {
			return err
		}
		if raw.Only && root.Partition != nil && len(root.Partition.Children) != 0 {
			err := sqlstate.New("42P16", "cannot drop column from only the partitioned table when partitions exist")
			err.Hint = "Do not specify the ONLY keyword."
			return err
		}
	}
	return nil
}

// partitionDescendantDropColumnDiagnostics rejects a propagated DROP COLUMN
// when the receiving partition node forms part of its own partition key.
func partitionDescendantDropColumnDiagnostics(node *catalog.Relation, actions []parser.AlterTableAction) error {
	for _, a := range actions {
		if a.Action != parser.DropColumn {
			continue
		}
		slot, exists := node.Index[a.Column.Text]
		if !exists {
			continue
		}
		if err := partitionKeyDropDiagnostic(node, a.Column.Text, node.Attributes[slot]); err != nil {
			return err
		}
	}
	return nil
}

func partitionKeyDropDiagnostic(node *catalog.Relation, column string, attribute int32) error {
	if !catalog.PartitionKeyDependsOn(node, ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: node.Address().ObjectID, SubID: attribute}) {
		return nil
	}
	return sqlstate.New("42P16", fmt.Sprintf(`cannot drop column "%s" because it is part of the partition key of relation "%s"`, column, node.Name()))
}

func planPartitionAlter(view catalog.Read, root *catalog.Relation, raw *parser.AlterTable) (InheritanceAlterPlan, bool, error) {
	if !PartitionAlterActions(root, raw.Actions) {
		return InheritanceAlterPlan{}, false, sqlstate.New("0A000", "altering partition hierarchies is unsupported")
	}
	if err := PartitionDropColumnDiagnostics(root, raw); err != nil {
		return InheritanceAlterPlan{}, false, err
	}
	if err := partitionDirectAlterGuard(root, raw.Actions); err != nil {
		return InheritanceAlterPlan{}, false, err
	}
	targets := InheritanceAlterOrder(view, root)
	if raw.Only && len(targets) > 1 {
		for _, a := range raw.Actions {
			fresh := false
			switch a.Action {
			case parser.AddColumn:
				if _, exists := root.Index[a.Definition.Name]; !exists {
					return InheritanceAlterPlan{}, false, sqlstate.New("42P16", "column must be added to child tables too")
				}
			case parser.AddCheck:
				fresh = !slices.ContainsFunc(root.Constraints.Check, func(c catalog.CheckConstraint) bool { return c.Name == a.Check.Name.Text })
			case parser.SetNotNull, parser.AddNotNull:
				fresh = true
				if slot, ok := root.Index[a.Column.Text]; ok {
					fresh = !slices.ContainsFunc(root.Constraints.NotNull, func(c catalog.NotNullConstraint) bool { return c.Attribute == root.Attributes[slot] })
				}
			}
			if fresh {
				err := sqlstate.New("42P16", "constraint must be added to child tables too")
				if a.Action == parser.SetNotNull {
					err.Hint = "Do not specify the ONLY keyword."
				}
				return InheritanceAlterPlan{}, false, err
			}
		}
	}
	return InheritanceAlterPlan{
		Root:      root,
		Targets:   targets,
		Partition: true,
		Only:      raw.Only,
		Actions:   raw.Actions,
		Selected:  map[ids.ObjectAddress]bool{},
		Events:    map[ids.ObjectAddress][]InheritanceAlterEvent{},
	}, inheritancePreparatoryLocks(root, raw.Actions, raw.Only), nil
}

func partitionDirectAlterGuard(root *catalog.Relation, actions []parser.AlterTableAction) error {
	for _, a := range actions {
		if a.Action == parser.AddColumn && root.Membership != nil {
			return sqlstate.New("42809", "cannot add column to a partition")
		}
		if a.Action == parser.DropConstraint {
			for _, c := range root.Constraints.Check {
				if c.Name == a.Constraint.Text && catalog.ConstraintOrigin(c.PartitionOrigin).Count() != 0 {
					return sqlstate.New("42P16", fmt.Sprintf(`cannot drop inherited constraint "%s" of relation "%s"`, c.Name, root.Name()))
				}
			}
		}
		for _, c := range root.Constraints.NotNull {
			match := a.Action == parser.DropConstraint && c.Name == a.Constraint.Text
			if slot, ok := root.Index[a.Column.Text]; ok && a.Action == parser.DropNotNull {
				match = c.Attribute == root.Attributes[slot]
			}
			if match && catalog.ConstraintOrigin(c.PartitionOrigin).Count() != 0 {
				if a.Action == parser.DropNotNull {
					return sqlstate.New("42P16", fmt.Sprintf(`column "%s" is marked NOT NULL in parent table`, a.Column.Text))
				}
				return sqlstate.New("42P16", fmt.Sprintf(`cannot drop inherited constraint "%s" of relation "%s"`, c.Name, root.Name()))
			}
		}
	}
	return nil
}

func partitionInheritedActions(state *InheritanceAlterPlan, old *catalog.Relation) ([]parser.AlterTableAction, *catalog.TableInheritance, error) {
	graph := AlterGraph(old)
	var actions []parser.AlterTableAction
	for _, a := range InheritanceParentActions(state, old) {
		switch a.Action {
		case parser.AddColumn:
			a.Definition = inheritedColumnDefinition(a.Definition)
			actions = append(actions, a)
		case parser.DropColumn:
			if !state.Only {
				actions = append(actions, a)
			}
		case parser.SetStorage, parser.SetColumnStatistics:
			if !state.Only {
				actions = append(actions, a)
			}
		case parser.SetColumnDefault, parser.DropColumnDefault:
			if !state.Only {
				actions = append(actions, a)
			}
		case parser.ValidateConstraint:
			// Keep the logical column until the completed child definition exists.
			actions = append(actions, a)
		case parser.AddCheck, parser.AddNotNull, parser.SetNotNull:
			if !state.Only {
				actions = append(actions, a)
			}
		case parser.DropConstraint:
			p := graph.Checks[a.Constraint.Text]
			p.Origins = nil
			if state.Only {
				p.Local = true
			}
			graph.Checks[a.Constraint.Text] = p
			if !p.Local {
				actions = append(actions, a)
			}
		case parser.DropNotNull:
			if slot, ok := old.Index[a.Column.Text]; ok {
				attr := old.Attributes[slot]
				p := graph.NotNull[attr]
				p.Origins = nil
				if state.Only {
					p.Local = true
				}
				graph.NotNull[attr] = p
				if !p.Local {
					actions = append(actions, a)
				}
			}
		}
	}
	if err := partitionDescendantDropColumnDiagnostics(old, actions); err != nil {
		return nil, nil, err
	}
	return actions, graph, nil
}

func finishPartitionCandidate(state *InheritanceAlterPlan, view catalog.Read, old, next *catalog.Relation) (*catalog.Relation, error) {
	copy := *next
	copy.Constraints.Check = slices.Clone(next.Constraints.Check)
	copy.Constraints.NotNull = slices.Clone(next.Constraints.NotNull)
	graph := state.Graph
	var incoming []parser.AlterTableAction
	if state.Descendant {
		incoming = InheritanceParentActions(state, old)
	}
	for i := range copy.Constraints.Check {
		c := &copy.Constraints.Check[i]
		p := catalog.ConstraintOrigin(c.PartitionOrigin)
		if state.Descendant {
			p = graph.Checks[c.Name]
		}
		if state.Descendant {
			for _, a := range incoming {
				if a.Action != parser.AddCheck || a.Check.Name.Text != c.Name {
					continue
				}
				parent := view.MustRelation(old.Membership.Parent)
				for _, pc := range parent.Constraints.Check {
					if pc.Name == c.Name {
						p = catalog.InheritedConstraint{Origins: []catalog.InheritanceOrigin{{Parent: parent.Address(), Constraint: pc.OID}}}
					}
				}
			}
		}
		c.PartitionOrigin = &p
	}
	for i := range copy.Constraints.NotNull {
		c := &copy.Constraints.NotNull[i]
		p := catalog.ConstraintOrigin(c.PartitionOrigin)
		if state.Descendant {
			p = graph.NotNull[c.Attribute]
		}
		if state.Descendant {
			for _, a := range incoming {
				if a.Action != parser.AddNotNull && a.Action != parser.SetNotNull {
					continue
				}
				slot, ok := copy.Index[a.Column.Text]
				if !ok || copy.Attributes[slot] != c.Attribute {
					continue
				}
				parent := view.MustRelation(old.Membership.Parent)
				ps := parent.Index[a.Column.Text]
				for _, pc := range parent.Constraints.NotNull {
					if pc.Attribute == parent.Attributes[ps] {
						p.Origins = []catalog.InheritanceOrigin{{Parent: parent.Address(), Attribute: pc.Attribute, Constraint: pc.OID}}
					}
				}
			}
		}
		c.PartitionOrigin = &p
	}
	return &copy, nil
}
