package reference_test

import (
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func nteBuiltinRewrite(t *testing.T, p *fixture.Pair, b fixture.Backend, index bool) string {
	t.Helper()
	columns := []string{"pid", "datid", "relid"}
	for n := 1; n <= 20; n++ {
		columns = append(columns, fmt.Sprintf("param%d", n))
	}
	database := []string{"oid", "datname", "datdba", "encoding", "datlocprovider", "datistemplate", "datallowconn", "dathasloginevt", "datconnlimit", "datfrozenxid", "datminmxid", "dattablespace", "datcollate", "datctype", "datlocale", "daticurules", "datcollversion", "datacl"}
	command := "COPY"
	if index {
		command = "CREATE INDEX"
	}
	function := strings.Replace(fixture.NodeTreeFunction(3318, 2249, 0, 100, nteText(command)), ":funcretset false", ":funcretset true", 1)
	source := nteFunctionRTE("", "s", columns, function)
	db := nteRelationRTE(1262, "pg_database", "d", database, 1, true, true)
	leftVars, rightVars := make([]string, 23), make([]string, 18)
	leftIndexes, rightIndexes := make([]string, 23), make([]string, 18)
	v := func(att int) string {
		typ := int64(20)
		if att == 1 {
			typ = 23
		} else if att == 2 || att == 3 {
			typ = 26
		}
		return fixture.NodeTreeVar(1, att, typ, 0)
	}
	for i := range leftVars {
		leftVars[i], leftIndexes[i] = v(i+1), fmt.Sprint(i+1)
	}
	for i, name := range database {
		var typ, collation int64
		var attribute int
		if err := b.DB.QueryRowContext(p.Ctx, "SELECT attnum,atttypid,attcollation FROM pg_attribute WHERE attrelid=1262 AND attname=$1", name).Scan(&attribute, &typ, &collation); err != nil {
			t.Fatal(name, err)
		}
		if attribute != i+1 {
			t.Fatal("database attribute identity", name, attribute)
		}
		rightVars[i] = strings.Replace(fixture.NodeTreeVar(2, attribute, typ, collation), ":varnullingrels (b)", ":varnullingrels (b 3)", 1)
		rightIndexes[i] = fmt.Sprint(attribute)
	}
	joinColumns := append(append([]string(nil), columns...), database...)
	joinVars := append(leftVars, rightVars...)
	joinRTE := "{RANGETBLENTRY :alias <> :eref " + nteAlias("unnamed_join", joinColumns) + " :rtekind 2 :jointype 1 :joinmergedcols 0 :joinaliasvars " + nteList(joinVars...) + " :joinleftcols (i " + strings.Join(leftIndexes, " ") + ") :joinrightcols (i " + strings.Join(rightIndexes, " ") + ") :join_using_alias <> :lateral false :inFromCl true :securityQuals <>}"
	condition := nteOperator(607, 184, 16, 0, 0, v(2), fixture.NodeTreeVar(2, 1, 26, 0))
	join := "{JOINEXPR :jointype 1 :isNatural false :larg " + nteReference(1) + " :rarg " + nteReference(2) + " :usingClause <> :join_using_alias <> :quals " + condition + " :alias <> :rtindex 3}"
	targets := []string{nteTarget(v(1), 1, "pid", 0, 0, 0, false), nteTarget(v(2), 2, "datid", 0, 0, 0, false), nteTarget(rightVars[1], 3, "datname", 1262, 2, 0, false), nteTarget(v(3), 4, "relid", 0, 0, 0, false)}
	integer := func(n int) string { return fixture.NodeTreeIntDatum(23, 4, fmt.Sprintf("%d 0 0 0 0 0 0 0", n)) }
	caseExpr := func(test string, start int, labels []string) string {
		branches := make([]string, len(labels))
		for i, label := range labels {
			condition := nteOperator(416, 474, 16, 0, 0, "{CASETESTEXPR :typeId 20 :typeMod -1 :collation 0}", integer(start+i))
			branches[i] = nteWhen(condition, nteText(label))
		}
		return "{CASEEXPR :casetype 25 :casecollid 100 :arg " + test + " :args " + nteList(branches...) + " :defresult " + fixture.NodeTreeNull(25, -1, false, 100) + " :location -1}"
	}
	add := func(name, expression string) {
		targets = append(targets, nteTarget(expression, len(targets)+1, name, 0, 0, 0, false))
	}
	if !index {
		add("command", caseExpr(v(8), 1, []string{"COPY FROM", "COPY TO"}))
		add("type", caseExpr(v(9), 1, []string{"FILE", "PROGRAM", "PIPE", "CALLBACK"}))
		for _, tc := range []struct {
			name string
			att  int
		}{{"bytes_processed", 4}, {"bytes_total", 5}, {"tuples_processed", 6}, {"tuples_excluded", 7}, {"tuples_skipped", 10}} {
			add(tc.name, v(tc.att))
		}
	} else {
		cast := func(value string) string {
			return strings.Replace(fixture.NodeTreeFunction(1287, 26, 0, 0, value), ":funcformat 0", ":funcformat 1", 1)
		}
		add("index_relid", cast(v(10)))
		add("command", caseExpr(v(4), 1, []string{"CREATE INDEX", "CREATE INDEX CONCURRENTLY", "REINDEX", "REINDEX CONCURRENTLY"}))
		phase := caseExpr(v(13), 0, []string{"initializing", "waiting for writers before build", "building index", "waiting for writers before validation", "index validation: scanning index", "index validation: sorting tuples", "index validation: scanning table", "waiting for old snapshots", "waiting for readers before marking dead", "waiting for readers before dropping"})
		phaseName := fixture.NodeTreeFunction(676, 25, 100, 0, cast(v(12)), v(14))
		concat := nteOperator(654, 1258, 25, 100, 100, nteText(": "), phaseName)
		coalesce := "{COALESCEEXPR :coalescetype 25 :coalescecollid 100 :args (" + concat + " " + nteText("") + ") :location -1}"
		building := nteOperator(654, 1258, 25, 100, 100, nteText("building index"), coalesce)
		phase = strings.Replace(phase, ":result "+nteText("building index"), ":result "+building, 1)
		add("phase", phase)
		for _, tc := range []struct {
			name string
			att  int
		}{{"lockers_total", 7}, {"lockers_done", 8}, {"current_locker_pid", 9}, {"blocks_total", 19}, {"blocks_done", 20}, {"tuples_total", 15}, {"tuples_done", 16}, {"partitions_total", 17}, {"partitions_done", 18}} {
			add(tc.name, v(tc.att))
		}
	}
	return nteList(nteSelectQuery(nteList(source, db, joinRTE), nteList(ntePermission(1262, true, "(b 8 9)")), nteList(join), "<>", targets, false))
}

func nodeTreeBuiltinRewritesExact(t *testing.T) {
	for _, name := range []string{"pg_stat_progress_copy", "pg_stat_progress_create_index"} {
		t.Run(name, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					query := " FROM pg_rewrite WHERE ev_class='pg_catalog." + name + "'::regclass AND rulename='_RETURN'"
					fixture.NodeTreeRoutes(t, p, b, "SELECT ev_qual"+query, "<>", nil, "")
					fixture.NodeTreeRoutes(t, p, b, "SELECT ev_action"+query, nteBuiltinRewrite(t, p, b, name == "pg_stat_progress_create_index"), nil, "")
				})
			}
		})
	}
}
