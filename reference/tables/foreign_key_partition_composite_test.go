package reference_test

import (
	"bytes"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceForeignKeyPartitionComposite(t *testing.T) {
	t.Run("reduced", testForeignKeyPartitionCompositeReduced)
	t.Run("drop_provenance", testForeignKeyPartitionCompositeDropProvenance)
	t.Run("hatchet_shape", testForeignKeyPartitionCompositeHatchetShape)
	t.Run("hash_parent_order", testForeignKeyPartitionCompositeHashParentOrder)
}

func testForeignKeyPartitionCompositeDropProvenance(t *testing.T) {
	foreignKeyScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
		for _, q := range []string{
			"CREATE TABLE fk_drop_audit(classid oid,objid oid,objsubid int,original bool,normal bool,object_type text,schema_name text,object_name text,object_identity text,address_names text[],address_args text[])",
			"CREATE FUNCTION fk_drop_audit_fn() RETURNS event_trigger LANGUAGE plpgsql AS $$ BEGIN INSERT INTO fk_drop_audit SELECT classid,objid,objsubid,original,normal,object_type,schema_name,object_name,object_identity,address_names,address_args FROM pg_event_trigger_dropped_objects(); END $$",
			"CREATE EVENT TRIGGER fk_drop_audit_et ON sql_drop WHEN TAG IN ('ALTER TABLE') EXECUTE FUNCTION fk_drop_audit_fn()",
			"CREATE TABLE fk_drop_p (tenant_id int, id bigint, PRIMARY KEY (tenant_id,id)) PARTITION BY RANGE(id)",
			"CREATE TABLE fk_drop_p1 PARTITION OF fk_drop_p FOR VALUES FROM (0) TO (100)",
			"CREATE TABLE fk_drop_c (tenant_id int, payload_id bigint, CONSTRAINT fk_drop FOREIGN KEY (payload_id,tenant_id) REFERENCES fk_drop_p(id,tenant_id) ON DELETE CASCADE) PARTITION BY HASH(tenant_id)",
			"CREATE TABLE fk_drop_c1 PARTITION OF fk_drop_c FOR VALUES WITH (MODULUS 2, REMAINDER 0)",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Exec("ALTER TABLE fk_drop_c DROP CONSTRAINT fk_drop", 0))
		run(fixture.Select(`SELECT classid::int AS classid,original,normal,object_type,object_identity
FROM fk_drop_audit WHERE classid=2606 ORDER BY original DESC,object_identity`,
			[]string{"classid", "original", "normal", "object_type", "object_identity"},
			[]string{"INT4", "BOOL", "BOOL", "TEXT", "TEXT"},
			[][]any{
				{int64(2606), true, false, "table constraint", "fk_drop on public.fk_drop_c"},
				{int64(2606), false, false, "table constraint", "fk_drop on public.fk_drop_c1"},
				{int64(2606), false, false, "table constraint", "fk_drop_1 on public.fk_drop_c"},
			}))
		run(fixture.Select(`SELECT original,normal,count(*)::int AS n
FROM fk_drop_audit WHERE classid=2620 GROUP BY original,normal ORDER BY original,normal`,
			[]string{"original", "normal", "n"}, []string{"BOOL", "BOOL", "INT4"},
			[][]any{{false, false, int64(8)}}))
	})
}

func testForeignKeyPartitionCompositeReduced(t *testing.T) {
	foreignKeyScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
		run(fixture.Exec("CREATE TABLE payload (tenant_id int, id bigint, PRIMARY KEY (tenant_id,id)) PARTITION BY RANGE (id)", 0))
		run(fixture.Exec("CREATE TABLE wal (tenant_id int, payload_id bigint, FOREIGN KEY (payload_id,tenant_id) REFERENCES payload (id,tenant_id) ON DELETE CASCADE) PARTITION BY HASH (tenant_id)", 0))
		run(fixture.Select(`SELECT c.conname,c.contype,c.confupdtype,c.confdeltype,c.conkey::text,c.confkey::text,
c.confrelid='payload'::regclass AS target,c.conindid='payload_pkey'::regclass AS support,c.conparentid=0::oid AS root
FROM pg_constraint c WHERE c.conrelid='wal'::regclass AND c.contype='f' ORDER BY c.conname`,
			[]string{"conname", "contype", "confupdtype", "confdeltype", "conkey", "confkey", "target", "support", "root"},
			[]string{"NAME", "CHAR", "CHAR", "CHAR", "TEXT", "TEXT", "BOOL", "BOOL", "BOOL"},
			[][]any{{"wal_payload_id_tenant_id_fkey", "f", "a", "c", "{2,1}", "{2,1}", true, true, true}}))
		run(fixture.Exec("ALTER TABLE wal DROP CONSTRAINT wal_payload_id_tenant_id_fkey", 0))
		run(fixture.Select("SELECT count(*)::int AS n FROM pg_constraint WHERE conrelid='wal'::regclass AND contype='f'",
			[]string{"n"}, []string{"INT4"}, [][]any{{int64(0)}}))
		run(fixture.Exec("CREATE TABLE wal_h0 PARTITION OF wal FOR VALUES WITH (MODULUS 1, REMAINDER 0)", 0))
		run(fixture.Exec("INSERT INTO wal VALUES (1,999)", 1))
	})
}

func testForeignKeyPartitionCompositeHatchetShape(t *testing.T) {
	foreignKeyScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
		for _, q := range []string{
			"CREATE TABLE fk_comp_p (tenant_id int, id bigint, kind int, seq int, PRIMARY KEY (tenant_id,id,kind,seq)) PARTITION BY RANGE (id)",
			"CREATE TABLE fk_comp_p_high PARTITION OF fk_comp_p FOR VALUES FROM (100) TO (MAXVALUE)",
			"CREATE TABLE fk_comp_p_low PARTITION OF fk_comp_p FOR VALUES FROM (MINVALUE) TO (10)",
			"CREATE TABLE fk_comp_p_default PARTITION OF fk_comp_p DEFAULT",
			"CREATE TABLE fk_comp_p_mid PARTITION OF fk_comp_p FOR VALUES FROM (20) TO (30)",
			"CREATE TABLE fk_comp_c (tenant_id int, payload_id bigint, kind int, seq int, CONSTRAINT fk_comp FOREIGN KEY (payload_id,tenant_id,kind,seq) REFERENCES fk_comp_p (id,tenant_id,kind,seq) ON DELETE CASCADE) PARTITION BY HASH (tenant_id)",
			"CREATE TABLE fk_comp_c_m8r4 PARTITION OF fk_comp_c FOR VALUES WITH (MODULUS 8, REMAINDER 4)",
			"CREATE TABLE fk_comp_c_m4r2 PARTITION OF fk_comp_c FOR VALUES WITH (MODULUS 4, REMAINDER 2)",
			"CREATE TABLE fk_comp_c_m2r1 PARTITION OF fk_comp_c FOR VALUES WITH (MODULUS 2, REMAINDER 1)",
		} {
			run(fixture.Exec(q, 0))
		}
		const root = `(SELECT oid FROM pg_constraint WHERE conrelid='fk_comp_c'::regclass AND conname='fk_comp' AND conparentid=0)`
		run(fixture.Select(`SELECT c.conname,c.conkey::text,c.confkey::text,
c.confrelid='fk_comp_p'::regclass AS target,c.conindid='fk_comp_p_pkey'::regclass AS support,c.conparentid=0::oid AS root
FROM pg_constraint c WHERE c.conrelid='fk_comp_c'::regclass AND c.conname='fk_comp' AND c.conparentid=0`,
			[]string{"conname", "conkey", "confkey", "target", "support", "root"},
			[]string{"NAME", "TEXT", "TEXT", "BOOL", "BOOL", "BOOL"},
			[][]any{{"fk_comp", "{2,1,3,4}", "{2,1,3,4}", true, true, true}}))
		actionQuery := `SELECT c.conname,r.relname,i.relname,c.conkey::text,c.confkey::text
FROM pg_constraint c JOIN pg_class r ON r.oid=c.confrelid JOIN pg_class i ON i.oid=c.conindid
WHERE c.conrelid='fk_comp_c'::regclass AND c.conparentid<>0 ORDER BY c.conname`
		actionCols := []string{"conname", "relname", "relname", "conkey", "confkey"}
		actionTypes := []string{"NAME", "NAME", "NAME", "TEXT", "TEXT"}
		initialActions := [][]any{
			{"fk_comp_1", "fk_comp_p_low", "fk_comp_p_low_pkey", "{2,1,3,4}", "{2,1,3,4}"},
			{"fk_comp_2", "fk_comp_p_mid", "fk_comp_p_mid_pkey", "{2,1,3,4}", "{2,1,3,4}"},
			{"fk_comp_3", "fk_comp_p_high", "fk_comp_p_high_pkey", "{2,1,3,4}", "{2,1,3,4}"},
			{"fk_comp_4", "fk_comp_p_default", "fk_comp_p_default_pkey", "{2,1,3,4}", "{2,1,3,4}"},
		}
		run(fixture.Select(actionQuery, actionCols, actionTypes, initialActions))
		checkQuery := `SELECT c.conrelid::regclass::text AS owner,c.conname,c.confrelid::regclass::text AS target,i.relname AS support,c.conkey::text,c.confkey::text
FROM pg_constraint c JOIN pg_class i ON i.oid=c.conindid
WHERE c.conparentid=` + root + ` AND c.conrelid<>'fk_comp_c'::regclass ORDER BY c.conrelid::regclass::text`
		run(fixture.Select(checkQuery, []string{"owner", "conname", "target", "support", "conkey", "confkey"},
			[]string{"TEXT", "NAME", "TEXT", "NAME", "TEXT", "TEXT"}, [][]any{
				{"fk_comp_c_m2r1", "fk_comp", "fk_comp_p", "fk_comp_p_pkey", "{2,1,3,4}", "{2,1,3,4}"},
				{"fk_comp_c_m4r2", "fk_comp", "fk_comp_p", "fk_comp_p_pkey", "{2,1,3,4}", "{2,1,3,4}"},
				{"fk_comp_c_m8r4", "fk_comp", "fk_comp_p", "fk_comp_p_pkey", "{2,1,3,4}", "{2,1,3,4}"},
			}))

		run(fixture.Exec("CREATE TABLE fk_comp_p_gap PARTITION OF fk_comp_p FOR VALUES FROM (10) TO (20)", 0))
		run(fixture.Exec("CREATE TABLE fk_comp_c_m8r0 PARTITION OF fk_comp_c FOR VALUES WITH (MODULUS 8, REMAINDER 0)", 0))
		run(fixture.Select(actionQuery, actionCols, actionTypes, append(initialActions, []any{"fk_comp_5", "fk_comp_p_gap", "fk_comp_p_gap_pkey", "{2,1,3,4}", "{2,1,3,4}"})))
		run(fixture.Select(checkQuery, []string{"owner", "conname", "target", "support", "conkey", "confkey"},
			[]string{"TEXT", "NAME", "TEXT", "NAME", "TEXT", "TEXT"}, [][]any{
				{"fk_comp_c_m2r1", "fk_comp", "fk_comp_p", "fk_comp_p_pkey", "{2,1,3,4}", "{2,1,3,4}"},
				{"fk_comp_c_m4r2", "fk_comp", "fk_comp_p", "fk_comp_p_pkey", "{2,1,3,4}", "{2,1,3,4}"},
				{"fk_comp_c_m8r0", "fk_comp", "fk_comp_p", "fk_comp_p_pkey", "{2,1,3,4}", "{2,1,3,4}"},
				{"fk_comp_c_m8r4", "fk_comp", "fk_comp_p", "fk_comp_p_pkey", "{2,1,3,4}", "{2,1,3,4}"},
			}))

		run(fixture.Exec("INSERT INTO fk_comp_p VALUES (3,5,7,9),(2,25,7,9),(17,105,7,9),(1,15,7,9)", 4))
		run(fixture.Exec("INSERT INTO fk_comp_c VALUES (3,5,7,9),(2,25,7,9),(17,105,7,9),(1,15,7,9)", 4))
		leafRows := func(table string, values ...[]any) fixture.Step {
			return fixture.Select("SELECT tenant_id,payload_id FROM "+table+" ORDER BY tenant_id,payload_id",
				[]string{"tenant_id", "payload_id"}, []string{"INT4", "INT8"}, values)
		}
		run(leafRows("fk_comp_c_m2r1", []any{int64(3), int64(5)}))
		run(leafRows("fk_comp_c_m4r2", []any{int64(2), int64(25)}))
		run(leafRows("fk_comp_c_m8r4", []any{int64(17), int64(105)}))
		run(leafRows("fk_comp_c_m8r0", []any{int64(1), int64(15)}))

		missingRoot := fixture.ForeignKeyFail("INSERT INTO fk_comp_c VALUES (3,999,7,9)",
			fixture.ForeignKeyChild("fk_comp_c_m2r1", "fk_comp", `Key (payload_id, tenant_id, kind, seq)=(999, 3, 7, 9) is not present in table "fk_comp_p".`), false)
		run(missingRoot)
		run(fixture.ForeignKeyFail("INSERT INTO fk_comp_c_m8r4 VALUES (17,888,7,9)",
			fixture.ForeignKeyChild("fk_comp_c_m8r4", "fk_comp", `Key (payload_id, tenant_id, kind, seq)=(888, 17, 7, 9) is not present in table "fk_comp_p".`), false))
		run(leafRows("fk_comp_c_m2r1", []any{int64(3), int64(5)}))
		run(leafRows("fk_comp_c_m8r4", []any{int64(17), int64(105)}))

		triggerCount := func(want int64) fixture.Step {
			return fixture.Select(`SELECT count(*) AS n FROM pg_trigger
WHERE tgrelid IN ('fk_comp_c'::regclass,'fk_comp_c_m2r1'::regclass,'fk_comp_c_m4r2'::regclass,'fk_comp_c_m8r0'::regclass,'fk_comp_c_m8r4'::regclass,
'fk_comp_p'::regclass,'fk_comp_p_low'::regclass,'fk_comp_p_mid'::regclass,'fk_comp_p_high'::regclass,'fk_comp_p_default'::regclass,'fk_comp_p_gap'::regclass)
AND tgname LIKE 'RI_ConstraintTrigger_%'`, []string{"n"}, []string{"INT8"}, [][]any{{want}})
		}
		run(triggerCount(22))
		run(fixture.ImplicitError("ALTER TABLE fk_comp_c DROP CONSTRAINT fk_comp, DROP CONSTRAINT fk_comp_missing",
			fixture.Diagnostic{Code: "42704", Message: `constraint "fk_comp_missing" of relation "fk_comp_c" does not exist`}))
		run(triggerCount(22))
		if !b.PG {
			archive := fixture.CheckDump(t, p)
			if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(archive)); err != nil {
				t.Fatal(err)
			}
			if redump := fixture.CheckDump(t, p); !bytes.Equal(archive, redump) {
				t.Fatal("replaying the composite partition foreign key changed the archive")
			}
			run(missingRoot)
			run(leafRows("fk_comp_c_m2r1", []any{int64(3), int64(5)}))
		}

		run(fixture.Exec("DELETE FROM fk_comp_p WHERE tenant_id > 0", 4))
		for _, leaf := range []string{"fk_comp_c_m2r1", "fk_comp_c_m4r2", "fk_comp_c_m8r4", "fk_comp_c_m8r0"} {
			run(leafRows(leaf))
		}
		run(fixture.Exec("ALTER TABLE fk_comp_c DROP CONSTRAINT fk_comp", 0))
		run(fixture.Select(`SELECT count(*)::int AS n FROM pg_constraint
WHERE contype='f' AND conrelid IN ('fk_comp_c'::regclass,'fk_comp_c_m2r1'::regclass,'fk_comp_c_m4r2'::regclass,'fk_comp_c_m8r4'::regclass,'fk_comp_c_m8r0'::regclass)`,
			[]string{"n"}, []string{"INT4"}, [][]any{{int64(0)}}))
		run(triggerCount(0))
		run(fixture.ImplicitError("ALTER TABLE fk_comp_c DROP CONSTRAINT fk_comp",
			fixture.Diagnostic{Code: "42704", Message: `constraint "fk_comp" of relation "fk_comp_c" does not exist`}))
		run(fixture.Exec("INSERT INTO fk_comp_c VALUES (3,999,7,9)", 1))
		run(leafRows("fk_comp_c_m2r1", []any{int64(3), int64(999)}))
	})
}

func testForeignKeyPartitionCompositeHashParentOrder(t *testing.T) {
	foreignKeyScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
		for _, q := range []string{
			"CREATE TABLE fk_hp (tenant_id int, id bigint, PRIMARY KEY (tenant_id,id)) PARTITION BY HASH (tenant_id)",
			"CREATE TABLE fk_hp_m8r4 PARTITION OF fk_hp FOR VALUES WITH (MODULUS 8, REMAINDER 4)",
			"CREATE TABLE fk_hp_m4r2 PARTITION OF fk_hp FOR VALUES WITH (MODULUS 4, REMAINDER 2)",
			"CREATE TABLE fk_hp_m2r1 PARTITION OF fk_hp FOR VALUES WITH (MODULUS 2, REMAINDER 1)",
			"CREATE TABLE fk_hc (tenant_id int, id bigint, CONSTRAINT fk_hc FOREIGN KEY (id,tenant_id) REFERENCES fk_hp (id,tenant_id) ON DELETE CASCADE) PARTITION BY HASH (tenant_id)",
			"CREATE TABLE fk_hc_m1 PARTITION OF fk_hc FOR VALUES WITH (MODULUS 1, REMAINDER 0)",
		} {
			run(fixture.Exec(q, 0))
		}
		actions := func(rows ...[]any) fixture.Step {
			return fixture.Select(`SELECT c.conname,r.relname FROM pg_constraint c JOIN pg_class r ON r.oid=c.confrelid
WHERE c.conrelid='fk_hc'::regclass AND c.conparentid<>0 ORDER BY c.conname`,
				[]string{"conname", "relname"}, []string{"NAME", "NAME"}, rows)
		}
		initial := [][]any{{"fk_hc_1", "fk_hp_m2r1"}, {"fk_hc_2", "fk_hp_m4r2"}, {"fk_hc_3", "fk_hp_m8r4"}}
		run(actions(initial...))
		run(fixture.Exec("CREATE TABLE fk_hp_m8r0 PARTITION OF fk_hp FOR VALUES WITH (MODULUS 8, REMAINDER 0)", 0))
		run(actions(append(initial, []any{"fk_hc_4", "fk_hp_m8r0"})...))
	})
}
