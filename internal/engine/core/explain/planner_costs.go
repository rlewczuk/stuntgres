package explain

import (
	"cmp"
	"slices"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/storage"
)

func PlannerSourceRows(store *storage.Relation) float64 {
	if store != nil && store.Maintenance.Scanned {
		return max(0, float64(store.Maintenance.Tuples))
	}
	return 1000
}

// explainScan consumes native planner metadata without scanning rows or
// evaluating probes. Opening an eligible method still owns its real factory.
func (r *Renderer) explainScan(filter *plan.FilterNode, trigram exec.TrigramQuery, frame uint32, scalarOnly bool) (plan.ScanDecision, error) {
	costs := r.host.Operation().PlannerCosts
	methods := r.host.AdmittedPlannerMethods()
	leaf := trigram.Source
	if filter != nil {
		leaf, _ = filter.Child.(*plan.SourceNode)
	}
	if leaf == nil {
		return plan.DecideScan(costs, 1000, 1, ids.ObjectAddress{}, ""), nil
	}
	engineStore := r.host.EngineStorageLocked()
	store := r.statisticsStorage(leaf.Ref.Address)
	rows := PlannerSourceRows(store)
	full := plan.DecideScan(costs, rows, 1, ids.ObjectAddress{}, "")
	if !r.host.ImplicitStatement() || len(r.scope.leaves) != 1 || r.scope.leaves[0].Mark.Mode != 0 {
		return full, nil
	}
	relation, ok := r.scope.auth.Catalog.Relation(leaf.Ref.Address)
	if !ok ||
		relation.RelationKind != catalog.TableRelation ||
		relation.Partition != nil ||
		catalog.InheritanceHasChildren(r.scope.auth.Catalog, relation.Address()) ||
		store == nil {
		return full, nil
	}
	principal := r.scope.auth.State.CurrentUser
	if r.scope.leaves[0].Principal != (authorization.PrincipalRef{}) {
		principal = r.scope.leaves[0].Principal
	}
	security, err := access.SelectRowSecurity(r.scope.auth.Roles, relation, principal, catalog.PolicySelect, false, false)
	if err != nil || security.Count != 0 {
		return full, nil
	}
	var indexes []exec.CapturedHashIndex
	var bloom []exec.CapturedBloomIndex
	var gist []exec.CapturedBtreeGiSTIndex
	var trigrams []exec.CapturedTrigramIndex
	gistEligible := methods.NoSeqScan && !methods.NoIndexScan && !r.scope.rowMarked &&
		r.host.PendingCatalog() == nil && len(r.viewActive) == 0 && !r.scope.foreign.outer && !r.scope.foreign.invocation &&
		relation.Membership == nil && relation.Inheritance == nil && !relation.Security.RLSEnabled &&
		store == engineStore.Relations[leaf.Ref.Address] && len(store.RepairedVersions()) == 0
	trigramEligible := trigram.Source == leaf && !r.scope.rowMarked && store == engineStore.Relations[leaf.Ref.Address]
	for address, carrier := range engineStore.IndexRoots {
		idx, ok := r.scope.auth.Catalog.Relation(address)
		if gistEligible && ok {
			if capture, _, eligible := index.BtreeGiSTRootCapture(r.scope.auth.Catalog, relation, idx, carrier); eligible {
				gist = append(gist, capture)
			}
		}
		if ok && trigramEligible && idx.SQLIndex != nil && idx.SQLIndex.Parent == leaf.Ref.Address {
			if capture, ok := index.TrigramIndexCapture(r.scope.auth.Catalog, relation, idx, carrier); ok {
				trigrams = append(trigrams, capture)
			}
		}
		if scalarOnly {
			continue
		}
		if ok && idx.SQLIndex != nil && idx.SQLIndex.Parent == leaf.Ref.Address && index.BloomRootCompatible(r.scope.auth.Catalog, relation, idx, carrier) {
			root := carrier.Bloom
			if root.Storage == store && root.Generation == store.Generation && root.Prefix == len(store.Versions) && root.Ends == store.Ends {
				method, ok := r.scope.auth.Catalog.AccessMethod(idx.SQLIndex.MethodIdentity())
				if !ok {
					return plan.ScanDecision{}, ids.ErrCatalogReplaced
				}
				physical, err := r.host.InitializeCapturedIndexMethodLocked(r.scope.auth.Catalog, method)
				if err != nil {
					return plan.ScanDecision{}, err
				}
				if physical != catalog.BloomMethod {
					return plan.ScanDecision{}, ids.ErrCatalogReplaced
				}
				bloom = append(bloom, exec.CapturedBloomIndex{Address: address, Name: idx.Name(), Definition: idx.SQLIndex, Root: carrier})
			}
		}
		if !ok ||
			idx.SQLIndex == nil ||
			idx.SQLIndex.Method != catalog.HashMethod ||
			idx.SQLIndex.Parent != leaf.Ref.Address ||
			!idx.SQLIndex.Ready ||
			!idx.SQLIndex.Valid ||
			!idx.SQLIndex.Live ||
			carrier == nil ||
			carrier.Hash == nil {
			continue
		}
		root := carrier.Hash
		if root.Storage != store || root.Generation != store.Generation || root.Prefix != len(store.Versions) || root.Ends != store.Ends {
			continue
		}
		method, ok := r.scope.auth.Catalog.AccessMethod(idx.SQLIndex.MethodIdentity())
		if !ok {
			return plan.ScanDecision{}, ids.ErrCatalogReplaced
		}
		physical, err := r.host.InitializeCapturedIndexMethodLocked(r.scope.auth.Catalog, method)
		if err != nil {
			return plan.ScanDecision{}, err
		}
		if physical != catalog.HashMethod {
			return plan.ScanDecision{}, ids.ErrCatalogReplaced
		}
		indexes = append(indexes, exec.CapturedHashIndex{Address: address, Name: idx.Name(), Definition: idx.SQLIndex, Root: root, Usage: root.Binding.Usage})
	}
	slices.SortFunc(indexes, func(a, b exec.CapturedHashIndex) int { return cmp.Compare(a.Address.ObjectID, b.Address.ObjectID) })
	slices.SortFunc(bloom, func(a, b exec.CapturedBloomIndex) int { return cmp.Compare(a.Address.ObjectID, b.Address.ObjectID) })
	slices.SortFunc(trigrams, func(a, b exec.CapturedTrigramIndex) int { return cmp.Compare(a.Address.ObjectID, b.Address.ObjectID) })
	// OrdinaryEquality/EqualityFor inspect concrete typed metadata only;
	// neither invokes the class's hash/equality implementation.
	decision := exec.ChooseScan(filter, leaf.Ref, 1, frame, methods, costs, rows, 1, indexes)
	decision = exec.ChooseBloomScan(decision, filter, leaf.Ref, 1, frame, methods, costs, rows, 1, bloom)
	slices.SortFunc(gist, func(a, b exec.CapturedBtreeGiSTIndex) int { return cmp.Compare(a.Address.ObjectID, b.Address.ObjectID) })
	decision = exec.ChooseBtreeGiSTScan(decision, filter, leaf.Ref, 1, frame, methods, gist)
	decision, _ = exec.ChooseTrigramScan(decision, trigram, exec.RoutineAccess{View: r.scope.auth.View, Env: r.scope.auth.full}, methods, trigrams)
	return decision, nil
}

// btreeLookupIndex names the index that execution chooses for an equality in
// filter, which sits directly on a source, or is empty. Unlike explainScan it
// holds in any transaction, at any depth and with row marks.
func (r *Renderer) btreeLookupIndex(filter *plan.FilterNode) string {
	leaf, ok := filter.Child.(*plan.SourceNode)
	// A negative occurrence is the target of an UPDATE or DELETE, which reads all rows.
	if !ok || leaf.Occurrence < 0 || leaf.Sample != nil || r.host.AdmittedPlannerMethods().NoIndexScan {
		return ""
	}
	view, address, engineStore := r.scope.auth.Catalog, leaf.Ref.Address, r.host.EngineStorageLocked()
	relation, ok := view.Relation(address)
	store := engineStore.Relations[address]
	if !ok || store == nil || len(store.RepairedVersions()) != 0 || store.Headers != nil && store.Headers.Stamp != 0 {
		return ""
	}
	capture := exec.BtreeLookupCapture{
		Relation: relation,
		Indexes:  index.BtreeLookupIndexes(view, r.host.PublishedCatalogLocked(), relation, index.TableIndexRoots(view, engineStore.IndexRoots, address)),
	}
	if metadata := engineStore.RelationMetadata[address]; metadata != nil {
		capture.Statistics = metadata.Statistics
	}
	planner := exec.SourcePlanner{Costs: r.host.Operation().PlannerCosts, Rows: PlannerSourceRows(store), ScanFraction: 1}
	table := capture.Table(view, planner, r.host.AdmittedPlannerMethods())
	lookup, ok := table.Choose(filter.Predicate, leaf.Ref, 1, r.scope.frame)
	if !ok {
		return ""
	}
	return lookup.Index.Name()
}
