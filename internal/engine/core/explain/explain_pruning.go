package explain

import (
	"strings"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/plan"
)

// sourcePruningRelock captures metadata only. The same bounded proof as execution
// runs unlocked; neither an execution source nor row populations are opened.
func (r *Renderer) sourcePruningRelock(
	tree *Tree,
	source *plan.SourceNode,
	relation *catalog.Relation,
	read catalog.Read,
	physicals []*catalog.Relation,
	inherited bool,
) error {
	filter := r.scope.scanFilter
	if !inherited && relation.Membership == nil && len(relation.Constraints.Check) == 0 && len(relation.Constraints.NotNull) == 0 {
		return nil
	}
	if filter == nil || filter.Child != source || relation.RelationKind != catalog.TableRelation && relation.RelationKind != catalog.PartitionedRelation {
		return nil
	}
	if filter.Predicate.Properties().ParameterDependent {
		tree.details = append(tree.details, "Pruning: unknown parameter values")
		r.property(tree, "Pruning", "unknown parameter values")
		return nil
	}
	if source.Occurrence < 0 || source.Occurrence >= len(r.scope.leaves) {
		return nil
	}
	leaf := r.scope.leaves[source.Occurrence]
	if leaf.Ref != source.Ref || leaf.Mark.Mode != 0 {
		return nil
	}
	principal := r.scope.auth.State.CurrentUser
	if leaf.Principal != (authorization.PrincipalRef{}) {
		principal = leaf.Principal
	}
	security, err := access.SelectRowSecurity(r.scope.auth.Roles, relation, principal, catalog.PolicySelect, false, false)
	if err != nil {
		return err
	}
	if security.Count != 0 {
		return nil
	}
	frame := uint32(1)
	for f, node := range r.scope.frames {
		if node == filter {
			frame = f
			break
		}
	}
	in, _ := r.host.Environments()
	evaluation := exec.Context{EvalFrame: exec.EvalFrame{Scope: 1, Frame: frame}, EvalStatement: exec.EvalStatement{Context: r.host.Context(), Input: in}}
	mode := r.host.Operation().ConstraintExclusion
	var excluded []*catalog.Relation
	err = r.host.RunOffLockRelock(false, func() error {
		proof, err := partition.NewBranchProof(r.host.Context(), &evaluation, read, relation, source.Ref, filter.Predicate, mode, inherited)
		if err != nil {
			return err
		}
		for _, physical := range physicals {
			possible, err := proof.Possible(physical, !r.host.AdmittedPlannerMethods().NoPartitionPruning)
			if err != nil {
				return err
			}
			if !possible {
				excluded = append(excluded, physical)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(excluded) > 0 {
		names := make([]string, len(excluded))
		var identities []map[string]any
		for i, physical := range excluded {
			names[i] = r.objectName(physical.Namespace(), physical.Name())
			if r.options.Structured() {
				identity := &Tree{}
				r.relationProperties(identity, physical, physical.Name())
				identities = append(identities, identity.properties)
			}
		}
		tree.details = append(tree.details, "Pruned Sources: "+strings.Join(names, ", "))
		r.property(tree, "Pruned Sources", identities)
	}
	return nil
}
