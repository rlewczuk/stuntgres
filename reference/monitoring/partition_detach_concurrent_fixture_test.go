package reference_test

import "stuntgres/reference/fixture"

func detachConcurrentState(run func(fixture.Step), attached, pending bool) {
	run(fixture.PartitionDetachGraph("dc_parent", "dc_leave", attached, pending))
	run(fixture.Select("SELECT relispartition,relpartbound IS NULL AS bound_null FROM pg_class WHERE oid='dc_leave'::regclass", []string{"relispartition", "bound_null"}, []string{"BOOL", "BOOL"}, [][]any{{attached, !attached}}))
	run(partitionDetachTopEdges("dc_leave_k_idx", attached))
	run(fixture.PartitionDetachRows("dc_leave", 2))
}

const detachConcurrentHint = "Use ALTER TABLE ... DETACH PARTITION ... FINALIZE to complete the pending detach operation."

// Unlike fixture.PartitionConstraintIndexState, this witness is for an ordinary
// nonunique index. Keep all four independent index flags explicit.
func detachConcurrentPlainIndex(name string) fixture.Step {
	return fixture.Select("SELECT indisunique,indisvalid,indisready,indislive FROM pg_index WHERE indexrelid='"+name+"'::regclass::OID",
		[]string{"indisunique", "indisvalid", "indisready", "indislive"}, []string{"BOOL", "BOOL", "BOOL", "BOOL"}, [][]any{{false, true, true, true}})
}
