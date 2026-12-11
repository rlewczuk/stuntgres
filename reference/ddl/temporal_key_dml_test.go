package reference_test

import (
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceTemporalKeyDML(t *testing.T) {
	t.Run("update_and_merge", func(t *testing.T) {
		fixture.ExclusionReferenceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			run := func(s fixture.Step) { fixture.ExclusionReferenceRun(t, p, b, b.DB, s) }
			run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
			run(fixture.Exec("CREATE TABLE t(id int4, valid_at int4range, note text, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("INSERT INTO t VALUES (1, '[1,3)', 'a'), (1, '[5,8)', 'b')", 2))

			// Self-overlap: updating a row's own period [1,3) -> [2,5) succeeds.
			run(fixture.Exec("UPDATE t SET valid_at = '[2,5)' WHERE note = 'a'", 1))
			// Shifting to overlap another row fails 23P01 atomically.
			run(fixture.ErrorDiagnostic("UPDATE t SET valid_at = '[4,6)' WHERE note = 'a'",
				fixture.ExclusionReferenceConflict("t", "t_pkey", "id, valid_at", "1, [4,6)", "1, [5,8)")))
			// Shifting to empty fails 23514.
			run(fixture.ErrorDiagnostic("UPDATE t SET valid_at = 'empty' WHERE note = 'a'",
				temporalKeyEmptyDiagnostic("valid_at", "t")))

			// MERGE: non-overlapping insert succeeds; overlapping fails 23P01; empty fails 23514.
			// lib/pq reports MERGE affected count 0; native reports actual affected count.
			mergeAffected := int64(1)
			if b.PG {
				mergeAffected = 0
			}
			run(fixture.Exec(
				"MERGE INTO t USING (VALUES (1, '[8,10)'::int4range, 'c')) AS s(id, valid_at, note) ON t.id = s.id AND t.valid_at = s.valid_at WHEN NOT MATCHED THEN INSERT VALUES (s.id, s.valid_at, s.note)",
				mergeAffected,
			))
			run(fixture.ErrorDiagnostic(
				"MERGE INTO t USING (VALUES (1, '[7,9)'::int4range, 'bad')) AS s(id, valid_at, note) ON t.id = s.id AND t.valid_at = s.valid_at WHEN NOT MATCHED THEN INSERT VALUES (s.id, s.valid_at, s.note)",
				fixture.ExclusionReferenceConflict("t", "t_pkey", "id, valid_at", "1, [7,9)", "1, [5,8)"),
			))
			run(fixture.ErrorDiagnostic(
				"MERGE INTO t USING (VALUES (2, 'empty'::int4range, 'bad')) AS s(id, valid_at, note) ON t.id = s.id AND t.valid_at = s.valid_at WHEN NOT MATCHED THEN INSERT VALUES (s.id, s.valid_at, s.note)",
				temporalKeyEmptyDiagnostic("valid_at", "t"),
			))

			run(fixture.Select(
				"SELECT id, valid_at, note FROM t ORDER BY id, lower(valid_at)",
				[]string{"id", "valid_at", "note"},
				[]string{"INT4", "INT4RANGE", "TEXT"},
				[][]any{
					{int64(1), "[2,5)", "a"},
					{int64(1), "[5,8)", "b"},
					{int64(1), "[8,10)", "c"},
				},
			))
		})
	})

	t.Run("copy_from", func(t *testing.T) {
		fixture.ExclusionReferenceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			run := func(s fixture.Step) { fixture.ExclusionReferenceRun(t, p, b, b.DB, s) }
			run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
			run(fixture.Exec("CREATE TABLE t(id int4, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))

			pool := fixture.CopyScenarioPool(t, p, b.PG, "", "")
			conn, err := pool.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()

			res, err := fixture.CopyFrom(p.Ctx, conn, b.PG, "COPY t FROM STDIN", strings.NewReader("1\t[1,3)\n1\t[3,5)\n"))
			if err != nil || res.Count != 2 {
				t.Fatalf("valid COPY got count=%d err=%v", res.Count, err)
			}
			_, err = fixture.CopyFrom(p.Ctx, conn, b.PG, "COPY t FROM STDIN", strings.NewReader("1\t[2,4)\n"))
			wantOverlap := fixture.ExclusionReferenceConflict("t", "t_pkey", "id, valid_at", "1, [2,4)", "1, [1,3)")
			wantOverlap.Context = "COPY t, line 1"
			fixture.AssertDiagnostic(t, err, &wantOverlap)

			_, err = fixture.CopyFrom(p.Ctx, conn, b.PG, "COPY t FROM STDIN", strings.NewReader("2\tempty\n"))
			wantEmpty := temporalKeyEmptyDiagnostic("valid_at", "t")
			wantEmpty.Context = "COPY t, line 1"
			fixture.AssertDiagnostic(t, err, &wantEmpty)

			run(fixture.Select("SELECT count(*) AS n FROM t", []string{"n"}, []string{"INT8"}, [][]any{{int64(2)}}))
		})
	})

	t.Run("deferrable_and_set_constraints", func(t *testing.T) {
		fixture.ExclusionReferenceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			c := fixture.ConcurrentIndexConn(t, p, b)
			run := func(s fixture.Step) { fixture.ExclusionReferenceRun(t, p, b, c, s) }
			run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
			run(fixture.Exec("CREATE TABLE t(id int4, valid_at int4range, CONSTRAINT t_pk PRIMARY KEY(id, valid_at WITHOUT OVERLAPS) DEFERRABLE INITIALLY DEFERRED)", 0))
			run(fixture.Exec("INSERT INTO t VALUES (1, '[1,5)')", 1))

			// Transient overlap resolved before IMMEDIATE/COMMIT succeeds.
			run(fixture.Exec("BEGIN", 0))
			run(fixture.Exec("INSERT INTO t VALUES (1, '[3,7)')", 1))
			run(fixture.Exec("SAVEPOINT sp", 0))
			conflict := fixture.ExclusionReferenceConflict("t", "t_pk", "id, valid_at", "1, [3,7)", "1, [1,5)")
			run(fixture.ErrorDiagnostic("SET CONSTRAINTS t_pk IMMEDIATE", conflict))
			run(fixture.Exec("ROLLBACK TO sp", 0))
			// Empty period fails immediately at INSERT even when deferred.
			run(fixture.ErrorDiagnostic("INSERT INTO t VALUES (2, 'empty')", temporalKeyEmptyDiagnostic("valid_at", "t")))
			run(fixture.Exec("ROLLBACK TO sp", 0))
			run(fixture.Exec("DELETE FROM t WHERE valid_at = '[1,5)'", 1))
			run(fixture.Exec("SET CONSTRAINTS t_pk IMMEDIATE", 0))
			run(fixture.Exec("COMMIT", 0))

			// Unresolved overlap fails at COMMIT.
			run(fixture.Exec("BEGIN", 0))
			run(fixture.Exec("INSERT INTO t VALUES (1, '[4,6)')", 1))
			run(fixture.ErrorDiagnostic("COMMIT", fixture.ExclusionReferenceConflict("t", "t_pk", "id, valid_at", "1, [4,6)", "1, [3,7)")))

			run(fixture.Select("SELECT id, valid_at FROM t", []string{"id", "valid_at"}, []string{"INT4", "INT4RANGE"}, [][]any{{int64(1), "[3,7)"}}))
		})
	})

	t.Run("on_conflict", func(t *testing.T) {
		fixture.ExclusionReferenceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			run := func(s fixture.Step) { fixture.ExclusionReferenceRun(t, p, b, b.DB, s) }
			run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
			run(fixture.Exec("CREATE TABLE t(id int4, valid_at int4range, CONSTRAINT t_pk PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("INSERT INTO t VALUES (1, '[1,3)')", 1))

			// ON CONFLICT DO NOTHING skips overlapping row, inserts non-overlapping row.
			run(fixture.Exec("INSERT INTO t VALUES (1, '[2,4)'), (1, '[3,5)') ON CONFLICT DO NOTHING", 1))
			// ON CONFLICT ON CONSTRAINT <name> DO NOTHING skips overlapping row.
			run(fixture.Prepared(fixture.Exec("INSERT INTO t VALUES (1, '[2,4)') ON CONFLICT ON CONSTRAINT t_pk DO NOTHING", 0)))
			// Empty period is NOT swallowed by ON CONFLICT DO NOTHING.
			run(fixture.ErrorDiagnostic("INSERT INTO t VALUES (2, 'empty') ON CONFLICT DO NOTHING", temporalKeyEmptyDiagnostic("valid_at", "t")))

			// Column-list inference rejects temporal index (42P10).
			noMatch := fixture.ControlsReferenceDiagnostic("42P10", "there is no unique or exclusion constraint matching the ON CONFLICT specification")
			run(fixture.ErrorDiagnostic("INSERT INTO t VALUES (1, '[2,4)') ON CONFLICT (id, valid_at) DO NOTHING", noMatch))
			run(fixture.ErrorDiagnostic("INSERT INTO t VALUES (1, '[2,4)') ON CONFLICT (id, valid_at) DO UPDATE SET id = EXCLUDED.id", noMatch))

			// ON CONFLICT ON CONSTRAINT ... DO UPDATE rejects exclusion constraint (42809).
			noUpdate := fixture.ControlsReferenceDiagnostic("42809", "ON CONFLICT DO UPDATE not supported with exclusion constraints")
			run(fixture.ErrorDiagnostic("INSERT INTO t VALUES (1, '[2,4)') ON CONFLICT ON CONSTRAINT t_pk DO UPDATE SET id = EXCLUDED.id", noUpdate))

			// Deferrable temporal constraint cannot be an ON CONFLICT arbiter (55000).
			run(fixture.Exec("CREATE TABLE td(id int4, valid_at int4range, CONSTRAINT td_pk PRIMARY KEY(id, valid_at WITHOUT OVERLAPS) DEFERRABLE)", 0))
			noDef := fixture.ControlsReferenceDiagnostic("55000", "ON CONFLICT does not support deferrable unique constraints/exclusion constraints as arbiters")
			noDef.Schema, noDef.Table, noDef.Constraint = "public", "td", "td_pk"
			run(fixture.ErrorDiagnostic("INSERT INTO td VALUES (1, '[1,3)') ON CONFLICT ON CONSTRAINT td_pk DO NOTHING", noDef))

			run(fixture.Select(
				"SELECT id, valid_at FROM t ORDER BY lower(valid_at)",
				[]string{"id", "valid_at"},
				[]string{"INT4", "INT4RANGE"},
				[][]any{{int64(1), "[1,3)"}, {int64(1), "[3,5)"}},
			))
		})
	})
}
