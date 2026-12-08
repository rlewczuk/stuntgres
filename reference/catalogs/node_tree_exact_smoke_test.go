package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceNodeTreeExactRepresentationFeatureSmoke(t *testing.T) {
	// Each serial child owns a bounded scenario and its cleanup. This is an
	// untagged public consumer, not an oracle-only discovery harness.
	t.Run("attribute_defaults_generated", TestReferenceNodeTreeExactRepresentationAttributeDefaults)
	t.Run("table_domain_checks", TestReferenceNodeTreeExactRepresentationConstraints)
	t.Run("domain_builtin_defaults", TestReferenceNodeTreeExactRepresentationTypes)
	t.Run("statistics_before_analyze", TestReferenceNodeTreeExactRepresentationStatistics)
	t.Run("routine_defaults_checked_quoted", TestReferenceNodeTreeExactRepresentationRoutines)
	t.Run("declarations", TestReferenceNodeTreeExactRepresentationDeclarations)
	t.Run("publication", TestReferenceNodeTreeExactRepresentationPublications)
	t.Run("released_view", nodeTreeViewExact)
	t.Run("released_nothing", TestReferenceNodeTreeExactRepresentationRuleNothing)
	t.Run("builtin_rewrite", TestReferenceNodeTreeExactRepresentationBuiltinRewrites)
	t.Run("non_evaluating", TestReferenceNodeTreeExactRepresentationEffects)
	t.Run("stored_value_destination", TestReferenceNodeTreeExactRepresentationReplayValues)
	t.Run("unowned_reg_numbers", TestReferenceNodeTreeExactRepresentationUnownedAliases)
	t.Run("other_public_owners", nodeTreeOtherOwnersSmoke)
}

func nodeTreeOtherOwnersSmoke(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			nodeTreeExec(t, p, b,
				"CREATE TABLE nte_other(v integer)",
				"CREATE INDEX nte_other_index ON nte_other((v+1)) WHERE v>1",
				"CREATE POLICY nte_other_policy ON nte_other USING(v>1) WITH CHECK(v>1)",
				"CREATE FUNCTION nte_other_trigger_fn() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NEW; END$$",
				"CREATE TRIGGER nte_other_trigger BEFORE INSERT ON nte_other FOR EACH ROW WHEN(NEW.v>1) EXECUTE FUNCTION nte_other_trigger_fn()",
				"CREATE FUNCTION nte_other_atomic() RETURNS integer BEGIN ATOMIC SELECT 1; END",
				"CREATE TABLE nte_part(v integer) PARTITION BY HASH((v+1))",
				"CREATE TABLE nte_hash PARTITION OF nte_part FOR VALUES WITH(MODULUS 4,REMAINDER 1)",
				"CREATE TABLE nte_range(v integer) PARTITION BY RANGE(v)",
				"CREATE TABLE nte_range_leaf PARTITION OF nte_range FOR VALUES FROM(MINVALUE) TO(MAXVALUE)",
				"CREATE TABLE nte_list(v integer) PARTITION BY LIST(v)",
				"CREATE TABLE nte_list_leaf PARTITION OF nte_list FOR VALUES IN(1)",
				"CREATE TABLE nte_list_default PARTITION OF nte_list DEFAULT")
			v := fixture.NodeTreeVar(1, 1, 23, 0)
			expression := fixture.NodeTreeIntOp(551, 23, v, fixture.NodeTreeIntOne)
			predicate := fixture.NodeTreeIntOp(521, 16, v, fixture.NodeTreeIntOne)
			for _, tc := range []struct{ query, payload string }{
				{"SELECT indexprs FROM pg_index WHERE indexrelid='nte_other_index'::regclass", "(" + expression + ")"},
				{"SELECT indpred FROM pg_index WHERE indexrelid='nte_other_index'::regclass", predicate},
				{"SELECT polqual FROM pg_policy WHERE polname='nte_other_policy'", predicate},
				{"SELECT polwithcheck FROM pg_policy WHERE polname='nte_other_policy'", predicate},
				{"SELECT tgqual FROM pg_trigger WHERE tgname='nte_other_trigger'", fixture.NodeTreeIntOp(521, 16, fixture.NodeTreeVar(2, 1, 23, 0), fixture.NodeTreeIntOne)},
				{"SELECT prosqlbody FROM pg_proc WHERE proname='nte_other_atomic'", "((" + fixture.NodeTreeSelect(fixture.NodeTreeIntOne) + "))"},
				{"SELECT partexprs FROM pg_partitioned_table WHERE partrelid='nte_part'::regclass", "(" + expression + ")"},
				{"SELECT relpartbound FROM pg_class WHERE oid='nte_hash'::regclass", fixture.NodeTreeHashBound},
				{"SELECT relpartbound FROM pg_class WHERE oid='nte_list_leaf'::regclass", "{PARTITIONBOUNDSPEC :strategy l :is_default false :modulus 0 :remainder 0 :listdatums (" + fixture.NodeTreeIntOne + ") :lowerdatums <> :upperdatums <> :location -1}"},
				{"SELECT relpartbound FROM pg_class WHERE oid='nte_list_default'::regclass", "{PARTITIONBOUNDSPEC :strategy l :is_default true :modulus 0 :remainder 0 :listdatums <> :lowerdatums <> :upperdatums <> :location -1}"},
				{"SELECT relpartbound FROM pg_class WHERE oid='nte_range_leaf'::regclass", "{PARTITIONBOUNDSPEC :strategy r :is_default false :modulus 0 :remainder 0 :listdatums <> :lowerdatums ({PARTITIONRANGEDATUM :kind -1 :value <> :location -1}) :upperdatums ({PARTITIONRANGEDATUM :kind 1 :value <> :location -1}) :location -1}"},
			} {
				fixture.NodeTreeRoutes(t, p, b, tc.query, tc.payload, nil, "")
			}
		})
	}
}
