package catalogindexes_test

import (
	"errors"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
)

// TestCatalogIndexReindex checks that REINDEX on system catalog indexes and
// tables and REINDEX SYSTEM install fresh CatalogCell generations/roots on
// local and shared catalogs while leaving user index roots untouched, and that
// CONCURRENTLY refusals remain deterministic and change nothing.
func TestCatalogIndexReindex(t *testing.T) {
	e := engine.New()
	s := enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, s, "CREATE TABLE sir_reindex(a int)")
	enginetest.SessionSQL(t, s, "INSERT INTO sir_reindex VALUES (1),(2)")
	enginetest.SessionSQL(t, s, "CREATE INDEX sir_reindex_a ON sir_reindex(a)")

	userRef := enginetest.RoleTableRef(t, e, "sir_reindex_a")
	e.Mu.Lock()
	userRootBefore := e.Storage.IndexRoots[userRef.Address]
	e.Mu.Unlock()

	// CONCURRENTLY on system catalogs remains refused without publishing changes.
	state := e.CatalogRead().State()
	idxDesc, _ := e.CatalogRead().Relation(relationAddress(2662))
	for _, tc := range []struct{ sql, message string }{
		{"REINDEX INDEX CONCURRENTLY pg_class_oid_index", "cannot reindex system catalogs concurrently"},
		{"REINDEX TABLE CONCURRENTLY pg_class", "cannot reindex system catalogs concurrently"},
		{"REINDEX SYSTEM CONCURRENTLY", "cannot reindex system catalogs concurrently"},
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
			if current, _ := e.CatalogRead().Relation(relationAddress(2662)); e.CatalogRead().State() != state || current != idxDesc {
				t.Fatal("refused REINDEX published a catalog", tc.sql, prepared)
			}
		}
	}

	// Capture initial served local catalog cell (pg_namespace) and seed shared catalog cell (pg_authid).
	nsBefore := captureSessionCatalogCell(t, e, s, "SELECT oid FROM pg_namespace")
	if nsBefore == nil {
		t.Fatal("expected served pg_namespace catalog cell")
	}

	// Direct REINDEX INDEX / TABLE on local catalog replaces cell generation/roots.
	enginetest.SessionSQL(t, s, "REINDEX INDEX pg_namespace_oid_index")
	nsAfterIdx := captureSessionCatalogCell(t, e, s, "SELECT oid FROM pg_namespace")
	if nsAfterIdx == nil || nsAfterIdx == nsBefore || nsAfterIdx.Generation <= nsBefore.Generation {
		t.Fatalf("REINDEX INDEX pg_namespace_oid_index did not replace cell: before=%+v after=%+v", nsBefore, nsAfterIdx)
	}
	enginetest.SessionSQL(t, s, "REINDEX TABLE pg_namespace")
	nsAfterTbl := captureSessionCatalogCell(t, e, s, "SELECT oid FROM pg_namespace")
	if nsAfterTbl == nil || nsAfterTbl == nsAfterIdx || nsAfterTbl.Generation <= nsAfterIdx.Generation {
		t.Fatalf("REINDEX TABLE pg_namespace did not replace cell: before=%+v after=%+v", nsAfterIdx, nsAfterTbl)
	}

	// Direct REINDEX on pg_class and shared catalog pg_authid.
	enginetest.SessionSQL(t, s, "REINDEX INDEX pg_class_oid_index")
	enginetest.SessionSQL(t, s, "REINDEX TABLE pg_class")
	enginetest.SessionSQL(t, s, "REINDEX INDEX pg_authid_oid_index")
	e.Mu.Lock()
	authBefore := e.CatalogIndexes.CellLocked(ids.RoleClassID, nil, nil)
	e.Mu.Unlock()
	if authBefore == nil {
		t.Fatal("expected pg_authid catalog cell after direct REINDEX")
	}

	// REINDEX SYSTEM replaces both local and shared catalog cells without touching user roots.
	enginetest.SessionSQL(t, s, "REINDEX SYSTEM")
	nsAfterSys := captureSessionCatalogCell(t, e, s, "SELECT oid FROM pg_namespace")
	e.Mu.Lock()
	authAfterSys := e.CatalogIndexes.CellLocked(ids.RoleClassID, nil, nil)
	e.Mu.Unlock()
	if nsAfterSys == nil || nsAfterSys == nsAfterTbl || nsAfterSys.Generation <= nsAfterTbl.Generation {
		t.Fatalf("REINDEX SYSTEM did not replace pg_namespace cell: before=%+v after=%+v", nsAfterTbl, nsAfterSys)
	}
	if authAfterSys == nil || authAfterSys == authBefore || authAfterSys.Generation <= authBefore.Generation {
		t.Fatalf("REINDEX SYSTEM did not replace pg_authid cell: before=%+v after=%+v", authBefore, authAfterSys)
	}

	e.Mu.Lock()
	userRootAfterSys := e.Storage.IndexRoots[userRef.Address]
	e.Mu.Unlock()
	if userRootAfterSys != userRootBefore {
		t.Fatal("REINDEX SYSTEM touched user index root")
	}

	// Subsequent DDL and role mutations maintain the rebuilt catalog roots.
	enginetest.SessionSQL(t, s, "CREATE TABLE sir_reindex_after(k int)")
	enginetest.SessionSQL(t, s, "CREATE ROLE sir_reindex_role")
	if rows := querySQLValues(t, e, "SELECT relname FROM pg_class WHERE relname = 'sir_reindex_after'"); len(rows) != 1 {
		t.Fatalf("post-REINDEX DDL missing from pg_class: %v", rows)
	}
	if rows := querySQLValues(t, e, "SELECT rolname FROM pg_authid WHERE rolname = 'sir_reindex_role'"); len(rows) != 1 {
		t.Fatalf("post-REINDEX role missing from pg_authid: %v", rows)
	}

	// User index REINDEX still rebuilds its root.
	enginetest.SessionSQL(t, s, "REINDEX INDEX sir_reindex_a")
	e.Mu.Lock()
	userRootAfterUser := e.Storage.IndexRoots[userRef.Address]
	e.Mu.Unlock()
	if userRootBefore == nil || userRootAfterUser == nil || userRootBefore == userRootAfterUser || len(userRootAfterUser.Entries) != 2 {
		t.Fatal("user index REINDEX", userRootBefore, userRootAfterUser)
	}
}
