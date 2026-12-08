package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

// A changed builtin domain default replaces the released default and its tree.
func TestReferenceNodeTreeExactRepresentationBuiltinDomainDefault(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			// The domain belongs to the whole database.
			tx, err := b.DB.BeginTx(p.Ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			exec := func(query string) { fixture.RunStep(t, p.Ctx, tx, b.Recorder, fixture.Exec(query, 0)) }
			const tree = "SELECT typdefaultbin FROM pg_type WHERE oid='information_schema.time_stamp'::regtype"
			text := func(domain string, want any) {
				t.Helper()
				fixture.RunStep(t, p.Ctx, tx, b.Recorder, fixture.Prepared(fixture.Select("SELECT typdefault FROM pg_type WHERE oid='information_schema."+domain+"'::regtype", []string{"typdefault"}, []string{"TEXT"}, [][]any{{want}})))
			}
			released := fixture.NodeTreeTimestamp
			text("time_stamp", "CURRENT_TIMESTAMP(2)")
			fixture.NodeTreeRead(t, p, b, tx, tree, &released)
			exec("ALTER DOMAIN information_schema.time_stamp SET DEFAULT CURRENT_TIMESTAMP(1)")
			changed := "{FUNCEXPR :funcid 1967 :funcresulttype 1184 :funcretset false :funcvariadic false :funcformat 2 :funccollid 0 :inputcollid 0 :args ({SQLVALUEFUNCTION :op 4 :type 1184 :typmod 1 :location -1} " + fixture.NodeTreeIntDatum(23, 4, "2 0 0 0 0 0 0 0") + ") :location -1}"
			text("time_stamp", "CURRENT_TIMESTAMP(1)")
			fixture.NodeTreeRead(t, p, b, tx, tree, &changed)
			exec("ALTER DOMAIN information_schema.time_stamp DROP DEFAULT")
			text("time_stamp", nil)
			fixture.NodeTreeRead(t, p, b, tx, tree, nil)
			exec("ALTER DOMAIN information_schema.yes_or_no SET DEFAULT 'YES'")
			text("yes_or_no", "'YES'::character varying")
		})
	}
}

// Installing a dependent extension resolves its CHECK helpers by their release
// role, not by their current extension membership.
func TestReferenceNodeTreeExactRepresentationDetachedCheckHelper(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			nodeTreeExec(t, p, b, "CREATE EXTENSION cube", "ALTER EXTENSION cube DROP FUNCTION cube_dim(cube)", "CREATE EXTENSION earthdistance")
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Prepared(fixture.Select(
				"SELECT conname::text AS conname, conbin IS NOT NULL AS published FROM pg_constraint WHERE contypid='earth'::regtype ORDER BY 1",
				[]string{"conname", "published"}, []string{"TEXT", "BOOL"},
				[][]any{{"not_3d", true}, {"not_point", true}, {"on_surface", true}})))
		})
	}
}
