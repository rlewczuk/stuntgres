package tablecmds

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

type partitionForeignKeyDropRelation struct {
	before *catalog.Relation
	oids   []ids.OID
}

type partitionForeignKeyDropPlan struct {
	source    catalog.Read
	relations []partitionForeignKeyDropRelation
	original  []ids.OID
	consumed  bool
}

func executePartitionForeignKeyDropAndUnlock(
	scope *core.StatementScope,
	auth core.AuthorizationView,
	root *catalog.Relation,
	syntax *parser.AlterTable,
) (core.Result, error) {
	e := scope.Engine()
	stage := e.BeginAuthorizedCatalogStage(auth, scope.Op.Session)
	stage.Indexes().Output = scope.Output
	for _, observed := range scope.PartitionRelations {
		stage.DomainBases = append(stage.DomainBases, observed)
	}
	path, err := core.ReferencePath(auth)
	if err != nil {
		e.Mu.Unlock()
		e.DiscardCatalogStage(stage)
		return core.Result{}, err
	}
	stage.Drop.DependencyPath = path
	e.Mu.Unlock()
	defer e.DiscardCatalogStage(stage)
	plan, err := preparePartitionForeignKeyDrop(scope, stage, root, syntax.Actions)
	if err != nil {
		return core.Result{}, err
	}
	if err := plan.Apply(stage); err != nil {
		return core.Result{}, err
	}
	if _, err := e.ValidateCatalogStage(scope.Op.Context(), stage); err != nil {
		return core.Result{}, err
	}
	err = e.StageCatalogOverlay(scope, stage, scope.PendingCatalog().Clone())
	return core.Result{}, err
}

func preparePartitionForeignKeyDrop(
	scope *core.StatementScope,
	stage *core.CatalogStage,
	root *catalog.Relation,
	actions []parser.AlterTableAction,
) (*partitionForeignKeyDropPlan, error) {
	view := stage.StageRead()
	current, ok := view.Relation(root.Address())
	if !ok || current.Partition == nil {
		return nil, ids.ErrCatalogReplaced
	}
	dropped := make(map[ids.OID]bool)
	var original []ids.OID
	for _, action := range actions {
		if action.Action != parser.DropConstraint {
			return nil, ids.ErrCatalogReplaced
		}
		name := action.Constraint.Text
		var found *catalog.ForeignKeyConstraint
		for i := range current.Constraints.ForeignKeys {
			foreign := &current.Constraints.ForeignKeys[i]
			if foreign.ParentOID == 0 && foreign.Name == name && !dropped[foreign.OID] {
				found = foreign
				break
			}
		}
		if found != nil {
			dropped[found.OID] = true
			original = append(original, found.OID)
			continue
		}
		if !action.IfExists {
			return nil, sqlstate.New("42704", fmt.Sprintf(`constraint "%s" of relation "%s" does not exist`, name, current.Name()))
		}
		scope.Op.EmitNotice(session.LevelNotice, sqlstate.Error{
			Severity:            "NOTICE",
			SeverityUnlocalized: "NOTICE",
			Code:                "00000",
			Message:             fmt.Sprintf(`constraint "%s" of relation "%s" does not exist, skipping`, name, current.Name()),
		})
	}
	plan := &partitionForeignKeyDropPlan{source: view, original: original}
	rootOIDs := make([]ids.OID, 0)
	for _, foreign := range current.Constraints.ForeignKeys {
		if dropped[foreign.OID] || foreign.ParentOID != 0 && dropped[foreign.ParentOID] {
			rootOIDs = append(rootOIDs, foreign.OID)
		}
	}
	if len(rootOIDs) == 0 {
		return nil, ids.ErrCatalogReplaced
	}
	plan.relations = append(plan.relations, partitionForeignKeyDropRelation{before: current, oids: rootOIDs})
	for _, address := range current.Partition.Children {
		leaf, exists := view.Relation(address)
		if !exists {
			return nil, ids.ErrCatalogReplaced
		}
		var leafOIDs []ids.OID
		for _, foreign := range leaf.Constraints.ForeignKeys {
			if foreign.ParentOID != 0 && dropped[foreign.ParentOID] {
				leafOIDs = append(leafOIDs, foreign.OID)
			}
		}
		if len(leafOIDs) != 0 {
			plan.relations = append(plan.relations, partitionForeignKeyDropRelation{before: leaf, oids: leafOIDs})
		}
	}
	slices.SortFunc(plan.relations, func(a, b partitionForeignKeyDropRelation) int {
		return ids.CompareObjectID(a.before.Address(), b.before.Address())
	})
	return plan, nil
}

func (plan *partitionForeignKeyDropPlan) Apply(stage *core.CatalogStage) error {
	if plan == nil || plan.consumed {
		return ids.ErrCatalogReplaced
	}
	current := stage.StageRead()
	if current.CatalogOwner() != plan.source.CatalogOwner() || current.Epoch() != plan.source.Epoch() {
		return ids.ErrCatalogReplaced
	}
	for _, relation := range plan.relations {
		if current.Get(relation.before.Address()) != relation.before {
			return ids.ErrCatalogReplaced
		}
	}
	plan.consumed = true
	for _, oid := range plan.original {
		stage.MarkDrop(ids.ObjectAddress{ClassID: ids.ConstraintClassID, ObjectID: oid}, catalog.DropProvenance{Original: true})
	}
	for _, relation := range plan.relations {
		if relation.before.Revision() == ids.DefinitionRevision(^uint64(0)) {
			return fmt.Errorf("stuntgres: definition revision exhausted")
		}
		next := *relation.before
		next.Constraints.ForeignKeys = slices.DeleteFunc(slices.Clone(relation.before.Constraints.ForeignKeys), func(foreign catalog.ForeignKeyConstraint) bool {
			return slices.Contains(relation.oids, foreign.OID)
		})
		next.ObjectRevision++
		if err := stage.ReplaceRelationProjection(relation.before, &next); err != nil {
			return err
		}
	}
	return nil
}
