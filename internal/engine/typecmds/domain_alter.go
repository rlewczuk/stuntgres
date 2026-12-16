package typecmds

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/parser"
)

// alterDomainStage is what ALTER DOMAIN's unlocked validation body needs from
// its staging window.
type alterDomainStage struct {
	auth           core.AuthorizationView
	stage          *core.CatalogStage
	edit           typedef.DomainEdit
	diagnosticPath []ids.ObjectAddress
}

// stageAlterDomainLocked reauthorizes the domain, begins the catalog stage and
// stages the requested edit. Engine.Mu is held on entry and on return.
func stageAlterDomainLocked(scope *core.StatementScope, raw *parser.AlterDomain, ref ids.ObjectRef, original *catalog.Type) (alterDomainStage, error) {
	e := scope.Engine()
	op := scope.Op
	var out alterDomainStage
	auth, err := e.AuthorizationLocked(op)
	var old *catalog.Type
	var current ids.ObjectRef
	if err == nil {
		old, current, err = typedef.ResolveAlterDomainLocked(core.DDLHost{E: e, Op: op}, auth, raw.Name)
	}
	if err == nil && (ref != current || old != original) {
		err = ids.ErrCatalogReplaced
	}
	if err != nil {
		return out, err
	}
	stage := e.BeginCatalogStage(auth.Catalog)
	stage.DomainAlterState().Ctx = op.Context()
	stage.AuthorizeLocked(auth, op.Session)
	scope.RoutineAuth = auth
	scope.Domains.InputCatalog = auth.Catalog
	stage.DomainBases = append(stage.DomainBases, old)
	edit, err := typedef.StageAlterDomainLocked(NewTypeHost(e, op, stage), auth, old, raw, scope.Input, scope.Output)
	out = alterDomainStage{auth: auth, stage: stage, edit: edit}
	if err == nil && edit.Skipped {
		if raw.Action == parser.DomainDropCheck && raw.IfExists {
			scope.RecordDDLCommand("ALTER DOMAIN", ref.Address)
		}
		return out, nil
	}
	if err == nil && edit.Validation != typedef.DomainValidateNone {
		out.diagnosticPath, err = core.ReferencePath(auth)
	}
	return out, err
}

// ExecuteAlterDomain runs ALTER DOMAIN other than RENAME and SET SCHEMA, which
// dispatch through the schema statements.
func ExecuteAlterDomain(scope *core.StatementScope, raw *parser.AlterDomain, count int) (outcome core.Result, err error) {
	defer scope.CompleteUtilityOnSuccess(&err)
	e := scope.Engine()
	if count != 0 {
		return core.Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	op := scope.Op
	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(op)
	var original *catalog.Type
	var ref ids.ObjectRef
	if err == nil {
		original, ref, err = typedef.ResolveAlterDomainLocked(core.DDLHost{E: e, Op: op}, auth, raw.Name)
	}
	e.Mu.Unlock()
	if err != nil {
		return core.Result{}, err
	}
	if err = scope.AcquireSequence(ref, lock.TypeExclusive, true); err != nil {
		return core.Result{}, err
	}
	e.Mu.Lock()
	result, err := stageAlterDomainLocked(scope, raw, ref, original)
	e.Mu.Unlock()
	if result.stage == nil {
		return core.Result{}, err
	}
	if err == nil && result.edit.Skipped {
		e.DiscardCatalogStage(result.stage)
		return core.Result{}, nil
	}
	defer e.DiscardCatalogStage(result.stage)
	if err != nil {
		return core.Result{}, err
	}
	stage := result.stage
	auth = result.auth
	next, selected, validation := result.edit.Next, result.edit.Selected, result.edit.Validation
	validating := validation != typedef.DomainValidateNone
	diagnosticPath := result.diagnosticPath
	if validating {
		chosen := next
		if validation == typedef.DomainValidateValues {
			chosen.DomainChecks = []catalog.DomainCheckConstraint{next.DomainChecks[selected]}
			scope.RoutineDependencies = chosen.DomainChecks[0].Dependencies
		}
		evaluation := exec.Context{
			EvalStatement: exec.EvalStatement{
				Context: scope.ActivateRuntime(op.Context()),
				Host:    core.HostOf(scope),
				Catalog: auth.Catalog,
				Input:   scope.Input,
				Output:  scope.Output,
			},
			EvalFrame: exec.EvalFrame{Scope: 1, Frame: 1},
		}
		if validation == typedef.DomainValidateValues {
			evaluation.Input.TypeDiagnosticName, err = core.CaptureTypeDiagnosticName(auth)
			if err != nil {
				return core.Result{}, err
			}
			if err := core.PrepareOwnDomainChecks(&evaluation, &chosen); err != nil {
				return core.Result{}, err
			}
		}
		fence, discoveryErr := typedef.DomainUsesAt(auth.Catalog, ref.Address, diagnosticPath)
		if fence != nil {
			for _, relation := range fence.Reads {
				if err := scope.AcquireSequence(e.Catalog.Domain.Ref(ref.Epoch, relation.Address()), lock.AccessShare, true); err != nil {
					return core.Result{}, err
				}
			}
		}
		if discoveryErr != nil {
			if fence != nil {
				e.Mu.Lock()
				current := e.StageCatalogBaseLocked(stage)
				stable := current.Epoch() == ref.Epoch
				for address, descriptor := range fence.Objects {
					stable = stable && current.Get(address) == descriptor
				}
				e.Mu.Unlock()
				if !stable {
					return core.Result{}, catalog.Conflict{}
				}
			}
			return core.Result{}, discoveryErr
		}
		for _, use := range fence.Uses {
			if err := scope.AcquireSequence(e.Catalog.Domain.Ref(ref.Epoch, use.Relation.Address()), lock.Share, true); err != nil {
				return core.Result{}, err
			}
		}
		e.Mu.Lock()
		view := e.Catalog.Read(e.StageCatalogBaseLocked(stage))
		currentUses, graphErr := typedef.DomainUsesAt(view, ref.Address, diagnosticPath)
		if graphErr == nil && !typedef.DomainGraphEqual(fence, currentUses) {
			graphErr = catalog.Conflict{}
		}
		frontier := e.Visibility.CommitSeq()
		if graphErr == nil {
			for i := range fence.Uses {
				use := &fence.Uses[i]
				use.Storage = e.StageStorageLocked(stage, use.Relation.Address())
				if use.Storage == nil {
					graphErr = catalog.Conflict{}
					break
				}
				use.Versions = use.Storage.Versions[:len(use.Storage.Versions):len(use.Storage.Versions)]
				use.Ends, use.Generation = use.Storage.Ends, use.Storage.Generation
				use.Headers = use.Storage.Headers
			}
		}
		e.Mu.Unlock()
		if graphErr != nil {
			return core.Result{}, graphErr
		}
		stage.DomainAlterState().Validation = fence
		for _, use := range fence.Uses {
			writes, deletes := scope.ColumnProjectionRoots(use.Relation.Address())
			if err := table.ValidateSelectedDomainRows(&evaluation, auth.Catalog, &chosen, use, frontier, writes, deletes, validation); err != nil {
				return core.Result{}, err
			}
		}
	}
	scope.ReleaseReplacementRead()
	prepared, err := e.ValidateCatalogStage(op.Context(), stage)
	if err != nil {
		return core.Result{}, err
	}
	stage.RecordDDLCommand("ALTER DOMAIN", ref.Address)
	_, err = e.PublishCatalogOperation(op, scope, prepared, core.PublishToken{Epoch: ref.Epoch})
	return core.Result{}, err
}
