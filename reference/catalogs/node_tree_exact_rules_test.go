package reference_test

import (
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceNodeTreeExactRepresentationRuleNothing(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			nodeTreeExec(t, p, b, "CREATE TABLE nte_rule(v integer)", "CREATE RULE nte_nothing AS ON UPDATE TO nte_rule DO INSTEAD NOTHING")
			var relation int64
			if err := b.DB.QueryRowContext(p.Ctx, "SELECT 'nte_rule'::regclass::oid").Scan(&relation); err != nil {
				t.Fatal(err)
			}
			old := nteRelationRTE(relation, "nte_rule", "old", []string{"v"}, 1, false, false)
			new := nteRelationRTE(relation, "nte_rule", "new", []string{"v"}, 2, false, false)
			permissions := nteList(ntePermission(relation, false, "(b)"), ntePermission(relation, false, "(b)"))
			query := nteSelectQuery(nteList(old, new), permissions, "<>", "<>", nil, false)
			query = strings.Replace(query, ":commandType 1", ":commandType 7", 1)
			query = strings.Replace(query, ":canSetTag true", ":canSetTag false", 1)
			where := " FROM pg_rewrite WHERE ev_class='nte_rule'::regclass AND rulename='nte_nothing'"
			fixture.NodeTreeRoutes(t, p, b, "SELECT ev_qual"+where, "<>", nil, "")
			fixture.NodeTreeRoutes(t, p, b, "SELECT ev_action"+where, nteList(query), nil, "")
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec("INSERT INTO nte_rule VALUES(1)", 1))
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec("UPDATE nte_rule SET v=2", 0))
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Select("SELECT v FROM nte_rule", []string{"v"}, []string{"INT4"}, [][]any{{int64(1)}}))
		})
	}
}
