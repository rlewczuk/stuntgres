package dml

import (
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/sqltype"
)

// ValidateMutationRow is the generation, NOT NULL and CHECK validation of an
// UPDATE row; public UPDATE and admitted RI assignment share it.
func ValidateMutationRow(h Host, b analyze.Binding, schema string, row []sqltype.Value, eval *exec.Context) error {
	return validateMutationRow(h, b, schema, row, eval, false)
}

func validateMutationRow(h Host, b analyze.Binding, schema string, row []sqltype.Value, eval *exec.Context, public bool) error {
	generationEval := *eval
	if err := table.EvaluateGenerations(eval.Context, b.Relation, row, &generationEval); err != nil {
		return err
	}
	return validateMutationConstraints(h, b, schema, row, &generationEval, public)
}

func validateMutationConstraints(h Host, b analyze.Binding, schema string, row []sqltype.Value, eval *exec.Context, public bool) error {
	if public {
		if err := h.Command().RLS.CheckProposal(row, eval); err != nil {
			return err
		}
	}
	violation, err := table.PhysicalRowViolation(b.Relation, row, eval)
	if err != nil || violation == nil {
		return err
	}
	if violation.Check != nil {
		return RowConstraintError(h, b, schema, "", violation.Check.Name, row)
	}
	return RowConstraintError(h, b, schema, violation.Column, "", row)
}

// Physical generation/checks use the full physical proposal; diagnostic values
// and SELECT rights are projected back to the named mutation target.
func validateInheritedMutationRow(
	h Host,
	named analyze.Binding,
	physical exec.QueryPhysicalRow,
	schema string,
	row, proposal []sqltype.Value,
	eval *exec.Context,
) error {
	generationEval := *eval
	if err := table.EvaluateGenerations(eval.Context, physical.Leaf.Relation, row, &generationEval); err != nil {
		return err
	}
	if physical.Segment != nil && physical.Segment.Layout != nil {
		for i, slot := range physical.Segment.Layout {
			proposal[i] = row[slot]
		}
	}
	return validateInheritedMutationConstraints(h, named, physical, schema, row, proposal, &generationEval)
}

func validateInheritedMutationConstraints(
	h Host,
	named analyze.Binding,
	physical exec.QueryPhysicalRow,
	schema string,
	row, proposal []sqltype.Value,
	eval *exec.Context,
) error {
	if physical.Leaf.Ref == named.Ref {
		return validateMutationConstraints(h, named, schema, row, eval, true)
	}
	relation := physical.Leaf.Relation
	if err := h.Command().RLS.CheckProposal(proposal, eval); err != nil {
		return err
	}
	violation, err := table.PhysicalRowViolation(relation, row, eval)
	if err != nil || violation == nil {
		return err
	}
	// A copy keeps named off the heap on the success path.
	failing := named
	detail, err := h.RowDetail(&failing, physical.Values(storage.RowVersion{Values: row}), detailConstraint)
	if err != nil {
		return err
	}
	physicalSchema := schema
	if name, ok := h.SchemaName(relation.Namespace()); ok {
		physicalSchema = name
	}
	return violation.Diagnostic(physicalSchema, detail)
}
