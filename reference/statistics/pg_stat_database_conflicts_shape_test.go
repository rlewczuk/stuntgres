package reference_test

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferencePGStatDatabaseConflictsShape(t *testing.T) {
	fixture.StatisticsScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		dbConflictsAssertMatchesCatalog(t, p, b, c, true)

		// Qualified, unqualified, and empty WHERE FALSE routes (direct & prepared).
		for _, query := range []string{
			dbConflictsSQL,
			"SELECT * FROM pg_stat_database_conflicts",
			dbConflictsSQL + " WHERE FALSE",
		} {
			held := bgwriterHeld(t, p, c, query)
			defer held.Statement.Close()
			for _, exec := range []fixture.Executor{c, held, held} {
				rows, err := exec.QueryContext(p.Ctx, query)
				if err != nil {
					t.Fatalf("%s: %v", query, err)
				}
				if query == dbConflictsSQL+" WHERE FALSE" {
					dbConflictsMetadata(t, rows, b.PG)
					if rows.Next() || rows.Err() != nil {
						t.Fatalf("WHERE FALSE returned rows: %v", rows.Err())
					}
					rows.Close()
				} else {
					list := dbConflictsReadRows(t, rows, b.PG)
					if len(list) == 0 {
						t.Fatal("expected at least one database row")
					}
					for _, r := range list {
						if !r.isAllZero() {
							t.Fatalf("expected primary zeros, got %+v", r)
						}
					}
				}
			}
		}

		// Reordered and repeated projections (direct & prepared).
		for _, query := range []string{
			"SELECT datname, confl_active_logicalslot, confl_lock, confl_lock, datid FROM pg_stat_database_conflicts",
			"SELECT datname, confl_active_logicalslot, confl_lock, confl_lock, datid FROM pg_catalog.pg_stat_database_conflicts",
		} {
			held := bgwriterHeld(t, p, c, query)
			for _, exec := range []fixture.Executor{c, held, held} {
				rows, err := exec.QueryContext(p.Ctx, query)
				if err != nil {
					t.Fatalf("%s: %v", query, err)
				}
				names, err := rows.Columns()
				wantNames := []string{"datname", "confl_active_logicalslot", "confl_lock", "confl_lock", "datid"}
				if err != nil || !reflect.DeepEqual(names, wantNames) {
					t.Fatalf("reordered names: got %v (%v), want %v", names, err, wantNames)
				}
				types, err := rows.ColumnTypes()
				wantTypes := []string{"NAME", "INT8", "INT8", "INT8", "OID"}
				if err != nil || len(types) != len(wantTypes) {
					t.Fatalf("reordered types: got %v (%v)", types, err)
				}
				for i, typ := range types {
					if typ.DatabaseTypeName() != wantTypes[i] {
						t.Fatalf("reordered type %d: got %s, want %s", i, typ.DatabaseTypeName(), wantTypes[i])
					}
				}
				count := 0
				for rows.Next() {
					var name string
					var ls, lk1, lk2 int64
					var rawOID any
					if err := rows.Scan(&name, &ls, &lk1, &lk2, &rawOID); err != nil {
						t.Fatal(err)
					}
					if ls != 0 || lk1 != 0 || lk2 != 0 || scanOIDCell(t, rawOID) <= 0 {
						t.Fatalf("unexpected reordered values: %q %d %d %d %v", name, ls, lk1, lk2, rawOID)
					}
					count++
				}
				if err := rows.Err(); err != nil || count == 0 {
					t.Fatalf("reordered count=%d err=%v", count, err)
				}
				rows.Close()
			}
			held.Statement.Close()
		}

		// pg_attribute metadata: 8 columns, attnotnull=false, exact OIDs and collations.
		var attributes [][]any
		for i, name := range dbConflictsNames {
			oid, collation := int64(20), int64(0)
			if i == 0 {
				oid = 26
			} else if i == 1 {
				oid, collation = 19, 950
			}
			attributes = append(attributes, []any{int64(i + 1), name, oid, false, int64(-1), collation, int64(0)})
		}
		shape := fixture.Select(
			"SELECT attnum,attname,atttypid,attnotnull,atttypmod,attcollation,attndims FROM pg_attribute WHERE attrelid='pg_catalog.pg_stat_database_conflicts'::regclass AND attnum>0 AND NOT attisdropped ORDER BY attnum",
			[]string{"attnum", "attname", "atttypid", "attnotnull", "atttypmod", "attcollation", "attndims"},
			[]string{"INT2", "NAME", "OID", "BOOL", "INT4", "OID", "INT2"},
			attributes,
		)
		links := fixture.Select(
			"SELECT c.relkind,c.relnatts,c.oid=t.typrelid AS relation_link,t.typarray=a.oid AS array_link,a.typelem=t.oid AS element_link FROM pg_class c JOIN pg_type t ON t.oid=c.reltype JOIN pg_type a ON a.oid=t.typarray WHERE c.oid='pg_catalog.pg_stat_database_conflicts'::regclass",
			[]string{"relkind", "relnatts", "relation_link", "array_link", "element_link"},
			[]string{"CHAR", "INT2", "BOOL", "BOOL", "BOOL"},
			[][]any{{"v", int64(8), true, true, true}},
		)
		infoViews := fixture.Select(
			"SELECT is_updatable,is_insertable_into,is_trigger_updatable,is_trigger_deletable,is_trigger_insertable_into FROM information_schema.views WHERE table_schema='pg_catalog' AND table_name='pg_stat_database_conflicts'",
			[]string{"is_updatable", "is_insertable_into", "is_trigger_updatable", "is_trigger_deletable", "is_trigger_insertable_into"},
			[]string{"VARCHAR", "VARCHAR", "VARCHAR", "VARCHAR", "VARCHAR"},
			[][]any{{"YES", "YES", "NO", "NO", "NO"}},
		)
		infoColumns := fixture.Select(
			"SELECT column_name,is_updatable FROM information_schema.columns WHERE table_schema='pg_catalog' AND table_name='pg_stat_database_conflicts' ORDER BY ordinal_position",
			[]string{"column_name", "is_updatable"},
			[]string{"NAME", "VARCHAR"},
			[][]any{
				{"datid", "YES"},
				{"datname", "YES"},
				{"confl_tablespace", "NO"},
				{"confl_lock", "NO"},
				{"confl_snapshot", "NO"},
				{"confl_bufferpin", "NO"},
				{"confl_deadlock", "NO"},
				{"confl_active_logicalslot", "NO"},
			},
		)
		steps := []fixture.Step{shape, links, infoViews, infoColumns}
		// pg_relation_is_updatable / pg_column_is_updatable are not callable native SQL builtins;
		// verify exact bitmask on PostgreSQL while information_schema.views/columns prove both.
		if b.PG {
			steps = append(steps, fixture.Select(
				"SELECT pg_relation_is_updatable('pg_catalog.pg_stat_database_conflicts'::regclass, false) AS u, pg_column_is_updatable('pg_catalog.pg_stat_database_conflicts'::regclass, 1::smallint, false) AS c1, pg_column_is_updatable('pg_catalog.pg_stat_database_conflicts'::regclass, 2::smallint, false) AS c2, pg_column_is_updatable('pg_catalog.pg_stat_database_conflicts'::regclass, 3::smallint, false) AS c3",
				[]string{"u", "c1", "c2", "c3"},
				[]string{"INT4", "BOOL", "BOOL", "BOOL"},
				[][]any{{int64(28), true, true, false}},
			))
		}
		for _, step := range steps {
			fixture.PgDescriptionExecutorRows(t, p, b, c, step)
			fixture.PgDescriptionExecutorRows(t, p, b, c, fixture.Prepared(step))
		}

		// Six routine metadata rows in pg_proc.
		var routineRows [][]any
		for _, g := range dbConflictsGetters {
			routineRows = append(routineRows, []any{g.oid, g.routine, "f", int64(20), true, "s", "r", false})
		}
		routines := fixture.Select(
			"SELECT oid, proname, prokind, prorettype, proisstrict, provolatile, proparallel, proretset FROM pg_catalog.pg_proc WHERE pronamespace='pg_catalog'::regnamespace AND oid IN (3065,3066,3067,3068,3069,6309) ORDER BY oid",
			[]string{"oid", "proname", "prokind", "prorettype", "proisstrict", "provolatile", "proparallel", "proretset"},
			[]string{"OID", "NAME", "CHAR", "OID", "BOOL", "CHAR", "CHAR", "BOOL"},
			routineRows,
		)
		fixture.PgDescriptionExecutorRows(t, p, b, c, routines)
		fixture.PgDescriptionExecutorRows(t, p, b, c, fixture.Prepared(routines))

		if !b.PG {
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select(
				"SELECT c.oid,c.reltype,t.typarray FROM pg_class c JOIN pg_type t ON t.oid=c.reltype WHERE c.oid='pg_catalog.pg_stat_database_conflicts'::regclass",
				[]string{"oid", "reltype", "typarray"},
				[]string{"OID", "OID", "OID"},
				[][]any{{int64(12275), int64(12277), int64(12276)}},
			))
		}

		// pg_views and pg_get_viewdef (default & pretty).
		const definition = ` SELECT oid AS datid,
    datname,
    pg_stat_get_db_conflict_tablespace(oid) AS confl_tablespace,
    pg_stat_get_db_conflict_lock(oid) AS confl_lock,
    pg_stat_get_db_conflict_snapshot(oid) AS confl_snapshot,
    pg_stat_get_db_conflict_bufferpin(oid) AS confl_bufferpin,
    pg_stat_get_db_conflict_startup_deadlock(oid) AS confl_deadlock,
    pg_stat_get_db_conflict_logicalslot(oid) AS confl_active_logicalslot
   FROM pg_database d;`
		for _, query := range []string{
			"SELECT definition FROM pg_views WHERE schemaname='pg_catalog' AND viewname='pg_stat_database_conflicts'",
			"SELECT pg_get_viewdef('pg_catalog.pg_stat_database_conflicts'::regclass) AS definition",
			"SELECT pg_get_viewdef('pg_catalog.pg_stat_database_conflicts'::regclass, true) AS definition",
		} {
			step := fixture.Select(query, []string{"definition"}, []string{"TEXT"}, [][]any{{definition}})
			fixture.RunStep(t, p.Ctx, c, b.Recorder, step)
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Prepared(step))
		}

		// Pre-cancelled context on native.
		if !b.PG {
			ctx, cancel := context.WithCancel(p.Ctx)
			cancel()
			held := bgwriterHeld(t, p, c, dbConflictsSQL)
			defer held.Statement.Close()
			for _, exec := range []fixture.Executor{c, held} {
				rows, err := exec.QueryContext(ctx, dbConflictsSQL)
				if rows != nil {
					rows.Close()
					t.Fatal("pre-canceled query returned rows")
				}
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("expected context.Canceled, got %v", err)
				}
			}
		}
	})
}
