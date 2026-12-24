package explain

import (
	"fmt"
	"slices"
	"strings"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/sqltype"
)

func (r *Renderer) foreignOptions() catalog.ForeignExplainOptions {
	return catalog.ForeignExplainOptions{Verbose: r.options.Verbose, Costs: r.options.Costs}
}

func (r *Renderer) foreignProperties(tree *Tree, properties []catalog.ForeignExplainProperty) error {
	for _, property := range properties {
		if strings.TrimSpace(property.Name) == "" || strings.ContainsAny(property.Name, "\r\n:") || strings.ContainsAny(property.Value, "\r\n") {
			return fmt.Errorf("stuntgres: invalid foreign EXPLAIN property")
		}
		tree.details = append(tree.details, property.Name+": "+property.Value)
		if r.options.Structured() {
			r.repeated(tree, "Provider Properties", map[string]any{"Name": property.Name, "Value": property.Value})
		}
	}
	return nil
}

// Entered with Mu; callbacks run with neither engine nor replacement locks.
// Every occurrence captures its own principal and actual provider plan.
func (r *Renderer) foreignScanRelock(tree *Tree, node *plan.SourceNode, relation *catalog.Relation) (float64, error) {
	if err := r.host.CheckRestoreEffect(); err != nil {
		return 0, err
	}
	principal := r.scope.auth.State.CurrentUser
	mark := r.scope.inheritedMark
	var uses []int
	if node.Occurrence >= 0 && node.Occurrence < len(r.scope.leaves) {
		leaf := r.scope.leaves[node.Occurrence]
		if leaf.Ref.Address == node.Ref.Address {
			mark = plan.MergeQueryRowMark(mark, leaf.Mark)
			uses = leaf.Uses
			if uses == nil {
				uses = []int{}
			}
		}
		if leaf.Ref.Address == node.Ref.Address && leaf.Principal != (authorization.PrincipalRef{}) {
			principal = leaf.Principal
		}
	}
	if node.Occurrence < 0 && node.Ref.Address == r.scope.policyTarget && r.scope.policyPrincipal != (authorization.PrincipalRef{}) {
		principal = r.scope.policyPrincipal
	}
	mark = exec.EffectiveQueryRowMark(relation, mark)
	modifyTarget := node.Occurrence < 0 && node.Ref.Address == r.scope.policyTarget
	var handler *catalog.ForeignProcedure
	var request catalog.ForeignRequest
	var err error
	if modifyTarget && r.scope.postgresModify != nil {
		handler, request, err = fdw.ExplainPostgresModifyRequest(r.scope.auth.View, principal, relation, r.scope.postgresModify.ScanSlots, r.scope.auth.RestrictedRelations())
	} else {
		handler, request, err = fdw.ScanRequest(r.scope.auth.View, principal, relation, uses, r.scope.auth.RestrictedRelations())
	}
	if err != nil {
		return 0, err
	}
	request.Parameters = r.parameters
	if modifyTarget {
		request.Identity = r.scope.modifyIdentity
	}
	source := &exec.ForeignQuerySource{
		Wrapper:   handler.Wrapper,
		Handler:   handler,
		Selection: exec.SelectForeignHandler(r.scope.auth.Catalog, ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: ids.OID(request.HandlerOID)}),
		Request:   request,
	}
	captured := r.scope.auth.Catalog.State()
	rowMarked := r.scope.rowMarked
	var execution exec.ForeignExecution
	var properties []catalog.ForeignExplainProperty
	err = r.host.RunOffLockRelock(true, func() error {
		if err := source.InitializeHandler(r.host); err != nil {
			return err
		}
		var err error
		if rowMarked {
			request, err = exec.PlanForeignRowMark(r.host.Context(), source.Wrapper, request, mark)
			if err != nil {
				return err
			}
		}
		if err := source.Plan(r.host.Context(), request, &execution); err != nil {
			return err
		}
		if provider, ok := source.Wrapper.(catalog.ForeignExplainScanProvider); ok {
			path, planned := execution.Path, execution.Plan
			path.Attributes = slices.Clone(path.Attributes)
			planned.Attributes = slices.Clone(planned.Attributes)
			properties, err = provider.ExplainForeignScan(
				r.host.Context(),
				catalog.ForeignExplainScanRequest{
					ForeignRequest: exec.CopyForeignRequest(request),
					Size:           execution.Size,
					Path:           path,
					Plan:           planned,
					Options:        r.foreignOptions(),
				},
			)
			err = exec.ForeignCallbackError(err)
			if err != nil {
				return err
			}
		}
		// Copy properties before returning to mutable engine ownership.
		properties = slices.Clone(properties)
		return nil
	})
	if err != nil {
		return 0, err
	}
	if err = r.ForeignFence(captured); err != nil {
		return 0, err
	}
	if err = r.foreignProperties(tree, properties); err != nil {
		return 0, err
	}
	if r.options.Costs {
		tree.details = append(
			tree.details,
			fmt.Sprintf(
				"Provider estimates: startup cost=%.2f total cost=%.2f rows=%.0f width=%.0f",
				execution.Path.StartupCost,
				execution.Path.TotalCost,
				execution.Size.Rows,
				execution.Size.Width,
			),
		)
		if r.options.Structured() {
			r.property(
				tree,
				"Provider Estimates",
				map[string]float64{
					"Startup Cost": execution.Path.StartupCost,
					"Total Cost":   execution.Path.TotalCost,
					"Plan Rows":    execution.Size.Rows,
					"Plan Width":   execution.Size.Width,
				},
			)
		}
	}
	return execution.Size.Rows, nil
}

func (r *Renderer) ForeignFence(captured *catalog.State) error {
	if err := r.host.Context().Err(); err != nil {
		return err
	}
	current, err := r.host.CurrentAccessLocked()
	if err != nil {
		return err
	}
	if current.Catalog.State() != captured || current.Roles != r.scope.auth.Roles {
		return ids.ErrCatalogReplaced
	}
	return nil
}

func (r *Renderer) planPostgresDirect(binding *analyze.Binding, spec *catalog.PostgresFDWModifySpec) *catalog.PostgresFDWDirectModify {
	hasInherited := !r.scope.targetOnly && len(catalog.InheritanceChildren(r.scope.auth.Catalog, binding.Relation.Address())) != 0
	_, output := r.host.Environments()
	return dml.PlanPostgresDirectModify(r.host.Context(), binding, hasInherited, binding.Relation.Security.RLSEnabled, spec, exec.ForeignPlanningInput{
		Output:      output,
		ExportValue: r.exportValue,
		Parameters:  r.typedParameters,
	})
}

func (r *Renderer) foreignModifyDirectAnalyze(binding *analyze.Binding, operation catalog.ForeignModifyOperation) (bool, error) {
	stock, err := fdw.RelationIsPostgresFDW(r.scope.auth.Catalog, binding.Relation)
	if err != nil || !stock {
		return false, err
	}
	planned := dml.PlanPostgresForeignWrite(binding, operation)
	return r.planPostgresDirect(binding, &planned.Spec) != nil, nil
}

func (r *Renderer) foreignModifyRelock(tree *Tree, binding *analyze.Binding, operation catalog.ForeignModifyOperation) error {
	if err := r.host.CheckRestoreEffect(); err != nil {
		return err
	}
	relation := binding.Relation
	stock, err := dml.AdmitForeignWrite(r.scope.auth.Catalog, binding, operation, r.scope.auth.RestrictedRelations())
	if err != nil {
		return err
	}
	var handler *catalog.ForeignProcedure
	var request catalog.ForeignRequest
	if stock {
		planned := dml.PlanPostgresForeignWrite(binding, operation)
		planned.Spec.Direct = r.planPostgresDirect(binding, &planned.Spec)
		r.scope.postgresModify = &planned
		principal := view.ViewWriteOf(binding.ViewWrite).TargetPrincipal(r.scope.auth.View)
		handler, request, err = fdw.ExplainPostgresModifyRequest(r.scope.auth.View, principal, relation, planned.ScanSlots, r.scope.auth.RestrictedRelations())
	} else {
		handler, request, err = fdw.ScanRequest(r.scope.auth.View, r.scope.policyPrincipal, relation, nil, r.scope.auth.RestrictedRelations())
	}
	if err != nil {
		return err
	}
	request.Parameters = r.parameters
	source := &exec.ForeignQuerySource{
		Wrapper:   handler.Wrapper,
		Handler:   handler,
		Selection: exec.SelectForeignHandler(r.scope.auth.Catalog, ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: ids.OID(request.HandlerOID)}),
		Request:   request,
	}
	captured := r.scope.auth.Catalog.State()
	var modification *fdw.Modification
	var properties []catalog.ForeignExplainProperty
	err = r.host.RunOffLockRelock(true, func() error {
		if err := source.InitializeHandler(r.host); err != nil {
			return err
		}
		var err error
		if stock {
			modification, err = fdw.PlanPostgresModification(r.host.Context(), source, &r.scope.postgresModify.Spec, sqltype.OutputEnvironment{})
		} else {
			modification, err = fdw.PlanModification(r.host.Context(), source, operation, false)
		}
		if err != nil {
			return err
		}
		if provider, ok := source.Wrapper.(catalog.ForeignExplainModifyProvider); ok {
			properties, err = provider.ExplainForeignModify(
				r.host.Context(),
				catalog.ForeignExplainModifyRequest{ForeignModifyRequest: modification.CallbackRequest(), Options: r.foreignOptions()},
			)
			err = exec.ForeignCallbackError(err)
			if err != nil {
				return err
			}
		}
		properties = slices.Clone(properties)
		return nil
	})
	if err != nil {
		return err
	}
	if err = r.ForeignFence(captured); err != nil {
		return err
	}
	targets := modification.Request.Targets
	targets.Names = slices.Clone(targets.Names)
	r.scope.modifyIdentity = &targets
	return r.foreignProperties(tree, properties)
}
