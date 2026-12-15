package reference_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

func alterDefaultPartitionCheck(run func(fixture.Step), table string, attrs, expressions [][]any) {
	run(alterDefaultListAttrs(table, attrs))
	run(alterDefaultListExpressions(table, expressions))
}

func alterDefaultPartitionRelations(tables []string) string {
	refs := make([]string, len(tables))
	for i, table := range tables {
		refs[i] = "'" + table + "'::regclass"
	}
	return strings.Join(refs, ",")
}

func alterDefaultPartitionIdentity(run func(fixture.Step), tables []string, defaults int64) {
	run(fixture.Select(
		"SELECT count(*) AS n,count(DISTINCT oid) AS distinct_oids FROM pg_attrdef WHERE adrelid IN ("+alterDefaultPartitionRelations(tables)+")",
		[]string{"n", "distinct_oids"}, []string{"INT8", "INT8"}, [][]any{{defaults, defaults}},
	))
}

func alterDefaultPartitionDependencies(run func(fixture.Step), tables []string, sequence string, dependencies int64) {
	run(fixture.Select(
		"SELECT count(*) AS n FROM pg_depend WHERE classid='pg_attrdef'::regclass AND objid IN (SELECT oid FROM pg_attrdef WHERE adrelid IN ("+alterDefaultPartitionRelations(tables)+")) AND refclassid='pg_class'::regclass AND refobjid='"+sequence+"'::regclass AND deptype='n'",
		[]string{"n"}, []string{"INT8"}, [][]any{{dependencies}},
	))
}

func TestReferenceAlterDefaultPartitionHierarchy(t *testing.T) {
	for _, prepared := range []bool{false, true} {
		t.Run(map[bool]string{false: "direct", true: "prepared"}[prepared], func(t *testing.T) {
			alterDefaultListScenario(t, prepared, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
				// Spec reproduction on a HASH hierarchy.
				run(fixture.Exec("CREATE TABLE wal (tenant int, operation text) PARTITION BY HASH (tenant)", 0))
				run(fixture.Exec("CREATE TABLE wal_0 PARTITION OF wal FOR VALUES WITH (modulus 1, remainder 0)", 0))
				run(fixture.Exec("ALTER TABLE wal ALTER COLUMN operation SET DEFAULT 'CREATE'", 0))
				alterDefaultPartitionCheck(run, "wal", [][]any{{"tenant", false}, {"operation", true}}, [][]any{{"'CREATE'::text"}})
				alterDefaultPartitionCheck(run, "wal_0", [][]any{{"tenant", false}, {"operation", true}}, [][]any{{"'CREATE'::text"}})
				run(fixture.Select("INSERT INTO wal(tenant) VALUES (10) RETURNING operation", []string{"operation"}, []string{"TEXT"}, [][]any{{"CREATE"}}))
				run(fixture.Exec("INSERT INTO wal(tenant) VALUES (11)", 1))
				run(fixture.Select("SELECT tenant,operation FROM wal ORDER BY tenant", []string{"tenant", "operation"}, []string{"INT4", "TEXT"}, [][]any{{int64(10), "CREATE"}, {int64(11), "CREATE"}}))
				// SET DEFAULT NULL removes the default on every member.
				run(fixture.Exec("ALTER TABLE wal ALTER COLUMN operation SET DEFAULT NULL", 0))
				alterDefaultPartitionCheck(run, "wal", [][]any{{"tenant", false}, {"operation", false}}, nil)
				alterDefaultPartitionCheck(run, "wal_0", [][]any{{"tenant", false}, {"operation", false}}, nil)
				run(fixture.Select("INSERT INTO wal(tenant) VALUES (12) RETURNING operation", []string{"operation"}, []string{"TEXT"}, [][]any{{nil}}))
				run(fixture.Exec("ALTER TABLE wal ALTER COLUMN operation SET DEFAULT 'UPDATE'", 0))
				alterDefaultPartitionCheck(run, "wal", [][]any{{"tenant", false}, {"operation", true}}, [][]any{{"'UPDATE'::text"}})
				alterDefaultPartitionCheck(run, "wal_0", [][]any{{"tenant", false}, {"operation", true}}, [][]any{{"'UPDATE'::text"}})
				run(fixture.Exec("ALTER TABLE wal ALTER COLUMN operation DROP DEFAULT", 0))
				alterDefaultPartitionCheck(run, "wal", [][]any{{"tenant", false}, {"operation", false}}, nil)
				alterDefaultPartitionCheck(run, "wal_0", [][]any{{"tenant", false}, {"operation", false}}, nil)
				run(fixture.Exec("INSERT INTO wal(tenant) VALUES (13)", 1))
				run(fixture.Select("SELECT tenant,operation FROM wal ORDER BY tenant", []string{"tenant", "operation"}, []string{"INT4", "TEXT"}, [][]any{{int64(10), "CREATE"}, {int64(11), "CREATE"}, {int64(12), nil}, {int64(13), nil}}))

				// RANGE parent with a partitioned middle node and leaves.
				run(fixture.Exec("CREATE TABLE rp(k INT, label TEXT, ts TIMESTAMPTZ, n INT) PARTITION BY RANGE(k)", 0))
				run(fixture.Exec("CREATE TABLE rp_mid PARTITION OF rp FOR VALUES FROM (0) TO (20) PARTITION BY RANGE(k)", 0))
				run(fixture.Exec("CREATE TABLE rp_a PARTITION OF rp_mid FOR VALUES FROM (0) TO (10)", 0))
				run(fixture.Exec("CREATE TABLE rp_b PARTITION OF rp_mid FOR VALUES FROM (10) TO (20)", 0))
				run(fixture.Exec("ALTER TABLE rp ALTER COLUMN label SET DEFAULT 'base'", 0))
				attrs := [][]any{{"k", false}, {"label", true}, {"ts", false}, {"n", false}}
				for _, table := range []string{"rp", "rp_mid", "rp_a", "rp_b"} {
					alterDefaultPartitionCheck(run, table, attrs, [][]any{{"'base'::text"}})
				}
				// Expression and timestamp defaults cook on each relation.
				run(fixture.Exec("ALTER TABLE rp ALTER COLUMN label SET DEFAULT lower('ABC')", 0))
				for _, table := range []string{"rp", "rp_mid", "rp_a", "rp_b"} {
					alterDefaultPartitionCheck(run, table, attrs, [][]any{{"lower('ABC'::text)"}})
				}
				run(fixture.Exec("ALTER TABLE rp ALTER COLUMN ts SET DEFAULT '2026-01-02 03:04:05+00'::timestamptz", 0))
				run(fixture.Exec("ALTER TABLE rp ALTER COLUMN n SET DEFAULT 40 + 2", 0))
				allSet := [][]any{{"k", false}, {"label", true}, {"ts", true}, {"n", true}}
				for _, table := range []string{"rp", "rp_mid", "rp_a", "rp_b"} {
					alterDefaultPartitionCheck(run, table, allSet, [][]any{{"lower('ABC'::text)"}, {"'2026-01-02 03:04:05+00'::timestamp with time zone"}, {"(40 + 2)"}})
				}
				run(fixture.Select("INSERT INTO rp(k) VALUES (1) RETURNING label,ts,n", []string{"label", "ts", "n"}, []string{"TEXT", "TIMESTAMPTZ", "INT4"}, [][]any{{"abc", time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), int64(42)}}))
				// ONLY changes the selected parent and leaves descendant defaults intact.
				run(fixture.Exec("ALTER TABLE ONLY rp ALTER COLUMN label SET DEFAULT 'parent-only'", 0))
				alterDefaultPartitionCheck(run, "rp", allSet, [][]any{{"'parent-only'::text"}, {"'2026-01-02 03:04:05+00'::timestamp with time zone"}, {"(40 + 2)"}})
				for _, table := range []string{"rp_mid", "rp_a", "rp_b"} {
					alterDefaultPartitionCheck(run, table, allSet, [][]any{{"lower('ABC'::text)"}, {"'2026-01-02 03:04:05+00'::timestamp with time zone"}, {"(40 + 2)"}})
				}
				run(fixture.Select("INSERT INTO rp(k) VALUES (2) RETURNING label", []string{"label"}, []string{"TEXT"}, [][]any{{"parent-only"}}))
				run(fixture.Select("INSERT INTO rp_a(k) VALUES (3) RETURNING label", []string{"label"}, []string{"TEXT"}, [][]any{{"abc"}}))
				run(fixture.Exec("ALTER TABLE ONLY rp ALTER COLUMN label DROP DEFAULT", 0))
				alterDefaultPartitionCheck(run, "rp", [][]any{{"k", false}, {"label", false}, {"ts", true}, {"n", true}}, [][]any{{"'2026-01-02 03:04:05+00'::timestamp with time zone"}, {"(40 + 2)"}})
				for _, table := range []string{"rp_mid", "rp_a", "rp_b"} {
					alterDefaultPartitionCheck(run, table, allSet, [][]any{{"lower('ABC'::text)"}, {"'2026-01-02 03:04:05+00'::timestamp with time zone"}, {"(40 + 2)"}})
				}

				// Every hierarchy member owns a distinct pg_attrdef row and dependency.
				run(fixture.Exec("CREATE SEQUENCE rp_oid_seq", 0))
				run(fixture.Exec("CREATE TABLE oidp(k INT, v INT) PARTITION BY RANGE(k)", 0))
				run(fixture.Exec("CREATE TABLE oidp_mid PARTITION OF oidp FOR VALUES FROM (0) TO (20) PARTITION BY RANGE(k)", 0))
				run(fixture.Exec("CREATE TABLE oidp_leaf PARTITION OF oidp_mid FOR VALUES FROM (0) TO (10)", 0))
				run(fixture.Exec("ALTER TABLE oidp ALTER COLUMN v SET DEFAULT nextval('rp_oid_seq')", 0))
				oidMembers := []string{"oidp", "oidp_mid", "oidp_leaf"}
				alterDefaultPartitionIdentity(run, oidMembers, 3)
				alterDefaultPartitionDependencies(run, oidMembers, "rp_oid_seq", 3)
				run(fixture.Select("INSERT INTO oidp(k) VALUES (1) RETURNING v", []string{"v"}, []string{"INT4"}, [][]any{{int64(1)}}))
			})
		})
	}
}

func TestReferenceAlterDefaultPartitionControls(t *testing.T) {
	roles := []string{"adp_parent_owner", "adp_child_owner"}
	for _, prepared := range []bool{false, true} {
		t.Run(map[bool]string{false: "direct", true: "prepared"}[prepared], func(t *testing.T) {
			fixture.RoleReferenceCleanup(t, roles)
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					conn, err := b.DB.Conn(p.Ctx)
					if err != nil {
						t.Fatal(err)
					}
					defer conn.Close()
					defer func() {
						ctx, cancel := context.WithTimeout(context.Background(), fixture.Liveness)
						defer cancel()
						if _, err := conn.ExecContext(ctx, "RESET SESSION AUTHORIZATION"); err != nil {
							t.Error(err)
						}
					}()
					run := func(s fixture.Step) {
						s.Prepared = prepared
						fixture.RunStep(t, p.Ctx, conn, b.Recorder, s)
					}

					// Explicit transaction rollback restores every hierarchy default.
					run(fixture.Exec("CREATE TABLE adp_roll(k INT, v INT) PARTITION BY RANGE(k)", 0))
					run(fixture.Exec("CREATE TABLE adp_roll_mid PARTITION OF adp_roll FOR VALUES FROM (0) TO (10) PARTITION BY RANGE(k)", 0))
					run(fixture.Exec("CREATE TABLE adp_roll_leaf PARTITION OF adp_roll_mid FOR VALUES FROM (0) TO (10)", 0))
					run(fixture.Exec("ALTER TABLE adp_roll ALTER COLUMN v SET DEFAULT 5", 0))
					tx, err := conn.BeginTx(p.Ctx, nil)
					if err != nil {
						t.Fatal(err)
					}
					txRun := func(s fixture.Step) {
						s.Prepared = prepared
						fixture.RunStep(t, p.Ctx, tx, b.Recorder, s)
					}
					txRun(fixture.Exec("ALTER TABLE adp_roll ALTER COLUMN v SET DEFAULT 7", 0))
					if err := tx.Rollback(); err != nil {
						t.Fatal(err)
					}
					for _, table := range []string{"adp_roll", "adp_roll_mid", "adp_roll_leaf"} {
						alterDefaultPartitionCheck(run, table, [][]any{{"k", false}, {"v", true}}, [][]any{{"5"}})
					}
					run(fixture.Select("INSERT INTO adp_roll(k) VALUES (1) RETURNING v", []string{"v"}, []string{"INT4"}, [][]any{{int64(5)}}))

					// A parent with no default still removes a descendant's local default.
					run(fixture.Exec("CREATE TABLE adp_drop(k INT, v INT) PARTITION BY RANGE(k)", 0))
					run(fixture.Exec("CREATE TABLE adp_drop_leaf PARTITION OF adp_drop(v DEFAULT 7) FOR VALUES FROM (0) TO (10)", 0))
					alterDefaultPartitionCheck(run, "adp_drop", [][]any{{"k", false}, {"v", false}}, nil)
					alterDefaultPartitionCheck(run, "adp_drop_leaf", [][]any{{"k", false}, {"v", true}}, [][]any{{"7"}})
					run(fixture.Exec("ALTER TABLE adp_drop ALTER COLUMN v DROP DEFAULT", 0))
					alterDefaultPartitionCheck(run, "adp_drop", [][]any{{"k", false}, {"v", false}}, nil)
					alterDefaultPartitionCheck(run, "adp_drop_leaf", [][]any{{"k", false}, {"v", false}}, nil)
					run(fixture.Select("INSERT INTO adp_drop(k) VALUES (1) RETURNING v", []string{"v"}, []string{"INT4"}, [][]any{{nil}}))

					// Mixed-owner descendant failure leaves all metadata and rows unchanged.
					run(fixture.Exec("CREATE USER adp_parent_owner", 0))
					run(fixture.Exec("CREATE USER adp_child_owner", 0))
					run(fixture.Exec("CREATE TABLE adp_fail(k INT, v INT) PARTITION BY RANGE(k)", 0))
					run(fixture.Exec("CREATE TABLE adp_fail_mid PARTITION OF adp_fail FOR VALUES FROM (0) TO (10) PARTITION BY RANGE(k)", 0))
					run(fixture.Exec("CREATE TABLE adp_fail_leaf PARTITION OF adp_fail_mid FOR VALUES FROM (0) TO (10)", 0))
					run(fixture.Exec("GRANT USAGE ON SCHEMA public TO adp_parent_owner", 0))
					run(fixture.Exec("GRANT USAGE ON SCHEMA public TO adp_child_owner", 0))
					run(fixture.Exec("ALTER TABLE adp_fail OWNER TO adp_parent_owner", 0))
					run(fixture.Exec("ALTER TABLE adp_fail_mid OWNER TO adp_parent_owner", 0))
					run(fixture.Exec("ALTER TABLE adp_fail_leaf OWNER TO adp_child_owner", 0))
					run(fixture.Exec("ALTER TABLE adp_fail ALTER COLUMN v SET DEFAULT 5", 0))
					run(fixture.Exec("INSERT INTO adp_fail(k) VALUES (1)", 1))
					run(fixture.Exec("SET SESSION AUTHORIZATION adp_parent_owner", 0))
					failure := fixture.ImplicitError("ALTER TABLE adp_fail ALTER COLUMN v SET DEFAULT 9", fixture.Diagnostic{Code: "42501", Message: "must be owner of table adp_fail_leaf"})
					failure.ErrorStage = "execute"
					run(failure)
					run(fixture.Exec("RESET SESSION AUTHORIZATION", 0))
					for _, table := range []string{"adp_fail", "adp_fail_mid", "adp_fail_leaf"} {
						alterDefaultPartitionCheck(run, table, [][]any{{"k", false}, {"v", true}}, [][]any{{"5"}})
					}
					run(fixture.Select("SELECT k,v FROM adp_fail ORDER BY k", []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(5)}}))
				})
			}
		})
	}
}
