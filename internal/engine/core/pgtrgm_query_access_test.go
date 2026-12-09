package core_test

import (
	"database/sql/driver"
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/statistics"
)

func TestPgTrgmQueryAccess(t *testing.T) {
	for _, method := range []string{"gin", "gist"} {
		t.Run(method, func(t *testing.T) {
			e := engine.New()
			s := enginetest.StartSession(t, e, nil)
			statsFunctionExec(t, s,
				"CREATE EXTENSION pg_trgm",
				"CREATE TABLE trgm_rows(id integer, s text)",
				"INSERT INTO trgm_rows VALUES (1,'cat'),(2,'CAT'),(4,'dog')",
				"CREATE INDEX trgm_rows_idx ON trgm_rows USING "+method+" (s "+method+"_trgm_ops)",
				"INSERT INTO trgm_rows VALUES (3,'cat cat'),(5,NULL)",
				"SET enable_seqscan=off",
			)
			indexRef := enginetest.RoleTableRef(t, e, "trgm_rows_idx")
			heapRef := enginetest.RoleTableRef(t, e, "trgm_rows")
			root := e.Storage.IndexRoots[indexRef.Address]
			generation := e.Storage.Relations[heapRef.Address]
			if method == "gin" && (root.Gin == nil || len(root.Gin.Columns[0].Tokens) == 0 || len(root.Gin.Pending) == 0) {
				t.Fatal("search witness must combine bulk and pending postings")
			}
			search := enginetest.SessionSQL(t, s, "SELECT id,s FROM trgm_rows WHERE s='cat'")
			defer search.Rows.Close()
			wantMethod := plan.GINTrigramCandidates
			if method == "gist" {
				wantMethod = plan.GiSTTrigramCandidates
			}
			checkSource := func(rows *exec.FinalRows, scan plan.ScanMethod) {
				t.Helper()
				source := rows.Source
				if source == nil || source.Planner.ScanDecision.Method != scan || source.Planner.ScanDecision.Index != indexRef.Address ||
					len(source.TrigramIndexes) != 1 || source.TrigramIndexes[0].Root != root || source.View.Data().GenerationAt(heapRef.Address) != generation {
					t.Fatal("execution did not retain the published native root and its actual heap generation", source)
				}
				for _, entry := range root.Entries {
					row := source.Heap.Committed[entry.Position]
					if row.Row != entry.Row || row.Version != entry.Version {
						t.Fatal("index entry points at another captured row version", entry)
					}
				}
			}
			checkSource(search.Rows.(*exec.FinalRows), wantMethod)
			wantSearch := [][]driver.Value{{int64(1), "cat"}}
			if got := enginetest.Tuples(search); !reflect.DeepEqual(got, wantSearch) {
				t.Fatal("lossy equality recheck", got)
			}
			if method == "gist" {
				order := enginetest.SessionSQL(t, s, "SELECT id,s FROM trgm_rows ORDER BY 'cat' <-> s NULLS FIRST, id LIMIT 4")
				defer order.Rows.Close()
				checkSource(order.Rows.(*exec.FinalRows), plan.GiSTTrigramOrder)
				want := [][]driver.Value{{int64(5), nil}, {int64(1), "cat"}, {int64(2), "CAT"}, {int64(3), "cat cat"}}
				if got := enginetest.Tuples(order); !reflect.DeepEqual(got, want) {
					t.Fatal("exact GiST input order with NULLs, ties and limit", got)
				}
			} else {
				statsFunctionExec(t, s, "SET enable_bitmapscan=off")
				fallback := enginetest.SessionSQL(t, s, "SELECT id,s FROM trgm_rows WHERE s='cat'")
				defer fallback.Rows.Close()
				if source := fallback.Rows.(*exec.FinalRows).Source; source == nil || source.Planner.ScanDecision.Method != plan.FullScan {
					t.Fatal("disabled GIN bitmap access was admitted")
				}
				if got := enginetest.Tuples(fallback); !reflect.DeepEqual(got, wantSearch) {
					t.Fatal("bitmap setting changed SQL results", got)
				}
			}
			statsFunctionRetire(t, s)
			key := statistics.Key{Object: indexRef, Category: statistics.Relation}
			if method == "gin" {
				indexStatsWant(t, e, key, 1, 3, 0)
			} else {
				// Three candidates for the one matching equality row, then all
				// five exact entries (including NULL) for the four-row top-N.
				indexStatsWant(t, e, key, 2, 8, 8)
			}
			enginetest.Run(t, e, "TRUNCATE trgm_rows")
			if e.Storage.IndexRoots[indexRef.Address] == root || e.Storage.Relations[heapRef.Address] == generation {
				t.Fatal("replacement did not create a new root and heap incarnation")
			}
			checkSource(search.Rows.(*exec.FinalRows), wantMethod)
			if got := enginetest.Tuples(search); !reflect.DeepEqual(got, wantSearch) {
				t.Fatal("held rows read from the replacement generation", got)
			}
		})
	}
}
