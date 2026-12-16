package core

import (
	"fmt"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"

	"stuntgres/internal/sqlstate"
)

// A command-private occurrence tree, not a permission/identity cache. Metadata
// admission completes the whole tree before a visibility root is captured.
// Materialization consumes these exact programs and stored roots once.
type querySourcePreparation struct {
	leaves      []exec.Leaf
	refs        []ids.ObjectRef
	topology    catalog.Read
	singleton   bool
	invoker     authorization.PrincipalRef
	inherited   plan.RowMark
	single      [1]querySourceOccurrence
	occurrences []querySourceOccurrence
	consumed    bool
}
type querySourceOccurrence struct {
	program       *exec.RLSProgram
	view          *storedSourcePreparation
	functionStats catalogrt.FunctionStatsDemand
}
type storedSourcePreparation struct {
	root       plan.Node
	definition *stored.View
	consumer   *catalog.Relation
	sources    *querySourcePreparation
}
type policySourcePreparation struct {
	clause  *exec.RLSRuntimeClause
	sources *querySourcePreparation
}

// Only compound partition DELETEs restrict source topology. The checked catalog
// travels to stored bases and physical capture, not to independent policy reads.
type querySourceTopology struct {
	read  catalog.Read
	check func(catalog.Read, *catalog.Relation) error
}

func (e *Engine) prepareQuerySourcesRelock(
	s *StatementScope,
	leaves []exec.Leaf,
	singleton bool,
	invoker authorization.PrincipalRef,
	inherited plan.RowMark,
	topology querySourceTopology,
) (*querySourcePreparation, error) {
	if err := s.executionContext().Err(); err != nil {
		return nil, err
	}
	if s.authority == nil {
		s.authority = &exec.Authority{Host: HostOf(s), RoutineCatalog: s.RoutineAuth.Catalog}
	}
	if err := e.CaptureCommentSnapshotLocked(s); err != nil {
		return nil, err
	}
	p := &querySourcePreparation{leaves: leaves, singleton: singleton, invoker: invoker, inherited: inherited}
	if len(leaves) == 1 {
		p.occurrences = p.single[:]
	} else if len(leaves) > 1 {
		p.occurrences = make([]querySourceOccurrence, len(leaves))
	}
	auth, err := e.AuthorizationLocked(s.Op)
	if err != nil {
		return nil, err
	}
	auth.Recapture(partition.CaptureCatalog(s.inheritanceRead(e.PrivateCatalogLocked(s.PendingCatalog())), s.PartitionRelations, s.PendingDetachSnapshot()))
	if s.authority.RoutineCatalog.CatalogOwner() == nil {
		s.authority.RoutineCatalog = auth.Catalog
	}
	if topology.check != nil {
		topology.read = auth.Catalog
	}
	p.topology = topology.read
	p.refs, err = e.queryTableRefsLocked(auth, invoker, leaves, nil, s.Op.Session.SessionToken, inherited, topology)
	if err != nil {
		return nil, err
	}
	s.rlsDataRefs = append(s.rlsDataRefs, p.refs...)
	for i, leaf := range leaves {
		if leaf.AnalysisOnly {
			continue
		}
		mark := exec.EffectiveQueryRowMark(leaf.Relation, plan.MergeQueryRowMark(inherited, leaf.Mark))
		command := catalog.PolicySelect
		if mark.Mode != 0 {
			command = catalog.PolicyUpdate
		}
		p.occurrences[i].program, err = e.captureRowSecurityRelock(s, leaf.Relation, leaf.Principal, command, false, mark.Mode != 0)
		if err != nil {
			return nil, err
		}
		if p.occurrences[i].program.Denied() {
			continue
		}
		if leaf.Relation.Address().ObjectID == pgcatalog.StatUserFunctionsOID {
			demand, err := s.catalogKeep.FunctionStats(s.executionContext(), s.Input, s.Output, leaves, i, mark, s.QueryLockContext)
			if err != nil {
				return nil, err
			}
			if err := admitFunctionStatsGetters(auth, demand.Getters); err != nil {
				return nil, err
			}
			p.occurrences[i].functionStats = demand
		}
		if leaf.Relation.Address().ObjectID == pgcatalog.StatXactUserFunctionsOID {
			suppressed := s.catalogKeep.ScalarStatsReadSuppressed(leaves, i, mark)
			if !suppressed {
				// The current bound parameter can eliminate this direct input,
				// just as it does at capture. No permission decision is cached.
				suppressed, err = s.catalogKeep.RejectsInput(s.executionContext(), s.Input, s.Output, leaves, i, mark, s.QueryLockContext)
				if err != nil {
					return nil, err
				}
			}
			if !suppressed {
				if err := admitScalarStatsGetters(auth, pgcatalog.StatXactUserFunctionsOID, nil); err != nil {
					return nil, err
				}
			}
		}
		if oid := leaf.Relation.Address().ObjectID; oid == pgcatalog.ReplicationOriginStatusOID ||
			oid == pgcatalog.ReplicationSlotsOID ||
			oid == pgcatalog.StatSubscriptionStatsOID {
			// Function-scan initialization requires current EXECUTE even when
			// LIMIT 0 never requests a row. A proven false WHERE can instead
			// eliminate the input itself, before function initialization.
			rejected, err := s.catalogKeep.RejectsInput(s.executionContext(), s.Input, s.Output, leaves, i, mark, s.QueryLockContext)
			if err != nil {
				return nil, err
			}
			if !rejected {
				procedure := ids.OID(6014)
				if oid == pgcatalog.ReplicationSlotsOID {
					procedure = 3781
				} else if oid == pgcatalog.StatSubscriptionStatsOID {
					procedure = 6231
				}
				if err := auth.Check(
					access.Requirement{Object: auth.Ref(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: procedure}), Privileges: authorization.ExecutePrivilege},
				); err != nil {
					return nil, err
				}
			}
		}
		if oid := leaf.Relation.Address().ObjectID; oid == pgcatalog.StatBGWriterOID || oid == pgcatalog.StatCheckpointerOID || oid == pgcatalog.StatDatabaseConflictsOID {
			uses := leaf.Uses
			if uses == nil {
				uses = []int{}
			}
			// This recursive metadata frontier completes for the whole selected
			// query/policy/view closure before any source can populate a Reader.
			// Scalar execution keeps the current invoker, not the view owner.
			if err := admitScalarStatsGetters(auth, leaf.Relation.Address().ObjectID, uses); err != nil {
				return nil, err
			}
		}
		if leaf.Relation.RelationKind != catalog.ViewRelation {
			continue
		}
		for _, active := range s.ViewCreationOrZero().Active {
			if active == leaf.Relation.Address() {
				return nil, sqlstate.New("42P17", fmt.Sprintf(`infinite recursion detected in rules for relation "%s"`, leaf.Relation.Name()))
			}
		}
		active := s.viewCreation()
		active.Active = append(active.Active, leaf.Relation.Address())
		uses := leaf.Uses
		if uses == nil {
			uses = []int{}
		}
		sourceInvoker := invoker
		if s.ruleAction.Auth != nil && leaf.Principal != (authorization.PrincipalRef{}) {
			sourceInvoker = leaf.Principal
		}
		p.occurrences[i].view, err = e.prepareStoredSourceRelock(s, leaf.Ref, stored.ViewOf(leaf.Relation), sourceInvoker, mark, uses, p.topology)
		active.Active = active.Active[:len(active.Active)-1]
		if err != nil {
			return nil, err
		}
	}
	return p, nil
}

func (p *querySourcePreparation) volatile() bool {
	for i, leaf := range p.leaves {
		occurrence := &p.occurrences[i]
		if leaf.AnalysisOnly {
			continue
		}
		if leaf.Relation.RelationKind == catalog.ForeignRelation ||
			occurrence.program != nil && occurrence.program.Volatile ||
			occurrence.view != nil && occurrence.view.sources.volatile() {
			return true
		}
	}
	return false
}

// configure already owns the command's admission depth, so OLD/NEW and SQL
// source closure share one final metadata fence and one physical ref union.
func (e *Engine) prepareCommandSourcesRelock(s *StatementScope, bRef ids.ObjectRef) error {
	command := s.rlsCommand
	if command == nil {
		return nil
	}
	binding := view.PhysicalBinding(command.binding)
	auth, err := e.AuthorizationLocked(s.Op)
	if err != nil {
		return err
	}
	auth.State.CurrentUser = command.auth.State.CurrentUser
	auth.Recapture(s.inheritanceRead(e.PrivateCatalogLocked(s.PendingCatalog())))
	deletion, deleting := command.syntax.(*parser.Delete)
	if binding.Relation != nil && (binding.Relation.RelationKind.Stored() || deleting && binding.Relation.Partition != nil) {
		s.rlsDataRefs, err = e.QueryTableRefsLocked(
			auth,
			auth.State.CurrentUser,
			nil,
			append(s.rlsDataRefs, s.Command.TargetRefs(bRef, binding.Relation)...),
			s.Op.Session.SessionToken,
			plan.RowMark{},
		)
		if err != nil {
			return err
		}
	} else if binding.Relation != nil && binding.Relation.RelationKind == catalog.PartitionedRelation {
		target := [1]exec.Leaf{{Ref: binding.Ref, Relation: binding.Relation}}
		s.rlsDataRefs, err = e.QueryTableRefsLocked(auth, auth.State.CurrentUser, target[:], s.rlsDataRefs, s.Op.Session.SessionToken, plan.RowMark{})
		if err != nil {
			return err
		}
	}
	if w := view.ViewWriteOf(binding.ViewWrite); w != nil && w.Instead && w.TriggerEvent != stored.TriggerInsert {
		uses := make([]int, len(binding.Relation.Columns))
		for i := range uses {
			uses[i] = i
		}
		command.viewTarget, err = e.prepareStoredSourceRelock(s, binding.Ref, stored.ViewOf(binding.Relation), auth.State.CurrentUser, plan.RowMark{}, uses, catalog.Read{})
		if err != nil {
			return err
		}
	}
	if len(binding.QuerySources) == 0 && !binding.SubqueryDemand && binding.Query == nil {
		return nil
	}
	var topology querySourceTopology
	if deleting && (deletion.Using != nil || binding.SubqueryDemand) && catalog.HierarchyRelation(binding.Relation) {
		topology.check = partition.DeleteSourceBoundary
	}
	command.sources, err = e.prepareQuerySourcesRelock(s, binding.QuerySources, false, auth.State.CurrentUser, plan.RowMark{}, topology)
	return err
}

// Called only after the complete selected closure has been admitted. Ordinary
// captureDataViews keeps its strict outside-view guard; no roots are rebased.
func (e *Engine) materializePolicySourcesLocked(s *StatementScope) error {
	if err := e.fenceRowSecurityProgramsRelock(s); err != nil {
		return err
	}
	if len(s.rlsDataRefs) != 0 && s.View == nil {
		if _, err := s.captureDataRootsAtLocked(e, s.rlsDataRefs, false, nil, false); err != nil {
			return err
		}
	}
	for _, program := range s.rls.programs {
		for i := range program.sources {
			pending := &program.sources[i]
			if pending.sources == nil {
				continue
			}
			inputs, err := e.capturePreparedQuerySourcesRelock(s, pending.sources, s.QueryLockContext)
			if err != nil {
				return err
			}
			pending.clause.State = exec.State{Source: inputs, SourceMode: exec.SourceReusable, Input: s.Input, Output: s.Output, Locking: inputs.Locks.RowMarked()}
			pending.clause.State.CapturePlannerAdmission()
			e.Mu.Unlock()
			err = exec.SelectQuerySources(s.executionContext(), inputs)
			if err == nil {
				pending.clause.State.Source = view.FreezeWriteSources(inputs, pending.sources.leaves, s.authority, HostOf(s))
			}
			e.Mu.Lock()
			if err != nil {
				return err
			}
			pending.sources = nil
		}
		program.sources = nil
	}
	return e.fenceRowSecurityProgramsRelock(s)
}
