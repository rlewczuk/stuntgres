package core_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func intarrayGiSTStageIDs(t *testing.T, stage *exec.Stage, want ...int64) {
	t.Helper()
	if err := stage.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := make([]int64, 0, stage.Count())
	for i := range stage.Count() {
		n, err := stage.Source.Row(stage.Index(i))[0].Integer()
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, n)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("got rows %v, want %v", got, want)
	}
}

func intarrayGiSTStageRoot(t *testing.T, stage *exec.Stage, root *storage.IndexRoot, candidates int) {
	t.Helper()
	selection := stage.HashCandidates
	if selection == nil || selection.IntarrayGiST != root || selection.Root != nil || selection.Bloom != nil || len(selection.Occurrences) != candidates {
		t.Fatalf("expected %d positions from the actual GiST root %p, got %+v", candidates, root, selection)
	}
}

func TestIntarrayGiSTIndexedExecution(t *testing.T) {
	for _, tc := range []struct{ class, options string }{
		{"gist__int_ops", "numranges=2"},
		{"gist__intbig_ops", "siglen=1"},
	} {
		t.Run(tc.class, func(t *testing.T) {
			e := engine.New()
			for _, q := range []string{
				"CREATE EXTENSION intarray",
				"CREATE TABLE ig_exec(id integer, a integer[])",
				"INSERT INTO ig_exec VALUES (1,'{1,2}'),(2,'{2,1}'),(3,'[0:1]={1,2}'),(4,'{}'),(5,NULL),(6,'{10}'),(7,'{1,1,2}')",
				"CREATE INDEX ig_exec_i ON ig_exec USING gist(a public." + tc.class + "(" + tc.options + "))",
			} {
				enginetest.Run(t, e, q)
			}
			_, root := btreeRoot(t, e, "ig_exec_i")
			const prefix = "SELECT id FROM ig_exec WHERE "
			const overlap = prefix + "a OPERATOR(public.&&) '{2}'"
			const equality = prefix + "a OPERATOR(pg_catalog.=) '{1,2}'"
			expect := func(q string, root *storage.IndexRoot, candidates int, want ...int64) {
				t.Helper()
				query, source, release := hashImplicitQuery(t, e, q)
				defer release()
				stage := hashFilterStage(t, query, source, nil)
				defer stage.Close()
				if root != nil {
					if len(source.IntarrayGiSTIndexes) != 1 || source.IntarrayGiSTIndexes[0].Root != root {
						t.Fatal("source did not retain the authentic logical root", source.IntarrayGiSTIndexes)
					}
					intarrayGiSTStageRoot(t, &stage, root, candidates)
				} else if stage.HashCandidates != nil {
					t.Fatal("unsupported or retired strategy selected candidates", q)
				}
				intarrayGiSTStageIDs(t, &stage, want...)
			}
			for _, witness := range []struct {
				q          string
				candidates int
				want       []int64
			}{
				{overlap, 4, []int64{1, 2, 3, 7}},
				{prefix + "a OPERATOR(public.@>) '{1,2}'", 4, []int64{1, 2, 3, 7}},
				{prefix + "a OPERATOR(public.@@) '!2'::public.query_int", 2, []int64{4, 6}},
				{equality, 3, []int64{1}},
			} {
				expect(witness.q, root, witness.candidates, witness.want...)
			}

			t.Run("rebound_parameter", func(t *testing.T) {
				query, source, release := hashImplicitQuery(t, e, prefix+"a OPERATOR(public.@@) $1::public.query_int")
				defer release()
				if len(source.IntarrayGiSTIndexes) != 1 || source.IntarrayGiSTIndexes[0].Query == nil {
					t.Fatal("parameterized source did not retain installed query strategy")
				}
				desc, ok := source.View.Catalog().LookupType(sqltype.ID(source.IntarrayGiSTIndexes[0].Query.Right))
				if !ok || !desc.IsQueryInt() {
					t.Fatal("parameter has no installed query type")
				}
				for _, witness := range []struct {
					input string
					want  []int64
				}{{"!2", []int64{4, 6}}, {"2", []int64{1, 2, 3, 7}}} {
					value, err := desc.Input(context.Background(), witness.input, -1)
					if err != nil {
						t.Fatal(err)
					}
					stage := hashFilterStage(t, query, source, []sqltype.Value{value})
					intarrayGiSTStageRoot(t, &stage, root, len(witness.want))
					intarrayGiSTStageIDs(t, &stage, witness.want...)
					stage.Close()
				}
			})

			t.Run("disabled", func(t *testing.T) {
				disabled := enginetest.StartSession(t, e, nil)
				enginetest.SessionSQL(t, disabled, "SET enable_indexscan=off")
				query, source, release := indexStatsCapture(t, e, disabled, equality)
				defer release()
				stage := hashFilterStage(t, query, source, nil)
				defer stage.Close()
				if stage.HashCandidates != nil {
					t.Fatal("disabled candidate path was selected")
				}
				intarrayGiSTStageIDs(t, &stage, 1)
			})
			expect(prefix+"a OPERATOR(public.<@) '{1,2}'", nil, 0, 1, 2, 3, 4, 7)
			if r := enginetest.Run(t, e, "WITH unused AS (SELECT 1) "+prefix+"a = '{NULL}'::integer[]"); len(enginetest.Tuples(r)) != 0 {
				t.Fatal("CTE fallback did not retain scalar equality semantics")
			}

			heldQuery, heldSource, heldRelease := hashImplicitQuery(t, e, overlap)
			defer heldRelease()
			enginetest.Run(t, e, "UPDATE ig_exec SET a='{3}' WHERE id=1")
			enginetest.Run(t, e, "DELETE FROM ig_exec WHERE id=3")
			_, fresh := btreeRoot(t, e, "ig_exec_i")
			if fresh == root {
				t.Fatal("committed writes did not publish fresh keys")
			}
			held := hashFilterStage(t, heldQuery, heldSource, nil)
			defer held.Close()
			intarrayGiSTStageRoot(t, &held, root, 4)
			intarrayGiSTStageIDs(t, &held, 1, 2, 3, 7)
			held.Close()
			heldRelease()

			expect(overlap, fresh, 2, 2, 7)
			t.Run("private", func(t *testing.T) {
				writer := enginetest.StartSession(t, e, nil)
				tx := enginetest.TransactionBegin(t, writer)
				defer enginetest.TransactionEnd(t, writer, tx, false)
				enginetest.SessionSQL(t, writer, "INSERT INTO ig_exec VALUES (8,'{2}')")
				op := enginetest.TransactionOperation(t, writer)
				defer op.Done()
				query, source, release := enginetest.HashCaptureQuery(t, e, op, overlap)
				defer release()
				if len(source.IntarrayGiSTIndexes) != 0 {
					t.Fatal("private visibility captured a committed root as complete")
				}
				stage := hashFilterStage(t, query, source, nil)
				defer stage.Close()
				if stage.HashCandidates != nil {
					t.Fatal("private heap used published candidates")
				}
				intarrayGiSTStageIDs(t, &stage, 2, 7, 8)
			})

			enginetest.Run(t, e, "ALTER OPERATOR FAMILY public."+tc.class+" USING gist DROP OPERATOR 3 (integer[],integer[])")
			expect(overlap, nil, 0, 2, 7)
			prefixFamily := "ALTER OPERATOR FAMILY public." + tc.class + " USING gist "
			compress := "g_int_compress"
			if tc.class == "gist__intbig_ops" {
				compress = "g_intbig_compress"
			}
			enginetest.Run(t, e, prefixFamily+"DROP FUNCTION 3 (integer[],integer[])")
			enginetest.Run(t, e, "INSERT INTO ig_exec VALUES (9,'{NULL}')")
			enginetest.Run(t, e, prefixFamily+"ADD FUNCTION 3 (integer[],integer[]) public."+compress+"(internal)")
			enginetest.Run(t, e, prefixFamily+"ADD OPERATOR 3 public.&& (integer[],integer[])")
			query, source, release := hashImplicitQuery(t, e, prefix+"a OPERATOR(public.&&) '{}'::integer[]")
			defer release()
			stage := hashFilterStage(t, query, source, nil)
			defer stage.Close()
			if stage.HashCandidates != nil {
				t.Fatal("root written without leaf verification was used")
			}
			var diagnostic *sqlstate.Error
			if err := stage.Drain(context.Background()); !errors.As(err, &diagnostic) || diagnostic.Code != "22004" || diagnostic.Message != "array must not contain nulls" {
				t.Fatalf("fallback hid original operator error: %v", err)
			}
		})
	}
}
