package dml

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/sqltype"
)

// EvaluateInsertQuery owns the source pin and all destination rows. Evaluation
// runs unlocked; only the complete, constrained batch reaches the write stage.
// A nil h evaluates without statement authority.
func EvaluateInsertQuery(
	ctx context.Context,
	b analyze.Binding,
	source *exec.Source,
	parameters []sqltype.Value,
	schema string,
	input sqltype.InputEnvironment,
	output sqltype.OutputEnvironment,
	h Host,
	occurrence exec.DefaultOccurrence,
) (index.WriteBatch, error) {
	defer source.Close()
	state := &exec.State{Source: source, SourceMode: exec.SourceReusable, Parameters: parameters, Input: input, Output: output, Locking: source.Locks != nil}
	if h != nil {
		state.Methods = h.AdmittedPlannerMethods()
	}
	state.CapturePlannerAdmission()
	defer state.ReleaseMemberships()
	return evaluateInsertQuery(ctx, b, state, schema, h, occurrence)
}

// evaluateInsertQuery assembles against the caller's invocation. Foreign INSERT
// borrows its live command source through checks and RETURNING; the public
// evaluator above still consumes its source and owns its memberships.
func evaluateInsertQuery(
	ctx context.Context,
	b analyze.Binding,
	state *exec.State,
	schema string,
	h Host,
	occurrence exec.DefaultOccurrence,
) (index.WriteBatch, error) {
	project, ok := b.Query.Root.(*plan.ProjectNode)
	if !ok {
		return index.WriteBatch{}, fmt.Errorf("stuntgres: INSERT query lacks final projection")
	}
	// Bind uniqueness before opening the producer: opening can itself evaluate
	// rows. A target without unique indexes needs no per-row catalog recapture;
	// its epoch is still checked when the completed batch reaches Apply.
	unique := len(b.Relation.Constraints.Unique) != 0
	if h != nil && h.Command().PartitionInsert == nil && b.Relation.RelationKind != catalog.ForeignRelation {
		bound, err := BindUniqueWrite(h, b.Ref)
		if err != nil {
			return index.WriteBatch{}, err
		}
		unique = len(bound.Keys) != 0 || bound.Checked
	}
	stage, err := exec.OpenQueryProjectStage(ctx, state, project)
	if err != nil {
		return index.WriteBatch{}, err
	}
	return AssembleInsertRows(ctx, AssembleInsertRowsInput{
		Binding:    b,
		Cursor:     &stage,
		Count:      -1,
		Schema:     schema,
		Input:      state.Input,
		Output:     state.Output,
		Host:       h,
		Unique:     unique,
		Parameters: state.Parameters,
		Query:      state,
		Occurrence: occurrence,
	})
}

// AssembleInsertRowsInput carries the arguments of AssembleInsertRows.
type AssembleInsertRowsInput struct {
	Binding    analyze.Binding
	Cursor     exec.RowCursor
	Count      int
	Schema     string
	Input      sqltype.InputEnvironment
	Output     sqltype.OutputEnvironment
	Host       Host
	Unique     bool
	Parameters []sqltype.Value
	Query      *exec.State
	Occurrence exec.DefaultOccurrence
}

// AssembleInsertRows produces, validates and admits the destination rows of
// cursor (count rows, or until EOF when count is negative). A nil h
// assembles without statement authority.
func AssembleInsertRows(ctx context.Context, in AssembleInsertRowsInput) (rows index.WriteBatch, err error) {
	b := in.Binding
	cursor := in.Cursor
	unique := in.Unique
	// A required Close error vetoes the batch, but never hides a primary failure.
	defer func() {
		closeErr := cursor.Close()
		if err == nil {
			if closeErr != nil {
				err = closeErr
			} else {
				err = ctx.Err()
			}
			if err != nil {
				rows = index.WriteBatch{}
			}
		}
	}()
	var command *Command
	var op *session.Operation
	var runtime exec.Host
	if in.Host != nil {
		command, op, runtime = in.Host.Command(), in.Host.Operation(), in.Host
	}
	if command == nil || command.InsertReturning == nil {
		if in.Count >= 0 {
			rows.Values = make([][]sqltype.Value, 0, in.Count)
		} else {
			rows.Values = make([][]sqltype.Value, 0)
		}
	}
	scratch := make([]sqltype.Value, len(b.Targets))
	defaultSource, _ := cursor.(interface{ rowDefaults() []bool })
	var copyInsert *copyInsertionState
	if producer, ok := cursor.(copyInsertionCursor); ok && command != nil && command.InsertReturning == nil && (unique || command.PartitionInsert != nil) {
		copyInsert = newCopyInsertionState(producer, b)
		unique = false // COPY admission belongs to its genuine flush, not decode.
	}
	evaluation := exec.Context{
		EvalStatement: exec.EvalStatement{Context: ctx, Parameters: in.Parameters, Input: in.Input, Output: in.Output, Host: runtime},
		EvalAdmission: exec.EvalAdmission{DefaultOccurrence: in.Occurrence},
		EvalFrame:     exec.EvalFrame{Scope: 1, Frame: 1, Query: in.Query},
	}
	copyInput := op != nil && op.CopyInput.Active.Load()
	for consumed := 0; in.Count < 0 || consumed < in.Count; consumed++ {
		if copyInput {
			op.CopyInput.Decoding.Store(true)
			ctx = in.Host.CopyInputContext()
		} else if err := ctx.Err(); err != nil {
			return index.WriteBatch{}, err
		}
		present, err := cursor.Next(ctx, scratch)
		if copyInput {
			op.CopyInput.Decoding.Store(false)
			ctx = in.Host.CopyInputContext()
			evaluation.Context = ctx
		}
		if err != nil {
			return index.WriteBatch{}, err
		}
		if !present {
			if in.Count >= 0 {
				return index.WriteBatch{}, fmt.Errorf("stuntgres: early INSERT source EOF")
			}
			break
		}
		row := make([]sqltype.Value, len(b.Relation.Columns))
		for j, c := range b.Relation.Columns {
			row[j] = sqltype.Null(c.Usage.Type)
		}
		for j, target := range b.Targets {
			value := scratch[j]
			if len(b.ArrayTargets) != 0 && b.ArrayTargets[j] != nil {
				value, err = b.ArrayTargets[j].Apply(&evaluation, row[target], value)
				if err != nil {
					return index.WriteBatch{}, err
				}
			}
			row[target] = value
		}
		for j, expression := range b.Insert.Defaults {
			if expression != nil && (defaultSource == nil || defaultSource.rowDefaults()[j]) {
				row[j], err = view.EvalBindingDefault(&b, &evaluation, j, expression)
				if err != nil {
					return index.WriteBatch{}, err
				}
			}
		}
		if command != nil && command.CopyFrom != nil {
			evaluation.Row, evaluation.Physical.Table = row, b.Ref
			accepted, err := command.CopyFrom.admit(&evaluation)
			if err != nil {
				return index.WriteBatch{}, err
			}
			if !accepted {
				continue
			}
		}
		candidate := index.WriteCandidate{Values: row}
		if command != nil && command.PartitionInsert != nil {
			proceed, failure := ValidateInsertRow(in.Host, b, in.Schema, row, &evaluation)
			if failure != nil {
				return index.WriteBatch{}, failure
			}
			if !proceed {
				continue
			}
			if copyInsert != nil {
				recordCopyInsertion(copyInsert, in.Host, b, &candidate, len(rows.Values))
				rows.Append(candidate)
				if copyInsert.Full() {
					if err := flushCopyInsertion(copyInsert, in.Host, b, &rows, &evaluation); err != nil {
						return index.WriteBatch{}, err
					}
				}
				continue
			}
			if command.InsertReturning != nil {
				if _, err := AdmitInsertProducer(ctx, in.Host, b, &candidate, index.WriteBatch{}, &evaluation); err != nil {
					return index.WriteBatch{}, err
				}
				continue
			}
			admitted, err := AdmitInsertProducer(ctx, in.Host, b, &candidate, rows, &evaluation)
			if err != nil {
				return index.WriteBatch{}, err
			}
			if !admitted {
				continue
			}
			rows.Append(candidate)
			if command.CopyFrom != nil {
				command.CopyFrom.completed(1)
			}
			continue
		}
		if in.Host != nil {
			result, failure := before(in.Host, b.Relation, BeforeRow{Relation: b.Ref, Event: BeforeInsert, New: row})
			if failure != nil {
				return index.WriteBatch{}, failure
			}
			if !result.Proceed {
				continue
			}
			copy(row, result.Row)
		}
		if err := table.EvaluateGenerations(ctx, b.Relation, row, &evaluation); err != nil {
			return index.WriteBatch{}, err
		}
		if b.Relation.RelationKind == catalog.ForeignRelation {
			if command != nil && command.ForeignTriggerInsert != nil {
				if err := command.ForeignTriggerInsert.accept(in.Host, row, &evaluation); err != nil {
					return index.WriteBatch{}, err
				}
				continue
			}
			rows.Append(candidate)
			continue
		}
		if command != nil {
			if err := command.RLS.CheckProposal(row, &evaluation); err != nil {
				return index.WriteBatch{}, err
			}
		}
		for j, c := range b.Relation.Columns {
			if err := ctx.Err(); err != nil {
				return index.WriteBatch{}, err
			}
			if c.Nullable {
				continue
			}
			value, err := table.LogicalColumnValue(b.Relation, j, row, &evaluation)
			if err != nil {
				return index.WriteBatch{}, err
			}
			if value.IsNull() {
				if in.Host == nil {
					return index.WriteBatch{}, fmt.Errorf("stuntgres: NOT NULL disclosure requires statement authority")
				}
				return index.WriteBatch{}, RowConstraintError(in.Host, b, in.Schema, c.Name, "", row)
			}
		}
		if len(b.Relation.Constraints.Check) != 0 {
			constraint, checkErr := table.ValidateCheckRow(b.Relation, row, &evaluation)
			if checkErr != nil {
				return index.WriteBatch{}, checkErr
			}
			if constraint != nil {
				if in.Host == nil {
					return index.WriteBatch{}, fmt.Errorf("stuntgres: CHECK disclosure requires statement authority")
				}
				return index.WriteBatch{}, RowConstraintError(in.Host, b, in.Schema, "", constraint.Name, row)
			}
		}
		if err := table.MaterializeInsertDatums(ctx, b.Relation, row); err != nil {
			return index.WriteBatch{}, err
		}
		if unique || command != nil && command.InsertReturning != nil {
			if in.Host == nil {
				return index.WriteBatch{}, fmt.Errorf("stuntgres: uniqueness requires statement authority")
			}
			admitted, err := AdmitInsertProducer(ctx, in.Host, b, &candidate, rows, &evaluation)
			if err != nil {
				return index.WriteBatch{}, err
			}
			if !admitted {
				continue
			}
		}
		if b.ViewWrite != nil {
			if err := CheckViewRow(in.Host, &b, row, &evaluation); err != nil {
				return index.WriteBatch{}, err
			}
		}
		if copyInsert != nil {
			recordCopyInsertion(copyInsert, in.Host, b, &candidate, len(rows.Values))
		}
		rows.Append(candidate)
		// Buffered COPY owns completion at its genuine flush. Unbuffered
		// no-index rows have completed validation/admission into this batch.
		if copyInsert == nil && command != nil && command.CopyFrom != nil {
			command.CopyFrom.completed(1)
		}
		if copyInsert != nil && copyInsert.Full() {
			if err := flushCopyInsertion(copyInsert, in.Host, b, &rows, &evaluation); err != nil {
				return index.WriteBatch{}, err
			}
		}
	}
	if copyInsert != nil && len(copyInsert.Lines) != 0 {
		if err := flushCopyInsertion(copyInsert, in.Host, b, &rows, &evaluation); err != nil {
			return index.WriteBatch{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return index.WriteBatch{}, err
	}
	return rows, nil
}
