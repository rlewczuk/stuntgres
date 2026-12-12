package reference_test

import (
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

const statioSysViewDef = " SELECT relid,\n    indexrelid,\n    schemaname,\n    relname,\n    indexrelname,\n    idx_blks_read,\n    idx_blks_hit\n   FROM pg_statio_all_indexes\n  WHERE ((schemaname = ANY (ARRAY['pg_catalog'::name, 'information_schema'::name])) OR (schemaname ~ '^pg_toast'::text));"

func TestReferenceStatioSysIndexesMetadata(t *testing.T) {
	copyProgressScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		c := vacuumConn(t, p, b)
		for _, view := range []string{"pg_statio_sys_indexes", "pg_catalog.pg_statio_sys_indexes"} {
			for _, predicate := range []string{"false", "indexrelname='pg_class_oid_index'"} {
				q := "SELECT * FROM " + view + " WHERE " + predicate + " ORDER BY indexrelname"
				got := statioRows(t, p, b, c, q)
				if predicate == "false" {
					if len(got) != 0 {
						t.Fatal("empty predicate returned rows", got)
					}
				} else {
					if len(got) != 1 || got[0][2] != "pg_catalog" || got[0][3] != "pg_class" || got[0][4] != "pg_class_oid_index" {
						t.Fatal("bootstrap pg_class_oid_index row", got)
					}
					if got[0][5].(int64) < 0 || got[0][6].(int64) < 0 {
						t.Fatal("negative counters", got)
					}
				}
				stmt, err := c.PrepareContext(p.Ctx, q)
				if err != nil {
					t.Fatal(err)
				}
				rows, err := stmt.QueryContext(p.Ctx)
				if err != nil {
					stmt.Close()
					t.Fatal(err)
				}
				prepared := statioConsumeRows(t, rows, b.PG)
				stmt.Close()
				if predicate == "false" {
					if len(prepared) != 0 {
						t.Fatal("prepared empty predicate returned rows", prepared)
					}
				} else if len(prepared) != 1 || prepared[0][0] != got[0][0] || prepared[0][1] != got[0][1] || prepared[0][2] != "pg_catalog" || prepared[0][3] != "pg_class" || prepared[0][4] != "pg_class_oid_index" {
					t.Fatal("prepared bootstrap identity mismatch", prepared, got)
				}
			}
		}
		var attrs [][]any
		for i, name := range statioNames {
			collation := int64(0)
			if i >= 2 && i <= 4 {
				collation = 950
			}
			attrs = append(attrs, []any{name, int64(i + 1), []int64{26, 26, 19, 19, 19, 20, 20}[i], int64(-1), collation, false, false})
		}
		infoCols := [][]any{
			{"relid", int64(1), "oid", "oid"},
			{"indexrelid", int64(2), "oid", "oid"},
			{"schemaname", int64(3), "name", "name"},
			{"relname", int64(4), "name", "name"},
			{"indexrelname", int64(5), "name", "name"},
			{"idx_blks_read", int64(6), "bigint", "int8"},
			{"idx_blks_hit", int64(7), "bigint", "int8"},
		}
		for _, step := range []fixture.Step{
			fixture.Select("SELECT relnamespace::bigint,relkind,pg_get_userbyid(relowner) AS owner,relhasindex FROM pg_class WHERE oid='pg_catalog.pg_statio_sys_indexes'::regclass", []string{"relnamespace", "relkind", "owner", "relhasindex"}, []string{"INT8", "CHAR", "NAME", "BOOL"}, [][]any{{int64(11), "v", fixture.PGTableViewsOwner(b), false}}),
			fixture.Select("SELECT t.typname,t.typtype,t.typrelid=c.oid AS linked,t.typowner=c.relowner AS owned,a.typname AS array_name,a.typelem=t.oid AS element_link,a.typowner=c.relowner AS array_owned FROM pg_class c JOIN pg_type t ON t.oid=c.reltype JOIN pg_type a ON a.oid=t.typarray WHERE c.oid='pg_catalog.pg_statio_sys_indexes'::regclass", []string{"typname", "typtype", "linked", "owned", "array_name", "element_link", "array_owned"}, []string{"NAME", "CHAR", "BOOL", "BOOL", "NAME", "BOOL", "BOOL"}, [][]any{{"pg_statio_sys_indexes", "c", true, true, "_pg_statio_sys_indexes", true, true}}),
			fixture.Select("SELECT attname,attnum,atttypid::bigint,atttypmod,attcollation::bigint,attnotnull,attisdropped FROM pg_attribute WHERE attrelid='pg_catalog.pg_statio_sys_indexes'::regclass AND attnum>0 ORDER BY attnum", []string{"attname", "attnum", "atttypid", "atttypmod", "attcollation", "attnotnull", "attisdropped"}, []string{"NAME", "INT2", "INT8", "INT4", "INT8", "BOOL", "BOOL"}, attrs),
			fixture.Select("SELECT column_name,ordinal_position,data_type::text,udt_name FROM information_schema.columns WHERE table_schema='pg_catalog' AND table_name='pg_statio_sys_indexes' ORDER BY ordinal_position", []string{"column_name", "ordinal_position", "data_type", "udt_name"}, []string{"NAME", "INT4", "TEXT", "NAME"}, infoCols),
			fixture.Select("SELECT pg_get_viewdef('pg_catalog.pg_statio_sys_indexes'::regclass) AS definition", []string{"definition"}, []string{"TEXT"}, [][]any{{statioSysViewDef}}),
			fixture.Select("SELECT definition FROM pg_views WHERE schemaname='pg_catalog' AND viewname='pg_statio_sys_indexes'", []string{"definition"}, []string{"TEXT"}, [][]any{{statioSysViewDef}}),
		} {
			vacuumRun(t, p, b, c, step)
			vacuumRun(t, p, b, c, fixture.Prepared(step))
		}
		if !b.PG {
			nativeOIDs := fixture.Select(
				"SELECT c.reltype::bigint AS reltype,t.typarray::bigint AS typarray,'pg_catalog.pg_statio_sys_indexes'::regtype::oid::bigint AS regtype_oid FROM pg_class c JOIN pg_type t ON t.oid=c.reltype WHERE c.oid='pg_catalog.pg_statio_sys_indexes'::regclass",
				[]string{"reltype", "typarray", "regtype_oid"},
				[]string{"INT8", "INT8", "INT8"},
				[][]any{{int64(12207), int64(12206), int64(12207)}},
			)
			vacuumRun(t, p, b, c, nativeOIDs)
			vacuumRun(t, p, b, c, fixture.Prepared(nativeOIDs))
		}
		wantMissing := fixture.Diagnostic{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42703", Message: "column \"stats_reset\" does not exist", Position: "8"}
		for _, qualified := range []bool{false, true} {
			for _, prepared := range []bool{false, true} {
				q := "SELECT stats_reset FROM pg_statio_sys_indexes"
				if qualified {
					q = strings.ReplaceAll(q, "pg_statio_sys_indexes", "pg_catalog.pg_statio_sys_indexes")
				}
				s := fixture.ImplicitError(q, wantMissing)
				s.Prepared = prepared
				s.SelectRows = true
				s.ErrorStage = "execute"
				if prepared {
					s.ErrorStage = "prepare"
				}
				vacuumRun(t, p, b, c, s)
			}
		}
	})
}
