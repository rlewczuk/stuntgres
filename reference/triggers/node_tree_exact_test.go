package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceNodeTreeExactRepresentationTriggers(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			for _, q := range []string{"CREATE TABLE nte_trigger(v integer)", "CREATE FUNCTION nte_trigger_fn() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NEW; END$$", "CREATE TRIGGER nte_new BEFORE INSERT ON nte_trigger FOR EACH ROW WHEN(NEW.v>1) EXECUTE FUNCTION nte_trigger_fn()", "CREATE TRIGGER nte_old BEFORE UPDATE ON nte_trigger FOR EACH ROW WHEN(OLD.v>1) EXECUTE FUNCTION nte_trigger_fn()", "CREATE TRIGGER nte_absent BEFORE DELETE ON nte_trigger FOR EACH ROW EXECUTE FUNCTION nte_trigger_fn()"} {
				fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec(q, 0))
			}
			for _, tc := range []struct {
				name  string
				varno int
			}{{"nte_new", 2}, {"nte_old", 1}} {
				predicate := fixture.NodeTreeIntOp(521, 16, fixture.NodeTreeVar(tc.varno, 1, 23, 0), fixture.NodeTreeIntOne)
				fixture.NodeTreeRoutes(t, p, b, "SELECT tgqual FROM pg_trigger WHERE tgname='"+tc.name+"'", predicate, nil, "")
			}
			fixture.NodeTreeRead(t, p, b, b.DB, "SELECT tgqual FROM pg_trigger WHERE tgname='nte_absent'", nil)
		})
	}
}
