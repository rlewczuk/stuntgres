package reference_test

import (
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"stuntgres/reference/fixture"
)

func TestReferenceTemporalKeyDDLAndMetadata(t *testing.T) {
	t.Run("catalog_metadata_and_deparsing", func(t *testing.T) {
		fixture.ExclusionReferenceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			run := func(s fixture.Step) { fixture.ExclusionReferenceRun(t, p, b, b.DB, s) }
			run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
			run(fixture.Exec("CREATE TABLE t(id int4, valid_at int4range, CONSTRAINT t_pk PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("CREATE TABLE u(id int4, valid_at int4multirange, CONSTRAINT u_uk UNIQUE(id, valid_at WITHOUT OVERLAPS) DEFERRABLE INITIALLY DEFERRED)", 0))

			run(fixture.Select(
				`SELECT c.conname, c.contype, c.conperiod, c.condeferrable, c.condeferred,
				        pg_get_constraintdef(c.oid) AS def,
				        i.indisunique, i.indisprimary, i.indisexclusion, i.indimmediate,
				        am.amname,
				        (SELECT array_agg(o.oprname ORDER BY u.ord)::text FROM unnest(c.conexclop) WITH ORDINALITY AS u(opoid, ord) JOIN pg_operator o ON o.oid = u.opoid) AS ops
				 FROM pg_constraint c
				 JOIN pg_index i ON i.indexrelid = c.conindid
				 JOIN pg_class ic ON ic.oid = i.indexrelid
				 JOIN pg_am am ON am.oid = ic.relam
				 WHERE c.conname IN ('t_pk', 'u_uk')
				 ORDER BY c.conname`,
				[]string{"conname", "contype", "conperiod", "condeferrable", "condeferred", "def", "indisunique", "indisprimary", "indisexclusion", "indimmediate", "amname", "ops"},
				[]string{"NAME", "CHAR", "BOOL", "BOOL", "BOOL", "TEXT", "BOOL", "BOOL", "BOOL", "BOOL", "NAME", "TEXT"},
				[][]any{
					{"t_pk", "p", true, false, false, "PRIMARY KEY (id, valid_at WITHOUT OVERLAPS)", true, true, true, true, "gist", "{=,&&}"},
					{"u_uk", "u", true, true, true, "UNIQUE (id, valid_at WITHOUT OVERLAPS) DEFERRABLE INITIALLY DEFERRED", true, false, true, false, "gist", "{=,&&}"},
				},
			))

			run(fixture.Select(
				"SELECT pg_get_indexdef(c.conindid, 0, true) AS idxdef FROM pg_constraint c WHERE c.conname = 't_pk'",
				[]string{"idxdef"},
				[]string{"TEXT"},
				[][]any{{"CREATE UNIQUE INDEX t_pk ON t USING gist (id, valid_at)"}},
			))
		})
	})

	t.Run("alter_table_add_type_rename_drop", func(t *testing.T) {
		fixture.ExclusionReferenceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			run := func(s fixture.Step) { fixture.ExclusionReferenceRun(t, p, b, b.DB, s) }
			run(fixture.Exec("CREATE EXTENSION btree_gist", 0))

			// Populated table with overlap fails ADD CONSTRAINT with 23P01 atomically.
			run(fixture.Exec("CREATE TABLE bad_overlap(id int4, valid_at int4range)", 0))
			run(fixture.Exec("INSERT INTO bad_overlap VALUES (1, '[1,4)'), (1, '[2,5)')", 2))
			buildOverlap := fixture.ExclusionReferenceConflict("bad_overlap", "bo_pk", "id, valid_at", "1, [2,5)", "1, [1,4)")
			buildOverlap.Message = `could not create exclusion constraint "bo_pk"`
			buildOverlap.Detail = "Key (id, valid_at)=(1, [1,4)) conflicts with key (id, valid_at)=(1, [2,5))."
			run(fixture.ErrorDiagnostic("ALTER TABLE bad_overlap ADD CONSTRAINT bo_pk PRIMARY KEY(id, valid_at WITHOUT OVERLAPS)", buildOverlap))
			run(fixture.Select("SELECT conname FROM pg_constraint WHERE conname = 'bo_pk'", []string{"conname"}, []string{"NAME"}, nil))

			// Populated table with empty period fails ADD CONSTRAINT with 23514.
			run(fixture.Exec("CREATE TABLE bad_empty(id int4, valid_at int4range)", 0))
			run(fixture.Exec("INSERT INTO bad_empty VALUES (1, 'empty')", 1))
			run(fixture.ErrorDiagnostic("ALTER TABLE bad_empty ADD CONSTRAINT be_uk UNIQUE(id, valid_at WITHOUT OVERLAPS)",
				temporalKeyEmptyDiagnostic("valid_at", "bad_empty")))
			run(fixture.Select("SELECT conname FROM pg_constraint WHERE conname = 'be_uk'", []string{"conname"}, []string{"NAME"}, nil))

			// Populated table with NULL fails ADD PRIMARY KEY with 23502.
			run(fixture.Exec("CREATE TABLE bad_null(id int4, valid_at int4range)", 0))
			run(fixture.Exec("INSERT INTO bad_null VALUES (1, NULL)", 1))
			nullBuild := fixture.ControlsReferenceDiagnostic("23502", `column "valid_at" of relation "bad_null" contains null values`)
			nullBuild.Schema, nullBuild.Table, nullBuild.Column = "public", "bad_null", "valid_at"
			run(fixture.ErrorDiagnostic("ALTER TABLE bad_null ADD CONSTRAINT bn_pk PRIMARY KEY(id, valid_at WITHOUT OVERLAPS)", nullBuild))

			// Valid ADD CONSTRAINT, ALTER COLUMN TYPE, RENAME COLUMN, DROP CONSTRAINT.
			run(fixture.Exec("CREATE TABLE good(id int4, valid_at int4range)", 0))
			run(fixture.Exec("INSERT INTO good VALUES (1, '[1,3)'), (1, '[3,5)')", 2))
			run(fixture.Exec("ALTER TABLE good ADD CONSTRAINT good_pk PRIMARY KEY(id, valid_at WITHOUT OVERLAPS)", 0))
			run(fixture.ErrorDiagnostic("INSERT INTO good VALUES (1, '[2,4)')",
				fixture.ExclusionReferenceConflict("good", "good_pk", "id, valid_at", "1, [2,4)", "1, [1,3)")))

			// ALTER COLUMN TYPE to incompatible non-range fails 42804 atomically.
			badType := fixture.ControlsReferenceDiagnostic("42804", `column "valid_at" in WITHOUT OVERLAPS is not a range or multirange type`)
			if b.PG {
				// PostgreSQL's ATPostAlterTypeParse reports the position inside its
				// internally synthesized "ALTER TABLE public.good ADD CONSTRAINT ..." string.
				badType.Position = "29"
			}
			run(fixture.ErrorDiagnostic("ALTER TABLE good ALTER COLUMN valid_at TYPE int4 USING lower(valid_at)", badType))

			// ALTER COLUMN TYPE to compatible range type rebinds and validates.
			run(fixture.Exec("ALTER TABLE good ALTER COLUMN valid_at TYPE int8range USING valid_at::text::int8range", 0))
			run(fixture.ErrorDiagnostic("INSERT INTO good VALUES (1, '[2,4)')",
				fixture.ExclusionReferenceConflict("good", "good_pk", "id, valid_at", "1, [2,4)", "1, [1,3)")))

			// RENAME COLUMN preserves temporal enforcement and updates deparsing.
			run(fixture.Exec("ALTER TABLE good RENAME COLUMN valid_at TO period", 0))
			run(fixture.Select("SELECT pg_get_constraintdef(oid) FROM pg_constraint WHERE conname = 'good_pk'",
				[]string{"pg_get_constraintdef"}, []string{"TEXT"}, [][]any{{"PRIMARY KEY (id, period WITHOUT OVERLAPS)"}}))

			// DROP CONSTRAINT retains NOT NULL on PK columns.
			run(fixture.Exec("ALTER TABLE good DROP CONSTRAINT good_pk", 0))
			run(fixture.Exec("INSERT INTO good VALUES (1, '[2,4)')", 1))
			run(fixture.ErrorDiagnostic("INSERT INTO good VALUES (1, NULL)", fixture.PrimaryKeyReferenceNull("good", "period", "1, null")))
		})
	})

	t.Run("like_and_partitions", func(t *testing.T) {
		fixture.ExclusionReferenceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			run := func(s fixture.Step) { fixture.ExclusionReferenceRun(t, p, b, b.DB, s) }
			run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
			run(fixture.Exec("CREATE TABLE src(id int4, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("CREATE TABLE dst(LIKE src INCLUDING ALL)", 0))
			run(fixture.Select("SELECT conperiod, pg_get_constraintdef(oid) FROM pg_constraint WHERE conname = 'dst_pkey'",
				[]string{"conperiod", "pg_get_constraintdef"}, []string{"BOOL", "TEXT"},
				[][]any{{true, "PRIMARY KEY (id, valid_at WITHOUT OVERLAPS)"}}))
			run(fixture.Exec("INSERT INTO dst VALUES (1, '[1,3)')", 1))
			run(fixture.ErrorDiagnostic("INSERT INTO dst VALUES (1, '[2,4)')",
				fixture.ExclusionReferenceConflict("dst", "dst_pkey", "id, valid_at", "1, [2,4)", "1, [1,3)")))
			run(fixture.ErrorDiagnostic("INSERT INTO dst VALUES (1, 'empty')", temporalKeyEmptyDiagnostic("valid_at", "dst")))

			// Partitioned table by equality key succeeds and enforces on children & ATTACH PARTITION.
			run(fixture.Exec("CREATE TABLE pt(id int4, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS)) PARTITION BY LIST (id)", 0))
			run(fixture.Exec("CREATE TABLE pt_1 PARTITION OF pt FOR VALUES IN (1)", 0))
			run(fixture.Exec("INSERT INTO pt VALUES (1, '[1,3)'), (1, '[3,5)')", 2))
			run(fixture.ErrorDiagnostic("INSERT INTO pt VALUES (1, '[2,4)')",
				fixture.ExclusionReferenceConflict("pt_1", "pt_1_pkey", "id, valid_at", "1, [2,4)", "1, [1,3)")))
			run(fixture.Exec("CREATE TABLE pt_2 PARTITION OF pt FOR VALUES IN (2)", 0))
			run(fixture.Exec("INSERT INTO pt VALUES (2, '[1,3)')", 1))
			run(fixture.ErrorDiagnostic("INSERT INTO pt VALUES (2, '[2,4)')",
				fixture.ExclusionReferenceConflict("pt_2", "pt_2_pkey", "id, valid_at", "2, [2,4)", "2, [1,3)")))

			// Partitioned table missing partition key in temporal PK fails 0A000 with PRIMARY KEY label.
			partErr := fixture.ControlsReferenceDiagnostic("0A000", "unique constraint on partitioned table must include all partitioning columns")
			partErr.Detail = `PRIMARY KEY constraint on table "pt_bad" lacks column "other" which is part of the partition key.`
			run(fixture.ErrorDiagnostic("CREATE TABLE pt_bad(id int4, other int4, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS)) PARTITION BY LIST (other)", partErr))
		})
	})

	t.Run("diagnostics_and_oracle_items", func(t *testing.T) {
		fixture.ExclusionReferenceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			run := func(s fixture.Step) { fixture.ExclusionReferenceRun(t, p, b, b.DB, s) }

			// Oracle item 3: single column 42601 and non-range last column 42804 + Position.
			oneCol := fixture.ControlsReferenceDiagnostic("42601", "constraint using WITHOUT OVERLAPS needs at least two columns")
			run(fixture.ErrorDiagnostic("CREATE TABLE t1(valid_at int4range, PRIMARY KEY(valid_at WITHOUT OVERLAPS))", oneCol))

			badColSQL := "CREATE TABLE t2(id int4, name text, PRIMARY KEY(id, name WITHOUT OVERLAPS))"
			badColDiag := fixture.ControlsReferenceDiagnostic("42804", `column "name" in WITHOUT OVERLAPS is not a range or multirange type`)
			badColDiag.Position = strconv.Itoa(utf8.RuneCountInString(badColSQL[:strings.Index(badColSQL, "PRIMARY")]) + 1)
			run(fixture.ErrorDiagnostic(badColSQL, badColDiag))

			// Missing scalar GiST opclass without btree_gist -> 42704 + Hint.
			noClass := fixture.ControlsReferenceDiagnostic("42704", `data type integer has no default operator class for access method "gist"`)
			noClass.Hint = "You must specify an operator class for the index or define a default operator class for the data type."
			run(fixture.ErrorDiagnostic("CREATE TABLE t3(id int4, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", noClass))

			// GiST type lacking support 12 (point) -> 42704 + Detail.
			noEq := fixture.ControlsReferenceDiagnostic("42704", "could not identify an equality operator for type point")
			noEq.Detail = `Could not translate compare type 3 for operator family "point_ops" of access method "gist".`
			run(fixture.ErrorDiagnostic("CREATE TABLE t4(pt point, valid_at int4range, PRIMARY KEY(pt, valid_at WITHOUT OVERLAPS))", noEq))

			// GiST type with support 12 but no strategy 18 equality operator (box) -> 42704 + Detail.
			noBoxEq := fixture.ControlsReferenceDiagnostic("42704", "could not identify an equality operator for type box")
			noBoxEq.Detail = `There is no suitable operator in operator family "box_ops" for access method "gist".`
			run(fixture.ErrorDiagnostic("CREATE TABLE t_box(b box, valid_at int4range, PRIMARY KEY(b, valid_at WITHOUT OVERLAPS))", noBoxEq))

			// Oracle item 5: ADD CONSTRAINT ... USING INDEX <gist_idx> -> 42809 + Detail.
			run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
			run(fixture.Exec("CREATE TABLE t5(id int4, valid_at int4range)", 0))
			run(fixture.Exec("CREATE INDEX t5_gist_idx ON t5 USING gist (id, valid_at)", 0))
			usingIdx := fixture.ControlsReferenceDiagnostic("42809", `"t5_gist_idx" is not a unique index`)
			usingIdx.Detail = "Cannot create a primary key or unique constraint using such an index."
			usingIdx.Position = "20"
			run(fixture.ErrorDiagnostic("ALTER TABLE t5 ADD PRIMARY KEY USING INDEX t5_gist_idx", usingIdx))

			// Oracle item 4: non-temporal FK referencing temporal PK (implicit and explicit).
			run(fixture.Exec("CREATE TABLE parent(id int4, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			fkImplicit := fixture.ControlsReferenceDiagnostic("42830", "foreign key uses PERIOD on the referenced table but not the referencing table")
			run(fixture.ErrorDiagnostic("CREATE TABLE child1(id int4, valid_at int4range, FOREIGN KEY(id, valid_at) REFERENCES parent)", fkImplicit))
			fkExplicit := fixture.ControlsReferenceDiagnostic("42830", "foreign key must use PERIOD when referencing a primary key using WITHOUT OVERLAPS")
			run(fixture.ErrorDiagnostic("CREATE TABLE child2(id int4, valid_at int4range, FOREIGN KEY(id, valid_at) REFERENCES parent(id, valid_at))", fkExplicit))
		})
	})

	t.Run("authorization", func(t *testing.T) {
		fixture.RoleReferenceCleanup(t, []string{"tk_actor"})
		fixture.ExclusionReferenceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			a, _ := fixture.LockConnections(t, p.Ctx, b.DB)
			defer a.ExecContext(p.Ctx, "RESET SESSION AUTHORIZATION")
			run := func(s fixture.Step) { fixture.ExclusionReferenceRun(t, p, b, a, s) }
			run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
			run(fixture.Exec("CREATE ROLE tk_actor", 0))
			if b.PG {
				run(fixture.Exec("GRANT USAGE ON SCHEMA public TO tk_actor", 0))
			}
			run(fixture.Exec("CREATE TABLE t(id int4, valid_at int4range, PRIMARY KEY(id, valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("INSERT INTO t VALUES (1, '[1,3)')", 1))
			run(fixture.Exec("SET SESSION AUTHORIZATION tk_actor", 0))
			run(fixture.ImplicitError("INSERT INTO t VALUES (1, '[2,4)')", fixture.Diagnostic{Code: "42501", Message: "permission denied for table t"}))
			run(fixture.ImplicitError("ALTER TABLE t DROP CONSTRAINT t_pkey", fixture.Diagnostic{Code: "42501", Message: "must be owner of table t"}))
			run(fixture.Exec("RESET SESSION AUTHORIZATION", 0))
			if b.PG {
				run(fixture.Exec("GRANT INSERT ON t TO tk_actor", 0))
				run(fixture.Exec("SET SESSION AUTHORIZATION tk_actor", 0))
				redacted := fixture.ExclusionReferenceConflict("t", "t_pkey", "id, valid_at", "1, [2,4)", "1, [1,3)")
				redacted.Detail = "Key conflicts with existing key."
				run(fixture.ErrorDiagnostic("INSERT INTO t VALUES (1, '[2,4)')", redacted))
				run(fixture.Exec("RESET SESSION AUTHORIZATION", 0))
			}
		})
	})
}
