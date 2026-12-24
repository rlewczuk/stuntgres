package tablecmds_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

func alterGenerationPopulate(t *testing.T, e *core.Engine, op *session.Operation) {
	t.Helper()
	insert := &parser.Insert{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: "g"}}}, Targets: []parser.InsertTarget{{Name: "a"}}, Rows: [][]parser.Expr{{alterGenerationLiteral(1)}, {alterGenerationLiteral(2)}}}
	if _, err := e.Execute(op, insert, 0, nil); err != nil {
		t.Fatal(err)
	}
}

func alterGenerationReplacement() parser.AlterTableAction {
	return alterGenerationAction(parser.OperatorExpr{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: "+"}}}, Args: []parser.Expr{parser.ColumnExpr{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: "a"}}}}, alterGenerationLiteral(2)}})
}

func TestAlterGeneratedExpressionPublication(t *testing.T) {
	for _, drop := range []bool{false, true} {
		for _, veto := range []bool{false, true} {
			t.Run(map[bool]string{false: "set", true: "drop"}[drop]+"-"+map[bool]string{false: "commit", true: "cancel"}[veto], func(t *testing.T) {
				e, admin, _, ref := generatedAuthorizationFixture(t)
				alterGenerationPopulate(t, e, admin)
				old := e.Catalog.State.MustRelation(ref.Address)
				store := e.Storage.Relations[ref.Address]
				snapshot := e.Catalog.State
				ends, generation := store.Ends, store.Generation
				rowID, versionID, frontier := e.Storage.RowFrontier(), e.Storage.VersionFrontier(), e.Visibility.CommitSeq()
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				op, cleanup, err := enginetest.Operation(e, ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer cleanup()
				scope, err := e.StartStatement(op)
				if err != nil {
					t.Fatal(err)
				}
				defer scope.Finish(errors.New("unfinished unit"))
				action := alterGenerationReplacement()
				if drop {
					action = parser.AlterTableAction{Action: parser.DropExpression, Column: parser.Identifier{Text: "b"}}
				}
				if _, err := scope.Execute(alterGenerationStatement(action), 0, nil); err != nil {
					t.Fatal(err)
				}
				candidate := scope.StatementCatalog().Descriptors[ref.Address].(*catalog.Relation)
				if candidate == old || candidate.Revision() != old.Revision()+1 || e.Catalog.State != snapshot || e.Storage.Relations[ref.Address] != store {
					t.Fatal("stage published before Finish")
				}
				shape := scope.StatementCatalog().Storage[ref.Address]
				if drop {
					if len(candidate.ColumnMeta.Generations) != 0 || shape.Shape.Replacement != store {
						t.Fatal("DROP rewrote source storage")
					}
				} else {
					if shape.Shape.Replacement == store || candidate.ColumnMeta.Generations[2].OID == old.ColumnMeta.Generations[2].OID {
						t.Fatal("SET lacked detached rewrite/definition")
					}
					for i, r := range shape.Shape.Replacement.Versions {
						n, err := r.Values[1].Integer()
						if err != nil || n != int64(i+3) {
							t.Fatal(n, err)
						}
					}
				}
				if !veto {
					if err := scope.Finish(nil); err != nil {
						t.Fatal(err)
					}
					if drop {
						if e.Catalog.State.Get(ref.Address) != candidate {
							t.Fatal("metadata-only DROP replaced its candidate")
						}
					} else {
						enginetest.RelationLocatorReplacement(t, e.CatalogRead(), candidate)
					}
					if scope.Owner.Journal() != nil || snapshot.Get(ref.Address) != old || old.ColumnMeta.Generations[2].Kind != catalog.GenerationStored {
						t.Fatal("publication changed retained source/failed install")
					}
					for i, row := range store.Versions {
						n, err := row.Values[1].Integer()
						if err != nil || n != int64(i+2) {
							t.Fatal("retained rows changed", n, err)
						}
					}
					for i, row := range e.Storage.Relations[ref.Address].Versions {
						n, err := row.Values[1].Integer()
						offset := 2
						if !drop {
							offset = 3
						}
						if err != nil || n != int64(i+offset) {
							t.Fatal("installed values wrong", n, err)
						}
					}
					lockEmpty(t, e)
					return
				}
				cancel()
				if err := scope.Finish(nil); !errors.Is(err, context.Canceled) {
					t.Fatal("Finish cancellation veto", err)
				}
				if e.Catalog.State != snapshot || e.Catalog.State.Get(ref.Address) != old || e.Storage.Relations[ref.Address] != store || store.Ends != ends || store.Generation != generation || e.Storage.RowFrontier() != rowID || e.Storage.VersionFrontier() != versionID || e.Visibility.CommitSeq() != frontier || scope.Owner.Journal() != nil {
					t.Fatal("Finish veto changed installed roots/counters/owner")
				}
				lockEmpty(t, e)
			})
		}
	}
}

func TestAlterGeneratedExpressionProviderFences(t *testing.T) {
	for _, kind := range []string{"cancel", "reset", "restore", "acl", "principal", "descriptor", "role"} {
		t.Run(kind, func(t *testing.T) {
			e, admin, actor, ref := generatedAuthorizationFixture(t)
			alterGenerationPopulate(t, e, admin)
			old := e.Catalog.State.MustRelation(ref.Address)
			store := e.Storage.Relations[ref.Address]
			retained := e.CatalogRead()
			rowID, versionID, frontier := e.Storage.RowFrontier(), e.Storage.VersionFrontier(), e.Visibility.CommitSeq()
			generation, ends := store.Generation, store.Ends
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			op, cleanup, err := enginetest.Operation(e, ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer cleanup()
			provider := e.Catalog.Providers[ids.RelationClassID]
			defer func() { e.Catalog.Providers[ids.RelationClassID] = provider }()
			calls := 0
			e.Catalog.Providers[ids.RelationClassID] = alterDropProvider{provider, func() {
				calls++
				e.Catalog.Providers[ids.RelationClassID] = provider
				if !e.Mu.TryLock() {
					t.Error("generation callback held Engine.mu")
				} else {
					e.Mu.Unlock()
				}
				if e.Catalog.State.Get(ref.Address) != old || e.Storage.Relations[ref.Address] != store {
					t.Error("candidate leaked before provider validation")
				}
				switch kind {
				case "cancel":
					cancel()
				case "reset":
					if err := engine.Reset(context.Background(), e); err != nil {
						t.Fatal(err)
					}
				case "restore":
					if err := engine.Restore(context.Background(), e, strings.NewReader("")); err != nil {
						t.Fatal(err)
					}
				case "acl":
					if err := setObjectACL(e, context.Background(), ref, authorization.ACLValue{Explicit: true, Entries: []authorization.ACLEntry{{Grantor: admin.RoleState().CurrentUser, Grantee: authorization.ACLGrantee{Role: actor.RoleState().CurrentUser}, Privileges: authorization.SelectPrivilege}}}); err != nil {
						t.Fatal(err)
					}
				case "principal":
					op.Session.Mu.Lock()
					op.Session.Authorization.Revision++
					op.Session.Mu.Unlock()
				case "role":
					if _, err := e.Execute(admin, &parser.CreateRole{Name: parser.Identifier{Text: "generation_changed_role"}}, 0, nil); err != nil {
						t.Fatal(err)
					}
				case "descriptor":
					changed := *old
					changed.ObjectRevision++
					changed.Comment = "external generation provider change"
					stage := e.BeginCatalogStage(e.CatalogRead())
					if err := stage.Replace(&changed); err != nil {
						t.Fatal(err)
					}
					validated, err := e.ValidateCatalogStage(context.Background(), stage)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := publishCatalog(e, validated, core.PublishToken{Epoch: ref.Epoch}); err != nil {
						t.Fatal(err)
					}
				}
			}}
			_, err = e.Execute(op, alterGenerationStatement(alterGenerationReplacement()), 0, nil)
			if err == nil || calls != 1 {
				t.Fatal("provider fence accepted stale generation", kind, calls, err)
			}
			if kind == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if kind == "descriptor" || kind == "acl" {
				var conflict catalog.Conflict
				if !errors.As(err, &conflict) {
					t.Fatal("provider conflict changed error boundary", err)
				}
			}
			if kind == "reset" || kind == "restore" {
				if !errors.Is(err, ids.ErrCatalogReplaced) {
					t.Fatal(err)
				}
			} else {
				if e.Storage.Relations[ref.Address] != store || store.Generation != generation || store.Ends != ends || e.Storage.RowFrontier() != rowID || e.Storage.VersionFrontier() != versionID {
					t.Fatal("provider veto changed storage/counters", err)
				}
				current := e.Catalog.State.MustRelation(ref.Address)
				if !reflect.DeepEqual(current.ColumnMeta.Generations, old.ColumnMeta.Generations) || current.ColumnMeta.Generations[2].OID != old.ColumnMeta.Generations[2].OID {
					t.Fatal("failed generation replaced old recipe")
				}
				if kind == "cancel" && e.Visibility.CommitSeq() != frontier {
					t.Fatal("canceled generation advanced commit frontier")
				}
			}
			if retained.Get(ref.Address) != old || len(old.ColumnMeta.Generations) != 1 || len(store.Versions) != 2 {
				t.Fatal("retained snapshot changed")
			}
			lockEmpty(t, e)
		})
	}
}

func TestAlterGeneratedExpressionDeniedEvaluation(t *testing.T) {
	e, admin, actor, ref := generatedAuthorizationFixture(t)
	generatedAuthorizationGrant(t, e, admin, actor, ref, 0, authorization.SelectPrivilege|authorization.InsertPrivilege|authorization.UpdatePrivilege|authorization.DeletePrivilege|authorization.ReferencesPrivilege|authorization.TriggerPrivilege)
	before := e.Catalog.State.Get(ref.Address)
	// Cooking this constant division would fail22012 if denied admission evaluated it.
	expr := parser.OperatorExpr{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: "/"}}}, Args: []parser.Expr{alterGenerationLiteral(1), alterGenerationLiteral(0)}}
	_, err := e.Execute(actor, alterGenerationStatement(alterGenerationAction(expr)), 0, nil)
	var diagnostic *sqlstate.Error
	if !errors.As(err, &diagnostic) || diagnostic.Code != "42501" || diagnostic.Message != "must be owner of table g" || e.Catalog.State.Get(ref.Address) != before {
		t.Fatal("denied generation cooked/published", err)
	}
	lockEmpty(t, e)
}

func TestAlterGeneratedExpressionRevisionExhaustion(t *testing.T) {
	e, admin, _, ref := generatedAuthorizationFixture(t)
	old := e.Catalog.State.MustRelation(ref.Address)
	limit := *old
	limit.ObjectRevision = ids.DefinitionRevision(^uint64(0))
	stage := e.BeginCatalogStage(e.CatalogRead())
	if err := stage.Replace(&limit); err != nil {
		t.Fatal(err)
	}
	validated, err := e.ValidateCatalogStage(context.Background(), stage)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := publishCatalog(e, validated, core.PublishToken{Epoch: ref.Epoch}); err != nil {
		t.Fatal(err)
	}
	catalog, store, oid := e.Catalog.State, e.Storage.Relations[ref.Address], e.Catalog.NextOID()
	_, err = e.Execute(admin, alterGenerationStatement(alterGenerationReplacement()), 0, nil)
	if err == nil || err.Error() != "stuntgres: definition revision exhausted" || e.Catalog.State != catalog || e.Storage.Relations[ref.Address] != store || e.Catalog.NextOID() != oid {
		t.Fatal("revision overflow changed state", err)
	}
	lockEmpty(t, e)
}

// setObjectACL publishes acl on ref directly, outside GRANT and REVOKE,
// with the validation, revision and publication steps of a grant.
func setObjectACL(e *core.Engine, ctx context.Context, ref ids.ObjectRef, acl authorization.ACLValue) error {
	e.Mu.Lock()
	defer e.Mu.Unlock()
	if ref.Domain() != e.Catalog.Domain || ref.Epoch != e.Catalog.State.Epoch() {
		return fmt.Errorf("stuntgres: foreign or stale ACL object")
	}
	addr := ref.Address
	addr.SubID = 0
	d, ok := e.Catalog.State.Find(addr)
	if !ok {
		return fmt.Errorf("stuntgres: missing ACL object")
	}
	if !acl.Explicit && len(acl.Entries) != 0 {
		return fmt.Errorf("stuntgres: entries in absent ACL")
	}
	acl.Entries = append([]authorization.ACLEntry(nil), acl.Entries...)
	next, err := withObjectACL(d, ref.Address.SubID, acl)
	if err != nil {
		return err
	}
	if err := access.ValidateACL(e.RoleStore.PublishedRead(&e.Catalog.Owner, e.Catalog.Current()), next); err != nil {
		return err
	}
	if e.RoleStore.Published.Revision == ^uint64(0) {
		return fmt.Errorf("stuntgres: authorization revision exhausted")
	}
	state := catalog.CloneState(e.Catalog.State)
	if parameter, ok := next.(*catalog.Parameter); ok {
		catalog.InstallParameterGrant(state, parameter)
	} else {
		state.SetDescriptor(addr, next)
	}
	roles := e.RoleStore.Published.Advance()
	sharedRoots := e.Catalog.ProjectSharedLocked(state, e.Cluster.Catalogs)
	if err := ctx.Err(); err != nil {
		return err
	}
	if n, ok := next.(*catalog.Relation); ok && n.RelationKind == catalog.SequenceRelation && ref.Address.SubID == 0 {
		stamp, err := e.Catalog.RevisionLocked()
		if err != nil {
			return err
		}
		n.SequencePlanStamp = stamp
	}
	if _, ok := next.(*catalog.Namespace); ok {
		if err := state.AdvanceNamespaceGeneration(); err != nil {
			return err
		}
	}
	e.Catalog.PublishLocked(state)
	sharedRoots.InstallLocked()
	e.RoleStore.PublishLocked(roles)
	return nil
}

// withObjectACL backs the SetObjectACL fixture. It returns a copy of d whose
// ACL is acl: the object's own ACL when subID is 0, otherwise the ACL of
// column subID of a relation (an absent acl removes it; the column map is
// copied, never written). acl is stored as given, so the caller owns its
// entries. Types reset their synthetic default.
func withObjectACL(d catalog.Descriptor, subID int32, acl authorization.ACLValue) (catalog.Descriptor, error) {
	switch d := d.(type) {
	case *catalog.Database:
		if subID != 0 {
			return nil, fmt.Errorf("stuntgres: database subobject")
		}
		n := *d
		n.ACL = acl
		return &n, nil
	case *catalog.Namespace:
		if subID != 0 {
			return nil, fmt.Errorf("stuntgres: namespace subobject")
		}
		n := *d
		n.ACL = acl
		return &n, nil
	case *catalog.Type:
		if subID != 0 || d.SQLType.IsArray() {
			return nil, fmt.Errorf("stuntgres: invalid type ACL target")
		}
		n := *d
		n.ACL = acl
		n.ACLSyntheticDefault = false
		return &n, nil
	case *catalog.Procedure:
		if subID != 0 {
			return nil, fmt.Errorf("stuntgres: procedure subobject")
		}
		n := *d
		n.ACL = acl
		return &n, nil
	case *catalog.Language:
		if subID != 0 {
			return nil, fmt.Errorf("stuntgres: language subobject")
		}
		n := *d
		n.ACL = acl
		return &n, nil
	case *catalog.Parameter:
		if subID != 0 {
			return nil, fmt.Errorf("stuntgres: parameter subobject")
		}
		n := *d
		n.ACL = acl
		return &n, nil
	case *catalog.Tablespace:
		if subID != 0 {
			return nil, fmt.Errorf("stuntgres: tablespace subobject")
		}
		n := *d
		n.ACL = acl
		return &n, nil
	case *catalog.LargeObject:
		if subID != 0 {
			return nil, fmt.Errorf("stuntgres: large object subobject")
		}
		n := *d
		n.ACL = acl
		return &n, nil
	case *catalog.Relation:
		if subID < 0 || subID > 0 && !d.HasAttribute(subID) {
			return nil, fmt.Errorf("stuntgres: invalid ACL column")
		}
		n := *d
		if subID == 0 {
			n.Security.ACL = acl
		} else {
			n.Security.ColumnACL = make(map[int32]authorization.ACLValue, len(d.Security.ColumnACL)+1)
			for k, v := range d.Security.ColumnACL {
				n.Security.ColumnACL[k] = v
			}
			if acl.Explicit {
				n.Security.ColumnACL[subID] = acl
			} else {
				delete(n.Security.ColumnACL, subID)
			}
		}
		return &n, nil
	default:
		return nil, fmt.Errorf("stuntgres: unsupported ACL object")
	}
}
