package enginetests_test

import (
	"context"
	"fmt"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

func TestBtreeGiSTTemporalCandidates(t *testing.T) {
	e := engine.New()
	for _, ddl := range []string{
		"CREATE EXTENSION btree_gist",
		"CREATE TABLE gist_temporal_rows(id int, d date, tm time, tz timetz, ts timestamp, tstz timestamptz, iv interval)",
		`INSERT INTO gist_temporal_rows VALUES
		 (1, '-infinity', '00:00:00', '00:00:00+00', '-infinity', '-infinity', '-infinity'),
		 (2, '1999-12-31', '06:00:00', '10:00:00+00', '1970-01-01 00:00:00', '2026-01-01 00:00:00+00', '0'),
		 (3, '2000-01-01', '12:30:00', '10:00:00+00', '2026-01-01 00:00:00', '2026-01-01 02:00:00+02', '1 day'),
		 (4, '2000-01-01', '12:30:00', '11:00:00+01', '2026-01-01 00:00:00', '2026-06-15 12:00:00+00', '24 hours'),
		 (5, 'infinity', '24:00:00', '23:59:59-05', 'infinity', 'infinity', 'infinity'),
		 (6, NULL, NULL, NULL, NULL, NULL, NULL)`,
		"CREATE INDEX gist_temporal_idx ON gist_temporal_rows USING gist(d, tm, tz, ts, tstz, iv)",
	} {
		enginetest.Run(t, e, ddl)
	}
	idxAddr := enginetest.RoleTableRef(t, e, "gist_temporal_idx").Address
	root := e.Storage.IndexRoots[idxAddr]
	if root == nil || len(root.Entries) != 6 {
		t.Fatal("missing actual six-key temporal GiST index membership")
	}

	for _, tc := range []struct {
		column string
		typ    sqltype.ID
		input  string
		want   [6][]int64
	}{
		{"d", sqltype.Date, "2000-01-01", [6][]int64{{1, 2}, {1, 2, 3, 4}, {3, 4}, {3, 4, 5}, {5}, {1, 2, 5}}},
		{"tm", sqltype.Time, "12:30:00", [6][]int64{{1, 2}, {1, 2, 3, 4}, {3, 4}, {3, 4, 5}, {5}, {1, 2, 5}}},
		{"tz", sqltype.Timetz, "10:00:00+00", [6][]int64{{1, 4}, {1, 2, 3, 4}, {2, 3}, {2, 3, 5}, {5}, {1, 4, 5}}},
		{"ts", sqltype.Timestamp, "2026-01-01 00:00:00", [6][]int64{{1, 2}, {1, 2, 3, 4}, {3, 4}, {3, 4, 5}, {5}, {1, 2, 5}}},
		{"tstz", sqltype.Timestamptz, "2026-01-01 00:00:00+00", [6][]int64{{1}, {1, 2, 3}, {2, 3}, {2, 3, 4, 5}, {4, 5}, {1, 4, 5}}},
		{"iv", sqltype.Interval, "1 day", [6][]int64{{1, 2}, {1, 2, 3, 4}, {3, 4}, {3, 4, 5}, {5}, {1, 2, 5}}},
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
					q, source, end := temporalGiSTCapture(t, e, "SELECT id FROM gist_temporal_rows WHERE "+tc.column+op+"$1")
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

	t.Run("commuted and NULL probes", func(t *testing.T) {
		for _, tc := range []struct {
			predicate string
			want      []int64
		}{
			{"'2000-01-01'::date > d", []int64{1, 2}},
			{"'12:30:00'::time > tm", []int64{1, 2}},
			{"'10:00:00+00'::timetz > tz", []int64{1, 4}},
			{"'2026-01-01 00:00:00'::timestamp > ts", []int64{1, 2}},
			{"'2026-01-01 00:00:00+00'::timestamptz > tstz", []int64{1}},
			{"'1 day'::interval > iv", []int64{1, 2}},
			{"d = NULL", nil},
			{"iv = NULL", nil},
		} {
			q, source, end := temporalGiSTCapture(t, e, "SELECT id FROM gist_temporal_rows WHERE "+tc.predicate)
			stage := textGiSTFilterStage(t, q, source, nil)
			assertTextGiSTCandidates(t, &stage, source, root, tc.want)
			stage.Close()
			end()
		}
		dateType, _ := e.CatalogRead().LookupType(sqltype.Date)
		q, source, end := temporalGiSTCapture(t, e, "SELECT id FROM gist_temporal_rows WHERE d=$1")
		defer end()
		stage := textGiSTFilterStage(t, q, source, []sqltype.Value{sqltype.Null(dateType)})
		defer stage.Close()
		assertTextGiSTCandidates(t, &stage, source, root, nil)
	})
}

func temporalGiSTCapture(t *testing.T, e *core.Engine, sql string) (*plan.Query, *exec.Source, func()) {
	t.Helper()
	s := enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, s, "SET TimeZone='UTC'")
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
