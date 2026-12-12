package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

const (
	pgClassOIDIndexOID        ids.OID = 2662
	pgClassRelnameNspIndexOID ids.OID = 2663
)

// catalogIndexKeyOnly reports whether a declared catalog's query capture arm is
// session/runtime-dependent, so its cells are never served directly as query
// rows. The live capture tail uses the arm flags directly; this mirrors it for
// cells built through the canonical frontier path.
func catalogIndexKeyOnly(oid ids.OID) bool {
	switch oid {
	case pgcatalog.ShdependOID,
		pgcatalog.ClassOID,
		ids.RoleClassID,
		pgcatalog.AuthMembersOID,
		ids.DatabaseClassID,
		ids.ForeignServerClassID,
		ids.ForeignMappingClassID,
		pgcatalog.SequenceOID,
		ids.ForeignWrapperClassID,
		pgcatalog.ShdescriptionOID,
		pgcatalog.DescriptionOID,
		pgcatalog.LargeObjectOID,
		ids.TriggerClassID,
		pgcatalog.DBRoleSettingOID,
		pgcatalog.ExtensionOID,
		ids.ForeignTableClassID,
		ids.PolicyClassID,
		pgcatalog.StatisticOID,
		pgcatalog.StatisticExtDataOID,
		pgcatalog.ShseclabelOID,
		pgcatalog.ReplicationOriginOID,
		pgcatalog.SubscriptionOID,
		pgcatalog.SubscriptionRelOID,
		pgcatalog.PublicationOID,
		pgcatalog.PublicationRelationOID,
		pgcatalog.PublicationNamespaceOID,
		ids.ParameterClassID:
		return true
	}
	return false
}

// catalogFrontierLocked returns the published frontier memo (replacing
// e.CatalogIndexes whenever its key differs from the current published pair),
// the journal memo for a journal-private pair, or nil when (view, roles) is a
// historical or foreign pair that must not be memoized. Caller holds Engine.Mu.
func (e *Engine) catalogFrontierLocked(journal *session.Journal, view catalog.Read, roles *access.RoleRecord) *catalogrt.Frontier {
	state := view.State()
	if state == nil || roles == nil || view.CatalogOwner() != &e.Catalog.Owner {
		return nil
	}
	key := catalogrt.FrontierKey{State: state, Roles: roles}
	if state == e.Catalog.State && roles == e.RoleStore.Published {
		if e.CatalogIndexes == nil || e.CatalogIndexes.Key() != key {
			e.CatalogIndexes = catalogrt.NewFrontier(key)
		}
		return e.CatalogIndexes
	}
	if journal != nil {
		privateRoles := e.RoleStore.Published
		if journal.Roles != nil {
			privateRoles = journal.Roles
		}
		if state == e.PrivateCatalogLocked(journal).State() && roles == privateRoles {
			if f, ok := journal.LoadCatalogIndexMemo().(*catalogrt.Frontier); ok && f != nil && f.Key() == key {
				return f
			}
			f := catalogrt.NewFrontier(key)
			journal.StoreCatalogIndexMemo(f)
			return f
		}
	}
	return nil
}

// frontierAuthorizationLocked builds the canonical bootstrap-superuser view
// over (view, roles) used by canonical catalog root captures.
// Caller holds Engine.Mu.
func (e *Engine) frontierAuthorizationLocked(view catalog.Read, roles *access.RoleRecord) AuthorizationView {
	bootstrap := e.RoleStore.Domain.Principal(authorization.BootstrapPrincipalID)
	return e.AuthorityView(access.View{
		CatalogOwner:  &e.Catalog.Owner,
		PairedCatalog: view,
		RoleRecord:    roles,
		Catalog:       view,
		Roles:         e.RoleStore.Read(&e.Catalog.Owner, view, roles),
		State:         authorization.RoleState{CurrentUser: bootstrap, SessionUser: bootstrap},
	})
}

// catalogIndexesOfLocked resolves the declared system index descriptors for
// parent in view. Caller holds Engine.Mu.
func (e *Engine) catalogIndexesOfLocked(view catalog.Read, parent ids.OID) ([]*catalog.Relation, error) {
	defs := pgcatalog.CatalogIndexesOf(parent)
	if len(defs) == 0 {
		return nil, fmt.Errorf("stuntgres: undeclared catalog index parent %d", parent)
	}
	indexes := make([]*catalog.Relation, len(defs))
	for i, d := range defs {
		rel, ok := view.Relation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: d.IndexOID})
		if !ok || !catalog.IsCatalogIndex(rel) || rel.SQLIndex.Parent.ObjectID != parent {
			return nil, fmt.Errorf("stuntgres: missing declared catalog index descriptor %d", d.IndexOID)
		}
		indexes[i] = rel
	}
	return indexes, nil
}

// catalogFrontierExtraLocked computes the additional frontier key components
// beyond (State, Roles): sorted PeerStates for pg_shdepend, and resolved
// RelationMetadata pointers in address order for pg_statistic and
// pg_statistic_ext_data.
// Caller holds Engine.Mu.
func (e *Engine) catalogFrontierExtraLocked(
	ctx context.Context,
	journal *session.Journal,
	view catalog.Read,
	oid ids.OID,
) ([]catalogrt.PeerState, []*storage.RelationMetadata, []catalogrt.SharedDependencyDatabase, error) {
	switch oid {
	case pgcatalog.ShdependOID:
		dbs, err := e.sharedDependencyRootsLocked(ctx, view)
		if err != nil {
			return nil, nil, nil, err
		}
		peers := make([]catalogrt.PeerState, len(dbs))
		for i, db := range dbs {
			peers[i] = catalogrt.PeerState{Database: db.Database, State: db.Catalog.State()}
		}
		return peers, nil, dbs, nil
	case pgcatalog.StatisticOID:
		var addrs []ids.ObjectAddress
		for _, rel := range catalog.OfKind[*catalog.Relation](view.Descriptors()) {
			if err := ctx.Err(); err != nil {
				return nil, nil, nil, err
			}
			addrs = append(addrs, rel.Address())
		}
		slices.SortFunc(addrs, func(a, b ids.ObjectAddress) int {
			return cmp.Or(cmp.Compare(a.ClassID, b.ClassID), cmp.Compare(a.ObjectID, b.ObjectID), cmp.Compare(a.SubID, b.SubID))
		})
		stats := make([]*storage.RelationMetadata, len(addrs))
		for i, addr := range addrs {
			stats[i] = session.ResolveRelationMetadata(journal, e.Storage.RelationMetadata, addr)
		}
		return nil, stats, nil, nil
	case pgcatalog.StatisticExtDataOID:
		seen := make(map[ids.ObjectAddress]struct{})
		var addrs []ids.ObjectAddress
		for _, stat := range catalog.OfKind[*catalog.Statistics](view.Descriptors()) {
			if err := ctx.Err(); err != nil {
				return nil, nil, nil, err
			}
			addr := stat.Relation.Address
			if _, ok := seen[addr]; !ok {
				seen[addr] = struct{}{}
				addrs = append(addrs, addr)
			}
		}
		slices.SortFunc(addrs, func(a, b ids.ObjectAddress) int {
			return cmp.Or(cmp.Compare(a.ClassID, b.ClassID), cmp.Compare(a.ObjectID, b.ObjectID), cmp.Compare(a.SubID, b.SubID))
		})
		stats := make([]*storage.RelationMetadata, len(addrs))
		for i, addr := range addrs {
			stats[i] = session.ResolveRelationMetadata(journal, e.Storage.RelationMetadata, addr)
		}
		return nil, stats, nil, nil
	}
	return nil, nil, nil, nil
}

// catalogRootInputLocked builds the canonical pgcatalog.Input for one declared
// catalog on (view, roles). Caller holds Engine.Mu.
func (e *Engine) catalogRootInputLocked(
	ctx context.Context,
	view catalog.Read,
	roles *access.RoleRecord,
	source *catalog.Relation,
) (pgcatalog.Input, error) {
	if err := ctx.Err(); err != nil {
		return pgcatalog.Input{}, err
	}
	if view.State() == nil || roles == nil || source == nil || view.CatalogOwner() != &e.Catalog.Owner {
		return pgcatalog.Input{}, fmt.Errorf("stuntgres: invalid catalog frontier root input")
	}
	auth := e.frontierAuthorizationLocked(view, roles)
	ref := e.Catalog.Domain.Ref(view.Epoch(), source.Address())
	rtFields := CatalogRuntimeFields{
		Engine:       e,
		Auth:         auth,
		engineLocked: true,
	}
	in := pgcatalog.Input{
		Context:      ctx,
		Catalog:      view,
		Roles:        auth.Roles,
		CatalogOwner: &e.Catalog.Owner,
		Ref:          ref,
		Source:       source,
	}
	switch source.Address().ObjectID {
	case pgcatalog.DBRoleSettingOID, ids.RoleClassID, pgcatalog.AuthMembersOID:
		in.RoleSettings = catalogRoleSettings{settings: roles.Settings}
	case pgcatalog.SequenceOID:
		rtFields.SequenceBase = view.State()
	}
	in.Runtime = newCatalogRuntime(rtFields)
	return in, nil
}

// captureCatalogCellLocked returns the frontier cell for source, capturing
// canonical rows on a miss with unbuilt roots. pg_shdepend classifies off-lock
// and must not enter here. Caller holds Engine.Mu.
func (e *Engine) captureCatalogCellLocked(
	ctx context.Context,
	f *catalogrt.Frontier,
	view catalog.Read,
	roles *access.RoleRecord,
	source *catalog.Relation,
) (*index.CatalogCell, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if source == nil {
		return nil, fmt.Errorf("stuntgres: missing catalog cell source")
	}
	oid := source.Address().ObjectID
	if oid == pgcatalog.ShdependOID {
		return nil, fmt.Errorf("stuntgres: pg_shdepend capture must run unlocked")
	}
	produce, ok := pgcatalog.ProducerFor(oid)
	if !ok || !pgcatalog.HasCatalogIndexes(oid) {
		return nil, fmt.Errorf("stuntgres: undeclared catalog index source %d", oid)
	}
	peers, stats, _, err := e.catalogFrontierExtraLocked(ctx, nil, view, oid)
	if err != nil {
		return nil, err
	}
	if cell := f.CellLocked(oid, peers, stats); cell != nil {
		return cell, nil
	}
	in, err := e.catalogRootInputLocked(ctx, view, roles, source)
	if err != nil {
		return nil, err
	}
	captured, err := catalogrt.CaptureRows(in, produce)
	if err != nil {
		return nil, err
	}
	indexes, err := e.catalogIndexesOfLocked(view, oid)
	if err != nil {
		return nil, err
	}
	cell := index.NewCatalogCell(view, source, indexes, captured.Anonymous, !catalogIndexKeyOnly(oid))
	f.StoreLocked(cell, peers, stats)
	return cell, nil
}

// captureServedCatalogLocked completes a captureUnderLock catalog source read.
// Served catalogs share their immutable frontier cell rows and attach the cell
// as CatalogRoots; key-only and unmemoized sources capture fresh rows.
// Caller holds Engine.Mu.
func (e *Engine) captureServedCatalogLocked(c *catalogCapture) (*exec.Source, error) {
	if !c.privateCatalog || c.sharedRoles == nil || !pgcatalog.HasCatalogIndexes(c.oid) || c.oid == ids.DatabaseClassID {
		return catalogrt.CaptureRows(c.in, c.produce)
	}
	f := e.catalogFrontierLocked(c.scope.PendingCatalog(), c.in.Catalog, c.sharedRoles)
	if f == nil {
		return catalogrt.CaptureRows(c.in, c.produce)
	}
	if cell := f.CellLocked(c.oid, nil, nil); cell != nil {
		if err := c.in.Context.Err(); err != nil {
			return nil, err
		}
		return &exec.Source{Kind: exec.SourceAnonymous, Ref: c.in.Ref, Anonymous: cell.Rows, CatalogRoots: cell}, nil
	}
	if c.in.Keep.Test != nil {
		return catalogrt.CaptureRows(c.in, c.produce)
	}
	captured, err := catalogrt.CaptureRows(c.in, c.produce)
	if err != nil {
		return nil, err
	}
	indexes, err := e.catalogIndexesOfLocked(c.in.Catalog, c.oid)
	if err != nil {
		return nil, err
	}
	cell := index.NewCatalogCell(c.in.Catalog, c.source, indexes, captured.Anonymous, true)
	f.StoreLocked(cell, nil, nil)
	captured.CatalogRoots = cell
	return captured, nil
}

// pgClassRootKeepRelock resolves an equality probe on pg_class (oid or
// relname[, relnamespace]) through the canonical pg_class frontier root off
// Engine.Mu and returns a pg_class.oid membership Keep. Caller holds Engine.Mu;
// Engine.Mu is held on every return. Root-build 23505 and context errors are
// returned directly; all other failures fall back to today's capture path.
func (e *Engine) pgClassRootKeepRelock(
	scope *StatementScope,
	leaves []exec.Leaf,
	i int,
	mark plan.RowMark,
	locks *exec.LockContext,
) (pgcatalog.Keep, bool, error) {
	ctx := scope.Op.Context()
	values, bound := scope.catalogKeep.KeyEqualities(ctx, scope.Input, scope.Output, leaves, i, mark, locks, []int{0, 1, 2})
	if len(bound) != 3 {
		return pgcatalog.Keep{}, false, nil
	}
	var indexOID ids.OID
	var prefix []sqltype.Value
	switch {
	case bound[0]:
		indexOID = pgClassOIDIndexOID
		prefix = values[0:1]
	case bound[1]:
		indexOID = pgClassRelnameNspIndexOID
		if bound[2] {
			prefix = values[1:3]
		} else {
			prefix = values[1:2]
		}
	default:
		return pgcatalog.Keep{}, false, nil
	}
	auth, err := e.AuthorizationLocked(scope.Op)
	if err != nil {
		return pgcatalog.Keep{}, false, nil
	}
	f := e.catalogFrontierLocked(scope.PendingCatalog(), auth.Catalog, auth.RoleRecord)
	if f == nil {
		return pgcatalog.Keep{}, false, nil
	}
	classSource, ok := auth.Catalog.Relation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: pgcatalog.ClassOID})
	if !ok {
		return pgcatalog.Keep{}, false, nil
	}
	cell, err := e.captureCatalogCellLocked(ctx, f, auth.Catalog, auth.RoleRecord, classSource)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return pgcatalog.Keep{}, false, err
		}
		return pgcatalog.Keep{}, false, nil
	}
	pinnedKey := f.Key()
	e.Mu.Unlock()
	keep, err := catalogrt.ClassKeyKeep(ctx, cell, indexOID, prefix)
	e.Mu.Lock()
	if err != nil {
		if catalogRootFatalError(err) {
			return pgcatalog.Keep{}, false, err
		}
		return pgcatalog.Keep{}, false, nil
	}
	freshAuth, err := e.AuthorizationLocked(scope.Op)
	if err != nil {
		return pgcatalog.Keep{}, false, nil
	}
	if (catalogrt.FrontierKey{State: freshAuth.Catalog.State(), Roles: freshAuth.RoleRecord}) != pinnedKey {
		return pgcatalog.Keep{}, false, nil
	}
	return keep, true, nil
}

func catalogRootFatalError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var sqlErr *sqlstate.Error
	return errors.As(err, &sqlErr) && sqlErr.Code == "23505"
}
