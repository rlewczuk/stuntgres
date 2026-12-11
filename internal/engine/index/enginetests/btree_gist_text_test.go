package enginetests_test

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

func TestBtreeGiSTTextCandidates(t *testing.T) {
	e := engine.New()
	for _, ddl := range []string{
		"CREATE EXTENSION btree_gist",
		"CREATE TABLE gist_text_rows(id int, t text, v varchar(16), c char(6), b bytea)",
		`INSERT INTO gist_text_rows VALUES
		 (1, '', '', '', ''::bytea),
		 (2, 'A', 'A', ' a', '\x00'::bytea),
		 (3, 'ab', 'ab', 'ab', '\x80'::bytea),
		 (4, 'ab', 'ab', 'ab  ', '\x80'::bytea),
		 (5, 'ab ', 'ab ', E'ab\t', '\xff'::bytea),
		 (6, NULL, NULL, NULL, NULL)`,
		"CREATE INDEX gist_text_idx ON gist_text_rows USING gist(t, v, c, b)",
	} {
		enginetest.Run(t, e, ddl)
	}
	idxAddr := enginetest.RoleTableRef(t, e, "gist_text_idx").Address
	root := e.Storage.IndexRoots[idxAddr]
	if root == nil || len(root.Entries) != 6 {
		t.Fatal("missing actual four-key text GiST index membership")
	}

	for _, tc := range []struct {
		column string
		typ    sqltype.ID
		input  string
		want   [6][]int64
	}{
		{"t", sqltype.Text, "ab", [6][]int64{{1, 2}, {1, 2, 3, 4}, {3, 4}, {3, 4, 5}, {5}, {1, 2, 5}}},
		{"v", sqltype.Text, "ab", [6][]int64{{1, 2}, {1, 2, 3, 4}, {3, 4}, {3, 4, 5}, {5}, {1, 2, 5}}},
		{"c", sqltype.BPChar, "ab", [6][]int64{{1, 2}, {1, 2, 3, 4}, {3, 4}, {3, 4, 5}, {5}, {1, 2, 5}}},
		{"b", sqltype.Bytea, `\x80`, [6][]int64{{1, 2}, {1, 2, 3, 4}, {3, 4}, {3, 4, 5}, {5}, {1, 2, 5}}},
	} {
		t.Run(tc.column, func(t *testing.T) {
			typ, ok := e.CatalogRead().LookupType(tc.typ)
			if !ok {
				t.Fatal("missing probe type", tc.typ)
			}
			probe, err := typ.Input(context.Background(), tc.input, -1)
			if err != nil {
				t.Fatal(err)
			}
			for strategy, op := range []string{"<", "<=", "=", ">=", ">", "<>"} {
				t.Run(fmt.Sprint(strategy+1), func(t *testing.T) {
					q, source, end := textGiSTCapture(t, e, "SELECT id FROM gist_text_rows WHERE "+tc.column+op+"$1")
					defer end()
					if len(source.BtreeGiSTIndexes) != 1 || source.BtreeGiSTIndexes[0].Root != root {
						t.Fatal("capture did not borrow published index root", source.BtreeGiSTIndexes)
					}
					stage := textGiSTFilterStage(t, q, source, []sqltype.Value{probe})
					defer stage.Close()
					assertTextGiSTCandidates(t, &stage, source, root, tc.want[strategy])
				})
			}
		})
	}

	t.Run("reversed operands and NULL", func(t *testing.T) {
		for _, tc := range []struct {
			predicate string
			want      []int64
		}{
			{"'ab' > t", []int64{1, 2}},
			{"'ab' > v", []int64{1, 2}},
			{"'ab'::char(6) > c", []int64{1, 2}},
			{"'\\x80'::bytea > b", []int64{1, 2}},
			{"t = NULL", nil},
			{"v = NULL", nil},
		} {
			q, source, end := textGiSTCapture(t, e, "SELECT id FROM gist_text_rows WHERE "+tc.predicate)
			stage := textGiSTFilterStage(t, q, source, nil)
			assertTextGiSTCandidates(t, &stage, source, root, tc.want)
			stage.Close()
			end()
		}
		textType, _ := e.CatalogRead().LookupType(sqltype.Text)
		q, source, end := textGiSTCapture(t, e, "SELECT id FROM gist_text_rows WHERE v=$1")
		defer end()
		stage := textGiSTFilterStage(t, q, source, []sqltype.Value{sqltype.Null(textType)})
		defer stage.Close()
		assertTextGiSTCandidates(t, &stage, source, root, nil)
	})

	t.Run("collation match and mismatch fallback", func(t *testing.T) {
		for _, ddl := range []string{
			`CREATE TABLE gist_text_coll(id int, t text)`,
			`INSERT INTO gist_text_coll VALUES (1,'A'),(2,'a'),(3,'ab'),(4,NULL)`,
			`CREATE INDEX gist_text_coll_idx ON gist_text_coll USING gist(t COLLATE "C")`,
		} {
			enginetest.Run(t, e, ddl)
		}
		collRoot := e.Storage.IndexRoots[enginetest.RoleTableRef(t, e, "gist_text_coll_idx").Address]
		// Matching COLLATE "C" uses BtreeGiSTCandidates.
		q, source, end := textGiSTCapture(t, e, `SELECT id FROM gist_text_coll WHERE t COLLATE "C" = 'ab'`)
		stage := textGiSTFilterStage(t, q, source, nil)
		assertTextGiSTCandidates(t, &stage, source, collRoot, []int64{3})
		stage.Close()
		end()

		// Mismatched COLLATE "POSIX" falls back to FullScan and preserves exact rows.
		q2, source2, end2 := textGiSTCapture(t, e, `SELECT id FROM gist_text_coll WHERE t COLLATE "POSIX" = 'ab'`)
		stage2 := textGiSTFilterStage(t, q2, source2, nil)
		assertTextGiSTFullScan(t, &stage2, source2, []int64{3})
		stage2.Close()
		end2()
	})

	t.Run("text on gist_bpchar_ops falls back to FullScan", func(t *testing.T) {
		for _, ddl := range []string{
			`CREATE TABLE gist_text_as_bpchar(id int, t text)`,
			`INSERT INTO gist_text_as_bpchar VALUES (1,'ab'),(2,'ab  '),(3,NULL)`,
			`CREATE INDEX gist_text_as_bpchar_idx ON gist_text_as_bpchar USING gist(t gist_bpchar_ops)`,
		} {
			enginetest.Run(t, e, ddl)
		}
		q, source, end := textGiSTCapture(t, e, `SELECT id FROM gist_text_as_bpchar WHERE t = 'ab'`)
		defer end()
		stage := textGiSTFilterStage(t, q, source, nil)
		defer stage.Close()
		assertTextGiSTFullScan(t, &stage, source, []int64{1})
	})
}

func textGiSTCapture(t *testing.T, e *core.Engine, sql string) (*plan.Query, *exec.Source, func()) {
	t.Helper()
	s := enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, s, "SET enable_seqscan=off")
	op, _, err := s.AcquireCommand(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	query, source, release := enginetest.HashCaptureQuery(t, e, op, sql)
	done := func() { release(); op.Done() }
	t.Cleanup(done)
	return query, source, done
}

func textGiSTFilterStage(t *testing.T, query *plan.Query, source *exec.Source, parameters []sqltype.Value) exec.Stage {
	t.Helper()
	filter := exec.HashQueryFilter(query.Root)
	if filter == nil {
		t.Fatal("fixture has no top-level filter")
	}
	exec.AdmitScan(query.Root, source)
	state := &exec.State{Source: source, Parameters: parameters, HashFilter: filter, Frame: query.Root.(*plan.ProjectNode).Frame}
	if scope := core.ScopeOf(source.LiveHost()); scope != nil {
		state.Input, state.Output = scope.Input, scope.Output
	}
	stage, err := exec.OpenNode(context.Background(), state, filter)
	if err != nil {
		t.Fatal(err)
	}
	return stage
}

func assertTextGiSTCandidates(t *testing.T, stage *exec.Stage, source *exec.Source, root *storage.IndexRoot, want []int64) {
	t.Helper()
	selection := stage.HashCandidates
	if source.Planner.ScanDecision.Method != plan.BtreeGiSTCandidates ||
		selection == nil ||
		selection.GiST != root ||
		selection.Root != nil ||
		selection.Bloom != nil {
		t.Fatal("filter did not open from exact GiST membership", source.Planner.ScanDecision, selection)
	}
	var got []int64
	for _, ordinal := range selection.Occurrences {
		position := source.RawIndex(ordinal)
		row := source.Heap.Committed[position]
		if !slices.ContainsFunc(root.Entries, func(entry storage.IndexEntry) bool {
			return entry.Position == position && entry.Row == row.Row && entry.Version == row.Version
		}) {
			t.Fatal("candidate did not reference exact published occurrence", ordinal, position)
		}
		id, err := row.Values[0].Integer()
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, id)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("candidate row IDs = %v, want %v", got, want)
	}
	assertTextGiSTFilterRows(t, stage, want)
	if selection.Position != len(selection.Occurrences) {
		t.Fatal("filter did not consume admitted candidate frontier")
	}
}

func assertTextGiSTFullScan(t *testing.T, stage *exec.Stage, source *exec.Source, want []int64) {
	t.Helper()
	if source.Planner.ScanDecision.Method != plan.FullScan || stage.HashCandidates != nil {
		t.Fatal("expected FullScan fallback, got", source.Planner.ScanDecision, stage.HashCandidates)
	}
	assertTextGiSTFilterRows(t, stage, want)
}

func assertTextGiSTFilterRows(t *testing.T, stage *exec.Stage, want []int64) {
	t.Helper()
	if err := stage.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
	var got []int64
	for ordinal := range stage.Count() {
		id, err := stage.Source.Row(stage.Index(ordinal))[0].Integer()
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, id)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("filter row IDs = %v, want %v", got, want)
	}
}
