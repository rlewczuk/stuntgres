package tablecmds

import (
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/parser"
)

const (
	alterPassDrop = iota
	alterPassAlterType
	alterPassAddColumn
	alterPassSetExpression
	alterPassSetNotNull
	alterPassAddIndex
	alterPassAddNotNull
	alterPassAddIdentity
	alterPassSetIdentity
	alterPassRelation
	alterPassCount
)

// alterCandidateActions maps an action kind to a representative kind for the
// step that stages it on the candidate in its pass (table.AlterActionPhase).
// A kind without an entry takes candidateNotNull.
var alterCandidateActions = [parser.DropColumnDefault + 1]parser.AlterTableActionKind{
	parser.SetWithoutOIDs:       parser.SetWithoutOIDs,
	parser.SetRelationOptions:   parser.SetRelationOptions,
	parser.ResetRelationOptions: parser.SetRelationOptions,
	parser.InheritTable:         parser.InheritTable,
	parser.NoInheritTable:       parser.InheritTable,
	parser.AddIdentity:          parser.AddIdentity,
	parser.DropIdentity:         parser.AddIdentity,
	parser.SetIdentity:          parser.AddIdentity,
	parser.SetExpression:        parser.SetExpression,
	parser.DropExpression:       parser.SetExpression,
	parser.DropColumn:           parser.DropColumn,
	parser.AddColumn:            parser.AddColumn,
	parser.AlterColumnType:      parser.AlterColumnType,
	parser.AddUsingIndex:        parser.AddUsingIndex,
	parser.AddUnique:            parser.AddUnique,
	parser.AddExclusion:         parser.AddExclusion,
	parser.DropColumnDefault:    parser.DropColumnDefault,
	parser.SetNotNull:           parser.SetNotNull,
	parser.DropNotNull:          parser.SetNotNull,
	parser.AddNotNull:           parser.SetNotNull,
	parser.DropConstraint:       parser.SetNotNull,
}

// stageCandidateAction stages one action on the candidate.
// Direct calls retain callee escape information to keep the run call-local.
func (r *alterTableRun) stageCandidateAction(actionIndex int, action parser.AlterTableAction) (table.AddedColumn, error) {
	var stage parser.AlterTableActionKind
	if int(action.Action) < len(alterCandidateActions) {
		stage = alterCandidateActions[action.Action]
	}
	switch stage {
	case parser.SetWithoutOIDs:
		return r.candidateWithoutOIDs(actionIndex, action)
	case parser.SetRelationOptions:
		return r.candidateRelationOptions(actionIndex, action)
	case parser.InheritTable:
		return r.candidateRelationship(actionIndex, action)
	case parser.AddIdentity:
		return r.candidateIdentity(actionIndex, action)
	case parser.SetExpression:
		return r.candidateExpression(actionIndex, action)
	case parser.DropColumn:
		return r.candidateDropColumn(actionIndex, action)
	case parser.AddColumn:
		return r.candidateAddColumn(actionIndex, action)
	case parser.AlterColumnType:
		return r.candidateColumnType(actionIndex, action)
	case parser.AddUsingIndex:
		return r.candidateUsingIndex(actionIndex, action)
	case parser.AddUnique:
		return r.candidateAddUnique(actionIndex, action)
	case parser.AddExclusion:
		return r.candidateAddExclusion(actionIndex, action)
	case parser.DropColumnDefault:
		return r.candidateDropColumnDefault(actionIndex, action)
	default:
		return r.candidateNotNull(actionIndex, action)
	}
}

func (r *alterTableRun) candidateWithoutOIDs(actionIndex int, action parser.AlterTableAction) (added table.AddedColumn, err error) {
	// Accepted compatibility syntax; no physical OID column exists.
	return added, err
}

func (r *alterTableRun) candidateRelationOptions(actionIndex int, action parser.AlterTableAction) (added table.AddedColumn, err error) {
	r.next, err = table.RelationOptionsCandidate(r.next, action)
	return added, err
}

func (r *alterTableRun) candidateRelationship(actionIndex int, action parser.AlterTableAction) (added table.AddedColumn, err error) {
	r.next, err = inheritanceRelationshipCandidate(r.scope, r.stage, r.next, actionIndex, action)
	return added, err
}

func (r *alterTableRun) candidateIdentity(actionIndex int, action parser.AlterTableAction) (added table.AddedColumn, err error) {
	r.stage = authorizedStage(r.e, r.stage, r.auth, r.op.Session)
	r.next, err = identityCandidate(r.scope, r.auth, r.stage, r.next, action)
	return added, err
}

func (r *alterTableRun) candidateExpression(actionIndex int, action parser.AlterTableAction) (added table.AddedColumn, err error) {
	var attribute int32
	r.next, attribute, err = GenerationCandidate(r.scope, r.auth, r.next, action)
	if err == nil && attribute != 0 && !slices.Contains(r.replacements, attribute) {
		r.replacements = append(r.replacements, attribute)
	}
	return added, err
}

func (r *alterTableRun) candidateDropColumn(actionIndex int, action parser.AlterTableAction) (added table.AddedColumn, err error) {
	if _, exists := r.next.Index[action.Column.Text]; exists {
		r.stage = authorizedStage(r.e, r.stage, r.auth, r.op.Session)
		r.stage.Drop.DependencyPath = r.columnDropPath
	}
	r.next, err = DropColumnCandidate(r.scope, r.stage, r.next, r.ref, action, r.changes)
	return added, err
}

func (r *alterTableRun) candidateAddColumn(actionIndex int, action parser.AlterTableAction) (added table.AddedColumn, err error) {
	r.next, added, err = AddColumnCandidate(r.e, r.scope, r.op, r.auth, r.next, action, nil)
	return added, err
}

func (r *alterTableRun) candidateColumnType(actionIndex int, action parser.AlterTableAction) (added table.AddedColumn, err error) {
	var transformation index.ColumnTransformation
	captured := r.prepared[r.typeIndex]
	r.typeIndex++
	r.next, transformation, err = AlterTypeCandidate(r.scope, r.auth, AlterTypeCandidateInput{
		Stage:            r.stage,
		Original:         r.old,
		Next:             r.next,
		Ref:              r.ref,
		AlterTableAction: action,
		Prepared:         captured,
	})
	if err == nil {
		r.transformations = append(r.transformations, transformation)
	}
	return added, err
}

func (r *alterTableRun) candidateUsingIndex(actionIndex int, action parser.AlterTableAction) (added table.AddedColumn, err error) {
	r.next, err = stageUsingIndex(r.e, r.op, r.stage, r.next, r.attachments[r.attachmentIndex])
	r.attachmentIndex++
	return added, err
}

func (r *alterTableRun) candidateAddUnique(actionIndex int, action parser.AlterTableAction) (added table.AddedColumn, err error) {
	if r.stage == nil {
		r.stage = r.e.BeginCatalogStage(r.auth.Catalog)
		r.stage.AuthorizeLocked(r.auth, r.op.Session)
	}
	r.next, err = stageAddedUnique(r.e, r.op, r.auth, r.stage, r.next, action.Unique)
	if err == nil {
		r.addedIndexes = append(r.addedIndexes, r.next.Constraints.Unique[len(r.next.Constraints.Unique)-1].Index)
	}
	return added, err
}

func (r *alterTableRun) candidateAddExclusion(actionIndex int, action parser.AlterTableAction) (added table.AddedColumn, err error) {
	r.stage = authorizedStage(r.e, r.stage, r.auth, r.op.Session)
	copy := *r.next
	copy.Constraints.Exclusion = slices.Clone(r.next.Constraints.Exclusion)
	r.next = &copy
	r.e.Mu.Lock()
	err = index.StageExclusion(NewTableHost(r.e, r.op, r.stage), r.auth, r.scope.Input, r.next, action.Exclusion, true)
	r.e.Mu.Unlock()
	if err == nil {
		r.addedIndexes = append(r.addedIndexes, r.next.Constraints.Exclusion[len(r.next.Constraints.Exclusion)-1].Index)
	}
	return added, err
}

func (r *alterTableRun) candidateDropColumnDefault(actionIndex int, action parser.AlterTableAction) (added table.AddedColumn, err error) {
	r.next, err = dropColumnDefaultCandidate(r.scope, r.next, action)
	return added, err
}

func (r *alterTableRun) candidateNotNull(actionIndex int, action parser.AlterTableAction) (added table.AddedColumn, err error) {
	r.next, err = table.NotNullCandidate(r.op, r.auth.Catalog, r.next, action, inheritancePlan(r.scope).NotNullMode(action.Column.Text))
	return added, err
}

func (r *alterTableRun) runPass(pass int, actions []parser.AlterTableAction, admittedAdds *[]int) error {
	var err error
	r.typeIndex, r.attachmentIndex = 0, 0
	for actionIndex, action := range actions {
		selected := table.AlterActionPhase(action.Action) == pass
		if selected && r.materializedOptions && table.RelationOptionsAction(action.Action) {
			// MV storage properties share source-ordered misc validation,
			// regardless of which ALTER spelling addressed the relation.
			selected = false
		}
		if !selected {
			continue
		}
		if err := r.op.Context().Err(); err != nil {
			return err
		}
		before := r.next
		var added table.AddedColumn
		cachedNext, cachedAdded, cached, cachedErr := consumeInheritancePreparedAction(r.scope, r.stage, r.definition, actionIndex, r.next, r.ref, r.changes)
		if cached {
			r.next, added, err = cachedNext, cachedAdded, cachedErr
		} else {
			added, err = r.stageCandidateAction(actionIndex, action)
		}
		if err == nil && action.Action == parser.AddNotNull {
			err = inheritancePlan(r.scope).OnlyCreatedConstraint(before, r.next)
		}
		if err != nil {
			return err
		}
		if r.e.Sepgsql != nil && action.Action == parser.AddColumn && added.Column != nil {
			r.stage = authorizedStage(r.e, r.stage, r.auth, r.op.Session)
			if err = r.stage.SepgsqlPostCreateColumn(r.next, added.Attribute); err != nil {
				return err
			}
		}
		if r.e.Sepgsql != nil && (action.Action == parser.SetNotNull || action.Action == parser.DropNotNull) {
			if slot, exists := before.Index[action.Column.Text]; exists {
				attribute := before.Attributes[slot]
				had := slices.ContainsFunc(before.Constraints.NotNull, func(n catalog.NotNullConstraint) bool { return n.Attribute == attribute })
				has := slices.ContainsFunc(r.next.Constraints.NotNull, func(n catalog.NotNullConstraint) bool { return n.Attribute == attribute })
				if action.Action == parser.SetNotNull && !had && has || action.Action == parser.DropNotNull && had && !has {
					r.stage = authorizedStage(r.e, r.stage, r.auth, r.op.Session)
					address := r.next.Address()
					address.SubID = attribute
					if err = r.stage.SepgsqlPostAlter(r.next, address, false); err != nil {
						return err
					}
				}
			}
		}
		if r.e.Sepgsql != nil && action.Action == parser.AlterColumnType {
			r.stage = authorizedStage(r.e, r.stage, r.auth, r.op.Session)
			address := r.next.Address()
			address.SubID = r.next.Attributes[r.next.Index[action.Column.Text]]
			if err = r.stage.SepgsqlPostAlter(r.next, address, false); err != nil {
				return err
			}
		}
		if r.e.Sepgsql != nil && table.RelationOptionsAction(action.Action) && len(action.Options) != 0 {
			r.stage = authorizedStage(r.e, r.stage, r.auth, r.op.Session)
			if err = r.stage.SepgsqlPostAlter(r.next, r.next.Address(), false); err != nil {
				return err
			}
		}
		if added.Column != nil {
			r.additions = append(r.additions, added)
			if added.Declaration.Generation != nil && !slices.Contains(r.replacements, added.Attribute) {
				r.replacements = append(r.replacements, added.Attribute)
			}
			if admittedAdds != nil {
				*admittedAdds = append(*admittedAdds, actionIndex)
			}
		}
		r.scope.RecordAlterDeletion(r.auth, before, r.next, action)
		inheritancePlan(r.scope).RecordAction(before, r.next, action)
	}
	return r.afterPass(pass, actions)
}

func (r *alterTableRun) afterPass(pass int, actions []parser.AlterTableAction) error {
	var err error
	switch pass {
	case alterPassDrop:
		if r.definition != nil {
			if r.definition.AfterDropOld != r.next {
				return ids.ErrCatalogReplaced
			}
			if r.definition.AfterDropError != nil {
				err = r.definition.AfterDropError
			} else if r.definition.AfterDrop != nil {
				r.next, err = consumePreparedDrop(r.scope, r.stage, preparedDropOf(r.definition.AfterDrop), r.next, r.ref, r.changes)
			}
		} else {
			r.next, r.stage, err = stageDroppedConstraintIndexes(r.scope, r.auth, r.stage, r.old, r.next, actions, r.changes)
		}
		if err == nil {
			cleanupView := r.auth.Catalog
			if r.stage != nil {
				cleanupView = r.e.StageRead(r.stage)
			}
			r.next = table.ReleaseRetiredTypeConstraints(cleanupView, r.next, actions)
			r.next = table.ReleaseInheritedTypeConstraints(cleanupView, inheritancePlan(r.scope), r.next, actions)
		}
		if err == nil {
			r.pendingChecks, err = table.CaptureAlterTypeChecks(r.op, r.auth.Catalog, r.old, r.next, actions)
		}
		if err == nil {
			r.pendingIndexes, err = CaptureAlterTypeIndexes(r.scope, r.auth.Catalog, r.old, r.next, actions)
		}
	case alterPassAlterType:
		r.next, r.typeChecks, err = RebindAlterTypeChecks(r.scope, r.auth, r.ref, r.next, r.pendingChecks)
		if err == nil && len(r.pendingIndexes) > 0 {
			r.stage = authorizedStage(r.e, r.stage, r.auth, r.op.Session)
			err = RebindAlterTypeIndexes(r.scope, r.auth, r.next, r.stage, r.pendingIndexes)
		}
		if err == nil && r.hasAttachments {
			if r.stage == nil {
				r.stage = r.e.BeginCatalogStage(r.auth.Catalog)
			}
			err = r.stage.Replace(r.next)
			if r.definition != nil && !r.definition.PhaseZeroOnly {
				if r.definition.UsingCaptureOld != r.next {
					return ids.ErrCatalogReplaced
				}
				if r.definition.UsingCaptureError != nil {
					err = r.definition.UsingCaptureError
				} else {
					r.attachments = r.definition.UsingIndexes
				}
			} else if err == nil {
				r.e.Mu.Lock()
				err = core.EvolveStageIndexesLocked(r.stage, r.ref.Address, r.transformations)
				if err == nil {
					r.attachments, err = index.CaptureUsingIndexes(NewTableHost(r.e, r.op, r.stage), r.next, actions, r.transformations)
				}
				r.e.Mu.Unlock()
			}
		}
	case alterPassSetNotNull:
		r.next, err = table.AlterNotNullPass(
			r.op,
			r.auth.Catalog,
			core.StageDefinitions(r.stage),
			inheritancePlan(r.scope),
			r.definition,
			r.next,
			r.additions,
			r.attachments,
		)
		if err == nil {
			for _, raw := range table.AddedUniqueSyntax(r.additions) {
				r.stage = authorizedStage(r.e, r.stage, r.auth, r.op.Session)
				r.next, err = stageAddedUnique(r.e, r.op, r.auth, r.stage, r.next, &raw)
				if err != nil {
					break
				}
				r.addedIndexes = append(r.addedIndexes, r.next.Constraints.Unique[len(r.next.Constraints.Unique)-1].Index)
			}
		}
	case alterPassAddNotNull:
		raw := table.AddedCheckSyntax(actions, r.additions)
		if len(raw) != 0 && r.stage == nil {
			r.stage = r.e.BeginCatalogStage(r.auth.Catalog)
			r.stage.AuthorizeLocked(r.auth, r.op.Session)
		}
		r.next, err = stageAddedChecks(r.scope, r.auth, r.stage, r.next, raw, &r.addedChecks)
	}
	if err != nil {
		return index.DefaultClassDiagnostic(core.DDLHost{E: r.e, Op: r.op, CatalogStage: r.stage}, r.auth, err)
	}
	return nil
}
