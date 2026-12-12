package reference_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

var pgStatisticNames = strings.Fields(
	"starelid staattnum stainherit stanullfrac stawidth stadistinct " +
		"stakind1 stakind2 stakind3 stakind4 stakind5 " +
		"staop1 staop2 staop3 staop4 staop5 " +
		"stacoll1 stacoll2 stacoll3 stacoll4 stacoll5 " +
		"stanumbers1 stanumbers2 stanumbers3 stanumbers4 stanumbers5 " +
		"stavalues1 stavalues2 stavalues3 stavalues4 stavalues5",
)

var pgStatisticDBTypes = strings.Fields(
	"OID INT2 BOOL FLOAT4 INT4 FLOAT4 " +
		"INT2 INT2 INT2 INT2 INT2 " +
		"OID OID OID OID OID " +
		"OID OID OID OID OID " +
		"_FLOAT4 _FLOAT4 _FLOAT4 _FLOAT4 _FLOAT4 " +
		"ANYARRAY ANYARRAY ANYARRAY ANYARRAY ANYARRAY",
)

var pgStatisticTypeOIDs = []int64{
	26, 21, 16, 700, 23, 700,
	21, 21, 21, 21, 21,
	26, 26, 26, 26, 26,
	26, 26, 26, 26, 26,
	1021, 1021, 1021, 1021, 1021,
	2277, 2277, 2277, 2277, 2277,
}

func pgStatisticRunBoth(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, step fixture.Step) {
	t.Helper()
	fixture.RunStep(t, p.Ctx, c, b.Recorder, step)
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Prepared(step))
}

func TestReferencePGStatisticCatalogIdentity(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c := fixture.IdentityConnection(t, p.Ctx, b.DB)
			var owner string
			if err := c.QueryRowContext(p.Ctx, "SELECT rolname FROM pg_roles WHERE oid=10").Scan(&owner); err != nil {
				t.Fatal(err)
			}
			wantACL := "{" + owner + "=arwdDxtm/" + owner + "}"

			// pg_class identity and no-PUBLIC ACL contract.
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT oid::bigint,relnamespace::bigint,reltype::bigint,relkind,relpersistence,relisshared,relhasindex,relnatts,"+
					"COALESCE(relacl,acldefault('r'::\"char\",relowner))::text AS effacl,"+
					"has_table_privilege('public','pg_catalog.pg_statistic','SELECT') AS pub_sel "+
					"FROM pg_class WHERE oid=2619::oid",
				[]string{"oid", "relnamespace", "reltype", "relkind", "relpersistence", "relisshared", "relhasindex", "relnatts", "effacl", "pub_sel"},
				[]string{"INT8", "INT8", "INT8", "CHAR", "CHAR", "BOOL", "BOOL", "INT2", "TEXT", "BOOL"},
				[][]any{{int64(2619), int64(11), int64(10029), "r", "p", false, true, int64(31), wantACL, false}},
			))

			// pg_attribute 31 columns in exact order, types, nullability, and dimensions.
			attrRows := make([][]any, 31)
			for i := range 31 {
				ndims := int64(0)
				if i >= 21 && i < 26 {
					ndims = 1
				}
				attrRows[i] = []any{int64(i + 1), pgStatisticNames[i], pgStatisticTypeOIDs[i], i < 21, ndims}
			}
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT attnum,attname,atttypid::bigint,attnotnull,attndims FROM pg_attribute WHERE attrelid=2619::oid AND attnum>0 ORDER BY attnum",
				[]string{"attnum", "attname", "atttypid", "attnotnull", "attndims"},
				[]string{"INT2", "NAME", "INT8", "BOOL", "INT2"},
				attrRows,
			))

			// pg_type reciprocal row (10029) and array (10028) linkage.
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT oid::bigint,typname,typtype,typrelid::bigint,typelem::bigint,typarray::bigint FROM pg_type WHERE oid IN (10028::oid,10029::oid) ORDER BY oid",
				[]string{"oid", "typname", "typtype", "typrelid", "typelem", "typarray"},
				[]string{"INT8", "NAME", "CHAR", "INT8", "INT8", "INT8"},
				[][]any{
					{int64(10028), "_pg_statistic", "b", int64(0), int64(10029), int64(0)},
					{int64(10029), "pg_statistic", "c", int64(2619), int64(0), int64(10028)},
				},
			))

			// pg_index and pg_constraint for pg_statistic_relid_att_inh_index (2696, constraint 10171).
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT i.indexrelid::bigint,c.relname,i.indrelid::bigint,i.indisunique,i.indisprimary,i.indnatts,i.indkey,i.indclass "+
					"FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid WHERE i.indrelid=2619::oid",
				[]string{"indexrelid", "relname", "indrelid", "indisunique", "indisprimary", "indnatts", "indkey", "indclass"},
				[]string{"INT8", "NAME", "INT8", "BOOL", "BOOL", "INT2", "INT2VECTOR", "OIDVECTOR"},
				[][]any{{int64(2696), "pg_statistic_relid_att_inh_index", int64(2619), true, true, int64(3), "1 2 3", "1981 1979 10003"}},
			))
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT oid::bigint,conname,contype,conrelid::bigint,conindid::bigint,conkey FROM pg_constraint WHERE conindid=2696::oid",
				[]string{"oid", "conname", "contype", "conrelid", "conindid", "conkey"},
				[]string{"INT8", "NAME", "CHAR", "INT8", "INT8", "_INT2"},
				[][]any{{int64(10171), "pg_statistic_relid_att_inh_index", "p", int64(2619), int64(2696), "{1,2,3}"}},
			))

			// pg_tables and pg_init_privs entries.
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT schemaname,tablename,hasindexes FROM pg_tables WHERE schemaname='pg_catalog' AND tablename='pg_statistic'",
				[]string{"schemaname", "tablename", "hasindexes"},
				[]string{"NAME", "NAME", "BOOL"},
				[][]any{{"pg_catalog", "pg_statistic", true}},
			))
			pgStatisticRunBoth(t, p, b, c, fixture.Select(
				"SELECT classoid::bigint,objoid::bigint,objsubid,privtype::text AS privtype,initprivs::text AS initprivs "+
					"FROM pg_init_privs WHERE classoid=1259::oid AND objoid=2619::oid",
				[]string{"classoid", "objoid", "objsubid", "privtype", "initprivs"},
				[]string{"INT8", "INT8", "INT4", "TEXT", "TEXT"},
				[][]any{{int64(1259), int64(2619), int64(0), "i", wantACL}},
			))

			// Direct and prepared SELECT * metadata check.
			for _, prepared := range []bool{false, true} {
				const q = "SELECT * FROM pg_catalog.pg_statistic WHERE FALSE"
				var rows *sql.Rows
				var stmt *sql.Stmt
				var err error
				if prepared {
					stmt, err = c.PrepareContext(p.Ctx, q)
					if err == nil {
						rows, err = stmt.QueryContext(p.Ctx)
					}
				} else {
					rows, err = c.QueryContext(p.Ctx, q)
				}
				if err != nil {
					t.Fatalf("prepared=%v: %v", prepared, err)
				}
				cols, err := rows.ColumnTypes()
				if err != nil {
					t.Fatal(err)
				}
				if len(cols) != 31 {
					t.Fatalf("prepared=%v: got %d columns, want 31", prepared, len(cols))
				}
				for i, col := range cols {
					if col.Name() != pgStatisticNames[i] || col.DatabaseTypeName() != pgStatisticDBTypes[i] {
						t.Fatalf("prepared=%v col %d: got (%s, %s), want (%s, %s)",
							prepared, i, col.Name(), col.DatabaseTypeName(), pgStatisticNames[i], pgStatisticDBTypes[i])
					}
				}
				if rows.Next() || rows.Err() != nil {
					t.Fatalf("prepared=%v unexpected rows: %v", prepared, rows.Err())
				}
				rows.Close()
				if stmt != nil {
					stmt.Close()
				}
			}
		})
	}
}

func TestReferencePGStatisticPrivileges(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"pgs_priv_actor"})
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			admin := fixture.IdentityConnection(t, p.Ctx, b.DB)
			actor := fixture.IdentityConnection(t, p.Ctx, b.DB)
			t.Cleanup(func() {
				for _, q := range []string{
					"RESET ROLE",
					"REVOKE SELECT ON pg_catalog.pg_statistic FROM pgs_priv_actor",
					"DROP TABLE IF EXISTS pgs_priv_owned, pgs_priv_hidden, pgs_priv_rls",
					"REVOKE USAGE ON SCHEMA public FROM pgs_priv_actor",
					"DROP ROLE IF EXISTS pgs_priv_actor",
				} {
					_, _ = actor.ExecContext(context.Background(), q)
					_, _ = admin.ExecContext(context.Background(), q)
				}
			})

			for _, step := range []struct {
				q     string
				count int64
			}{
				{"CREATE ROLE pgs_priv_actor", 0},
				{"GRANT USAGE ON SCHEMA public TO pgs_priv_actor", 0},
				{"CREATE TABLE pgs_priv_owned(a int4)", 0},
				{"ALTER TABLE pgs_priv_owned OWNER TO pgs_priv_actor", 0},
				{"INSERT INTO pgs_priv_owned VALUES (1),(2),(3),(4)", 4},
				{"ANALYZE pgs_priv_owned", 0},
				{"CREATE TABLE pgs_priv_hidden(a int4)", 0},
				{"INSERT INTO pgs_priv_hidden VALUES (10),(20),(30),(40)", 4},
				{"ANALYZE pgs_priv_hidden", 0},
				{"CREATE TABLE pgs_priv_rls(a int4)", 0},
				{"INSERT INTO pgs_priv_rls VALUES (100),(200),(300),(400)", 4},
				{"GRANT SELECT ON pgs_priv_rls TO pgs_priv_actor", 0},
				{"ALTER TABLE pgs_priv_rls ENABLE ROW LEVEL SECURITY", 0},
				{"ANALYZE pgs_priv_rls", 0},
			} {
				fixture.StatisticsExec(t, p, b, admin, step.q, step.count)
			}

			fixture.StatisticsExec(t, p, b, actor, "SET ROLE pgs_priv_actor", 0)
			denied := fixture.ControlsReferenceDiagnostic("42501", "permission denied for table pg_statistic")

			// Non-superuser (even table owner) is denied on pg_statistic (direct & prepared, even WHERE FALSE).
			for _, q := range []string{
				"SELECT * FROM pg_catalog.pg_statistic",
				"SELECT * FROM pg_catalog.pg_statistic WHERE FALSE",
			} {
				pgStatisticRunBoth(t, p, b, actor, fixture.ImplicitError(q, denied))
			}

			// Contrast with pg_stats: actor sees only pgs_priv_owned (not pgs_priv_hidden or RLS-active pgs_priv_rls).
			pgStatisticRunBoth(t, p, b, actor, fixture.Select(
				"SELECT tablename,attname FROM pg_stats WHERE schemaname='public' AND tablename IN ('pgs_priv_owned','pgs_priv_hidden','pgs_priv_rls') ORDER BY tablename",
				[]string{"tablename", "attname"},
				[]string{"NAME", "NAME"},
				[][]any{{"pgs_priv_owned", "a"}},
			))

			// After GRANT SELECT ON pg_statistic, actor sees ALL three tables (no per-table or RLS filtering).
			fixture.StatisticsExec(t, p, b, admin, "GRANT SELECT ON pg_catalog.pg_statistic TO pgs_priv_actor", 0)
			const allThreeQuery = "SELECT c.relname,s.staattnum FROM pg_catalog.pg_statistic s JOIN pg_class c ON c.oid=s.starelid " +
				"WHERE c.relname IN ('pgs_priv_owned','pgs_priv_hidden','pgs_priv_rls') ORDER BY c.relname"
			wantAllThree := [][]any{
				{"pgs_priv_hidden", int64(1)},
				{"pgs_priv_owned", int64(1)},
				{"pgs_priv_rls", int64(1)},
			}
			pgStatisticRunBoth(t, p, b, actor, fixture.Select(
				allThreeQuery,
				[]string{"relname", "staattnum"},
				[]string{"NAME", "INT2"},
				wantAllThree,
			))

			// Hold a prepared statement across REVOKE SELECT to verify no cached authorization.
			held, err := actor.PrepareContext(p.Ctx, allThreeQuery)
			if err != nil {
				t.Fatal(err)
			}
			defer held.Close()
			fixture.RunStep(t, p.Ctx, fixture.HeldStatement{Executor: actor, Statement: held, SQL: allThreeQuery}, b.Recorder, fixture.Select(
				allThreeQuery,
				[]string{"relname", "staattnum"},
				[]string{"NAME", "INT2"},
				wantAllThree,
			))

			fixture.StatisticsExec(t, p, b, admin, "REVOKE SELECT ON pg_catalog.pg_statistic FROM pgs_priv_actor", 0)
			pgStatisticRunBoth(t, p, b, actor, fixture.ImplicitError(allThreeQuery, denied))
			fixture.RunStep(t, p.Ctx, fixture.HeldStatement{Executor: actor, Statement: held, SQL: allThreeQuery}, b.Recorder, fixture.ImplicitError(allThreeQuery, denied))
			if err := held.Close(); err != nil {
				t.Fatal(fmt.Errorf("close held statement: %w", err))
			}
		})
	}
}
