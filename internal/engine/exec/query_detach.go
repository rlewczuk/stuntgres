package exec

// Retained physical prefixes and already-produced view rows are immutable data.
// No expression producer, bound frame or finished StatementScope crosses the
// eager public boundary, including a direct column projection of a lazy view.
func detachQuerySource(source *Source) {
	if source == nil {
		return
	}
	source.discardProjection()
	source.reportDatabaseStatistics()
	for _, child := range source.Sources {
		if child != source {
			detachQuerySource(child)
		}
	}
	for _, leaf := range source.Inheritance.Segments {
		detachQuerySource(leaf.Prefix)
	}
	if source.Input != nil {
		detachQuerySource(source.Input)
	}
	if source.Nested.Stage != nil {
		source.Nested.Stage.Close()
		source.Nested.Stage = nil
	}
	source.Nested.Root = nil
	if source.Lineage != nil {
		stage, inputs := source.Lineage.Stage, source.Lineage.Inputs
		source.Lineage = nil
		stage.Close()
		if inputs != stage {
			inputs.Close()
		}
		source.Nested.Inputs = nil
	} else if source.Nested.Inputs != nil {
		source.Nested.Inputs.Close()
		source.Nested.Inputs = nil
	}
	source.Host, source.Locks = nil, nil
	source.RowSecurity.Program = nil // Programs belong to the statement/retained producer, not detached data.
	source.PGSequences = nil
	source.BtreeGiSTIndexes, source.btreeGiSTFilter = nil, nil
	source.Heap.BtreeXIDIndexes = nil
	source.Heap.BtreeLookup = BtreeLookupCapture{}
	source.Authority = nil
	source.Manifest.Recipe, source.Manifest.Checks = nil, nil
	source.trigramScan = nil // Finalized rows retain no executable probe or sort graph.
	source.Identity.Versions = nil
	source.finishIntarrayGiSTReadLeases()
	source.IntarrayGiSTIndexes = nil
	source.Join.Left, source.Join.Right, source.Join.Pairs = nil, nil, nil
	// Dependent outputs share the left source and consecutive right invocation
	// sources; detach each once rather than traversing a graph per padded row.
	var left, right *Source
	for _, lineage := range source.Join.invocationLineage {
		if lineage.left != left {
			detachQuerySource(lineage.left)
			left = lineage.left
		}
		if lineage.right != right {
			detachQuerySource(lineage.right)
			right = lineage.right
		}
	}
	source.Join.invocationLineage = nil
}
