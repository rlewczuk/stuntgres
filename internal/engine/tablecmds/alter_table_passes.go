package tablecmds

import (
	"slices"

	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/parser"
)

// alterCandidateActions maps an action kind to a representative kind for the
// step that stages it on the candidate in its pass (table.AlterActionPhase).
// A kind without an entry takes candidateNotNull, as the former else arm did.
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
	r.next, err = identityCandidate(r.e, r.scope, r.auth, r.stage, r.next, action)
	return added, err
}

func (r *alterTableRun) candidateExpression(actionIndex int, action parser.AlterTableAction) (added table.AddedColumn, err error) {
	var attribute int32
	r.next, attribute, err = GenerationCandidate(r.e, r.scope, r.op, r.auth, r.next, action)
	if err == nil && attribute != 0 && !slices.Contains(r.replacements, attribute) {
		r.replacements = append(r.replacements, attribute)
	}
	return added, err
}

func (r *alterTableRun) candidateDropColumn(actionIndex int, action parser.AlterTableAction) (added table.AddedColumn, err error) {
	if _, exists := r.next.Index[action.Column.Text]; exists {
		r.stage = authorizedStage(r.e, r.stage, r.auth, r.op.Session)
		r.stage.DependencyPath = r.columnDropPath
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
	r.next, transformation, err = AlterTypeCandidate(r.e, r.scope, r.op, r.auth, r.stage, r.old, r.next, r.ref, action, captured)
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
	err = index.StageExclusion(TableHost{core.DDLHost{E: r.e, Op: r.op, CatalogStage: r.stage}}, r.auth, r.scope.Input, r.next, action.Exclusion, true)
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
