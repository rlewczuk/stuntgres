package reference_test

import (
	"strconv"
	"testing"

	"stuntgres/reference/fixture"
)

func nodeTreeViewExact(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			nodeTreeExec(t, p, b, "CREATE VIEW nte_view AS SELECT 1")
			fixture.NodeTreeRoutes(t, p, b, "SELECT ev_qual FROM pg_rewrite WHERE ev_class='nte_view'::regclass", "<>", nil, "")
			fixture.NodeTreeRoutes(t, p, b, "SELECT ev_action FROM pg_rewrite WHERE ev_class='nte_view'::regclass", "("+fixture.NodeTreeSelect(fixture.NodeTreeIntOne)+")", nil, "")
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Select("SELECT * FROM nte_view", []string{"?column?"}, []string{"INT4"}, [][]any{{int64(1)}}))
		})
	}
}

func TestReferenceNodeTreeExactRepresentationRewrites(t *testing.T) {
	t.Run("released_view_query", nodeTreeViewExact)
}

func TestReferenceNodeTreeExactRepresentationBuiltinRewrites(t *testing.T) {
	// Two actions have separately written templates; DeclarationInventory reads
	// all nine builtin views that publish a rule.
	t.Run("released_complete_payloads", nodeTreeBuiltinRewritesExact)
}

func TestReferenceNodeTreeExactRepresentationEffects(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			nodeTreeExec(t, p, b, "CREATE SEQUENCE nte_ticks START 101", "CREATE TABLE nte_effect(v bigint DEFAULT nextval('nte_ticks'))", "CREATE FUNCTION nte_dormant() RETURNS bigint RETURN nextval('nte_ticks')")
			var oid int64
			if err := b.DB.QueryRowContext(p.Ctx, "SELECT 'nte_ticks'::regclass::oid").Scan(&oid); err != nil {
				t.Fatal(err)
			}
			if oid <= 0 || oid > 4294967295 {
				t.Fatal("actual sequence identity", oid)
			}
			// regclass physical bytes are regenerated from THIS server's identity,
			// not copied from another allocator or compared by digit length.
			bytes := ""
			for shift := uint(0); shift < 64; shift += 8 {
				if bytes != "" {
					bytes += " "
				}
				bytes += nteSignedByte(byte(uint64(oid) >> shift))
			}
			constant := fixture.NodeTreeIntDatum(2205, 4, bytes)
			call := fixture.NodeTreeFunction(1574, 20, 0, 0, constant)
			fixture.NodeTreeRoutes(t, p, b, "SELECT adbin FROM pg_attrdef WHERE adrelid='nte_effect'::regclass", call, nil, "")
			fixture.NodeTreeRoutes(t, p, b, "SELECT prosqlbody FROM pg_proc WHERE proname='nte_dormant'", fixture.NodeTreeReturn(call), nil, "")
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Select("SELECT nextval('nte_ticks') AS v", []string{"v"}, []string{"INT8"}, [][]any{{int64(101)}}))
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Select("INSERT INTO nte_effect DEFAULT VALUES RETURNING v", []string{"v"}, []string{"INT8"}, [][]any{{int64(102)}}))
		})
	}
}

func nteSignedByte(value byte) string {
	return strconv.FormatInt(int64(int8(value)), 10)
}
