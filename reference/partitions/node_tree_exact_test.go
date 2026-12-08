package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func ntePartitionExec(t *testing.T, p *fixture.Pair, b fixture.Backend, queries ...string) {
	t.Helper()
	for _, q := range queries {
		fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec(q, 0))
	}
}

func TestReferenceNodeTreeExactRepresentationPartitions(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			ntePartitionExec(t, p, b, "CREATE TABLE nte_partition(a integer,b integer) PARTITION BY RANGE(a,(b+1))", "CREATE TABLE nte_partition_default PARTITION OF nte_partition DEFAULT", "CREATE TABLE nte_plain_partition(a integer) PARTITION BY HASH(a)")
			expression := "(" + fixture.NodeTreeIntOp(551, 23, fixture.NodeTreeVar(1, 2, 23, 0), fixture.NodeTreeIntOne) + ")"
			fixture.NodeTreeRoutes(t, p, b, "SELECT partexprs FROM pg_partitioned_table WHERE partrelid='nte_partition'::regclass", expression, nil, "")
			fixture.NodeTreeRead(t, p, b, b.DB, "SELECT partexprs FROM pg_partitioned_table WHERE partrelid='nte_plain_partition'::regclass", nil)
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec("INSERT INTO nte_partition VALUES(2,3)", 1))
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Select("SELECT a,b FROM nte_partition", []string{"a", "b"}, []string{"INT4", "INT4"}, [][]any{{int64(2), int64(3)}}))
		})
	}
}

func TestReferenceNodeTreeExactRepresentationPartitionBounds(t *testing.T) {
	for _, tc := range []struct{ name, setup, payload string }{
		{"hash", "CREATE TABLE nte_parent(v integer) PARTITION BY HASH(v); CREATE TABLE nte_child PARTITION OF nte_parent FOR VALUES WITH(MODULUS 4,REMAINDER 1)", fixture.NodeTreeHashBound},
		{"default", "CREATE TABLE nte_parent(v integer) PARTITION BY LIST(v); CREATE TABLE nte_child PARTITION OF nte_parent DEFAULT", "{PARTITIONBOUNDSPEC :strategy l :is_default true :modulus 0 :remainder 0 :listdatums <> :lowerdatums <> :upperdatums <> :location -1}"},
		{"list", "CREATE TABLE nte_parent(v integer) PARTITION BY LIST(v); CREATE TABLE nte_child PARTITION OF nte_parent FOR VALUES IN(1,NULL)", "{PARTITIONBOUNDSPEC :strategy l :is_default false :modulus 0 :remainder 0 :listdatums (" + fixture.NodeTreeIntOne + " " + fixture.NodeTreeNull(23, 4, true, 0) + ") :lowerdatums <> :upperdatums <> :location -1}"},
		{"range", "CREATE TABLE nte_parent(v integer) PARTITION BY RANGE(v); CREATE TABLE nte_child PARTITION OF nte_parent FOR VALUES FROM(MINVALUE) TO(1)", "{PARTITIONBOUNDSPEC :strategy r :is_default false :modulus 0 :remainder 0 :listdatums <> :lowerdatums ({PARTITIONRANGEDATUM :kind -1 :value <> :location -1}) :upperdatums ({PARTITIONRANGEDATUM :kind 0 :value " + fixture.NodeTreeIntOne + " :location -1}) :location -1}"},
		{"maximum", "CREATE TABLE nte_parent(v integer) PARTITION BY RANGE(v); CREATE TABLE nte_child PARTITION OF nte_parent FOR VALUES FROM(1) TO(MAXVALUE)", "{PARTITIONBOUNDSPEC :strategy r :is_default false :modulus 0 :remainder 0 :listdatums <> :lowerdatums ({PARTITIONRANGEDATUM :kind 0 :value " + fixture.NodeTreeIntOne + " :location -1}) :upperdatums ({PARTITIONRANGEDATUM :kind 1 :value <> :location -1}) :location -1}"},
		{"multibyte", "CREATE TABLE nte_parent(v text) PARTITION BY LIST(v); CREATE TABLE nte_child PARTITION OF nte_parent FOR VALUES IN('é')", "{PARTITIONBOUNDSPEC :strategy l :is_default false :modulus 0 :remainder 0 :listdatums (" + fixture.NodeTreeTextEAcute + ") :lowerdatums <> :upperdatums <> :location -1}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					ntePartitionExec(t, p, b, tc.setup)
					fixture.NodeTreeRoutes(t, p, b, "SELECT relpartbound FROM pg_class WHERE oid='nte_child'::regclass", tc.payload, nil, "")
					fixture.NodeTreeRead(t, p, b, b.DB, "SELECT relpartbound FROM pg_class WHERE oid='nte_parent'::regclass", nil)
				})
			}
		})
	}
}
