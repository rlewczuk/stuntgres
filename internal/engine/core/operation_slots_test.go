package core_test

import (
	"context"
	"maps"
	"reflect"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/parser"
)

func TestOperationAnalysisSlotHoldsItsHost(t *testing.T) {
	e := engine.New()
	op, cleanup, err := enginetest.Operation(e, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	h, _ := op.Analysis.(*core.BindingHost)
	if h == nil || h.Op != op || h.Engine != e || e.AnalysisHost(op) != h {
		t.Fatalf("analysis slot %#v is not the operation's own host", op.Analysis)
	}
	if literal := (&session.Operation{}); literal.Analysis != nil {
		t.Fatal("an operation literal has an analysis slot")
	}
}

func TestOperationReplaySlot(t *testing.T) {
	op := &session.Operation{}
	allocs := testing.AllocsPerRun(10, func() {
		if core.OperationReplayOrZero(op).Ambient.TableDestination {
			t.Fatal("missing replay state does not read as zero")
		}
	})
	if allocs != 0 || op.ReplaySlot != nil {
		t.Fatalf("reading missing replay state allocated (%v allocs, slot %v)", allocs, op.ReplaySlot)
	}
	r := core.OperationReplay(op)
	r.Ambient.TableDestination = true
	if core.OperationReplay(op) != r || !core.OperationReplayOrZero(op).Ambient.TableDestination {
		t.Fatal("operationReplay did not keep one replay state")
	}
}

func TestOperationPartitionIndexReplayAuthority(t *testing.T) {
	coreParallel(t)
	for _, sql := range []string{
		"CREATE INDEX replay_new ON ONLY public.replay_parent USING hash(v)",
		"CREATE INDEX replay_new ON ONLY public.replay_parent USING btree(v)",
		"ALTER INDEX public.replay_index ATTACH PARTITION public.replay_child_v_idx",
	} {
		t.Run(sql, func(t *testing.T) {
			target := engine.New()
			stage, err := target.RestoreStage()
			if err != nil {
				t.Fatal(err)
			}
			for _, ddl := range []string{
				"CREATE ROLE replay_user LOGIN",
				"CREATE TABLE replay_parent(v int) PARTITION BY RANGE(v)",
				"CREATE TABLE replay_child PARTITION OF replay_parent FOR VALUES FROM (0) TO (10)",
				"CREATE INDEX replay_index ON replay_parent(v)",
				"CREATE UNIQUE INDEX replay_unique ON replay_parent(v)",
				"ALTER TABLE ONLY replay_parent ADD CONSTRAINT replay_exclusion EXCLUDE USING btree(v WITH =)",
				"CREATE INDEX replay_brin ON replay_child USING brin(v)",
				"CREATE TABLE replay_other(v int) PARTITION BY RANGE(v)",
				"CREATE INDEX replay_other_index ON replay_other(v)",
				"INSERT INTO replay_child VALUES (1)",
			} {
				enginetest.Run(t, stage, ddl)
			}
			raw := enginetest.Statement(t, sql)
			op, cleanup := enginetest.RestoreOperation(t, stage, "postgres")
			defer cleanup()
			arm := func(candidate *session.Operation, statement parser.Statement) {
				r := core.OperationReplay(candidate)
				r.Run.StagingEffects = true
				_, r.Ambient.TableDestination = statement.(*parser.CreateIndex)
				r.Execution.PartitionIndex = statement
			}
			authorize := func(candidate *session.Operation) core.AuthorizationView {
				t.Helper()
				stage.Mu.Lock()
				view, err := stage.StatementAuthorizationLocked(candidate, raw)
				stage.Mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
				return view
			}
			arm(op, raw)
			auth := authorize(op)
			resolve := func(statement parser.Statement) *catalog.Relation {
				t.Helper()
				var name parser.ObjectName
				switch s := statement.(type) {
				case *parser.CreateIndex:
					name = s.Table
				case *parser.AlterIndex:
					name = s.Name
				}
				stage.Mu.Lock()
				ref, err := stage.ResolveRelationReference(auth, name, true)
				stage.Mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
				return auth.Catalog.MustRelation(ref.Address)
			}
			d := resolve(raw)
			state, roots, stores := stage.Catalog.State, maps.Clone(stage.Storage.IndexRoots), maps.Clone(stage.Storage.Relations)
			backings := make(map[*storage.IndexRoot]storage.IndexRoot)
			for _, root := range roots {
				copy := *root
				copy.Entries = slices.Clone(root.Entries)
				for i := range copy.Entries {
					copy.Entries[i].Keys = slices.Clone(copy.Entries[i].Keys)
				}
				copy.Membership = maps.Clone(root.Membership)
				copy.RowEntries = maps.Clone(root.RowEntries)
				copy.MembershipVersions = maps.Clone(root.MembershipVersions)
				copy.RowEntryVersions = maps.Clone(root.RowEntryVersions)
				backings[root] = copy
			}
			before := make(map[*catalog.Relation]catalog.Relation)
			for _, relation := range auth.Catalog.Relations() {
				copy := *relation
				if relation.Membership != nil {
					membership := *relation.Membership
					copy.Membership = &membership
				}
				if relation.SQLIndex != nil {
					index := *relation.SQLIndex
					index.Keys = slices.Clone(index.Keys)
					index.Include = slices.Clone(index.Include)
					copy.SQLIndex = &index
				}
				if relation.Partition != nil {
					partition := *relation.Partition
					partition.Children = append(partition.Children[:0:0], partition.Children...)
					copy.Partition = &partition
				}
				before[relation] = copy
			}
			check := func(label string, candidate *session.Operation, view core.AuthorizationView, statement parser.Statement, relation *catalog.Relation, want bool) {
				t.Helper()
				stage.Mu.Lock()
				got := core.PartitionIndexReplayAllowed(candidate, view, statement, relation)
				stage.Mu.Unlock()
				if got != want {
					t.Errorf("%s: admission %v, want %v", label, got, want)
				}
				if stage.Catalog.State != state || !maps.Equal(stage.Storage.IndexRoots, roots) || !maps.Equal(stage.Storage.Relations, stores) {
					t.Fatalf("%s mutated catalog/backing ownership", label)
				}
				for current, saved := range before {
					if !reflect.DeepEqual(*current, saved) {
						t.Fatalf("%s mutated descriptor or edge %s", label, current.Name())
					}
				}
				for root, saved := range backings {
					if !reflect.DeepEqual(*root, saved) {
						t.Fatalf("%s mutated physical index backing", label)
					}
				}
			}
			healthy := func() { check("prior authority", op, auth, raw, d, true) }
			healthy()
			copied := session.Operation{Self: op.Self, Session: op.Session, Ctx: op.Ctx, Lease: op.Lease, ReplaySlot: op.ReplaySlot}
			check("copied", &copied, auth, raw, d, false)
			copied.Self = &copied
			check("self-restamped", &copied, auth, raw, d, false)
			public, endPublic, err := enginetest.Operation(stage, context.Background())
			if err != nil {
				t.Fatal(err)
			}
			arm(public, raw)
			check("same imported stage public forgery", public, authorize(public), raw, d, false)
			endPublic()
			otherStage, err := target.RestoreStage()
			if err != nil {
				t.Fatal(err)
			}
			for _, owner := range []*core.Engine{stage, otherStage} {
				other, endOther := enginetest.RestoreOperation(t, owner, "postgres")
				arm(other, raw)
				check("other private session/stage/domain", other, auth, raw, d, false)
				if owner != stage {
					foreign, err := core.OperationAuthorization(other)
					if err != nil {
						t.Fatal(err)
					}
					foreign.View, foreign.Session = auth.View, auth.Session
					check("foreign engine authority inputs", op, foreign, raw, d, false)
				}
				endOther()
			}
			for _, e := range []*core.Engine{target, engine.New()} {
				ordinary, end, err := enginetest.Operation(e, context.Background())
				if err != nil {
					t.Fatal(err)
				}
				arm(ordinary, raw)
				check("ordinary engine forgery", ordinary, auth, raw, d, false)
				end()
			}
			restricted, endRestricted := enginetest.RestoreOperation(t, stage, "replay_user")
			restrictedAuth := authorize(restricted)
			arm(restricted, raw)
			check("non-superuser", restricted, restrictedAuth, raw, d, false)
			restrictedPrincipal := restrictedAuth.State.Authenticated
			endRestricted()
			for _, change := range []func(*core.AuthorizationView){
				func(v *core.AuthorizationView) { v.CatalogOwner = &target.Catalog.Owner },
				func(v *core.AuthorizationView) { v.Catalog = target.CatalogRead() },
				func(v *core.AuthorizationView) { v.Catalog = catalog.NewRead(&target.Catalog.Owner, v.Catalog.State()) },
				func(v *core.AuthorizationView) { v.Session = public.Session },
				func(v *core.AuthorizationView) { v.RoleRecord = target.RoleStore.Published },
				func(v *core.AuthorizationView) { v.Roles = target.Roles() },
				func(v *core.AuthorizationView) { v.State.Authenticated = restrictedPrincipal },
				func(v *core.AuthorizationView) { v.State.CurrentUser = restrictedPrincipal },
				func(v *core.AuthorizationView) { v.SessionRoleState.CurrentUser = restrictedPrincipal },
				func(v *core.AuthorizationView) { v.PairedCatalog = target.CatalogRead() },
				func(v *core.AuthorizationView) { v.Revision++ },
				func(v *core.AuthorizationView) { v.Catalog = v.Catalog.WithState(catalog.CloneState(v.Catalog.State())) },
				func(v *core.AuthorizationView) {
					clone := catalog.CloneState(v.Catalog.State())
					clone.SetEpoch(clone.Epoch() + 1)
					v.Catalog = v.Catalog.WithState(clone)
				},
			} {
				bad := auth
				change(&bad)
				check("foreign/stale authorization", op, bad, raw, d, false)
				healthy()
			}
			stale := *d
			check("noncurrent descriptor", op, auth, raw, &stale, false)
			wrongSQL := "CREATE INDEX wrong ON ONLY public.replay_other(v)"
			if _, attach := raw.(*parser.AlterIndex); attach {
				wrongSQL = "ALTER INDEX public.replay_other_index ATTACH PARTITION public.replay_child_v_idx"
			}
			check("wrong current target", op, auth, raw, resolve(enginetest.Statement(t, wrongSQL)), false)
			check("copied AST", op, auth, enginetest.Statement(t, sql), d, false)
			nested := enginetest.Statement(t, "CREATE INDEX nested ON ONLY public.replay_parent(v)")
			check("nested statement", op, auth, nested, d, false)
			enginetest.RoleError(t, stage, op, "CREATE INDEX nested ON ONLY public.replay_parent(v)", "0A000", "partitioned indexes are unsupported", "")
			healthy()
			for _, malformed := range []parser.Statement{nil, &parser.CreateIndex{}, &parser.AlterIndex{}} {
				arm(op, malformed)
				check("malformed/replaced capture", op, auth, malformed, d, false)
				check("previous capture revoked", op, auth, raw, d, false)
			}
			for _, invalidSQL := range []string{
				"CREATE INDEX bad ON public.replay_parent(v)",
				"CREATE INDEX bad ON ONLY public.replay_parent USING gist(v)",
				"CREATE UNIQUE INDEX bad ON ONLY public.replay_parent(v)",
				"CREATE INDEX IF NOT EXISTS bad ON ONLY public.replay_parent(v)",
				"CREATE INDEX CONCURRENTLY bad ON public.replay_parent(v)",
				"ALTER INDEX public.replay_unique ATTACH PARTITION public.replay_child_v_idx",
				"ALTER INDEX public.replay_exclusion ATTACH PARTITION public.replay_child_v_idx",
				"ALTER INDEX public.replay_brin ATTACH PARTITION public.replay_child_v_idx",
				"ALTER INDEX IF EXISTS public.replay_index ATTACH PARTITION public.replay_child_v_idx",
				"ALTER INDEX public.replay_index RENAME TO renamed",
			} {
				invalid := enginetest.Statement(t, invalidSQL)
				arm(op, invalid)
				check("unsupported form", op, auth, invalid, resolve(invalid), false)
			}
			arm(op, raw)
			core.OperationReplay(op).Run.StagingEffects = false
			check("flags absent", op, auth, raw, d, false)
			arm(op, raw)
			core.OperationReplay(op).Ambient.TableDestination = false
			_, create := raw.(*parser.CreateIndex)
			check("creation ambient required only for CREATE", op, auth, raw, d, !create)
			arm(op, raw)
			healthy()
			for _, terminal := range []string{"released", "cancelled"} {
				ended, end := enginetest.RestoreOperation(t, stage, "postgres")
				arm(ended, raw)
				view := authorize(ended)
				check("terminal baseline", ended, view, raw, d, true)
				if terminal == "released" {
					ended.Done()
				} else {
					ended.Cancel(context.Canceled)
				}
				check(terminal, ended, view, raw, d, false)
				end()
				healthy()
			}
		})
	}
}
