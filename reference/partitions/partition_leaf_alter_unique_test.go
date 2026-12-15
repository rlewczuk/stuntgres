package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferencePartitionLeafAlterUnique(t *testing.T) {
	for _, tc := range []struct {
		name string
		body func(*testing.T, *fixture.Pair, fixture.Backend, bool)
	}{
		{"reduced_repro", partitionLeafAlterUniqueRepro},
		{"generated_name", partitionLeafAlterUniqueGenerated},
		{"range_no_fk", partitionLeafAlterUniqueStrategy("range", false)},
		{"range_with_fk", partitionLeafAlterUniqueStrategy("range", true)},
		{"list_no_fk", partitionLeafAlterUniqueStrategy("list", false)},
		{"list_with_fk", partitionLeafAlterUniqueStrategy("list", true)},
		{"hash_no_fk", partitionLeafAlterUniqueStrategy("hash", false)},
		{"hash_with_fk", partitionLeafAlterUniqueStrategy("hash", true)},
		{"local_primary_key", partitionLeafAlterUniquePrimaryKey},
		{"using_index", partitionLeafAlterUniqueUsingIndex},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, route := range []struct {
				name     string
				prepared bool
			}{{"direct", false}, {"prepared", true}} {
				t.Run(route.name, func(t *testing.T) {
					fixture.RangePartitionScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
						tc.body(t, p, b, route.prepared)
					})
				})
			}
		})
	}
	t.Run("do_loop", func(t *testing.T) {
		fixture.RangePartitionScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			partitionLeafAlterUniqueDO(t, p, b)
		})
	})
}

func partitionLeafAlterUniqueRun(t *testing.T, p *fixture.Pair, b fixture.Backend, prepared bool) func(fixture.Step) {
	t.Helper()
	return func(s fixture.Step) {
		s.Prepared = prepared
		fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s)
	}
}

func partitionLeafAlterUniqueFacts(run func(fixture.Step), leaf, parent, name, kind string, primary bool, parentKey string) {
	run(fixture.Select("SELECT conname,contype,conislocal,coninhcount,conparentid=0::OID AS no_parent,conindid='"+name+"'::regclass::OID AS own_index,convalidated FROM pg_constraint WHERE conrelid='"+leaf+"'::regclass::OID AND conname='"+name+"'",
		[]string{"conname", "contype", "conislocal", "coninhcount", "no_parent", "own_index", "convalidated"},
		[]string{"NAME", "CHAR", "BOOL", "INT2", "BOOL", "BOOL", "BOOL"},
		[][]any{{name, kind, true, int64(0), true, true, true}}))
	run(fixture.Select("SELECT indisunique,indisprimary,indisvalid,indisready,indislive,indnullsnotdistinct FROM pg_index WHERE indexrelid='"+name+"'::regclass::OID",
		[]string{"indisunique", "indisprimary", "indisvalid", "indisready", "indislive", "indnullsnotdistinct"},
		[]string{"BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL"},
		[][]any{{true, primary, true, true, true, false}}))
	run(fixture.Select("SELECT i.relname,i.relkind,i.relispartition,t.relname FROM pg_class i JOIN pg_index x ON x.indexrelid=i.oid JOIN pg_class t ON t.oid=x.indrelid WHERE i.oid='"+name+"'::regclass::OID",
		[]string{"relname", "relkind", "relispartition", "relname"},
		[]string{"NAME", "CHAR", "BOOL", "NAME"},
		[][]any{{name, "i", false, leaf}}))
	var parentKeys [][]any
	if parentKey != "" {
		parentKeys = [][]any{{parentKey}}
	}
	run(fixture.Select("SELECT conname FROM pg_constraint WHERE conrelid='"+parent+"'::regclass::OID AND contype IN ('p','u') ORDER BY conname",
		[]string{"conname"}, []string{"NAME"}, parentKeys))
}

func partitionLeafAlterUniqueRows(run func(fixture.Step), table string, rows [][]any, columns, types []string) {
	run(fixture.Select("SELECT "+columnList(columns)+" FROM "+table+" ORDER BY "+columnList(columns),
		columns, types, rows))
}

func columnList(columns []string) string {
	out := columns[0]
	for _, column := range columns[1:] {
		out += "," + column
	}
	return out
}

func partitionLeafAlterUniqueRepro(t *testing.T, p *fixture.Pair, b fixture.Backend, prepared bool) {
	run := partitionLeafAlterUniqueRun(t, p, b, prepared)
	const leaf = "plu_payload_20260101"
	const parent = "plu_payload"
	const name = "plu_payload_20260101_external_id_uq"
	const external = "123e4567-e89b-12d3-a456-426614174000"
	run(fixture.Exec("CREATE TABLE "+parent+" (tenant_id uuid NOT NULL, id bigint NOT NULL, inserted_at timestamptz NOT NULL, PRIMARY KEY (tenant_id, inserted_at, id)) PARTITION BY RANGE (inserted_at)", 0))
	run(fixture.Exec("CREATE TABLE "+leaf+" PARTITION OF "+parent+" FOR VALUES FROM ('2026-01-01') TO ('2026-01-02')", 0))
	run(fixture.Exec("ALTER TABLE "+parent+" ADD COLUMN external_id uuid", 0))
	run(fixture.Exec("INSERT INTO "+leaf+" (tenant_id,id,inserted_at,external_id) VALUES ('11111111-1111-1111-1111-111111111111',1,'2026-01-01 01:00:00+00','"+external+"')", 1))
	run(fixture.Exec("ALTER TABLE "+leaf+" ADD CONSTRAINT "+name+" UNIQUE (external_id)", 0))
	partitionLeafAlterUniqueFacts(run, leaf, parent, name, "u", false, parent+"_pkey")
	partitionLeafAlterUniqueRows(run, leaf, [][]any{{int64(1), external}}, []string{"id", "external_id"}, []string{"INT8", "UUID"})
	run(fixture.PartitionConstraintDuplicate("INSERT INTO "+leaf+" (tenant_id,id,inserted_at,external_id) VALUES ('22222222-2222-2222-2222-222222222222',2,'2026-01-01 02:00:00+00','"+external+"')",
		leaf, name, "Key (external_id)=("+external+") already exists."))
}

func partitionLeafAlterUniqueGenerated(t *testing.T, p *fixture.Pair, b fixture.Backend, prepared bool) {
	run := partitionLeafAlterUniqueRun(t, p, b, prepared)
	const parent = "plu_gen_parent"
	const leaf = "plu_gen_leaf"
	const name = "plu_gen_leaf_payload_key"
	run(fixture.Exec("CREATE TABLE "+parent+" (k INT, payload INT) PARTITION BY RANGE (k)", 0))
	run(fixture.Exec("CREATE TABLE "+leaf+" PARTITION OF "+parent+" FOR VALUES FROM (0) TO (10)", 0))
	run(fixture.Exec("INSERT INTO "+leaf+" VALUES (1, 10)", 1))
	run(fixture.Exec("ALTER TABLE "+leaf+" ADD UNIQUE (payload)", 0))
	partitionLeafAlterUniqueFacts(run, leaf, parent, name, "u", false, "")
	partitionLeafAlterUniqueRows(run, leaf, [][]any{{int64(1), int64(10)}}, []string{"k", "payload"}, []string{"INT4", "INT4"})
	run(fixture.PartitionConstraintDuplicate("INSERT INTO "+parent+" VALUES (2, 10)", leaf, name, "Key (payload)=(10) already exists."))
}

func partitionLeafAlterUniqueStrategy(strategy string, withFK bool) func(*testing.T, *fixture.Pair, fixture.Backend, bool) {
	return func(t *testing.T, p *fixture.Pair, b fixture.Backend, prepared bool) {
		run := partitionLeafAlterUniqueRun(t, p, b, prepared)
		const parent = "plu_parent"
		const leaf = "plu_leaf"
		const name = "plu_leaf_payload_uq"
		definition := "CREATE TABLE " + parent + " (k INT, payload INT"
		if withFK {
			definition += ", PRIMARY KEY (k, payload)"
		}
		definition += ") PARTITION BY "
		var bound string
		switch strategy {
		case "range":
			definition += "RANGE (k)"
			bound = " FOR VALUES FROM (0) TO (10)"
		case "list":
			definition += "LIST (k)"
			bound = " FOR VALUES IN (1, 2)"
		case "hash":
			definition += "HASH (k)"
			bound = " FOR VALUES WITH (MODULUS 1, REMAINDER 0)"
		}
		run(fixture.Exec(definition, 0))
		run(fixture.Exec("CREATE TABLE "+leaf+" PARTITION OF "+parent+bound, 0))
		if withFK {
			run(fixture.Exec("CREATE TABLE plu_ref (rid INT, rk INT, rpayload INT, CONSTRAINT plu_ref_fk FOREIGN KEY (rk, rpayload) REFERENCES "+parent+" (k, payload) ON DELETE CASCADE) PARTITION BY RANGE (rid)", 0))
			run(fixture.Exec("CREATE TABLE plu_ref_leaf PARTITION OF plu_ref DEFAULT", 0))
		}
		run(fixture.Exec("INSERT INTO "+leaf+" VALUES (1, 10)", 1))
		if withFK {
			run(fixture.Exec("INSERT INTO plu_ref_leaf VALUES (1, 1, 10)", 1))
		}
		run(fixture.Exec("ALTER TABLE "+leaf+" ADD CONSTRAINT "+name+" UNIQUE (payload)", 0))
		parentKey := ""
		if withFK {
			parentKey = parent + "_pkey"
		}
		partitionLeafAlterUniqueFacts(run, leaf, parent, name, "u", false, parentKey)
		partitionLeafAlterUniqueRows(run, leaf, [][]any{{int64(1), int64(10)}}, []string{"k", "payload"}, []string{"INT4", "INT4"})
		run(fixture.PartitionConstraintDuplicate("INSERT INTO "+leaf+" VALUES (2, 10)", leaf, name, "Key (payload)=(10) already exists."))
		run(fixture.PartitionConstraintDuplicate("INSERT INTO "+parent+" VALUES (2, 10)", leaf, name, "Key (payload)=(10) already exists."))
		run(fixture.Exec("INSERT INTO "+parent+" VALUES (2, 20)", 1))
		partitionLeafAlterUniqueRows(run, parent, [][]any{{int64(1), int64(10)}, {int64(2), int64(20)}}, []string{"k", "payload"}, []string{"INT4", "INT4"})
		if !withFK {
			return
		}
		run(fixture.Exec("INSERT INTO plu_ref_leaf VALUES (2, 2, 20)", 1))
		missing := fixture.ImplicitError("INSERT INTO plu_ref_leaf VALUES (3, 5, 55)", fixture.Diagnostic{
			Code: "23503", Message: `insert or update on table "plu_ref_leaf" violates foreign key constraint "plu_ref_fk"`,
			Detail: `Key (rk, rpayload)=(5, 55) is not present in table "plu_parent".`, Schema: "public", Table: "plu_ref_leaf", Constraint: "plu_ref_fk",
		})
		missing.ErrorStage = "execute"
		run(missing)
	}
}

func partitionLeafAlterUniquePrimaryKey(t *testing.T, p *fixture.Pair, b fixture.Backend, prepared bool) {
	run := partitionLeafAlterUniqueRun(t, p, b, prepared)
	const parent = "plu_pk_parent"
	const leaf = "plu_pk_leaf"
	const name = "plu_pk_leaf_pk"
	run(fixture.Exec("CREATE TABLE "+parent+" (k INT, payload INT) PARTITION BY RANGE (k)", 0))
	run(fixture.Exec("CREATE TABLE "+leaf+" PARTITION OF "+parent+" FOR VALUES FROM (0) TO (10)", 0))
	run(fixture.Exec("INSERT INTO "+leaf+" VALUES (1, 10)", 1))
	run(fixture.Exec("ALTER TABLE "+leaf+" ADD CONSTRAINT "+name+" PRIMARY KEY (payload)", 0))
	partitionLeafAlterUniqueFacts(run, leaf, parent, name, "p", true, "")
	partitionLeafAlterUniqueRows(run, leaf, [][]any{{int64(1), int64(10)}}, []string{"k", "payload"}, []string{"INT4", "INT4"})
	run(fixture.Select("SELECT attnotnull FROM pg_attribute WHERE attrelid='"+leaf+"'::regclass::OID AND attname='payload'", []string{"attnotnull"}, []string{"BOOL"}, [][]any{{true}}))
	run(fixture.Select("SELECT attnotnull FROM pg_attribute WHERE attrelid='"+parent+"'::regclass::OID AND attname='payload'", []string{"attnotnull"}, []string{"BOOL"}, [][]any{{false}}))
	run(fixture.PartitionConstraintDuplicate("INSERT INTO "+leaf+" VALUES (2, 10)", leaf, name, "Key (payload)=(10) already exists."))
	run(fixture.ImplicitError("INSERT INTO "+leaf+" VALUES (2, NULL)", fixture.Diagnostic{
		Code: "23502", Message: `null value in column "payload" of relation "plu_pk_leaf" violates not-null constraint`,
		Detail: "Failing row contains (2, null).", Schema: "public", Table: leaf, Column: "payload",
	}))
}

func partitionLeafAlterUniqueUsingIndex(t *testing.T, p *fixture.Pair, b fixture.Backend, prepared bool) {
	run := partitionLeafAlterUniqueRun(t, p, b, prepared)
	const parent = "plu_ui_parent"
	const leaf = "plu_ui_leaf"
	const name = "plu_ui_uq"
	run(fixture.Exec("CREATE TABLE "+parent+" (k INT, payload INT, external_id INT) PARTITION BY RANGE (k)", 0))
	run(fixture.Exec("CREATE TABLE "+leaf+" PARTITION OF "+parent+" FOR VALUES FROM (0) TO (10)", 0))
	run(fixture.Exec("INSERT INTO "+leaf+" VALUES (1, 10, 100)", 1))
	run(fixture.Exec("CREATE UNIQUE INDEX plu_ui_idx ON "+leaf+" (external_id)", 0))
	run(fixture.Exec("ALTER TABLE "+leaf+" ADD CONSTRAINT "+name+" UNIQUE USING INDEX plu_ui_idx", 0))
	partitionLeafAlterUniqueFacts(run, leaf, parent, name, "u", false, "")
	run(fixture.Select("SELECT relname FROM pg_class WHERE relname='plu_ui_idx'", []string{"relname"}, []string{"NAME"}, nil))
	partitionLeafAlterUniqueRows(run, leaf, [][]any{{int64(1), int64(10), int64(100)}}, []string{"k", "payload", "external_id"}, []string{"INT4", "INT4", "INT4"})
	run(fixture.PartitionConstraintDuplicate("INSERT INTO "+leaf+" VALUES (2, 20, 100)", leaf, name, "Key (external_id)=(100) already exists."))
}

func partitionLeafAlterUniqueDO(t *testing.T, p *fixture.Pair, b fixture.Backend) {
	run := partitionLeafAlterUniqueRun(t, p, b, false)
	const parent = "plu_do_payload"
	const first = "plu_do_leaf_a"
	const second = "plu_do_leaf_b"
	const external = "123e4567-e89b-12d3-a456-426614174000"
	run(fixture.Exec("CREATE TABLE "+parent+" (tenant_id uuid NOT NULL, id bigint NOT NULL, inserted_at timestamptz NOT NULL, PRIMARY KEY (tenant_id, inserted_at, id)) PARTITION BY RANGE (inserted_at)", 0))
	run(fixture.Exec("CREATE TABLE "+first+" PARTITION OF "+parent+" FOR VALUES FROM ('2026-01-01') TO ('2026-01-02')", 0))
	run(fixture.Exec("CREATE TABLE "+second+" PARTITION OF "+parent+" FOR VALUES FROM ('2026-01-02') TO ('2026-01-03')", 0))
	run(fixture.Exec("ALTER TABLE "+parent+" ADD COLUMN external_id uuid", 0))
	run(fixture.Exec("INSERT INTO "+first+" (tenant_id,id,inserted_at,external_id) VALUES ('11111111-1111-1111-1111-111111111111',1,'2026-01-01 01:00:00+00','"+external+"')", 1))
	run(fixture.Exec("INSERT INTO "+second+" (tenant_id,id,inserted_at,external_id) VALUES ('11111111-1111-1111-1111-111111111111',2,'2026-01-02 01:00:00+00','aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa')", 1))
	run(fixture.Exec(`DO $$
DECLARE
  part text;
BEGIN
  FOR part IN SELECT c.relname FROM pg_class c WHERE c.relname IN ('plu_do_leaf_a','plu_do_leaf_b') ORDER BY c.relname
  LOOP
    EXECUTE format('ALTER TABLE %I ADD CONSTRAINT %I UNIQUE (external_id)', part, part || '_external_id_uq');
  END LOOP;
END$$`, 0))
	partitionLeafAlterUniqueFacts(run, first, parent, first+"_external_id_uq", "u", false, parent+"_pkey")
	partitionLeafAlterUniqueFacts(run, second, parent, second+"_external_id_uq", "u", false, parent+"_pkey")
	run(fixture.PartitionConstraintDuplicate("INSERT INTO "+first+" (tenant_id,id,inserted_at,external_id) VALUES ('22222222-2222-2222-2222-222222222222',3,'2026-01-01 02:00:00+00','"+external+"')",
		first, first+"_external_id_uq", "Key (external_id)=("+external+") already exists."))
	run(fixture.Exec("INSERT INTO "+second+" (tenant_id,id,inserted_at,external_id) VALUES ('22222222-2222-2222-2222-222222222222',4,'2026-01-02 02:00:00+00','"+external+"')", 1))
	run(fixture.Select("SELECT id,external_id FROM "+parent+" ORDER BY inserted_at,id",
		[]string{"id", "external_id"}, []string{"INT8", "UUID"},
		[][]any{{int64(1), external}, {int64(2), "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"}, {int64(4), external}}))
}
