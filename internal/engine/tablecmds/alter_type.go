package tablecmds

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/parser"
)

// Sequence AS uses admitted target usages, including the prefix retained when
// transformation completion fails. It never visits an unadmitted later TYPE.
func stageAlterIdentityTypes(
	e *core.Engine,
	scope *core.StatementScope,
	op *session.Operation,
	auth core.AuthorizationView,
	original *catalog.Relation,
	actions []parser.AlterTableAction,
	prepared []table.AlterTypePreparation,
) (*core.CatalogStage, error) {
	var stage *core.CatalogStage
	index := 0
	for _, action := range actions {
		if action.Action != parser.AlterColumnType {
			continue
		}
		if index == len(prepared) {
			break
		}
		slot := original.Index[action.Column.Text]
		attribute := original.Attributes[slot]
		if identity, exists := original.ColumnMeta.Identities[attribute]; exists {
			if stage == nil {
				if scope.Inheritance.Alter != nil {
					stage = scope.Inheritance.Alter.Stage
				} else {
					stage = e.BeginAuthorizedCatalogStage(auth, op.Session)
				}
			}
			if err := alterIdentityTypeSequence(e, scope, stage, original, attribute, identity.Sequence, prepared[index].Usage); err != nil {
				return stage, err
			}
		}
		index++
	}
	return stage, nil
}

// AlterTypeCandidateInput carries the arguments of AlterTypeCandidate.
type AlterTypeCandidateInput struct {
	Stage            *core.CatalogStage
	Original         *catalog.Relation
	Next             *catalog.Relation
	Ref              ids.ObjectRef
	AlterTableAction parser.AlterTableAction
	Prepared         table.AlterTypePreparation
}

// AlterTypeCandidate runs the TYPE candidate under Engine.mu; stage, when
// begun, supplies the staged dependent views.
func AlterTypeCandidate(
	e *core.Engine,
	scope *core.StatementScope,
	op *session.Operation,
	auth core.AuthorizationView,
	in AlterTypeCandidateInput,
) (*catalog.Relation, index.ColumnTransformation, error) {
	e.Mu.Lock()
	defer e.Mu.Unlock()
	return table.AlterTypeCandidate(NewAlterHost(e, op, in.Stage, scope), auth, in.Original, in.Next, in.Ref, in.AlterTableAction, in.Prepared)
}

// AlterRowEvaluation is the statement's evaluation template for ALTER row
// fills, rewrites and scans; read is the catalog local lowering admits against.
func AlterRowEvaluation(scope *core.StatementScope, op *session.Operation, read catalog.Read) exec.Context {
	return exec.Context{
		EvalStatement: exec.EvalStatement{
			Context: scope.ActivateRuntime(op.Context()),
			Host:    core.HostOf(scope),
			Input:   scope.Input,
			Output:  scope.Output,
			Catalog: read,
		},
		EvalFrame: exec.EvalFrame{Scope: 1, Frame: 1},
	}
}
