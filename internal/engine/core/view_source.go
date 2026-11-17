package core

import (
	"fmt"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/sqlstate"
)

// openRelationSourceAndUnlockInput carries the arguments of openRelationSourceAndUnlock.
type openRelationSourceAndUnlockInput struct {
	Ref                     ids.ObjectRef
	Invoker                 authorization.PrincipalRef
	Mark                    plan.RowMark
	Locks                   *exec.LockContext
	OutputUses              []int
	Keep                    pgcatalog.Keep
	Capture                 bool
	SuppressScalarStatsRead bool
	FunctionStats           *catalogrt.FunctionStatsDemand
}

// openRelationSourceAndUnlock consumes e.mu on every return. Definition relation
// principals affect ACL and row-security checks; expressions keep the invoker.
// keep is the catalog producer row test (see catalogSourceKeep), or zero.
// capture is false only for this SELECT's proven undemanded catalog input.
// Scalar statistics suppression preserves separately admitted getter ACLs.
func (e *Engine) openRelationSourceAndUnlock(scope *StatementScope, in openRelationSourceAndUnlockInput) (*exec.Source, error) {
	ctx := scope.Op.Context()
	if err := ctx.Err(); err != nil {
		e.Mu.Unlock()
		return nil, err
	}
	d, exists := e.PrivateCatalogLocked(scope.PendingCatalog()).Relation(in.Ref.Address)
	if in.Ref.Domain() != e.Catalog.Domain || in.Ref.Epoch != e.Catalog.State.Epoch() || !exists {
		e.Mu.Unlock()
		return nil, ids.ErrCatalogReplaced
	}
	if err := stored.AdmitView(d, restrictedRelations(scope.Op.EffectiveSettings())); err != nil {
		e.Mu.Unlock()
		return nil, err
	}
	switch d.RelationKind {
	case catalog.ForeignRelation:
		source, err := e.captureForeignSourceLocked(scope, in.Ref, d, in.Invoker, in.OutputUses, in.Mark)
		e.Mu.Unlock()
		return source, err
	case catalog.CatalogRelation:
		// Common SELECT admission and current descriptor/view validation remain
		// mandatory. Only a proven undemanded input elides its producer/getter.
		// Scalar statistics getter ACLs were already admitted during preparation.
		if !in.Capture {
			e.Mu.Unlock()
			return &exec.Source{Ref: in.Ref, Kind: exec.SourceMaterialized, FlatWidth: len(d.Columns), Anonymous: [][]sqltype.Value{}}, nil
		}
		return e.openCatalogSourceAndUnlock(scope, in.Ref, d, in.Keep, in.OutputUses, in.SuppressScalarStatsRead, in.FunctionStats)
	case catalog.SequenceRelation:
		source, err := e.captureSequenceSourceLocked(scope, in.Ref, d)
		e.Mu.Unlock()
		return source, err
	case catalog.ViewRelation:
		for _, active := range scope.ViewCreationOrZero().Active {
			if active == d.Address() {
				e.Mu.Unlock()
				return nil, sqlstate.New("42P17", fmt.Sprintf(`infinite recursion detected in rules for relation "%s"`, d.Name()))
			}
		}
		views := scope.viewCreation()
		views.Active = append(views.Active, d.Address())
		defer func() { views.Active = views.Active[:len(views.Active)-1] }()
		root, source, err := e.PrepareStoredQueryAndUnlock(scope, in.Ref, stored.ViewOf(d), in.Invoker, in.Mark, in.Locks, in.OutputUses)
		if err != nil {
			return nil, err
		}
		bridge := &exec.Source{
			Ref:          in.Ref,
			Authority:    scope.authority,
			Locks:        in.Locks,
			NestedRoot:   root,
			NestedInputs: source,
			Kind:         exec.SourceMaterialized,
			FlatWidth:    len(root.Schema()),
			Inherited:    in.Mark,
		}
		borrowQueryAuthority(bridge, scope)
		if in.Locks != nil {
			occurrences := exec.QueryTreeOccurrences(root, source, nil)
			bridge.Lineage = &exec.QueryLockLineage{Root: root, Inputs: source, Stage: &exec.Source{Kind: exec.SourceMaterialized, Occurrences: occurrences}}
		}
		return bridge, nil
	case catalog.PartitionedRelation:
		var leaves [1]exec.Leaf
		leaves[0] = exec.Leaf{Ref: in.Ref, Relation: d}
		source, err := e.CaptureQuerySourcesForInvokerRelock(scope, leaves[:], false, in.Invoker, in.Mark, in.Locks)
		e.Mu.Unlock()
		if err != nil {
			return nil, err
		}
		if err = exec.SelectQuerySources(ctx, source); err != nil {
			source.Close()
			return nil, err
		}
		return source, nil
	case catalog.IndexRelation:
		e.Mu.Unlock()
		return nil, sqlstate.New("42809", fmt.Sprintf(`cannot read from index "%s"`, d.Name()))
	default:
		e.Mu.Unlock()
		return nil, fmt.Errorf("stuntgres: unsupported relation source")
	}
}

// Called before unlocked preflight and immediately before source capture. Each
// leaf checks current ACLs; an ordinary outer owner never replaces the invoker.
func (e *Engine) authorizeViewSourceLocked(
	scope *StatementScope,
	ref ids.ObjectRef,
	definition *stored.View,
	invoker authorization.PrincipalRef,
	mark plan.RowMark,
) (AuthorizationView, error) {
	auth, err := e.AuthorizationLocked(scope.Op)
	if err != nil {
		return AuthorizationView{}, err
	}
	auth.Catalog = e.PrivateCatalogLocked(scope.PendingCatalog())
	auth.Recapture(auth.Catalog)
	return auth, view.AuthorizeSource(auth.View, auth, ref, definition, invoker, mark, auth.RestrictedRelations())
}
