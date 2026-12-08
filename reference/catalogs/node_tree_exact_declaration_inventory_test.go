package reference_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// nteDeclarationIdentities resolves the identity slots of one template.
func nteDeclarationIdentities(t *testing.T, p *fixture.Pair, b fixture.Backend, template string, named map[string]string) string {
	t.Helper()
	resolve := func(query string) string {
		t.Helper()
		var oid int64
		if err := b.DB.QueryRowContext(p.Ctx, query).Scan(&oid); err != nil {
			t.Fatal(query, err)
		}
		return strconv.FormatInt(oid, 10)
	}
	for {
		_, rest, ok := strings.Cut(template, "@")
		if !ok {
			return template
		}
		slot, _, ok := strings.Cut(rest, "@")
		if !ok {
			t.Fatal("unterminated identity slot", template)
		}
		kind, argument, _ := strings.Cut(slot, ":")
		var query string
		switch kind {
		case "operator", "implementation":
			parts := strings.Split(argument, ",")
			column := map[string]string{"operator": "oid", "implementation": "oprcode::oid"}[kind]
			query = fmt.Sprintf("SELECT %s::bigint FROM pg_operator WHERE oprnamespace=11 AND oprname='%s' AND oprleft=%s AND oprright=%s", column, parts[0], parts[1], parts[2])
		case "dbtype", "dbcoll":
			column := map[string]string{"dbtype": "atttypid", "dbcoll": "attcollation"}[kind]
			query = fmt.Sprintf("SELECT %s::bigint FROM pg_attribute WHERE attrelid=1262 AND attnum=%s", column, argument)
		default:
			if named[slot] == "" {
				t.Fatal("unknown identity slot", slot)
			}
			query = "SELECT " + named[slot] + "::oid::bigint"
		}
		template = strings.ReplaceAll(template, "@"+slot+"@", resolve(query))
	}
}

// Every builtin declaration body and builtin view rewrite, and the installed
// declaration bodies that no owner-specific template covers.
func TestReferenceNodeTreeExactRepresentationDeclarationInventory(t *testing.T) {
	templates := fixture.NodeTreeDeclarations(t)
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			read := func(key, query string, named map[string]string) {
				t.Helper()
				template, ok := templates[key]
				if !ok {
					t.Fatal("missing template", key)
				}
				payload := nteDeclarationIdentities(t, p, b, template, named)
				t.Run(key, func(t *testing.T) { fixture.NodeTreeRoutes(t, p, b, query, payload, nil, "") })
			}
			builtins := 0
			for key := range templates {
				if oid, ok := strings.CutPrefix(key, "builtin/"); ok {
					builtins++
					read(key, "SELECT prosqlbody FROM pg_proc WHERE oid="+oid, nil)
				}
			}
			if builtins != 45 {
				t.Fatal("builtin declaration inventory", builtins)
			}
			for key, view := range map[string]string{
				"copy": "pg_stat_progress_copy", "index": "pg_stat_progress_create_index",
				"pg_seclabels": "", "pg_stat_database": "", "pg_stat_progress_analyze": "", "pg_stat_progress_cluster": "",
				"pg_stat_subscription": "", "pg_stat_subscription_stats": "", "pg_stat_wal": "",
			} {
				if view == "" {
					view = key
				}
				from := " FROM pg_rewrite WHERE ev_class='pg_catalog." + view + "'::regclass AND rulename='_RETURN'"
				read("rewrite/"+key, "SELECT ev_action"+from, nil)
				fixture.NodeTreeRoutes(t, p, b, "SELECT ev_qual"+from, "<>", nil, "")
			}
			nodeTreeExec(t, p, b, "CREATE EXTENSION cube", "CREATE EXTENSION earthdistance", "CREATE EXTENSION pageinspect", "CREATE EXTENSION pg_freespacemap", "CREATE EXTENSION xml2")
			procedure := func(signature string) string { return "'" + signature + "'::regprocedure" }
			earth := map[string]string{
				"earth": "'earth'::regtype", "cube": "'cube'::regtype",
				"cubedistance": procedure("cube_distance(cube,cube)"), "cubeenlarge": procedure("cube_enlarge(cube,float8,integer)"),
				"member:3": procedure("sec_to_gc(float8)"), "member:4": procedure("gc_to_sec(float8)"),
			}
			pages := map[string]string{
				"member:15": procedure("heap_page_items(bytea)"),
				"member:18": procedure("tuple_data_split(oid,bytea,integer,integer,text,boolean)"),
				"member:19": procedure("heap_page_item_attrs(bytea,regclass,boolean)"),
			}
			xml := map[string]string{"member:5": procedure("xpath_nodeset(text,text,text,text)"), "member:8": procedure("xpath_list(text,text,text)")}
			for _, tc := range []struct {
				key, signature string
				named          map[string]string
			}{
				{"earthdistance/6", "earth_distance(earth,earth)", earth},
				{"earthdistance/7", "earth_box(earth,float8)", earth},
				{"pageinspect/0", "heap_page_item_attrs(bytea,regclass,boolean)", pages},
				{"pageinspect/1", "heap_page_item_attrs(bytea,regclass)", pages},
				{"pg_freespacemap/0", "pg_freespace(regclass)", map[string]string{"member:0": procedure("pg_freespace(regclass,bigint)")}},
				{"xml2/0", "xpath_nodeset(text,text,text)", xml},
				{"xml2/1", "xpath_nodeset(text,text)", xml},
				{"xml2/2", "xpath_list(text,text)", xml},
			} {
				read(tc.key, "SELECT prosqlbody FROM pg_proc WHERE oid="+procedure(tc.signature), tc.named)
			}
		})
	}
}
