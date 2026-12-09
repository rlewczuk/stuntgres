package session

import "stuntgres/internal/engine/settings"

// PlannerMethodsLocked captures effective values while the caller holds Mu.
func (s *SettingsStore) PlannerMethodsLocked() settings.PlannerMethods {
	return settings.PlannerMethods{
		NoHashJoin:         !s.TypedValue("enable_hashjoin").Boolean,
		NoHashAgg:          !s.TypedValue("enable_hashagg").Boolean,
		NoIndexScan:        !s.TypedValue("enable_indexscan").Boolean,
		NoBitmapScan:       !s.TypedValue("enable_bitmapscan").Boolean,
		NoSeqScan:          !s.TypedValue("enable_seqscan").Boolean,
		NoPartitionPruning: !s.TypedValue("enable_partition_pruning").Boolean,
		NoGatherMerge:      !s.TypedValue("enable_gathermerge").Boolean,
	}
}
