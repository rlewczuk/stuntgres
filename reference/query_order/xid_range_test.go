package reference_test

import (
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

const xidRangeGCIndex = "ix_gc_index"

func TestReferenceBtreeXIDRangeGC(t *testing.T) {
	const (
		locatorSQL   = "SELECT tableoid,ctid FROM relation_tuple WHERE deleted_xid < '3'::xid8 LIMIT 1000"
		deleteSQL    = "WITH rows AS (" + locatorSQL + ") DELETE FROM relation_tuple WHERE (tableoid,ctid) IN (SELECT tableoid,ctid FROM rows)"
		selectiveSQL = "SELECT id FROM relation_tuple WHERE deleted_xid < '3'::xid8 ORDER BY id"
		wideSQL      = "SELECT id FROM relation_tuple WHERE deleted_xid < '9223372036854775808'::xid8 ORDER BY id"
		boundSQL     = "SELECT id FROM relation_tuple WHERE deleted_xid < $1::xid8 ORDER BY id"
		jsonExplain  = "EXPLAIN (ANALYZE, FORMAT JSON, COSTS OFF, TIMING OFF, SUMMARY OFF, BUFFERS OFF) "
		textExplain  = "EXPLAIN (ANALYZE, FORMAT TEXT, COSTS OFF, TIMING OFF, SUMMARY OFF, BUFFERS OFF) "
	)
	allIDs := make([][]any, 500)
	for i := range allIDs {
		allIDs[i] = []any{int64(i + 1)}
	}
	selectiveIDs := allIDs[:2]
	idStep := func(query string, want [][]any, args ...any) fixture.Step {
		return fixture.Select(query, []string{"id"}, []string{"INT4"}, want, args...)
	}

	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			conn := analyzeConn(t, p, b)
			run := func(step fixture.Step) {
				t.Helper()
				fixture.RunStep(t, p.Ctx, conn, b.Recorder, step)
			}
			run(fixture.Exec("CREATE TABLE relation_tuple (id integer PRIMARY KEY, deleted_xid xid8 NOT NULL)", 0))
			run(fixture.Exec(`INSERT INTO relation_tuple
SELECT i, CASE WHEN i BETWEEN 1 AND 3 THEN i::text::xid8 ELSE '9223372036854775807'::xid8 END
FROM generate_series(1,500) AS g(i)`, 500))
			run(fixture.Exec("CREATE INDEX "+xidRangeGCIndex+" ON relation_tuple (deleted_xid DESC) WHERE deleted_xid < '9223372036854775807'::xid8", 0))
			run(fixture.Exec("ANALYZE relation_tuple", 0))

			run(idStep(selectiveSQL, selectiveIDs))
			document, text := explainJSONQuery(t, p, conn, jsonExplain+locatorSQL)
			if rows, loops := xidRangeGCScanWork(t, document, text); rows != 2 || loops != 1 {
				t.Fatalf("standalone range scan executed %v rows over %v loops, want 2 rows and 1 loop:\n%s", rows, loops, text)
			}

			// The wider cutoff admits all 497 sentinels omitted by the partial index.
			run(idStep(wideSQL, allIDs))
			document, text = explainJSONQuery(t, p, conn, jsonExplain+wideSQL)
			for _, node := range explainJSONNodes(document) {
				if loops, _ := node["Actual Loops"].(float64); node["Index Name"] == xidRangeGCIndex && loops > 0 {
					t.Fatalf("wide cutoff reached partial index:\n%s", text)
				}
			}
			heldIDs := analyzeHeld(t, p, conn, boundSQL)
			for _, step := range []fixture.Step{
				idStep(boundSQL, selectiveIDs, "3"),
				idStep(boundSQL, allIDs, "9223372036854775808"),
				idStep(boundSQL, selectiveIDs, "3"),
			} {
				run(step)
				fixture.RunStep(t, p.Ctx, heldIDs, b.Recorder, step)
			}

			assertSurvivors := func() {
				t.Helper()
				run(fixture.Select("SELECT count(*) AS survivors, min(id) AS first_id FROM relation_tuple",
					[]string{"survivors", "first_id"}, []string{"INT8", "INT4"}, [][]any{{int64(498), int64(3)}}))
				run(idStep("SELECT id FROM relation_tuple ORDER BY id", allIDs[2:]))
			}
			document, text = explainJSONQuery(t, p, conn, jsonExplain+deleteSQL)
			// IN can stop pulling the inner scan as soon as it finds a match.
			xidRangeGCScanWork(t, document, text)
			assertSurvivors()

			run(fixture.Exec("INSERT INTO relation_tuple VALUES (1,'1'::xid8),(2,'2'::xid8)", 2))
			boundDeleteSQL := textExplain + strings.Replace(deleteSQL, "'3'::xid8", "$1", 1)
			heldDelete := analyzeHeld(t, p, conn, boundDeleteSQL)
			executeHeldDelete := func(cutoff string) []string {
				t.Helper()
				rows, err := heldDelete.QueryContext(p.Ctx, boundDeleteSQL, cutoff)
				if err != nil {
					t.Fatal(err)
				}
				return explainPlanRows(t, rows)
			}
			lines := executeHeldDelete("3")
			if scan := reachedXIDRangeGCTextScan(lines); !strings.HasPrefix(scan, "Index Scan using "+xidRangeGCIndex+" on relation_tuple ") {
				t.Fatalf("no executed %s scan on relation_tuple:\n%s", xidRangeGCIndex, strings.Join(lines, "\n"))
			}
			assertSurvivors()

			assertSelective := func(want [][]any) {
				t.Helper()
				run(idStep(selectiveSQL, want))
				fixture.RunStep(t, p.Ctx, heldIDs, b.Recorder, idStep(boundSQL, want, "3"))
			}
			assertSelective(nil)
			run(fixture.Exec("UPDATE relation_tuple SET deleted_xid = '2'::xid8 WHERE id = 500", 1))
			assertSelective([][]any{{int64(500)}})
			run(fixture.Exec("UPDATE relation_tuple SET deleted_xid = '9223372036854775807'::xid8 WHERE id = 500", 1))
			assertSelective(nil)

			// A later invocation cannot reuse the narrow cutoff's partial-index proof.
			lines = executeHeldDelete("9223372036854775808")
			if scan := reachedXIDRangeGCTextScan(lines); scan != "" {
				t.Fatalf("wide cutoff reached partial index: %s", scan)
			}
			run(fixture.Select("SELECT count(*) AS survivors FROM relation_tuple",
				[]string{"survivors"}, []string{"INT8"}, [][]any{{int64(0)}}))
		})
	}
}

func xidRangeGCScanWork(t *testing.T, document explainJSONDocument, text string) (rows, loops float64) {
	t.Helper()
	for _, node := range explainJSONNodes(document) {
		if node["Relation Name"] != "relation_tuple" || node["Index Name"] != xidRangeGCIndex {
			continue
		}
		loops, _ := node["Actual Loops"].(float64)
		if loops <= 0 {
			continue
		}
		rows, _ := node["Actual Rows"].(float64)
		if node["Node Type"] != "Index Scan" || rows <= 0 {
			t.Fatalf("want reached Index Scan with positive actual rows: %v", node)
		}
		// A scan with a fused residual must not read extra rows before filtering.
		work := rows
		for _, field := range []string{"Rows Removed by Filter", "Rows Removed by Index Recheck"} {
			if value, present := node[field]; present {
				removed, ok := value.(float64)
				if !ok || removed < 0 {
					t.Fatalf("invalid %s=%v: %v", field, value, node)
				}
				work += removed
			}
		}
		if work > 2 {
			t.Fatalf("range scan read %v source rows per loop, want at most 2: %v", work, node)
		}
		return rows, loops
	}
	t.Fatalf("no reached %s scan on relation_tuple:\n%s", xidRangeGCIndex, text)
	return 0, 0
}

func reachedXIDRangeGCTextScan(lines []string) string {
	for _, line := range lines {
		node := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "->"))
		if !strings.Contains(node, " using "+xidRangeGCIndex+" ") &&
			!strings.HasPrefix(node, "Bitmap Index Scan on "+xidRangeGCIndex+" ") {
			continue
		}
		if match := analyzeActual.FindStringSubmatch(node); match != nil && match[2] != "0" {
			return node
		}
	}
	return ""
}
