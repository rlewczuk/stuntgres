package reference_test

import "stuntgres/reference/fixture"

func referenceRangeLeafMiss(query, table, values string) fixture.Step {
	return fixture.RangePartitionError(query, "23514", "new row for relation \""+table+"\" violates partition constraint", fixture.Diagnostic{Schema: "public", Table: table, Detail: "Failing row contains (" + values + ")."})
}
