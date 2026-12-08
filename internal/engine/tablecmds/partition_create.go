package tablecmds

import (
	"slices"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/parser"
)

// A pending definition is private to one catalog stage. Raw bound datums are
// transformed in demand order; every Eval occurs outside Engine.mu.
type PendingPartitionDefinition struct {
	partition.Definition
	Stage *core.CatalogStage
	Auth  core.AuthorizationView
	view  *visibility.View
}

func SchemaPartitionTableLocked(
	e *core.Engine,
	scope *core.StatementScope,
	auth core.AuthorizationView,
	stage *core.CatalogStage,
	syntax *parser.CreateTable,
	namespace ids.ObjectAddress,
	kind ...catalog.RelationKind,
) (*PendingPartitionDefinition, error) {
	op := scope.Op
	if err := partition.CheckCreateForeignKeys(syntax); err != nil {
		return nil, err
	}
	for _, observed := range scope.PartitionRelations {
		stage.DomainBases = append(stage.DomainBases, observed)
	}
	var parent *catalog.Relation
	if syntax.PartitionOf != nil {
		parentAuth, err := e.PartitionParentAuthorization(op, auth, syntax)
		if err != nil {
			return nil, err
		}
		ref, err := e.ResolveRelationReference(parentAuth, syntax.PartitionOf.Name, true)
		if err != nil {
			return nil, err
		}
		parent = auth.Catalog.MustRelation(ref.Address)
		if ref != scope.LockedRef || parent != scope.LockedDescriptor {
			return nil, ids.ErrCatalogReplaced
		}
		if err = parentAuth.Check(access.Requirement{Object: ref, OwnerOnly: true}); err != nil {
			return nil, err
		}
	}
	definition, err := partition.StageCreate(
		NewTableHost(e, op, stage),
		auth,
		syntax,
		namespace,
		parent,
		auth.State.CurrentUser,
		scope.Input,
		foreignKeysOrZero(scope).KeyTargets,
		kind...,
	)
	if err != nil {
		return nil, err
	}
	pending := &PendingPartitionDefinition{Definition: *definition, Stage: stage, Auth: auth}
	if parent != nil && !pending.Bound.DefaultBound && parent.Partition.DefaultChild != (ids.ObjectAddress{}) {
		for _, ref := range pending.DefaultLeaves {
			storage := e.PrivateStorageLocked(scope.PendingCatalog(), ref.Address)
			if storage == nil {
				return nil, ids.ErrCatalogReplaced
			}
			stage.StorageReads = append(stage.StorageReads, session.NewStorageReadFence(ref.Address, storage))
		}
		// Constraint validation must include writers completed before the
		// hierarchy lock grant, without advancing the active utility pair.
		pending.view, err = AcquirePartitionValidationViewsLocked(scope, e, pending.DefaultLeaves)
		if err != nil {
			return nil, err
		}
	}
	return pending, nil
}

func (p *PendingPartitionDefinition) Finish(scope *core.StatementScope) error {
	if p == nil {
		return nil
	}
	if err := partition.CheckCoverage(p.Stage.StageRead(), p.Stage, p.Child); err != nil {
		return err
	}
	if p.Parent == nil {
		return partition.CheckSupported(&p.Definition)
	}
	ctx := scope.ActivateRuntime(scope.Op.Context())
	evaluation := exec.Context{EvalStatement: exec.EvalStatement{Context: ctx, Host: core.HostOf(scope), Input: scope.Input, Output: scope.Output}}
	if !p.Bound.DefaultBound {
		if err := partition.EvaluateBounds(ctx, &p.Definition, PartitionBoundBinder{Scope: scope, Pending: p}, &evaluation); err != nil {
			return err
		}
		if err := partition.ValidateBounds(ctx, scope.Input, &p.Definition); err != nil {
			return err
		}
		if err := partition.CheckOverlap(ctx, scope.Input, p.Stage.Base, &p.Definition); err != nil {
			return err
		}
		if err := partition.CheckSupported(&p.Definition); err != nil {
			return err
		}
		evaluation.Catalog, evaluation.RoutineAuthority = p.Auth.Catalog, &p.Auth
		if err := partition.CheckDefaultRows(ctx, &evaluation, p.view, p.Stage.Base, &p.Definition); err != nil {
			return err
		}
	} else if err := partition.EvaluateBounds(ctx, &p.Definition, nil, &evaluation); err != nil {
		return err
	}
	if err := partition.CheckSupported(&p.Definition); err != nil {
		return err
	}
	parent, err := partition.WithChild(p.Parent, p.Child.Address(), p.Bound.DefaultBound)
	if err != nil {
		return err
	}
	if err := p.Stage.Replace(parent); err != nil {
		return err
	}
	// Action clones for this new leaf replace existing FK owner definitions.
	// The DDL already holds the referenced parent; acquire those owners on
	// the same ticket before staging the clones, without requiring owner ACLs.
	var scratch [8]*catalog.Relation
	owners := scratch[:0]
	for _, owner := range p.Stage.Base.IncomingForeignKeyActionOwners(p.Parent.Address()) {
		owners = append(owners, owner)
	}
	slices.SortFunc(owners, func(a, b *catalog.Relation) int {
		return ids.CompareObjectID(a.Address(), b.Address())
	})
	for _, owner := range owners {
		ref := p.Stage.Base.Domain().Ref(p.Stage.Base.Epoch(), owner.Address())
		if err := scope.AcquirePartitionLock(ref, lock.ShareRowExclusive); err != nil {
			return err
		}
	}
	e := scope.Engine()
	e.Mu.Lock()
	defer e.Mu.Unlock()
	if len(owners) != 0 {
		current := e.PrivateCatalogLocked(scope.PendingCatalog())
		for _, owner := range owners {
			if current.Get(owner.Address()) != owner {
				return ids.ErrCatalogReplaced
			}
		}
	}
	h := NewTableHost(e, scope.Op, p.Stage)
	if err := partition.StageIndexChildren(h, p.Auth, p.Parent, p.Child.Address(), false); err != nil {
		return err
	}
	return table.StagePartitionForeignKeyChild(h, p.Parent, p.Child.Address())
}
