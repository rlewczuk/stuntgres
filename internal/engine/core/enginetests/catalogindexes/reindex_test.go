package catalogindexes_test

import (
	"errors"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/sqlstate"
)

// TestCatalogIndexReindexRefusal checks that REINDEX of a declared system
// catalog index is a deterministic SQLSTATE refusal that changes nothing,
// while REINDEX of a user index still rebuilds its root.
func TestCatalogIndexReindexRefusal(t *testing.T) {
	e := engine.New()
	s := enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, s, "CREATE TABLE sir_reindex(a int)")
	enginetest.SessionSQL(t, s, "INSERT INTO sir_reindex VALUES (1),(2)")
	enginetest.SessionSQL(t, s, "CREATE INDEX sir_reindex_a ON sir_reindex(a)")
	state := e.CatalogRead().State()
	index, _ := e.CatalogRead().Relation(relationAddress(2662))
	for _, tc := range []struct{ sql, message string }{
		{"REINDEX INDEX pg_class_oid_index", "reindexing system catalogs is unsupported"},
		{"REINDEX INDEX CONCURRENTLY pg_class_oid_index", "cannot reindex system catalogs concurrently"},
		{"REINDEX TABLE CONCURRENTLY pg_class", "cannot reindex system catalogs concurrently"},
	} {
		for _, prepared := range []bool{false, true} {
			var err error
			if prepared {
				ast, description := enginetest.PreparedDescription(t, e, s, tc.sql)
				_, err = enginetest.PreparedExecute(e, s, ast, &description)
			} else {
				_, err = enginetest.Execute(e, t.Context(), enginetest.Statement(t, tc.sql), nil)
			}
			var diagnostic *sqlstate.Error
			if !errors.As(err, &diagnostic) || diagnostic.Code != "0A000" || diagnostic.Message != tc.message {
				t.Fatal(tc.sql, prepared, err)
			}
			if current, _ := e.CatalogRead().Relation(relationAddress(2662)); e.CatalogRead().State() != state || current != index {
				t.Fatal("refused REINDEX published a catalog", tc.sql, prepared)
			}
		}
	}
	ref := enginetest.RoleTableRef(t, e, "sir_reindex_a")
	e.Mu.Lock()
	before := e.Storage.IndexRoots[ref.Address]
	e.Mu.Unlock()
	enginetest.SessionSQL(t, s, "REINDEX INDEX sir_reindex_a")
	e.Mu.Lock()
	after := e.Storage.IndexRoots[ref.Address]
	e.Mu.Unlock()
	if before == nil || after == nil || before == after || len(after.Entries) != 2 {
		t.Fatal("user index REINDEX", before, after)
	}
}
