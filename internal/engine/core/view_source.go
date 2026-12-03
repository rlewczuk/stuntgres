package core

import (
	"context"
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
	d, err := e.admitRelationSourceLocked(ctx, scope, in.Ref)
	if err != nil {
		e.Mu.Unlock()
		return nil, err
	}
	switch d.RelationKind {
	case catalog.CatalogRelation:
		// Common SELECT admission and current descriptor/view validation remain
		// mandatory. Only a proven undemanded input elides its producer/getter.
		// Scalar statistics getter ACLs were already admitted during preparation.
		if in.Capture {
			return e.openCatalogSourceAndUnlock(scope, in.Ref, d, in.Keep, in.OutputUses, in.SuppressScalarStatsRead, in.FunctionStats)
		}
	case catalog.ViewRelation:
		return e.openViewSourceAndUnlock(scope, in, d)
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
	}
	source, err := e.captureRelationSourceLocked(scope, in, d)
	e.Mu.Unlock()
	return source, err
}

// admitRelationSourceLocked returns the current descriptor of the source
// relation after the cancellation, incarnation and restricted-relation checks.
func (e *Engine) admitRelationSourceLocked(ctx context.Context, scope *StatementScope, ref ids.ObjectRef) (*catalog.Relation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d, exists := e.PrivateCatalogLocked(scope.PendingCatalog()).Relation(ref.Address)
	if ref.Domain() != e.Catalog.Domain || ref.Epoch != e.Catalog.State.Epoch() || !exists {
		return nil, ids.ErrCatalogReplaced
	}
	if err := stored.AdmitView(d, restrictedRelations(scope.Op.EffectiveSettings())); err != nil {
		return nil, err
	}
	return d, nil
}

// captureRelationSourceLocked captures the sources that need no unlocked
// work: foreign and sequence relations, an undemanded catalog relation, and
// the relation kinds that cannot be read.
func (e *Engine) captureRelationSourceLocked(scope *StatementScope, in openRelationSourceAndUnlockInput, d *catalog.Relation) (*exec.Source, error) {
	switch d.RelationKind {
	case catalog.ForeignRelation:
		return e.captureForeignSourceLocked(scope, in.Ref, d, in.Invoker, in.OutputUses, in.Mark)
	case catalog.CatalogRelation:
		return &exec.Source{Ref: in.Ref, Kind: exec.SourceMaterialized, Flat: exec.FlatRows{Width: len(d.Columns)}, Anonymous: [][]sqltype.Value{}}, nil
	case catalog.SequenceRelation:
		return e.captureSequenceSourceLocked(scope, in.Ref, d)
	case catalog.IndexRelation:
		return nil, sqlstate.New("42809", fmt.Sprintf(`cannot read from index "%s"`, d.Name()))
	default:
		return nil, fmt.Errorf("stuntgres: unsupported relation source")
	}
}

// openViewSourceAndUnlock refuses a recursive view reference, then prepares
// the stored query of the view as a nested source.
func (e *Engine) openViewSourceAndUnlock(scope *StatementScope, in openRelationSourceAndUnlockInput, d *catalog.Relation) (*exec.Source, error) {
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
		Ref:       in.Ref,
		Authority: scope.authority,
		Locks:     in.Locks,
		Nested: exec.NestedQuery{
			Root:      root,
			Inputs:    source,
			Inherited: in.Mark,
		},
		Barrier: stored.ViewOf(d).Barrier(),
		Kind:    exec.SourceMaterialized,
		Flat: exec.FlatRows{
			Width: len(root.Schema()),
		},
	}
	borrowQueryAuthority(bridge, scope)
	if in.Locks != nil {
		occurrences := exec.QueryTreeOccurrences(root, source, nil)
		bridge.Lineage = &exec.QueryLockLineage{Root: root, Inputs: source, Stage: &exec.Source{Kind: exec.SourceMaterialized, Identity: exec.SourceIdentity{
			Occurrences: occurrences,
		}}}
	}
	return bridge, nil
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
