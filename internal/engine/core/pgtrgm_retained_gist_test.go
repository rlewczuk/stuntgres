package core_test

import (
	"errors"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
)

func TestPgTrgmRetainedGiSTReplacement(t *testing.T) {
	coreParallel(t)
	const shifted = "CREATE SCHEMA replay_padding; CREATE EXTENSION pg_trgm; CREATE TABLE imported(n integer);"
	for _, mode := range []string{"reset", "restore_shifted_installation", "same_authority"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			e := engine.New()
			s := enginetest.StartSession(t, e, nil)
			enginetest.SessionSQL(t, s, "CREATE EXTENSION pg_trgm")
			enginetest.SessionSQL(t, s, "CREATE TEMP TABLE kept_trgm(s text)")
			enginetest.SessionSQL(t, s, "INSERT INTO kept_trgm VALUES ('cat')")
			enginetest.SessionSQL(t, s, "CREATE INDEX kept_trgm_gist ON kept_trgm USING gist (s gist_trgm_ops (siglen=1))")

			before := e.CatalogRead()
			var idx *catalog.Relation
			for _, candidate := range before.State().Relations() {
				if candidate.Name() == "kept_trgm_gist" && candidate.SQLIndex != nil {
					idx = candidate
					break
				}
			}
			if idx == nil || before.State().MustNamespace(idx.Namespace()).Temporary != s.SessionToken {
				t.Fatal("missing session-owned GiST index")
			}
			parent := before.MustRelation(idx.SQLIndex.Parent)
			store := e.Storage.Relations[parent.Address()]
			root := e.Storage.IndexRoots[idx.Address()]
			if root == nil || len(root.Entries) != 1 || store == nil || len(store.Versions) != 1 {
				t.Fatal("missing original indexed membership")
			}
			entry := root.Entries[0]
			oid, revision := e.Catalog.NextOID(), e.Catalog.NextRevision()
			row, version, frontier := e.Storage.RowFrontier(), e.Storage.VersionFrontier(), e.Visibility.CommitSeq()

			var err error
			switch mode {
			case "reset":
				err = engine.Reset(ctx, e)
			case "restore_shifted_installation":
				fresh := engine.New()
				if err := engine.Restore(ctx, fresh, strings.NewReader(shifted)); err != nil {
					t.Fatal("the replay stream is valid without a retained consumer", err)
				}
				prior, _ := before.OperatorClass(ids.OID(idx.SQLIndex.Keys[0].Class.OID()))
				if class, ok := fresh.CatalogRead().LookupOperatorClass(prior.Namespace(), prior.Method, prior.Name()); !ok || class.Address() == prior.Address() {
					t.Fatal("fixture did not shift the authentic GiST class identity")
				}
				err = engine.Restore(ctx, e, strings.NewReader(shifted))
			case "same_authority":
				_, err = e.ReplaceCatalog(ctx, e, before)
			}

			after := e.CatalogRead()
			if mode == "same_authority" {
				if err != nil || after.Epoch() == before.Epoch() {
					t.Fatal("genuine unchanged authority could not transfer", err)
				}
			} else {
				if !errors.Is(err, ids.ErrCatalogReplaced) {
					t.Fatal("replacement did not reject the lost class authority", err)
				}
				if after.State() != before.State() || e.Catalog.NextOID() != oid || e.Catalog.NextRevision() != revision ||
					e.Storage.RowFrontier() != row || e.Storage.VersionFrontier() != version || e.Visibility.CommitSeq() != frontier {
					t.Fatal("rejected replacement published catalog or allocator changes")
				}
			}
			if after.Get(idx.Address()) != idx || after.Get(parent.Address()) != parent || e.Storage.Relations[parent.Address()] != store ||
				e.Storage.IndexRoots[idx.Address()] != root || len(root.Entries) != 1 || root.Entries[0].Row != entry.Row || root.Entries[0].Version != entry.Version {
				t.Fatal("replacement did not preserve the exact TEMP storage and identity")
			}
			enginetest.SessionSQL(t, s, "INSERT INTO kept_trgm VALUES ('dog')")
			if current := e.Storage.IndexRoots[idx.Address()]; current == root || len(current.Entries) != 2 {
				t.Fatal("the retained index did not publish the subsequent write")
			}
		})
	}
}
