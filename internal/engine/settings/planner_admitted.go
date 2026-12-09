package settings

// PlannerCosts is a command-admitted value, never a live settings provider.
// Only work implemented by the memory executor contributes to these models.
type PlannerCosts struct {
	Tuple, IndexTuple, Operator  float64
	ParallelSetup, ParallelTuple float64
	MinParallelTableBlocks       float64
}

func DefaultPlannerCosts() PlannerCosts {
	return PlannerCosts{Tuple: .01, IndexTuple: .005, Operator: .0025, ParallelSetup: 1000, ParallelTuple: .1, MinParallelTableBlocks: 1024}
}

// PlannerMethods is an admitted value, never a live settings owner. Disabled
// bits make detached/internal zero values preserve existing enabled algorithms.
// Async and parallel authority remain separate admission capabilities.
type PlannerMethods struct {
	NoHashJoin         bool
	NoHashAgg          bool
	NoIndexScan        bool
	NoBitmapScan       bool
	NoSeqScan          bool
	NoPartitionPruning bool
	NoGatherMerge      bool
}
