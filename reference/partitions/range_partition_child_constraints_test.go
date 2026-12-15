package reference_test

import (
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferenceRangePartitionChildConstraints(t *testing.T) {
	fixture.RangePartitionScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
		run(fixture.Exec("CREATE TABLE rp_local(k INT,payload INT DEFAULT 10,CONSTRAINT rp_parent_check CHECK(payload>0)) PARTITION BY RANGE(k)", 0))
		run(fixture.Exec("CREATE TABLE rp_local_leaf PARTITION OF rp_local(payload NOT NULL DEFAULT 20,CONSTRAINT rp_child_check CHECK(payload<30)) FOR VALUES FROM(1) TO(3)", 0))
		run(fixture.Exec("INSERT INTO rp_local(k) VALUES(1)", 1))
		run(fixture.Prepared(fixture.Exec("INSERT INTO rp_local_leaf(k) VALUES($1)", 1, 2)))
		run(fixture.Select("SELECT * FROM rp_local ORDER BY k", []string{"k", "payload"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(10)}, {int64(2), int64(20)}}))
		run(fixture.RangePartitionError("INSERT INTO rp_local VALUES(1,11),(2,NULL)", "23502", `null value in column "payload" of relation "rp_local_leaf" violates not-null constraint`, fixture.Diagnostic{Detail: "Failing row contains (2, null).", Schema: "public", Table: "rp_local_leaf", Column: "payload"}))
		run(fixture.RangePartitionError("INSERT INTO rp_local VALUES(1,11),(2,30)", "23514", `new row for relation "rp_local_leaf" violates check constraint "rp_child_check"`, fixture.Diagnostic{Detail: "Failing row contains (2, 30).", Schema: "public", Table: "rp_local_leaf", Constraint: "rp_child_check"}))
		run(fixture.RangePartitionError("INSERT INTO rp_local_leaf VALUES(1,0)", "23514", `new row for relation "rp_local_leaf" violates check constraint "rp_parent_check"`, fixture.Diagnostic{Detail: "Failing row contains (1, 0).", Schema: "public", Table: "rp_local_leaf", Constraint: "rp_parent_check"}))
		run(fixture.Select("SELECT * FROM rp_local_leaf ORDER BY k", []string{"k", "payload"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(10)}, {int64(2), int64(20)}}))
	})
}
