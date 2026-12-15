package reference_test

import (
	"database/sql"
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferenceConstraintRenamePLpgSQL(t *testing.T) {
	t.Run("static_and_execute", func(t *testing.T) {
		constraintRenameScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			run(fixture.Exec("CREATE TABLE t(k INT, payload TEXT, CONSTRAINT old_pkey PRIMARY KEY(k), CONSTRAINT old_uq UNIQUE(payload))", 0))
			run(fixture.Exec("DO $$ BEGIN ALTER TABLE t RENAME CONSTRAINT old_pkey TO new_pkey; END $$", 0))
			run(fixture.Exec("DO $$ BEGIN EXECUTE format('ALTER TABLE %I RENAME CONSTRAINT %I TO %I', 't', 'old_uq', 'new_uq'); END $$", 0))
			run(fixture.Select("SELECT conname,contype FROM pg_constraint WHERE conrelid='t'::regclass AND contype IN ('p','u') ORDER BY conname", []string{"conname", "contype"}, []string{"NAME", "CHAR"}, [][]any{{"new_pkey", "p"}, {"new_uq", "u"}}))
			run(fixture.Select("SELECT conname FROM pg_constraint WHERE conname IN ('old_pkey','old_uq')", []string{"conname"}, []string{"NAME"}, nil))
			run(fixture.Select("SELECT relname FROM pg_class WHERE relname IN ('old_pkey','old_uq')", []string{"relname"}, []string{"NAME"}, nil))
			run(fixture.Select("SELECT relname FROM pg_class WHERE relname IN ('new_pkey','new_uq') ORDER BY relname", []string{"relname"}, []string{"NAME"}, [][]any{{"new_pkey"}, {"new_uq"}}))
			run(fixture.Exec("INSERT INTO t VALUES(1,'a')", 1))
			run(fixture.ErrorDiagnostic("INSERT INTO t VALUES(1,'b')", fixture.UniqueReferenceDuplicate("t", "new_pkey", "Key (k)=(1) already exists.")))
			run(fixture.ErrorDiagnostic("INSERT INTO t VALUES(2,'a')", fixture.UniqueReferenceDuplicate("t", "new_uq", "Key (payload)=(a) already exists.")))

			run(fixture.Exec("CREATE TABLE pt(k INT, u INT, CONSTRAINT old_pt_pkey PRIMARY KEY(k), CONSTRAINT old_pt_uq UNIQUE(k,u)) PARTITION BY RANGE(k)", 0))
			run(fixture.Exec("CREATE TABLE pt_1 PARTITION OF pt FOR VALUES FROM (0) TO (10)", 0))
			run(fixture.Exec("DO $$ BEGIN ALTER TABLE pt RENAME CONSTRAINT old_pt_pkey TO new_pt_pkey; END $$", 0))
			run(fixture.Exec("DO $$ BEGIN EXECUTE format('ALTER TABLE %I RENAME CONSTRAINT %I TO %I', 'pt', 'old_pt_uq', 'new_pt_uq'); END $$", 0))
			run(fixture.Select("SELECT conname,contype FROM pg_constraint WHERE conrelid='pt'::regclass AND contype IN ('p','u') ORDER BY conname", []string{"conname", "contype"}, []string{"NAME", "CHAR"}, [][]any{{"new_pt_pkey", "p"}, {"new_pt_uq", "u"}}))
			run(fixture.Select("SELECT conname FROM pg_constraint WHERE conname IN ('old_pt_pkey','old_pt_uq')", []string{"conname"}, []string{"NAME"}, nil))
			run(fixture.Select("SELECT relname FROM pg_class WHERE relname IN ('old_pt_pkey','old_pt_uq')", []string{"relname"}, []string{"NAME"}, nil))
			run(fixture.Select("SELECT relname FROM pg_class WHERE relname IN ('new_pt_pkey','new_pt_uq') ORDER BY relname", []string{"relname"}, []string{"NAME"}, [][]any{{"new_pt_pkey"}, {"new_pt_uq"}}))
			run(fixture.Exec("INSERT INTO pt VALUES(1,1)", 1))
			run(fixture.ErrorDiagnostic("INSERT INTO pt VALUES(1,2)", fixture.UniqueReferenceDuplicate("pt_1", "pt_1_pkey", "Key (k)=(1) already exists.")))
		})
	})

	t.Run("schema_and_search_path", func(t *testing.T) {
		fixture.SchemaReferenceCleanup(t, "ren_ns", "ren_ns2")
		constraintRenameScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			run(fixture.Exec("CREATE SCHEMA ren_ns", 0))
			run(fixture.Exec("CREATE TABLE ren_ns.t(k INT, CONSTRAINT old UNIQUE(k))", 0))
			run(fixture.Exec("DO $$ BEGIN ALTER TABLE ren_ns.t RENAME CONSTRAINT old TO qualified_new; END $$", 0))
			run(fixture.Select("SELECT conname FROM pg_constraint WHERE conrelid='ren_ns.t'::regclass ORDER BY conname", []string{"conname"}, []string{"NAME"}, [][]any{{"qualified_new"}}))
			run(fixture.Exec("CREATE SCHEMA ren_ns2", 0))
			run(fixture.Exec("CREATE TABLE ren_ns2.t(k INT, CONSTRAINT old UNIQUE(k))", 0))
			run(fixture.Exec("SET search_path TO ren_ns2", 0))
			run(fixture.Exec("DO $$ BEGIN EXECUTE format('ALTER TABLE %I RENAME CONSTRAINT %I TO %I', 't', 'old', 'path_new'); END $$", 0))
			run(fixture.Select("SELECT conname FROM pg_constraint WHERE conrelid='ren_ns2.t'::regclass ORDER BY conname", []string{"conname"}, []string{"NAME"}, [][]any{{"path_new"}}))
			run(fixture.Select("SELECT conname FROM pg_constraint WHERE conname='old' AND conrelid IN ('ren_ns.t'::regclass,'ren_ns2.t'::regclass)", []string{"conname"}, []string{"NAME"}, nil))
		})
	})

	for _, dynamic := range []bool{false, true} {
		t.Run(map[bool]string{false: "static_failure", true: "execute_failure"}[dynamic], func(t *testing.T) {
			constraintRenameScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
				run(fixture.Exec("CREATE TABLE t(k INT, CONSTRAINT old_pkey PRIMARY KEY(k))", 0))
				before := constraintRenameCapture(t, p, c, "old_pkey", true)
				failing := "ALTER TABLE t RENAME CONSTRAINT missing TO impossible"
				block := "DO $$\nBEGIN\n  ALTER TABLE t RENAME CONSTRAINT old_pkey TO mid_pkey;\n  " + failing + ";\nEND $$"
				context := "SQL statement \"" + failing + "\"\nPL/pgSQL function inline_code_block line 4 at SQL statement"
				if dynamic {
					first := "ALTER TABLE t RENAME CONSTRAINT old_pkey TO mid_pkey"
					block = "DO $$\nBEGIN\n  EXECUTE '" + first + "';\n  EXECUTE '" + failing + "';\nEND $$"
					context = "SQL statement \"" + failing + "\"\nPL/pgSQL function inline_code_block line 4 at EXECUTE"
				}
				want := constraintRenameError("42704", `constraint "missing" for table "t" does not exist`)
				want.Context = context
				run(fixture.ErrorDiagnostic(block, want))
				if got := constraintRenameCapture(t, p, c, "old_pkey", true); got != before {
					t.Fatal("failed DO block published earlier rename", before, got)
				}
				run(fixture.Select("SELECT conname FROM pg_constraint WHERE conname='mid_pkey'", []string{"conname"}, []string{"NAME"}, nil))
				run(fixture.Select("SELECT relname FROM pg_class WHERE relname='mid_pkey'", []string{"relname"}, []string{"NAME"}, nil))
			})
		})
	}

	t.Run("rename_table_and_index", func(t *testing.T) {
		constraintRenameScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			run(fixture.Exec("CREATE TABLE rt(k INT, CONSTRAINT old_rt_pkey PRIMARY KEY(k))", 0))
			run(fixture.Exec("DO $$ BEGIN EXECUTE 'ALTER TABLE rt RENAME TO rt_new'; END $$", 0))
			run(fixture.Select("SELECT relname FROM pg_class WHERE relname IN ('rt','rt_new') ORDER BY relname", []string{"relname"}, []string{"NAME"}, [][]any{{"rt_new"}}))
			run(fixture.Exec("CREATE INDEX old_rt_idx ON rt_new(k)", 0))
			run(fixture.Exec("DO $$ BEGIN ALTER INDEX old_rt_idx RENAME TO new_rt_idx; END $$", 0))
			run(fixture.Select("SELECT relname FROM pg_class WHERE relname IN ('old_rt_idx','new_rt_idx') ORDER BY relname", []string{"relname"}, []string{"NAME"}, [][]any{{"new_rt_idx"}}))
		})
	})

	t.Run("migration_shape", func(t *testing.T) {
		constraintRenameScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			run(fixture.Exec("CREATE TABLE mig_to_task(id BIGINT NOT NULL, CONSTRAINT mig_to_task_pkey PRIMARY KEY(id), CONSTRAINT mig_to_task_attach_bound CHECK (id >= 0))", 0))
			run(fixture.Exec("CREATE TABLE mig_to_task_partitioned(id BIGINT NOT NULL, CONSTRAINT mig_to_task_partitioned_pkey PRIMARY KEY(id)) PARTITION BY RANGE(id)", 0))
			run(fixture.Exec(`DO $$
DECLARE
    legacy_primary_key_name TEXT := (
        SELECT conname FROM pg_constraint
        WHERE conrelid = 'mig_to_task'::regclass AND contype = 'p'
    );
    legacy_partition_name TEXT := 'mig_to_task_20261215';
BEGIN
    IF legacy_primary_key_name IS NOT NULL THEN
        EXECUTE format('ALTER TABLE mig_to_task RENAME CONSTRAINT %I TO %I', legacy_primary_key_name, legacy_partition_name || '_pkey');
    END IF;
    EXECUTE format('ALTER TABLE mig_to_task RENAME TO %I', legacy_partition_name);
    EXECUTE format('ALTER TABLE mig_to_task_partitioned ATTACH PARTITION %I FOR VALUES FROM (%s) TO (%s)', legacy_partition_name, '0', '10');
    EXECUTE format('ALTER TABLE %I DROP CONSTRAINT mig_to_task_attach_bound', legacy_partition_name);
END $$`, 0))
			run(fixture.Select("SELECT conname,contype FROM pg_constraint WHERE conrelid='mig_to_task_20261215'::regclass AND contype='p'", []string{"conname", "contype"}, []string{"NAME", "CHAR"}, [][]any{{"mig_to_task_20261215_pkey", "p"}}))
			run(fixture.Select("SELECT conname FROM pg_constraint WHERE conname='mig_to_task_pkey'", []string{"conname"}, []string{"NAME"}, nil))
			run(fixture.Select("SELECT relname FROM pg_class WHERE relname='mig_to_task_20261215_pkey'", []string{"relname"}, []string{"NAME"}, [][]any{{"mig_to_task_20261215_pkey"}}))
		})
	})
}
