package reference_test

import (
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

func temporalKeyEmptyDiagnostic(column, table string) fixture.Diagnostic {
	return fixture.ControlsReferenceDiagnostic("23514", fmt.Sprintf(`empty WITHOUT OVERLAPS value found in column "%s" in relation "%s"`, column, table))
}

func TestReferenceTemporalKeyBasic(t *testing.T) {
	t.Run("primary_key_int4range", func(t *testing.T) {
		fixture.ExclusionReferenceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			c := fixture.ConcurrentIndexConn(t, p, b)
			run := func(s fixture.Step) { fixture.ExclusionReferenceRun(t, p, b, c, s) }
			run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
			run(fixture.Exec("CREATE TABLE t(id int4, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))

			const insertSQL = "INSERT INTO t VALUES($1, $2::int4range)"
			run(fixture.Exec("INSERT INTO t VALUES (1, '[1,3)'), (1, '[3,5)')", 2))
			run(fixture.Prepared(fixture.Exec(insertSQL, 1, int64(2), "[2,4)")))

			conflict := fixture.ExclusionReferenceConflict("t", "t_pkey", "id, valid_at", "1, [2,4)", "1, [1,3)")
			run(fixture.ErrorDiagnostic("INSERT INTO t VALUES (1, '[2,4)')", conflict))
			s := fixture.ErrorDiagnostic(insertSQL, conflict, int64(1), "[2,4)")
			s.Prepared, s.ErrorStage = true, "execute"
			run(s)
			// Atomicity: multi-row insert rolls back valid leading row on conflict.
			run(fixture.ErrorDiagnostic("INSERT INTO t VALUES (3, '[1,5)'), (1, '[2,4)')", conflict))

			// Empty period fails 23514 (Oracle item 2: exact fields).
			emptyDiag := temporalKeyEmptyDiagnostic("valid_at", "t")
			run(fixture.ErrorDiagnostic("INSERT INTO t VALUES (4, 'empty')", emptyDiag))
			sEmpty := fixture.ErrorDiagnostic(insertSQL, emptyDiag, int64(4), "empty")
			sEmpty.Prepared, sEmpty.ErrorStage = true, "execute"
			run(sEmpty)

			// PK nullability: both equality and period columns are NOT NULL.
			run(fixture.ErrorDiagnostic("INSERT INTO t VALUES (NULL, '[1,3)')", fixture.PrimaryKeyReferenceNull("t", "id", "null, [1,3)")))
			run(fixture.ErrorDiagnostic("INSERT INTO t VALUES (5, NULL)", fixture.PrimaryKeyReferenceNull("t", "valid_at", "5, null")))
			run(fixture.ErrorDiagnostic("ALTER TABLE t ALTER COLUMN valid_at DROP NOT NULL", fixture.PrimaryKeyReferenceProtected("valid_at")))

			wantRows := fixture.Select(
				"SELECT id, valid_at FROM t ORDER BY id, lower(valid_at)",
				[]string{"id", "valid_at"},
				[]string{"INT4", "INT4RANGE"},
				[][]any{
					{int64(1), "[1,3)"},
					{int64(1), "[3,5)"},
					{int64(2), "[2,4)"},
				},
			)
			run(wantRows)
			run(fixture.Prepared(wantRows))

			// Public result metadata: column names, database type names, native non-nullability on PK columns.
			rows, err := c.QueryContext(p.Ctx, wantRows.Query)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			colTypes, err := rows.ColumnTypes()
			if err != nil {
				t.Fatal(err)
			}
			if len(colTypes) != 2 || colTypes[0].Name() != "id" || colTypes[1].Name() != "valid_at" {
				t.Fatalf("unexpected column names: %+v", colTypes)
			}
			if colTypes[0].DatabaseTypeName() != "INT4" || colTypes[1].DatabaseTypeName() != "INT4RANGE" {
				t.Fatalf("unexpected column types: %s, %s", colTypes[0].DatabaseTypeName(), colTypes[1].DatabaseTypeName())
			}
			if !b.PG {
				for i, ct := range colTypes {
					nullable, ok := ct.Nullable()
					if !ok || nullable {
						t.Fatalf("PK column %d (%s) nullable=(%t,%t) want (false,true)", i, ct.Name(), nullable, ok)
					}
				}
			}
		})
	})

	t.Run("unique_nulls_and_empty", func(t *testing.T) {
		fixture.ExclusionReferenceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			run := func(s fixture.Step) { fixture.ExclusionReferenceRun(t, p, b, b.DB, s) }
			run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
			run(fixture.Exec("CREATE TABLE u(id int4, valid_at int4range, CONSTRAINT u_key UNIQUE(id, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("INSERT INTO u VALUES (1, '[1,3)'), (1, '[3,5)'), (NULL, '[1,3)'), (NULL, '[1,3)'), (1, NULL), (1, NULL)", 6))
			run(fixture.ErrorDiagnostic("INSERT INTO u VALUES (1, '[2,4)')",
				fixture.ExclusionReferenceConflict("u", "u_key", "id, valid_at", "1, [2,4)", "1, [1,3)")))
			// Empty period fails even when other key column is NULL.
			run(fixture.ErrorDiagnostic("INSERT INTO u VALUES (NULL, 'empty')", temporalKeyEmptyDiagnostic("valid_at", "u")))
			run(fixture.ErrorDiagnostic("INSERT INTO u VALUES (2, 'empty')", temporalKeyEmptyDiagnostic("valid_at", "u")))
			run(fixture.Select("SELECT count(*) AS n FROM u", []string{"n"}, []string{"INT8"}, [][]any{{int64(6)}}))
		})
	})

	t.Run("unique_nulls_not_distinct", func(t *testing.T) {
		// Oracle item 1: UNIQUE NULLS NOT DISTINCT (id, valid_at WITHOUT OVERLAPS).
		fixture.ExclusionReferenceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			run := func(s fixture.Step) { fixture.ExclusionReferenceRun(t, p, b, b.DB, s) }
			run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
			run(fixture.Exec("CREATE TABLE und(id int4, valid_at int4range, CONSTRAINT und_key UNIQUE NULLS NOT DISTINCT(id, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("INSERT INTO und VALUES (NULL, '[1,3)'), (NULL, '[3,5)'), (1, NULL)", 3))
			run(fixture.ErrorDiagnostic("INSERT INTO und VALUES (NULL, '[2,4)')",
				fixture.ExclusionReferenceConflict("und", "und_key", "id, valid_at", "null, [2,4)", "null, [1,3)")))
			run(fixture.ErrorDiagnostic("INSERT INTO und VALUES (1, NULL)",
				fixture.ExclusionReferenceConflict("und", "und_key", "id, valid_at", "1, null", "1, null")))
			run(fixture.ErrorDiagnostic("INSERT INTO und VALUES (NULL, 'empty')", temporalKeyEmptyDiagnostic("valid_at", "und")))
		})
	})

	t.Run("multirange_custom_domain_and_builtin_gist", func(t *testing.T) {
		fixture.ExclusionReferenceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			run := func(s fixture.Step) { fixture.ExclusionReferenceRun(t, p, b, b.DB, s) }
			// Built-in GiST classes without btree_gist: two range columns, and inet + int4range.
			run(fixture.Exec("CREATE TABLE rr(r1 int4range, r2 int4range, PRIMARY KEY(r1, r2 WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("INSERT INTO rr VALUES ('[1,2)', '[1,3)'), ('[1,2)', '[3,5)'), ('[2,3)', '[2,4)')", 3))
			run(fixture.ErrorDiagnostic("INSERT INTO rr VALUES ('[1,2)', '[2,4)')",
				fixture.ExclusionReferenceConflict("rr", "rr_pkey", "r1, r2", "[1,2), [2,4)", "[1,2), [1,3)")))

			run(fixture.Exec("CREATE TABLE rd(k int4range, valid_at daterange, PRIMARY KEY(k, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("INSERT INTO rd VALUES ('[1,2)', '[2025-01-01,2025-02-01)'), ('[1,2)', '[2025-02-01,2025-03-01)'), ('[2,3)', '[2025-01-15,2025-02-15)')", 3))
			run(fixture.ErrorDiagnostic("INSERT INTO rd VALUES ('[1,2)', '[2025-01-15,2025-02-15)')",
				fixture.ExclusionReferenceConflict("rd", "rd_pkey", "k, valid_at", "[1,2), [2025-01-15,2025-02-15)", "[1,2), [2025-01-01,2025-02-01)")))

			run(fixture.Exec("CREATE EXTENSION btree_gist", 0))

			// Multirange period.
			run(fixture.Exec("CREATE TABLE mr(id int4, valid_at int4multirange, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("INSERT INTO mr VALUES (1, '{[1,3),[5,7)}'), (1, '{[3,5)}')", 2))
			run(fixture.ErrorDiagnostic("INSERT INTO mr VALUES (1, '{[4,6)}')",
				fixture.ExclusionReferenceConflict("mr", "mr_pkey", "id, valid_at", "1, {[4,6)}", "1, {[1,3),[5,7)}")))
			run(fixture.ErrorDiagnostic("INSERT INTO mr VALUES (1, '{}')", temporalKeyEmptyDiagnostic("valid_at", "mr")))

			// daterange and tstzrange.
			run(fixture.Exec("CREATE TABLE dr(id int4, valid_at daterange, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("INSERT INTO dr VALUES (1, '[2025-01-01,2025-02-01)'), (1, '[2025-02-01,2025-03-01)')", 2))
			run(fixture.ErrorDiagnostic("INSERT INTO dr VALUES (1, '[2025-01-15,2025-02-15)')",
				fixture.ExclusionReferenceConflict("dr", "dr_pkey", "id, valid_at", "1, [2025-01-15,2025-02-15)", "1, [2025-01-01,2025-02-01)")))

			run(fixture.Exec("CREATE TABLE tz(id int4, valid_at tstzrange, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("INSERT INTO tz VALUES (1, '[2025-01-01 00:00:00+00,2025-01-02 00:00:00+00)'), (1, '[2025-01-02 00:00:00+00,2025-01-03 00:00:00+00)')", 2))
			run(fixture.ErrorDiagnostic("INSERT INTO tz VALUES (1, '[2025-01-01 12:00:00+00,2025-01-02 12:00:00+00)')",
				fixture.ExclusionReferenceConflict("tz", "tz_pkey", "id, valid_at",
					`1, ["2025-01-01 12:00:00+00","2025-01-02 12:00:00+00")`,
					`1, ["2025-01-01 00:00:00+00","2025-01-02 00:00:00+00")`)))

			// Custom range type and domain over int4range.
			run(fixture.Exec("CREATE TYPE myintrange AS RANGE (subtype = int4)", 0))
			run(fixture.Exec("CREATE TABLE cr(id int4, valid_at myintrange, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("INSERT INTO cr VALUES (1, '[1,3)'), (1, '[3,5)')", 2))
			run(fixture.ErrorDiagnostic("INSERT INTO cr VALUES (1, '[2,4)')",
				fixture.ExclusionReferenceConflict("cr", "cr_pkey", "id, valid_at", "1, [2,4)", "1, [1,3)")))
			run(fixture.ErrorDiagnostic("INSERT INTO cr VALUES (1, 'empty')", temporalKeyEmptyDiagnostic("valid_at", "cr")))

			run(fixture.Exec("CREATE DOMAIN domrange AS int4range", 0))
			run(fixture.Exec("CREATE TABLE dom(id int4, valid_at domrange, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("INSERT INTO dom VALUES (1, '[1,3)'), (1, '[3,5)')", 2))
			run(fixture.ErrorDiagnostic("INSERT INTO dom VALUES (1, '[2,4)')",
				fixture.ExclusionReferenceConflict("dom", "dom_pkey", "id, valid_at", "1, [2,4)", "1, [1,3)")))
			run(fixture.ErrorDiagnostic("INSERT INTO dom VALUES (1, 'empty')", temporalKeyEmptyDiagnostic("valid_at", "dom")))
		})
	})
}
