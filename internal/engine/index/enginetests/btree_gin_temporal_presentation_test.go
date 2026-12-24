package enginetests_test

import (
	"context"
	"errors"
	"slices"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/routine"
	"testing"
)

func TestBtreeGINTemporalPresentation(t *testing.T) {
	for _, populated := range []bool{false, true} {
		name := "empty"
		if populated {
			name = "populated"
		}
		t.Run(name, func(t *testing.T) {
			e, idx, original := temporalEngine(t, populated)
			view := e.CatalogRead()
			before, entries := ginCopyPayload(original.Gin), gistCopyEntries(original)
			enginetest.Run(t, e, "CREATE SCHEMA temporal_private_dest")
			enginetest.Run(t, e, "CREATE ROLE temporal_private_owner")
			enginetest.Run(t, e, "GRANT USAGE,CREATE ON SCHEMA public,temporal_private_dest TO temporal_private_owner")
			view = e.CatalogRead()
			// Use an SQL-callable builtin to retain genuine produced-key transport.
			enginetest.Run(t, e, "CREATE INDEX temporal_produced_i ON temporal_private USING gin((pg_catalog.btint4cmp(id,0)) int4_ops)")
			producedIndex, producedRoot := ginInstalledRoot(t, e, "temporal_produced_i")
			if !producedIndex.SQLIndex.RequiresInsertionOutput() {
				t.Fatal("callable key did not produce output")
			}
			view = e.CatalogRead()
			session := enginetest.StartSession(t, e, nil)
			tx := enginetest.TransactionBegin(t, session)
			enginetest.SessionSQL(t, session, temporalPrivateInsert(6, true))
			writes := session.Transactions.Writes[idx.SQLIndex.Parent]
			if len(writes) != 1 {
				t.Fatal("missing private row")
			}
			output, ok := writes[0].IndexOutputs[producedIndex.Address()]
			if !ok || !output.Member || !index.OutputMatches(output, producedIndex) {
				t.Fatal("missing produced keys")
			}
			enginetest.SessionSQL(t, session, "ALTER EXTENSION btree_gin SET SCHEMA temporal_private_dest")
			e.Mu.Lock()
			privateView := e.PrivateCatalogLocked(session.Transactions.Journal())
			privateIndex := privateView.MustRelation(idx.Address())
			privateRoot := index.EffectiveRoot(e.Storage.IndexRoots, session.Transactions.Journal(), idx.Address())
			privateProduced := privateView.MustRelation(producedIndex.Address())
			privateProducedRoot := index.EffectiveRoot(e.Storage.IndexRoots, session.Transactions.Journal(), producedIndex.Address())
			e.Mu.Unlock()
			networkSharedPresentation(t, original, privateRoot)
			compoundSharedPresentation(t, producedRoot, privateProducedRoot)
			for col := range temporalPrivateCases {
				if privateIndex.SQLIndex.Keys[col].Class != privateRoot.Gin.Columns[col].Binding.Class {
					t.Fatal("private live class capture", col)
				}
			}
			nextWrites := session.Transactions.Writes[idx.SQLIndex.Parent]
			next, ok := nextWrites[0].IndexOutputs[producedIndex.Address()]
			if !ok || next.Index != privateProduced || !next.Member || !slices.Equal(output.Keys, next.Keys) || &output.Keys[0] != &next.Keys[0] || &writes[0].Values[0] != &nextWrites[0].Values[0] {
				t.Fatal("presentation reconstructed private typed outputs")
			}
			if e.Storage.IndexRoots[idx.Address()] != original || e.CatalogRead().State() != view.State() {
				t.Fatal("private presentation escaped")
			}
			enginetest.TransactionEnd(t, session, tx, false)
			if e.Storage.IndexRoots[idx.Address()] != original || e.Storage.IndexRoots[producedIndex.Address()] != producedRoot || e.CatalogRead().State() != view.State() {
				t.Fatal("presentation rollback changed predecessor")
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			_, err := enginetest.Execute(e, ctx, enginetest.Statement(t, "ALTER EXTENSION btree_gin SET SCHEMA temporal_private_dest"), nil)
			if !errors.Is(err, context.Canceled) || e.Storage.IndexRoots[idx.Address()] != original || e.CatalogRead().State() != view.State() {
				t.Fatal("canceled presentation changed owner", err)
			}
			enginetest.Run(t, e, "ALTER EXTENSION btree_gin SET SCHEMA temporal_private_dest")
			_, relocated := ginInstalledRoot(t, e, "temporal_private_i")
			networkSharedPresentation(t, original, relocated)
			for col, tc := range temporalPrivateCases {
				old, current := original.Gin.Columns[col].Binding.Class, relocated.Gin.Columns[col].Binding.Class
				if old.OID() != current.OID() || old.FamilyOID() != current.FamilyOID() || old.Support(2).Routine != current.Support(2).Routine || old.Support(2).RoutineRevision == current.Support(2).RoutineRevision {
					t.Fatal("presentation changed identity or missed revision", tc.typ)
				}
				if _, err := routine.BindClassSupport(e.CatalogRead(), old); err == nil {
					t.Fatal("detached capture accepted")
				}
				for _, q := range []string{
					"ALTER OPERATOR CLASS temporal_private_dest." + tc.typ + "_ops USING gin RENAME TO temporal_current_" + tc.typ,
					"ALTER OPERATOR CLASS temporal_private_dest.temporal_current_" + tc.typ + " USING gin OWNER TO temporal_private_owner",
					"ALTER OPERATOR CLASS temporal_private_dest.temporal_current_" + tc.typ + " USING gin SET SCHEMA public",
					"ALTER OPERATOR CLASS public.temporal_current_" + tc.typ + " USING gin SET SCHEMA temporal_private_dest",
					"ALTER OPERATOR FAMILY temporal_private_dest." + tc.typ + "_ops USING gin OWNER TO temporal_private_owner",
					"ALTER OPERATOR FAMILY temporal_private_dest." + tc.typ + "_ops USING gin RENAME TO temporal_family_" + tc.typ,
					"ALTER OPERATOR FAMILY temporal_private_dest.temporal_family_" + tc.typ + " USING gin SET SCHEMA public",
					"ALTER OPERATOR FAMILY public.temporal_family_" + tc.typ + " USING gin SET SCHEMA temporal_private_dest",
					"ALTER FUNCTION temporal_private_dest.gin_extract_value_" + tc.typ + "(" + tc.typ + ",internal) OWNER TO temporal_private_owner",
				} {
					priorIndex, prior := ginInstalledRoot(t, e, "temporal_private_i")
					saved := ginCopyPayload(prior.Gin)
					enginetest.Run(t, e, q)
					currentIndex, currentRoot := ginInstalledRoot(t, e, "temporal_private_i")
					networkSharedPresentation(t, prior, currentRoot)
					if currentIndex == priorIndex || currentIndex.SQLIndex.Keys[col].Class != currentRoot.Gin.Columns[col].Binding.Class || !scalarSameGin(prior.Gin, saved) {
						t.Fatal("live presentation capture/backing", q)
					}
				}
			}
			// Current extension membership never replaces the original sealed origin.
			for _, object := range []string{
				"OPERATOR CLASS temporal_private_dest.temporal_current_date USING gin",
				"FUNCTION temporal_private_dest.gin_extract_value_date(date,internal)",
			} {
				priorIndex, prior := ginInstalledRoot(t, e, "temporal_private_i")
				priorClass, _ := e.CatalogRead().OperatorClass(ids.OID(priorIndex.SQLIndex.Keys[0].Class.OID()))
				origin := priorClass.Origin
				enginetest.Run(t, e, "ALTER EXTENSION btree_gin DROP "+object)
				detachedIndex, detached := ginInstalledRoot(t, e, "temporal_private_i")
				networkSharedPresentation(t, prior, detached)
				detachedClass, _ := e.CatalogRead().OperatorClass(ids.OID(detachedIndex.SQLIndex.Keys[0].Class.OID()))
				if detachedClass.Origin != origin || detached.Gin.Columns[0].Binding.Class.Support(2).Authority != prior.Gin.Columns[0].Binding.Class.Support(2).Authority {
					t.Fatal("membership changed sealed authority")
				}
				if _, err := routine.BindClassSupport(e.CatalogRead(), detachedIndex.SQLIndex.Keys[0].Class); err != nil {
					t.Fatal("current genuine detached origin rejected", err)
				}
				if _, err := routine.BindClassSupport(e.CatalogRead(), priorIndex.SQLIndex.Keys[0].Class); err == nil {
					t.Fatal("membership laundered detached stale capture")
				}
				enginetest.Run(t, e, temporalPrivateInsert(8, true))
				_, written := ginInstalledRoot(t, e, "temporal_private_i")
				ginAssertOwners(t, written, e.Storage.Relations[idx.SQLIndex.Parent])
				if len(written.Entries) != len(prior.Entries)+1 {
					t.Fatal("detached origin lost indexed DML")
				}
				enginetest.Run(t, e, "DELETE FROM temporal_private WHERE id=8")
				enginetest.Run(t, e, "ALTER EXTENSION btree_gin ADD "+object)
				_, reattached := ginInstalledRoot(t, e, "temporal_private_i")
				if _, err := routine.BindClassSupport(e.CatalogRead(), reattached.Gin.Columns[0].Binding.Class); err != nil {
					t.Fatal(err)
				}
			}
			// A fifth search revision is executable authority, not a presentation change.
			beforeIndex, beforeRoot := ginInstalledRoot(t, e, "temporal_private_i")
			beforeView := e.CatalogRead()
			enginetest.Run(t, e, "ALTER OPERATOR CLASS temporal_private_dest.temporal_current_timestamptz USING gin RENAME TO temporal_final_timestamptz")
			afterIndex, afterRoot := ginInstalledRoot(t, e, "temporal_private_i")
			afterView := e.CatalogRead()
			class := afterIndex.SQLIndex.Keys[4].Class
			member, _ := afterView.FamilyOperator(ids.OID(class.FamilyOID()), 1184, 1184, 5, 's')
			state := catalog.CloneState(afterView.State())
			changed := *member
			changed.ObjectRevision = member.Revision() + 1
			state.SetDescriptor(changed.Address(), &changed)
			badView := afterView.WithState(state)
			metadata, _ := badView.IndexClass(ids.OID(class.OID()))
			fresh, err := routine.BindClassSupport(badView, metadata)
			if err != nil {
				t.Fatal("revision fixture", err)
			}
			candidate, definition := *afterIndex, *afterIndex.SQLIndex
			definition.Keys = slices.Clone(definition.Keys)
			definition.Keys[4].Class = fresh
			candidate.SQLIndex = &definition
			parent := beforeView.MustRelation(idx.SQLIndex.Parent)
			if out, err := index.RebindGinPresentationRoot(beforeView, badView, parent, parent, beforeIndex, &candidate, beforeRoot); err == nil || out != nil || e.Storage.IndexRoots[idx.Address()] != afterRoot {
				t.Fatal("fifth search authority laundered", out, err)
			}
			enginetest.Run(t, e, temporalPrivateInsert(6, true))
			_, written := ginInstalledRoot(t, e, "temporal_private_i")
			ginAssertOwners(t, written, e.Storage.Relations[idx.SQLIndex.Parent])
			if len(written.Entries) != len(original.Entries)+1 {
				t.Fatal("presentation lost indexed writes")
			}
			if !scalarSameGin(original.Gin, before) || !scalarSameEntries(original.Entries, entries) {
				t.Fatal("presentation mutated saved predecessor")
			}
		})
	}
}
