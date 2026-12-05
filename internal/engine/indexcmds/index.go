package indexcmds

import (
	"errors"
	"fmt"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/tablecmds"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// ExecuteCreateIndex runs CREATE INDEX in the statement scope: it prepares and
// publishes the index in one catalog stage, retrying a generated name after a
// publication conflict, then runs the CONCURRENTLY phases.
// It takes Engine.Mu itself and releases it around lock waits.
func ExecuteCreateIndex(scope *core.StatementScope, s *parser.CreateIndex, count int) (core.Result, error) {
	e := scope.Engine()
	if count != 0 {
		return core.Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	concurrent := s.Concurrent.Character != 0
	if core.OperationReplayOrZero(scope.Op).Ambient.TableDestination && concurrent {
		return core.Result{}, fmt.Errorf("stuntgres: restore cannot execute concurrent index phases")
	}
	scope.Owner.Mu.Lock()
	var explicit bool
	if concurrent {
		explicit = scope.InOutsideBlockUtilityBlock()
	} else {
		explicit = scope.Owner.InBlock()
	}
	scope.Owner.Mu.Unlock()
	var nameScratch [8]ids.NameKey
	for {
		var reservedNames []ids.NameKey
		if s.Name.Text == "" && !concurrent {
			e.Mu.Lock()
			namespace := scope.LockedRef
			namespace.Address = scope.LockedDescriptor.(*catalog.Relation).Namespace()
			e.Mu.Unlock()
			var err error
			reservedNames, err = e.Locks.AppendRelationNameClaims(nameScratch[:0], scope.LockTicket, namespace)
			if err != nil {
				return core.Result{}, err
			}
		}
		e.Mu.Lock()
		fail := func(err error) (core.Result, error) { e.Mu.Unlock(); return core.Result{}, err }
		if err := scope.RefreshRelationGrantsLocked(e); err != nil {
			return fail(err)
		}
		auth, err := e.StatementAuthorizationLocked(scope.Op, s)
		if err != nil {
			return fail(err)
		}
		if err = scope.CaptureIdentityLocked(auth); err != nil {
			return fail(err)
		}
		parent, ok := auth.Catalog.Relation(scope.LockedRef.Address)
		if !ok {
			return fail(ids.ErrCatalogReplaced)
		}
		base := auth.Catalog
		stage := e.BeginCatalogStage(base)
		stage.AuthorizeLocked(auth, scope.Op.Session)
		stage.Indexes().Output = scope.Output
		failStage := func(err error) (core.Result, error) {
			e.Mu.Unlock()
			e.DiscardCatalogStage(stage)
			return core.Result{}, err
		}
		h := tablecmds.NewTableHost(e, scope.Op, stage)
		created, err := index.PrepareCreate(h, auth, parent, s, scope.Input, reservedNames)
		if err != nil {
			return failStage(err)
		}
		key, ns, name := created.Key, created.Namespace, created.Key.Name
		if created.Skip {
			e.Mu.Unlock()
			e.DiscardCatalogStage(stage)
			return skipCreateIndex(scope, name, concurrent)
		}
		d := created.Relation
		if !core.OperationReplayOrZero(scope.Op).Run.StagingEffects && !core.OperationReplayOrZero(scope.Op).Ambient.TableDestination {
			stage.Indexes().Progress = scope.BeginCreateIndexProgressLocked(parent.Address(), d.Address())
		}
		if concurrent {
			scope.IndexProgressCommand("CREATE INDEX CONCURRENTLY", 0)
			if err := e.VisibilityWriteLocked(scope.TxRef); err != nil {
				return failStage(err)
			}
		}
		err = index.StageCreate(h, auth, parent, d, s.Only)
		if err == nil && parent.Partition != nil {
			stage.Indexes().Progress.PartitionTree(h.StageRead(), h.StageBase(), d.Address())
		}
		e.Mu.Unlock()
		if err != nil {
			e.DiscardCatalogStage(stage)
			return core.Result{}, index.DefaultClassDiagnostic(h, auth, err)
		}
		prepared, err := e.ValidateCatalogStage(scope.Op.Context(), stage)
		if err != nil {
			e.DiscardCatalogStage(stage)
			return core.Result{}, err
		}
		token := core.PublishToken{Epoch: base.Epoch()}
		if concurrent {
			err = e.PublishConcurrentIndexPhase(scope, prepared, token)
		} else {
			_, err = e.PublishCatalogOperation(scope.Op, scope, prepared, token)
		}
		e.DiscardCatalogStage(stage)
		_, conflict := err.(catalog.Conflict)
		if err != nil && !conflict && (s.Name.Text == "" || s.IfNotExists) {
			// Explicit named creation preserves the post-capture catalog race.
			// Existing autocommit/generated recovery remains feature-owned.
			var diagnostic *sqlstate.Error
			conflict = errors.As(err, &diagnostic) && diagnostic.Code == "23505" &&
				diagnostic.Schema == "pg_catalog" && diagnostic.Table == "pg_class" &&
				diagnostic.Constraint == "pg_class_relname_nsp_index"
			if conflict && explicit && s.Name.Text != "" {
				return core.Result{}, err
			}
		}
		if conflict {
			if contextErr := scope.Op.Context().Err(); contextErr != nil {
				return core.Result{}, contextErr
			}
			if s.Name.Text == "" {
				continue
			}
			if s.IfNotExists {
				e.Mu.Lock()
				currentAuth, authErr := e.StatementAuthorizationLocked(scope.Op, s)
				current := e.PrivateCatalogLocked(scope.PendingCatalog())
				_, exists := current.LookupName(key)
				same := current.Epoch() == base.Epoch() && current.Get(parent.Address()) != nil
				if authErr == nil && same {
					authErr = currentAuth.Check(access.Requirement{Object: scope.LockedRef, OwnerOnly: true})
				}
				if authErr == nil && same {
					authErr = currentAuth.CheckCreate(ns)
				}
				e.Mu.Unlock()
				if authErr != nil {
					return core.Result{}, authErr
				}
				if same && exists {
					return skipCreateIndex(scope, name, concurrent)
				}
			}
			return core.Result{}, sqlstate.New("42P07", fmt.Sprintf(`relation "%s" already exists`, name))
		}
		if err == nil && concurrent {
			scope.RetireConcurrentIndexSiblingPortals()
			scope.IndexProgressCommand("CREATE INDEX CONCURRENTLY", d.Address().ObjectID)
			e.Mu.Lock()
			e.Visibility.ResetPhaseLocked(scope.TxRef)
			e.Mu.Unlock()
			return executeConcurrentIndex(scope, s, d)
		}
		if err == nil {
			scope.CompleteUtility()
		}
		return core.Result{}, err
	}
}

func skipCreateIndex(scope *core.StatementScope, name string, concurrent bool) (core.Result, error) {
	scope.Op.ExistingRelationNotice(name)
	if concurrent {
		scope.CompleteSkippedConcurrentIndex()
	} else {
		scope.CompleteUtility()
	}
	return core.Result{}, nil
}
