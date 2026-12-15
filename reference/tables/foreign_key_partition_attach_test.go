package reference_test

import (
	"bytes"
	"context"
	"fmt"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceForeignKeyPartitionAttach(t *testing.T) {
	t.Run("reduced_direct", func(t *testing.T) { foreignKeyPartitionAttachReduced(t, false) })
	t.Run("reduced_prepared", func(t *testing.T) { foreignKeyPartitionAttachReduced(t, true) })
	t.Run("referenced", testForeignKeyPartitionAttachReferenced)
	t.Run("nonempty", testForeignKeyPartitionAttachNonEmpty)
	t.Run("sequential", testForeignKeyPartitionAttachSequential)
	t.Run("roots", testForeignKeyPartitionAttachRoots)
	t.Run("create_column", testForeignKeyPartitionAttachCreateColumn)
	t.Run("hatchet_shape", testForeignKeyPartitionAttachHatchetShape)
	t.Run("drop", testForeignKeyPartitionAttachDrop)
	t.Run("archive", testForeignKeyPartitionAttachArchive)
	t.Run("boundaries", testForeignKeyPartitionAttachBoundaries)
	t.Run("eligibility", testForeignKeyPartitionAttachEligibility)
	t.Run("locks", testForeignKeyPartitionAttachLocks)
}

func foreignKeyPartitionAttachReduced(t *testing.T, prepared bool) {
	t.Helper()
	foreignKeyScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
		do := func(s fixture.Step) {
			s.Prepared = prepared
			run(s)
		}
		for _, q := range []string{
			"CREATE TABLE payload (tenant_id int, id bigint, PRIMARY KEY (tenant_id,id)) PARTITION BY RANGE (id)",
			"CREATE TABLE payload_0 PARTITION OF payload FOR VALUES FROM (0) TO (1000)",
			"CREATE TABLE wal (tenant_id int, payload_id bigint, CONSTRAINT wal_fk FOREIGN KEY (payload_id,tenant_id) REFERENCES payload (id,tenant_id) ON DELETE CASCADE) PARTITION BY HASH (tenant_id)",
			"CREATE TABLE wal_0 (LIKE wal INCLUDING INDEXES)",
			"ALTER TABLE wal ATTACH PARTITION wal_0 FOR VALUES WITH (MODULUS 4, REMAINDER 0)",
		} {
			do(fixture.Exec(q, 0))
		}
		do(fixture.Select(`SELECT c.conrelid::regclass::text AS owner,c.conname::text AS conname,c.contype::text AS contype,
c.conkey::text AS conkey,c.confkey::text AS confkey,c.confrelid::regclass::text AS target,
c.conindid::regclass::text AS backing,c.conparentid=0::oid AS root,c.conislocal,c.coninhcount,
c.confupdtype::text AS upd,c.confdeltype::text AS del
FROM pg_constraint c
WHERE c.conrelid IN ('payload'::regclass,'payload_0'::regclass,'wal'::regclass,'wal_0'::regclass) AND c.contype='f'
ORDER BY owner,conname`,
			[]string{"owner", "conname", "contype", "conkey", "confkey", "target", "backing", "root", "conislocal", "coninhcount", "upd", "del"},
			[]string{"TEXT", "TEXT", "TEXT", "TEXT", "TEXT", "TEXT", "TEXT", "BOOL", "BOOL", "INT2", "TEXT", "TEXT"},
			[][]any{
				{"wal", "wal_fk", "f", "{2,1}", "{2,1}", "payload", "payload_pkey", true, true, int64(0), "a", "c"},
				{"wal", "wal_fk_1", "f", "{2,1}", "{2,1}", "payload_0", "payload_0_pkey", false, false, int64(1), "a", "c"},
				{"wal_0", "wal_fk", "f", "{2,1}", "{2,1}", "payload", "payload_pkey", false, false, int64(1), "a", "c"},
			}))
		do(fixture.Select(`SELECT c.conrelid::regclass::text AS owner,c.conname::text AS conname,
p.conrelid::regclass::text AS parent_owner,p.conname::text AS parent_name
FROM pg_constraint c JOIN pg_constraint p ON p.oid=c.conparentid
WHERE c.conrelid IN ('wal'::regclass,'wal_0'::regclass) AND c.contype='f'
ORDER BY owner,conname`,
			[]string{"owner", "conname", "parent_owner", "parent_name"},
			[]string{"TEXT", "TEXT", "TEXT", "TEXT"},
			[][]any{
				{"wal", "wal_fk_1", "wal", "wal_fk"},
				{"wal_0", "wal_fk", "wal", "wal_fk"},
			}))
		do(fixture.Select(`SELECT tgrelid::regclass::text AS owner,tgtype,tgfoid::regproc::text AS fn,
tgparentid<>0::oid AS child,count(*)::int AS n
FROM pg_trigger
WHERE tgrelid IN ('payload'::regclass,'payload_0'::regclass,'wal'::regclass,'wal_0'::regclass)
  AND tgname LIKE 'RI_ConstraintTrigger_%'
GROUP BY owner,tgtype,fn,child ORDER BY owner,tgtype,fn`,
			[]string{"owner", "tgtype", "fn", "child", "n"},
			[]string{"TEXT", "INT2", "TEXT", "BOOL", "INT4"},
			[][]any{
				{"payload", int64(9), "\"RI_FKey_cascade_del\"", false, int64(1)},
				{"payload", int64(17), "\"RI_FKey_noaction_upd\"", false, int64(1)},
				{"payload_0", int64(9), "\"RI_FKey_cascade_del\"", true, int64(1)},
				{"payload_0", int64(17), "\"RI_FKey_noaction_upd\"", true, int64(1)},
				{"wal", int64(5), "\"RI_FKey_check_ins\"", false, int64(1)},
				{"wal", int64(17), "\"RI_FKey_check_upd\"", false, int64(1)},
				{"wal_0", int64(5), "\"RI_FKey_check_ins\"", true, int64(1)},
				{"wal_0", int64(17), "\"RI_FKey_check_upd\"", true, int64(1)},
			}))
		do(fixture.Exec("INSERT INTO payload VALUES (1,500)", 1))
		do(fixture.Exec("INSERT INTO wal VALUES (1,500)", 1))
		do(fixture.Select("SELECT tenant_id,payload_id FROM wal_0", []string{"tenant_id", "payload_id"}, []string{"INT4", "INT8"},
			[][]any{{int64(1), int64(500)}}))
		missing := fixture.ForeignKeyChild("wal_0", "wal_fk", `Key (payload_id, tenant_id)=(999, 1) is not present in table "payload".`)
		do(fixture.ForeignKeyFail("INSERT INTO wal VALUES (1,999)", missing, false))
		do(fixture.Exec("DELETE FROM payload WHERE tenant_id=1 AND id=500", 1))
		do(fixture.Select("SELECT count(*)::int AS n FROM wal_0", []string{"n"}, []string{"INT4"}, [][]any{{int64(0)}}))
	})
}

func testForeignKeyPartitionAttachReferenced(t *testing.T) {
	foreignKeyScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
		for _, q := range []string{
			"CREATE TABLE rp (tenant_id int, id bigint, PRIMARY KEY (tenant_id,id)) PARTITION BY RANGE (id)",
			"CREATE TABLE rp0 PARTITION OF rp FOR VALUES FROM (0) TO (100)",
			"CREATE TABLE rc (tenant_id int, payload_id bigint, CONSTRAINT rfk FOREIGN KEY (payload_id,tenant_id) REFERENCES rp (id,tenant_id) ON DELETE CASCADE) PARTITION BY HASH (tenant_id)",
			"CREATE TABLE rc0 PARTITION OF rc FOR VALUES WITH (MODULUS 2, REMAINDER 0)",
			"CREATE TABLE rp1 (tenant_id int, id bigint, PRIMARY KEY (tenant_id,id))",
			"ALTER TABLE rp ATTACH PARTITION rp1 FOR VALUES FROM (100) TO (200)",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Select(`SELECT c.conrelid::regclass::text AS owner,c.conname::text AS conname,
c.confrelid::regclass::text AS target,c.conindid::regclass::text AS backing,c.conparentid=0::oid AS root,
c.conislocal,c.coninhcount
FROM pg_constraint c WHERE c.conrelid IN ('rc'::regclass,'rc0'::regclass) AND c.contype='f'
ORDER BY owner,conname`,
			[]string{"owner", "conname", "target", "backing", "root", "conislocal", "coninhcount"},
			[]string{"TEXT", "TEXT", "TEXT", "TEXT", "BOOL", "BOOL", "INT2"},
			[][]any{
				{"rc", "rfk", "rp", "rp_pkey", true, true, int64(0)},
				{"rc", "rfk_1", "rp0", "rp0_pkey", false, false, int64(1)},
				{"rc", "rfk_2", "rp1", "rp1_pkey", false, false, int64(1)},
				{"rc0", "rfk", "rp", "rp_pkey", false, false, int64(1)},
			}))
		run(fixture.Select(`SELECT tgtype,tgfoid::regproc::text AS fn,tgparentid<>0::oid AS child
FROM pg_trigger WHERE tgrelid='rp1'::regclass AND tgname LIKE 'RI_ConstraintTrigger_%' ORDER BY tgtype`,
			[]string{"tgtype", "fn", "child"}, []string{"INT2", "TEXT", "BOOL"},
			[][]any{{int64(9), "\"RI_FKey_cascade_del\"", true}, {int64(17), "\"RI_FKey_noaction_upd\"", true}}))
		run(fixture.Exec("INSERT INTO rp VALUES (1,150)", 1))
		run(fixture.Exec("INSERT INTO rc VALUES (1,150)", 1))
		run(fixture.Select("SELECT tenant_id,payload_id FROM rc0", []string{"tenant_id", "payload_id"}, []string{"INT4", "INT8"},
			[][]any{{int64(1), int64(150)}}))
		run(fixture.Exec("DELETE FROM rp WHERE tenant_id=1 AND id=150", 1))
		run(fixture.Select("SELECT count(*)::int AS n FROM rc0", []string{"n"}, []string{"INT4"}, [][]any{{int64(0)}}))

		for _, q := range []string{
			"CREATE TABLE hp (id bigint PRIMARY KEY) PARTITION BY HASH (id)",
			"CREATE TABLE hp0 PARTITION OF hp FOR VALUES WITH (MODULUS 4, REMAINDER 0)",
			"CREATE TABLE hc (pid bigint, CONSTRAINT hfk FOREIGN KEY (pid) REFERENCES hp (id) ON DELETE CASCADE) PARTITION BY RANGE (pid)",
			"CREATE TABLE hc0 PARTITION OF hc FOR VALUES FROM (0) TO (10)",
			"CREATE TABLE hp1 (id bigint PRIMARY KEY)",
			"ALTER TABLE hp ATTACH PARTITION hp1 FOR VALUES WITH (MODULUS 4, REMAINDER 1)",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Select(`SELECT c.conrelid::regclass::text AS owner,c.conname::text AS conname,
c.confrelid::regclass::text AS target,c.conindid::regclass::text AS backing,c.conparentid=0::oid AS root
FROM pg_constraint c WHERE c.conrelid IN ('hc'::regclass,'hc0'::regclass) AND c.contype='f'
ORDER BY owner,conname`,
			[]string{"owner", "conname", "target", "backing", "root"}, []string{"TEXT", "TEXT", "TEXT", "TEXT", "BOOL"},
			[][]any{
				{"hc", "hfk", "hp", "hp_pkey", true},
				{"hc", "hfk_1", "hp0", "hp0_pkey", false},
				{"hc", "hfk_2", "hp1", "hp1_pkey", false},
				{"hc0", "hfk", "hp", "hp_pkey", false},
			}))
		run(fixture.Exec("INSERT INTO hp VALUES (3)", 1))
		run(fixture.Exec("INSERT INTO hc VALUES (3)", 1))
		run(fixture.Select("SELECT pid FROM hc0", []string{"pid"}, []string{"INT8"}, [][]any{{int64(3)}}))
		run(fixture.Exec("DELETE FROM hp WHERE id=3", 1))
		run(fixture.Select("SELECT count(*)::int AS n FROM hc0", []string{"n"}, []string{"INT4"}, [][]any{{int64(0)}}))

		for _, q := range []string{
			"CREATE TABLE lp (bucket text, id int, PRIMARY KEY (bucket,id)) PARTITION BY LIST (bucket)",
			"CREATE TABLE lp0 PARTITION OF lp FOR VALUES IN ('a')",
			"CREATE TABLE lc (bucket text, payload_id int, CONSTRAINT lfk FOREIGN KEY (payload_id,bucket) REFERENCES lp (id,bucket) ON DELETE CASCADE) PARTITION BY LIST (bucket)",
			"CREATE TABLE lc0 PARTITION OF lc FOR VALUES IN ('a')",
			"CREATE TABLE lc_b PARTITION OF lc FOR VALUES IN ('b')",
			"CREATE TABLE lp1 (bucket text, id int, PRIMARY KEY (bucket,id))",
			"ALTER TABLE lp ATTACH PARTITION lp1 FOR VALUES IN ('b')",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Select(`SELECT c.conrelid::regclass::text AS owner,c.conname::text AS conname,
c.confrelid::regclass::text AS target,c.conindid::regclass::text AS backing,c.conparentid=0::oid AS root
FROM pg_constraint c WHERE c.conrelid IN ('lc'::regclass,'lc0'::regclass,'lc_b'::regclass) AND c.contype='f'
ORDER BY owner,conname`,
			[]string{"owner", "conname", "target", "backing", "root"}, []string{"TEXT", "TEXT", "TEXT", "TEXT", "BOOL"},
			[][]any{
				{"lc", "lfk", "lp", "lp_pkey", true},
				{"lc", "lfk_1", "lp0", "lp0_pkey", false},
				{"lc", "lfk_2", "lp1", "lp1_pkey", false},
				{"lc0", "lfk", "lp", "lp_pkey", false},
				{"lc_b", "lfk", "lp", "lp_pkey", false},
			}))
		run(fixture.Exec("INSERT INTO lp VALUES ('b',1)", 1))
		run(fixture.Exec("INSERT INTO lc VALUES ('b',1)", 1))
		run(fixture.Select("SELECT bucket,payload_id FROM lc_b", []string{"bucket", "payload_id"}, []string{"TEXT", "INT4"},
			[][]any{{"b", int64(1)}}))
		run(fixture.Exec("DELETE FROM lp WHERE bucket='b' AND id=1", 1))
		run(fixture.Select("SELECT count(*)::int AS n FROM lc_b", []string{"n"}, []string{"INT4"}, [][]any{{int64(0)}}))
	})
}

func testForeignKeyPartitionAttachNonEmpty(t *testing.T) {
	foreignKeyScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
		for _, q := range []string{
			"CREATE TABLE tnp (tenant_id int, id bigint, PRIMARY KEY (tenant_id,id)) PARTITION BY RANGE (id)",
			"CREATE TABLE tnp0 PARTITION OF tnp FOR VALUES FROM (0) TO (100)",
			"CREATE TABLE tnc (tenant_id int, payload_id bigint, CONSTRAINT tnfk FOREIGN KEY (payload_id,tenant_id) REFERENCES tnp (id,tenant_id) ON DELETE CASCADE) PARTITION BY HASH (tenant_id)",
			"CREATE TABLE tnc0 PARTITION OF tnc FOR VALUES WITH (MODULUS 1, REMAINDER 0)",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Exec("INSERT INTO tnp VALUES (1,50)", 1))
		run(fixture.Exec("INSERT INTO tnc VALUES (1,50)", 1))
		for _, q := range []string{
			"CREATE TABLE tnp1 (tenant_id int, id bigint, PRIMARY KEY (tenant_id,id))",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Exec("INSERT INTO tnp1 VALUES (1,150)", 1))
		run(fixture.Exec("ALTER TABLE tnp ATTACH PARTITION tnp1 FOR VALUES FROM (100) TO (200)", 0))
		run(fixture.Select("SELECT tenant_id,id FROM tnp ORDER BY id", []string{"tenant_id", "id"}, []string{"INT4", "INT8"},
			[][]any{{int64(1), int64(50)}, {int64(1), int64(150)}}))
		run(fixture.Select("SELECT tenant_id,payload_id FROM tnc0", []string{"tenant_id", "payload_id"}, []string{"INT4", "INT8"},
			[][]any{{int64(1), int64(50)}}))

		for _, q := range []string{
			"CREATE TABLE trp (tenant_id int, id bigint, PRIMARY KEY (tenant_id,id)) PARTITION BY RANGE (id)",
			"CREATE TABLE trp0 PARTITION OF trp FOR VALUES FROM (0) TO (100)",
			"CREATE TABLE trc (tenant_id int, payload_id bigint, CONSTRAINT trfk FOREIGN KEY (payload_id,tenant_id) REFERENCES trp (id,tenant_id) ON DELETE CASCADE) PARTITION BY RANGE (payload_id)",
			"CREATE TABLE trc_ok (tenant_id int, payload_id bigint)",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Exec("INSERT INTO trp VALUES (1,7)", 1))
		run(fixture.Exec("INSERT INTO trc_ok VALUES (1,7)", 1))
		run(fixture.Exec("ALTER TABLE trc ATTACH PARTITION trc_ok FOR VALUES FROM (0) TO (100)", 0))
		run(fixture.Select("SELECT relispartition FROM pg_class WHERE oid='trc_ok'::regclass::oid",
			[]string{"relispartition"}, []string{"BOOL"}, [][]any{{true}}))
		run(fixture.Select("SELECT count(*)::int FROM pg_inherits WHERE inhrelid='trc_ok'::regclass::oid AND inhparent='trc'::regclass::oid",
			[]string{"count"}, []string{"INT4"}, [][]any{{int64(1)}}))
		run(fixture.Select("SELECT conname::text,conparentid<>0::oid AS clone FROM pg_constraint WHERE conrelid='trc_ok'::regclass::oid AND contype='f'",
			[]string{"conname", "clone"}, []string{"TEXT", "BOOL"}, [][]any{{"trfk", true}}))

		for _, q := range []string{
			"CREATE TABLE trc_bad (tenant_id int, payload_id bigint)",
			"CREATE INDEX trc_bad_idx ON trc_bad(tenant_id)",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Exec("INSERT INTO trc_bad VALUES (1,199)", 1))
		orphan := fixture.ForeignKeyChild("trc_bad", "trfk", `Key (payload_id, tenant_id)=(199, 1) is not present in table "trp".`)
		run(fixture.ImplicitError("ALTER TABLE trc ATTACH PARTITION trc_bad FOR VALUES FROM (100) TO (200)", orphan))
		run(fixture.Select("SELECT relispartition FROM pg_class WHERE oid='trc_bad'::regclass::oid", []string{"relispartition"}, []string{"BOOL"}, [][]any{{false}}))
		run(fixture.Select("SELECT count(*)::int FROM pg_inherits WHERE inhrelid='trc_bad'::regclass::oid", []string{"count"}, []string{"INT4"}, [][]any{{int64(0)}}))
		run(fixture.Select("SELECT count(*)::int FROM pg_constraint WHERE conrelid='trc_bad'::regclass::oid", []string{"count"}, []string{"INT4"}, [][]any{{int64(0)}}))
		run(fixture.Select("SELECT count(*)::int FROM pg_index WHERE indrelid='trc_bad'::regclass::oid AND indisvalid", []string{"count"}, []string{"INT4"}, [][]any{{int64(1)}}))
		run(fixture.Select("SELECT count(*)::int FROM trc_bad", []string{"count"}, []string{"INT4"}, [][]any{{int64(1)}}))

		for _, q := range []string{
			"CREATE TABLE trp2 (tenant_id int, id bigint, PRIMARY KEY (tenant_id,id)) PARTITION BY RANGE (id)",
			"CREATE TABLE trc2 (tenant_id int, payload_id bigint, CONSTRAINT tr2fk FOREIGN KEY (payload_id,tenant_id) REFERENCES trp2 (id,tenant_id) ON DELETE CASCADE) PARTITION BY RANGE (payload_id)",
			"CREATE TABLE trc2_prec (tenant_id int, payload_id bigint)",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Exec("INSERT INTO trc2_prec VALUES (1,199)", 1))
		precedence := fixture.Diagnostic{Code: "23514", Message: `partition constraint of relation "trc2_prec" is violated by some row`, Schema: "public", Table: "trc2_prec"}
		run(fixture.RangePartitionError("ALTER TABLE trc2 ATTACH PARTITION trc2_prec FOR VALUES FROM (0) TO (100)", "23514", precedence.Message, precedence))
	})
}

func testForeignKeyPartitionAttachSequential(t *testing.T) {
	foreignKeyScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
		for _, q := range []string{
			"CREATE TABLE sqp (tenant_id int, id bigint, PRIMARY KEY (tenant_id,id)) PARTITION BY RANGE (id)",
			"CREATE TABLE sqc (tenant_id int, payload_id bigint, CONSTRAINT sqfk FOREIGN KEY (payload_id,tenant_id) REFERENCES sqp (id,tenant_id) ON DELETE CASCADE) PARTITION BY HASH (tenant_id)",
			"CREATE TABLE sqc0 PARTITION OF sqc FOR VALUES WITH (MODULUS 1, REMAINDER 0)",
			"CREATE TABLE sqp_a (tenant_id int, id bigint, PRIMARY KEY (tenant_id,id))",
			"ALTER TABLE sqp ATTACH PARTITION sqp_a FOR VALUES FROM (100) TO (200)",
			"CREATE TABLE sqp_b (tenant_id int, id bigint, PRIMARY KEY (tenant_id,id))",
			"ALTER TABLE sqp ATTACH PARTITION sqp_b FOR VALUES FROM (0) TO (100)",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Select(`SELECT c.conname::text AS conname,c.confrelid::regclass::text AS target,
c.conindid::regclass::text AS backing
FROM pg_constraint c WHERE c.conrelid='sqc'::regclass::oid AND c.conparentid<>0::oid
ORDER BY c.conname`,
			[]string{"conname", "target", "backing"}, []string{"TEXT", "TEXT", "TEXT"},
			[][]any{
				{"sqfk_1", "sqp_a", "sqp_a_pkey"},
				{"sqfk_2", "sqp_b", "sqp_b_pkey"},
			}))
	})
}

func testForeignKeyPartitionAttachRoots(t *testing.T) {
	type rootCase struct {
		name, prefix, columns, primary, key, fkCols, refCols, strategy, bound0, bound1, row, deleteWhere string
	}
	cases := []rootCase{
		{"range_scalar", "rgs", "id bigint", "PRIMARY KEY(id)", "id", "id", "id", "RANGE", "FOR VALUES FROM (0) TO (100)", "FOR VALUES FROM (100) TO (200)", "(150)", "id=150"},
		{"range_composite", "rgc", "tenant_id int, id bigint", "PRIMARY KEY(tenant_id,id)", "id", "id,tenant_id", "id,tenant_id", "RANGE", "FOR VALUES FROM (0) TO (100)", "FOR VALUES FROM (100) TO (200)", "(1,150)", "tenant_id=1 AND id=150"},
		{"hash_scalar", "hhs", "id bigint", "PRIMARY KEY(id)", "id", "id", "id", "HASH", "FOR VALUES WITH (MODULUS 4, REMAINDER 1)", "FOR VALUES WITH (MODULUS 4, REMAINDER 0)", "(1)", "id=1"},
		{"hash_composite", "hhc", "tenant_id int, id bigint", "PRIMARY KEY(tenant_id,id)", "tenant_id", "id,tenant_id", "id,tenant_id", "HASH", "FOR VALUES WITH (MODULUS 4, REMAINDER 1)", "FOR VALUES WITH (MODULUS 4, REMAINDER 0)", "(1,10)", "tenant_id=1"},
		{"list_scalar", "lls", "id int", "PRIMARY KEY(id)", "id", "id", "id", "LIST", "FOR VALUES IN (1)", "FOR VALUES IN (2)", "(2)", "id=2"},
		{"list_composite", "llc", "tenant_id int, id bigint", "PRIMARY KEY(tenant_id,id)", "tenant_id", "id,tenant_id", "id,tenant_id", "LIST", "FOR VALUES IN (1)", "FOR VALUES IN (2)", "(2,10)", "tenant_id=2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			foreignKeyScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
				p0 := tc.prefix + "p"
				p1 := tc.prefix + "p1"
				c0 := tc.prefix + "c"
				c1 := tc.prefix + "c1"
				fk := tc.prefix + "_fk"
				for _, q := range []string{
					fmt.Sprintf("CREATE TABLE %s (%s, %s) PARTITION BY %s (%s)", p0, tc.columns, tc.primary, tc.strategy, tc.key),
					fmt.Sprintf("CREATE TABLE %s PARTITION OF %s %s", p0+"0", p0, tc.bound0),
					fmt.Sprintf("CREATE TABLE %s (%s, CONSTRAINT %s FOREIGN KEY (%s) REFERENCES %s (%s) ON DELETE CASCADE) PARTITION BY %s (%s)", c0, tc.columns, fk, tc.fkCols, p0, tc.refCols, tc.strategy, tc.key),
					fmt.Sprintf("CREATE TABLE %s PARTITION OF %s %s", c0+"0", c0, tc.bound0),
					fmt.Sprintf("CREATE TABLE %s (%s, %s)", p1, tc.columns, tc.primary),
					fmt.Sprintf("CREATE TABLE %s (%s)", c1, tc.columns),
					fmt.Sprintf("ALTER TABLE %s ATTACH PARTITION %s %s", p0, p1, tc.bound1),
				} {
					run(fixture.Exec(q, 0))
				}
				run(fixture.Exec(fmt.Sprintf("INSERT INTO %s VALUES %s", p0, tc.row), 1))
				run(fixture.Exec(fmt.Sprintf("INSERT INTO %s VALUES %s", c1, tc.row), 1))
				run(fixture.Exec(fmt.Sprintf("ALTER TABLE %s ATTACH PARTITION %s %s", c0, c1, tc.bound1), 0))
				run(fixture.Select(fmt.Sprintf(`SELECT c.conrelid::regclass::text AS owner,c.conname::text AS conname,
c.confrelid::regclass::text AS target,c.conindid::regclass::text AS backing,c.conparentid=0::oid AS root
FROM pg_constraint c WHERE c.conrelid IN ('%s'::regclass,'%s'::regclass,'%s'::regclass,'%s'::regclass,'%s'::regclass) AND c.contype='f'
ORDER BY owner,conname`, c0, c0+"0", c1, p0, p1),
					[]string{"owner", "conname", "target", "backing", "root"}, []string{"TEXT", "TEXT", "TEXT", "TEXT", "BOOL"},
					[][]any{
						{c0, fk, p0, p0 + "_pkey", true},
						{c0, fk + "_1", p0 + "0", p0 + "0_pkey", false},
						{c0, fk + "_2", p1, p1 + "_pkey", false},
						{c0 + "0", fk, p0, p0 + "_pkey", false},
						{c1, fk, p0, p0 + "_pkey", false},
					}))
				run(fixture.Exec(fmt.Sprintf("DELETE FROM %s WHERE %s", p0, tc.deleteWhere), 1))
				run(fixture.Select(fmt.Sprintf("SELECT count(*)::int FROM %s", c1), []string{"count"}, []string{"INT4"}, [][]any{{int64(0)}}))
			})
		})
	}
}

func testForeignKeyPartitionAttachCreateColumn(t *testing.T) {
	foreignKeyScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
		for _, q := range []string{
			"CREATE TABLE colp (id int PRIMARY KEY) PARTITION BY LIST (id)",
			"CREATE TABLE colp0 PARTITION OF colp FOR VALUES IN (1)",
			"CREATE TABLE colc (id int REFERENCES colp(id) ON DELETE CASCADE) PARTITION BY LIST (id)",
			"CREATE TABLE colc0 PARTITION OF colc FOR VALUES IN (1)",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Select(`SELECT c.conrelid::regclass::text AS owner,c.conname::text AS conname,
c.confrelid::regclass::text AS target,c.conindid::regclass::text AS backing,c.conparentid=0::oid AS root,
c.conkey::text AS conkey,c.confkey::text AS confkey
FROM pg_constraint c WHERE c.conrelid IN ('colc'::regclass,'colc0'::regclass) AND c.contype='f'
ORDER BY owner,conname`,
			[]string{"owner", "conname", "target", "backing", "root", "conkey", "confkey"},
			[]string{"TEXT", "TEXT", "TEXT", "TEXT", "BOOL", "TEXT", "TEXT"},
			[][]any{
				{"colc", "colc_id_fkey", "colp", "colp_pkey", true, "{1}", "{1}"},
				{"colc", "colc_id_fkey_1", "colp0", "colp0_pkey", false, "{1}", "{1}"},
				{"colc0", "colc_id_fkey", "colp", "colp_pkey", false, "{1}", "{1}"},
			}))
		run(fixture.Exec("INSERT INTO colp VALUES (1)", 1))
		run(fixture.Exec("INSERT INTO colc VALUES (1)", 1))
		run(fixture.Exec("DELETE FROM colp WHERE id=1", 1))
		run(fixture.Select("SELECT count(*)::int AS n FROM colc0", []string{"n"}, []string{"INT4"}, [][]any{{int64(0)}}))

		if b.PG {
			return
		}
		action := fixture.ForeignKeyError("0A000", "foreign keys involving partition hierarchies are unsupported", "", "", "")
		run(fixture.ForeignKeyFail("CREATE TABLE col_bad (id int REFERENCES colp(id)) PARTITION BY LIST (id)", action, false))
		run(fixture.Select("SELECT relname FROM pg_class WHERE relname='col_bad'", []string{"relname"}, []string{"NAME"}, nil))
	})
}

func testForeignKeyPartitionAttachHatchetShape(t *testing.T) {
	foreignKeyScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
		for _, q := range []string{
			"CREATE TABLE hsp_payload (tenant_id int, inserted_at timestamp, id bigint, PRIMARY KEY (tenant_id, inserted_at, id), CHECK (id > 0)) PARTITION BY RANGE (inserted_at)",
			"CREATE TABLE hsp_payload_0 (LIKE hsp_payload INCLUDING INDEXES INCLUDING CONSTRAINTS)",
			"ALTER TABLE hsp_payload_0 SET (autovacuum_vacuum_scale_factor = '0.1', autovacuum_analyze_scale_factor = '0.05')",
			"ALTER TABLE hsp_payload ATTACH PARTITION hsp_payload_0 FOR VALUES FROM ('2026-01-01') TO ('2026-01-02')",
			"CREATE TABLE hsp_wal (tenant_id int, offload_at timestamp, payload_id bigint, payload_inserted_at timestamp, PRIMARY KEY (offload_at, tenant_id, payload_id, payload_inserted_at), CONSTRAINT hsp_wal_fk FOREIGN KEY (payload_id, payload_inserted_at, tenant_id) REFERENCES hsp_payload (id, inserted_at, tenant_id) ON DELETE CASCADE) PARTITION BY HASH (tenant_id)",
			"CREATE TABLE hsp_wal_0 (LIKE hsp_wal INCLUDING INDEXES)",
			"ALTER TABLE hsp_wal_0 SET (autovacuum_vacuum_scale_factor = '0.1', autovacuum_analyze_scale_factor = '0.05')",
			"ALTER TABLE hsp_wal ATTACH PARTITION hsp_wal_0 FOR VALUES WITH (MODULUS 4, REMAINDER 0)",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Select("SELECT conname::text,conparentid<>0::oid AS clone FROM pg_constraint WHERE conrelid='hsp_wal_0'::regclass::oid AND contype='f'",
			[]string{"conname", "clone"}, []string{"TEXT", "BOOL"}, [][]any{{"hsp_wal_fk", true}}))
		run(fixture.Exec("INSERT INTO hsp_payload VALUES (1,'2026-01-01 12:00',10)", 1))
		run(fixture.Exec("INSERT INTO hsp_wal VALUES (1,'2026-01-01 12:00',10,'2026-01-01 12:00')", 1))
		run(fixture.Exec("DELETE FROM hsp_payload WHERE tenant_id=1 AND id=10", 1))
		run(fixture.Select("SELECT count(*)::int AS n FROM hsp_wal_0", []string{"n"}, []string{"INT4"}, [][]any{{int64(0)}}))
		run(fixture.Exec("ALTER TABLE hsp_wal DROP CONSTRAINT hsp_wal_fk", 0))
		run(fixture.Exec("INSERT INTO hsp_wal VALUES (1,'2026-01-01 12:00',99,'2026-01-01 12:00')", 1))
		run(fixture.Select("SELECT count(*)::int AS n FROM hsp_wal_0", []string{"n"}, []string{"INT4"}, [][]any{{int64(1)}}))
	})
}

func testForeignKeyPartitionAttachDrop(t *testing.T) {
	foreignKeyScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
		for _, q := range []string{
			"CREATE TABLE dpp (tenant_id int, id bigint, PRIMARY KEY (tenant_id,id)) PARTITION BY RANGE (id)",
			"CREATE TABLE dpp0 PARTITION OF dpp FOR VALUES FROM (0) TO (100)",
			"CREATE TABLE dpc (tenant_id int, payload_id bigint, CONSTRAINT dpfk FOREIGN KEY (payload_id,tenant_id) REFERENCES dpp (id,tenant_id) ON DELETE CASCADE) PARTITION BY HASH (tenant_id)",
			"CREATE TABLE dpc0 PARTITION OF dpc FOR VALUES WITH (MODULUS 2, REMAINDER 0)",
			"CREATE TABLE dpc1 (tenant_id int, payload_id bigint)",
			"ALTER TABLE dpc ATTACH PARTITION dpc1 FOR VALUES WITH (MODULUS 2, REMAINDER 1)",
			"CREATE TABLE dpp1 (tenant_id int, id bigint, PRIMARY KEY (tenant_id,id))",
			"ALTER TABLE dpp ATTACH PARTITION dpp1 FOR VALUES FROM (100) TO (200)",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Exec("INSERT INTO dpp VALUES (3,150)", 1))
		run(fixture.Exec("INSERT INTO dpc VALUES (3,150)", 1))
		scope := "'dpp'::regclass,'dpp0'::regclass,'dpp1'::regclass,'dpc'::regclass,'dpc0'::regclass,'dpc1'::regclass"
		run(fixture.Select(`SELECT count(*)::int AS n FROM pg_constraint WHERE contype='f' AND conrelid IN (`+scope+`)`,
			[]string{"n"}, []string{"INT4"}, [][]any{{int64(5)}}))
		run(fixture.Select(`SELECT count(*)::int AS n FROM pg_trigger WHERE tgrelid IN (`+scope+`) AND tgname LIKE 'RI_ConstraintTrigger_%'`,
			[]string{"n"}, []string{"INT4"}, [][]any{{int64(12)}}))
		run(fixture.Exec("ALTER TABLE dpc DROP CONSTRAINT dpfk", 0))
		run(fixture.Select(`SELECT count(*)::int AS n FROM pg_constraint WHERE contype='f' AND conrelid IN (`+scope+`)`,
			[]string{"n"}, []string{"INT4"}, [][]any{{int64(0)}}))
		run(fixture.Select(`SELECT count(*)::int AS n FROM pg_trigger WHERE tgrelid IN (`+scope+`) AND tgname LIKE 'RI_ConstraintTrigger_%'`,
			[]string{"n"}, []string{"INT4"}, [][]any{{int64(0)}}))
		run(fixture.Exec("INSERT INTO dpc VALUES (3,999)", 1))
		run(fixture.Select("SELECT count(*)::int AS n FROM dpc", []string{"n"}, []string{"INT4"}, [][]any{{int64(2)}}))
	})
}

func testForeignKeyPartitionAttachArchive(t *testing.T) {
	foreignKeyScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
		for _, q := range []string{
			"CREATE TABLE ap (tenant_id int, id bigint, PRIMARY KEY (tenant_id,id)) PARTITION BY RANGE (id)",
			"CREATE TABLE ap0 PARTITION OF ap FOR VALUES FROM (0) TO (1000)",
			"CREATE TABLE ac (tenant_id int, payload_id bigint, CONSTRAINT acfk FOREIGN KEY (payload_id,tenant_id) REFERENCES ap (id,tenant_id) ON DELETE CASCADE) PARTITION BY HASH (tenant_id)",
			"CREATE TABLE ac0 PARTITION OF ac FOR VALUES WITH (MODULUS 2, REMAINDER 0)",
			"CREATE TABLE ac1 (payload_id bigint, tenant_id int)",
			"CREATE TABLE al_p (tenant_id int, id bigint, PRIMARY KEY (tenant_id,id)) PARTITION BY RANGE (id)",
			"CREATE TABLE al_p0 PARTITION OF al_p FOR VALUES FROM (0) TO (1000)",
			"CREATE TABLE al_c (tenant_id int, payload_id bigint, CONSTRAINT alfk FOREIGN KEY (payload_id,tenant_id) REFERENCES al_p (id,tenant_id) ON DELETE CASCADE) PARTITION BY HASH (tenant_id)",
			"CREATE TABLE al_c0 (LIKE al_c INCLUDING INDEXES)",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Exec("INSERT INTO ap VALUES (3,150)", 1))
		run(fixture.Exec("INSERT INTO ac1 VALUES (150,3)", 1))
		run(fixture.Exec("ALTER TABLE ac ATTACH PARTITION ac1 FOR VALUES WITH (MODULUS 2, REMAINDER 1)", 0))
		run(fixture.Exec("ALTER TABLE al_c ATTACH PARTITION al_c0 FOR VALUES WITH (MODULUS 4, REMAINDER 0)", 0))
		run(fixture.Exec("INSERT INTO al_p VALUES (1,500)", 1))
		run(fixture.Exec("INSERT INTO al_c VALUES (1,500)", 1))
		run(fixture.Select("SELECT tenant_id,payload_id FROM ac1", []string{"tenant_id", "payload_id"}, []string{"INT4", "INT8"},
			[][]any{{int64(3), int64(150)}}))
		run(fixture.Select("SELECT tenant_id,payload_id FROM al_c0", []string{"tenant_id", "payload_id"}, []string{"INT4", "INT8"},
			[][]any{{int64(1), int64(500)}}))
		if b.PG {
			return
		}
		archive := fixture.CheckDump(t, p)
		if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(archive)); err != nil {
			t.Fatal(err)
		}
		if redump := fixture.CheckDump(t, p); !bytes.Equal(archive, redump) {
			t.Fatal("replaying an attached partition foreign key changed the archive")
		}
		missing := fixture.ForeignKeyChild("ac1", "acfk", `Key (payload_id, tenant_id)=(999, 3) is not present in table "ap".`)
		run(fixture.ImplicitError("INSERT INTO ac VALUES (3,999)", missing))
		missingLike := fixture.ForeignKeyChild("al_c0", "alfk", `Key (payload_id, tenant_id)=(999, 1) is not present in table "al_p".`)
		run(fixture.ImplicitError("INSERT INTO al_c VALUES (1,999)", missingLike))
		run(fixture.Exec("DELETE FROM ap WHERE tenant_id=3 AND id=150", 1))
		run(fixture.Exec("DELETE FROM al_p WHERE tenant_id=1 AND id=500", 1))
		run(fixture.Select("SELECT count(*)::int AS n FROM ac", []string{"n"}, []string{"INT4"}, [][]any{{int64(0)}}))
		run(fixture.Select("SELECT count(*)::int AS n FROM al_c", []string{"n"}, []string{"INT4"}, [][]any{{int64(0)}}))
	})
}

func testForeignKeyPartitionAttachBoundaries(t *testing.T) {
	foreignKeyScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
		for _, q := range []string{
			"CREATE TABLE bp (id bigint PRIMARY KEY) PARTITION BY RANGE (id)",
			"CREATE TABLE bp0 PARTITION OF bp FOR VALUES FROM (0) TO (100)",
			"CREATE TABLE bc (pid bigint, CONSTRAINT bfk FOREIGN KEY (pid) REFERENCES bp (id) ON DELETE CASCADE) PARTITION BY RANGE (pid)",
			"CREATE TABLE bc0 PARTITION OF bc FOR VALUES FROM (0) TO (100)",
			"CREATE TABLE bp1 (id bigint PRIMARY KEY)",
			"CREATE TABLE bc1 (pid bigint)",
			"ALTER TABLE bp ATTACH PARTITION bp1 FOR VALUES FROM (100) TO (200)",
			"ALTER TABLE bc ATTACH PARTITION bc1 FOR VALUES FROM (100) TO (200)",
		} {
			run(fixture.Exec(q, 0))
		}
		if b.PG {
			run(fixture.Exec("ALTER TABLE bp DETACH PARTITION bp1", 0))
			run(fixture.Select("SELECT relispartition FROM pg_class WHERE relname='bp1'", []string{"relispartition"}, []string{"BOOL"}, [][]any{{false}}))
			run(fixture.Exec("ALTER TABLE bc DETACH PARTITION bc1", 0))
			run(fixture.Select("SELECT relispartition FROM pg_class WHERE relname='bc1'", []string{"relispartition"}, []string{"BOOL"}, [][]any{{false}}))
			run(fixture.Exec("ALTER TABLE bc RENAME CONSTRAINT bfk TO bfk_renamed", 0))
			run(fixture.Select("SELECT count(*)::int FROM pg_constraint WHERE conrelid='bc'::regclass::oid AND contype='f' AND conname='bfk_renamed' AND conparentid=0::oid",
				[]string{"count"}, []string{"INT4"}, [][]any{{int64(1)}}))
			run(fixture.Exec("ALTER TABLE bc1 RENAME CONSTRAINT bfk TO bfk_renamed", 0))
			return
		}
		for _, q := range []string{
			"ALTER TABLE bp DETACH PARTITION bp1",
			"ALTER TABLE bc DETACH PARTITION bc1",
			"ALTER TABLE bc RENAME CONSTRAINT bfk TO bfk_renamed",
			"ALTER TABLE bc1 RENAME CONSTRAINT bfk TO bfk_renamed",
		} {
			run(fixture.RangePartitionError(q, "0A000", "foreign keys involving partition hierarchies are unsupported", fixture.Diagnostic{}))
		}
	})
}

func testForeignKeyPartitionAttachEligibility(t *testing.T) {
	foreignKeyScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
		t.Cleanup(func() {
			_, _ = b.DB.ExecContext(context.Background(), "DROP SERVER IF EXISTS fk_attach_srv CASCADE")
			_, _ = b.DB.ExecContext(context.Background(), "DROP FOREIGN DATA WRAPPER IF EXISTS fk_attach_fdw CASCADE")
		})
		for _, q := range []string{
			"CREATE TABLE elig_target (tenant_id int, pid bigint, PRIMARY KEY (tenant_id,pid)) PARTITION BY RANGE (pid)",
			"CREATE TABLE elig_parent (tenant_id int, pid bigint, CONSTRAINT elig_pfk FOREIGN KEY (pid,tenant_id) REFERENCES elig_target (pid,tenant_id) ON DELETE CASCADE) PARTITION BY HASH (tenant_id)",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.ImplicitError("ALTER TABLE elig_parent ATTACH PARTITION elig_target FOR VALUES WITH (MODULUS 2, REMAINDER 0)",
			fixture.Diagnostic{Code: "0A000", Message: `cannot attach table "elig_target" as a partition because it is referenced by foreign key "elig_pfk"`}))

		for _, q := range []string{
			"CREATE TABLE fk_ep (tenant_id int, id bigint, PRIMARY KEY (tenant_id,id)) PARTITION BY RANGE (id)",
			"CREATE TABLE fk_ep0 PARTITION OF fk_ep FOR VALUES FROM (0) TO (100)",
			"CREATE TABLE fk_ec (tenant_id int, pid bigint, CONSTRAINT fk_ecfk FOREIGN KEY (pid,tenant_id) REFERENCES fk_ep (id,tenant_id) ON DELETE CASCADE) PARTITION BY RANGE (pid)",
			"CREATE FOREIGN DATA WRAPPER fk_attach_fdw NO HANDLER NO VALIDATOR",
			"CREATE SERVER fk_attach_srv FOREIGN DATA WRAPPER fk_attach_fdw",
			"CREATE FOREIGN TABLE fk_attach_foreign (tenant_id int, pid bigint) SERVER fk_attach_srv",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.ImplicitError("ALTER TABLE fk_ec ATTACH PARTITION fk_attach_foreign FOR VALUES FROM (0) TO (100)",
			fixture.Diagnostic{Code: "42809", Message: "foreign key constraints are not supported on foreign tables"}))

		if b.PG {
			return
		}
		for _, q := range []string{
			"CREATE TABLE ex_p (tenant_id int, id bigint, PRIMARY KEY (tenant_id,id)) PARTITION BY RANGE (id)",
			"CREATE TABLE ex_p0 PARTITION OF ex_p FOR VALUES FROM (0) TO (100)",
			"CREATE TABLE ex_child_fk (tenant_id int, pid bigint, CONSTRAINT ex_cfk FOREIGN KEY (pid,tenant_id) REFERENCES ex_p (id,tenant_id) ON DELETE CASCADE) PARTITION BY HASH (tenant_id)",
			"CREATE TABLE ex_plain (tenant_id int, pid bigint) PARTITION BY HASH (tenant_id)",
			"CREATE TABLE ex_nested (tenant_id int, pid bigint) PARTITION BY HASH (tenant_id)",
			"CREATE TABLE ex_with_fk (tenant_id int, pid bigint, CONSTRAINT ex_wfk FOREIGN KEY (pid,tenant_id) REFERENCES ex_p (id,tenant_id) ON DELETE CASCADE) PARTITION BY HASH (tenant_id)",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.RangePartitionError("ALTER TABLE ex_plain ATTACH PARTITION ex_child_fk FOR VALUES WITH (MODULUS 2, REMAINDER 0)",
			"0A000", "foreign keys involving partition hierarchies are unsupported", fixture.Diagnostic{}))
		run(fixture.RangePartitionError("ALTER TABLE ex_with_fk ATTACH PARTITION ex_nested FOR VALUES WITH (MODULUS 2, REMAINDER 0)",
			"0A000", "foreign keys involving partition hierarchies are unsupported", fixture.Diagnostic{}))

		for _, q := range []string{
			"CREATE TABLE ord_p (id int PRIMARY KEY)",
			"CREATE TABLE ord_child (pid int CONSTRAINT ord_fk REFERENCES ord_p(id))",
			"CREATE TABLE ord_plain (pid int) PARTITION BY RANGE (pid)",
			"CREATE TABLE inc_child (id int)",
			"CREATE UNIQUE INDEX inc_child_key ON inc_child(id)",
			"CREATE TABLE inc_ref (id int CONSTRAINT inc_fk REFERENCES inc_child(id))",
			"CREATE TABLE inc_plain (id int) PARTITION BY RANGE (id)",
		} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.RangePartitionError("ALTER TABLE ord_plain ATTACH PARTITION ord_child FOR VALUES FROM (0) TO (100)",
			"0A000", "foreign keys involving partition hierarchies are unsupported", fixture.Diagnostic{}))
		run(fixture.RangePartitionError("ALTER TABLE inc_plain ATTACH PARTITION inc_child FOR VALUES FROM (0) TO (100)",
			"0A000", "foreign keys involving partition hierarchies are unsupported", fixture.Diagnostic{}))
	})
}
