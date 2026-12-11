package table

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/sqltype"
)

// RewriteCapture receives each validated destination row at its actual staging
// point, including a prefix later discarded by failure. It owns no execution
// registry; the statement's real catalog stage supplies the capture owner.
type RewriteCapture interface {
	CaptureRewriteRow(*catalog.Relation, storage.RowVersion) error
}

// RewriteTypeRowsInput carries the arguments of RewriteTypeRows.
type RewriteTypeRowsInput struct {
	Old         *catalog.Relation
	Next        *catalog.Relation
	Store       *storage.Relation
	Frontier    ids.CommitSeq
	Writes      []storage.RowVersion
	Deletes     *visibility.PrivateDeletes
	Transforms  []index.ColumnTransformation
	Additions   []AddedColumn
	Generations []int32
	Validator   AlterRowValidator
	Capture     RewriteCapture
}

// Rewrite only effective live heads. Own updates become inserts into the private
// replacement because their committed predecessors are intentionally omitted.
func RewriteTypeRows(evaluation exec.Context, in RewriteTypeRowsInput) (*storage.Relation, []storage.RowVersion, *visibility.PrivateDeletes, error) {
	old := in.Old
	next := in.Next
	store := in.Store
	frontier := in.Frontier
	deletes := in.Deletes
	transforms := in.Transforms
	additions := in.Additions
	validator := in.Validator
	capture := in.Capture
	if store.Generation == ^uint64(0) {
		return nil, nil, nil, fmt.Errorf("stuntgres: storage generation exhausted")
	}
	slots := make([]int, len(next.Attributes))
	destinations := make([]int, len(transforms))
	addedSlots := make([]struct {
		index  int
		perRow bool
	}, len(additions))
	generatedCount := len(in.Generations)
	for _, added := range additions {
		if next.ColumnMeta.Generations[added.Attribute].Kind == catalog.GenerationVirtual {
			generatedCount++
		}
	}
	generatedSlots := make([]int, len(in.Generations), generatedCount)
	for i, attribute := range in.Generations {
		generatedSlots[i] = next.IndexForAttribute(attribute)
	}
	// ADD queues both generation kinds for a real rewrite, but virtual-only
	// ADD never requests that rewrite. Existing virtual columns are not new
	// values, so an unrelated rewrite does not demand their recipes.
	for _, added := range additions {
		if next.ColumnMeta.Generations[added.Attribute].Kind == catalog.GenerationVirtual {
			generatedSlots = append(generatedSlots, next.IndexForAttribute(added.Attribute))
		}
	}
	for i, added := range additions {
		addedSlots[i].index = next.Index[added.Column.Name]
		if added.Expression != nil {
			properties := added.Expression.Properties()
			addedSlots[i].perRow = properties.Volatility > expr.Stable || properties.RuntimeDomainConversion
		}
	}
	for i, attribute := range next.Attributes {
		slots[i] = -1
		for j, id := range old.Attributes {
			if id == attribute {
				slots[i] = j
				break
			}
		}
	}
	for i, transform := range transforms {
		for slot, attribute := range next.Attributes {
			if transform.Attribute == attribute {
				destinations[i] = slot
				slots[slot] = -1
				break
			}
		}
	}
	var replaced map[ids.VersionID]bool
	for _, row := range in.Writes {
		if row.Base != 0 {
			if replaced == nil {
				replaced = make(map[ids.VersionID]bool)
			}
			replaced[row.Base] = true
		}
	}
	preparedTransforms := false
	var generationProgram []expr.Expr
	preparedGeneration := false
	convert := func(input []storage.RowVersion, committed bool) ([]storage.RowVersion, error) {
		result := make([]storage.RowVersion, 0, len(input))
		for _, row := range input {
			row = store.Headers.Apply(row)
			if err := evaluation.Context.Err(); err != nil {
				return nil, err
			}
			if committed && replaced[row.Version] || !visibility.LiveVersion(row, frontier, store.Ends, deletes) {
				continue
			}
			evaluation.Row = row.Values
			if !preparedTransforms {
				var private []index.ColumnTransformation
				for i, transform := range transforms {
					recipe := evaluation
					recipe.RoutineRecipe, recipe.RoutineGraft = true, false
					recipe.RoutineChecks = transform.Dependencies
					node, changed, err := exec.PreflightCoercionsWithPolicy(&recipe, transform.Expression, true)
					evaluation.PreparedDomainChecks = recipe.PreparedDomainChecks
					if err != nil {
						return nil, err
					}
					if err := exec.AdmitExpression(&recipe, node, recipe.Catalog); err != nil {
						return nil, err
					}
					if changed {
						if private == nil {
							private = append([]index.ColumnTransformation(nil), transforms...)
						}
						private[i].Expression = node
					}
				}
				if private != nil {
					transforms = private
				}
				preparedTransforms = true
			}
			values := make([]sqltype.Value, len(slots))
			for i, slot := range slots {
				if slot >= 0 {
					values[i] = row.Values[slot]
				}
			}
			for i, transform := range transforms {
				// Lazy SQL bodies still need this transformation's original
				// manifest after preparation has returned.
				recipe := evaluation
				recipe.RoutineRecipe, recipe.RoutineGraft = true, false
				recipe.RoutineChecks = transform.Dependencies
				v, err := transform.Expression.Eval(&recipe)
				evaluation.PreparedDomainChecks = recipe.PreparedDomainChecks
				if err != nil {
					return nil, err
				}
				values[destinations[i]] = v
			}
			for i, added := range additions {
				value := added.Value
				if addedSlots[i].perRow {
					var err error
					value, err = added.Expression.Eval(&evaluation)
					if err != nil {
						return nil, err
					}
				}
				values[addedSlots[i].index] = value
			}
			evaluation.Row = values
			if !preparedGeneration && len(generatedSlots) != 0 {
				var err error
				generationProgram, err = PrepareGenerationProgram(&evaluation, next, generatedSlots, old)
				if err != nil {
					return nil, err
				}
				preparedGeneration = true
			}
			for _, slot := range generatedSlots {
				definition := next.ColumnMeta.Generations[next.Attributes[slot]]
				expression := GenerationRecipeExpression(definition)
				if generationProgram != nil {
					expression = generationProgram[slot]
				}
				recipe := evaluation
				recipe.RoutineRecipe, recipe.RoutineGraft = true, false
				recipe.RoutineChecks = nil
				recipe.RoutineReferences = definition.Dependencies
				recipe.RoutineConsumer = old
				value, err := expression.Eval(&recipe)
				evaluation.PreparedDomainChecks = recipe.PreparedDomainChecks
				if err != nil {
					return nil, err
				}
				if definition.Kind == catalog.GenerationStored {
					values[slot] = value
				}
			}
			if err := validator.Validate(values, &evaluation); err != nil {
				return nil, err
			}
			if err := MaterializeDatums(evaluation.Context, next, values); err != nil {
				return nil, err
			}
			row.Values = values
			row.IndexOutputs = nil
			row.PrivateHistory = nil // A genuine rewrite starts a new physical heap.
			if !committed {
				row.Base = 0
			}
			if capture != nil {
				if err := capture.CaptureRewriteRow(next, row); err != nil {
					return nil, err
				}
			}
			result = append(result, row)
		}
		return result, nil
	}
	source := store.Versions
	if store.Headers != nil {
		source = storage.VisibleHeapVersions(store, frontier)
	}
	committed, err := convert(source, true)
	if err != nil {
		return nil, nil, nil, err
	}
	own, err := convert(in.Writes, false)
	if err != nil {
		return nil, nil, nil, err
	}
	var headers *storage.HeapHeaderRoot
	if store.Headers != nil {
		headers = &storage.HeapHeaderRoot{Stamp: store.Headers.Stamp}
		for _, row := range committed {
			if header := store.Headers.Header(row.Version); header.Repaired {
				headers.Versions = headers.Versions.Set(row.Version, header)
				headers.Additional = append(headers.Additional, row)
			}
		}
	}
	return &storage.Relation{Versions: committed, Headers: headers, Generation: store.Generation + 1}, own, nil, nil
}
