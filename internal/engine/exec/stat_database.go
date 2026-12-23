package exec

import (
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/engine/storage"
	"time"
)

// statisticsHost is an optional execution capability so detached/runtime test
// sources do not need a live session. No host or writer is called per row.
type statisticsHost interface {
	DatabaseStatisticsPolicy() statistics.Policy
	RecordDatabaseStatistics(statistics.DatabaseFact)
}

func (s *Source) prepareDatabaseStatistics() {
	if s.stats.initialized {
		return
	}
	s.stats.initialized = true
	if h, ok := s.LiveHost().(statisticsHost); ok {
		policy := h.DatabaseStatisticsPolicy()
		s.stats.counts, s.stats.timing = policy.Counts, policy.IOTiming
	}
	for _, leaf := range s.Inheritance.Segments {
		leaf.Prefix.stats.initialized = true
		leaf.Prefix.stats.counts, leaf.Prefix.stats.timing = s.stats.counts, s.stats.timing
	}
}
func (s *Source) reportDatabaseStatistics() {
	if !s.stats.worker && s.stats.database != (statistics.DatabaseFact{}) {
		if h, ok := s.LiveHost().(statisticsHost); ok {
			h.RecordDatabaseStatistics(s.stats.database)
		}
		s.stats.database = statistics.DatabaseFact{}
	}
	s.stats.initialized = false
	s.stats.counts, s.stats.timing = false, false
}

// FlushDatabaseStatistics consumes only real executed demand, including retained
// cursor demand before its current FETCH authority is detached.
func (s *Source) FlushDatabaseStatistics() {
	if s == nil {
		return
	}
	s.reportDatabaseStatistics()
	for _, child := range s.Sources {
		if child != s {
			child.FlushDatabaseStatistics()
		}
	}
	s.Input.FlushDatabaseStatistics()
	s.Nested.Inputs.FlushDatabaseStatistics()
	for _, leaf := range s.Inheritance.Segments {
		leaf.Prefix.FlushDatabaseStatistics()
	}
}
func (s *Stage) databaseFetched(count int, indexed bool) {
	if !s.physicalScan || count <= 0 {
		return
	}
	source := s.Source
	source.prepareDatabaseStatistics()
	if !source.stats.counts {
		return
	}
	source.stats.database.Returned += int64(count)
	source.stats.database.BlocksHit += int64(count)
	if indexed {
		source.stats.database.Fetched += int64(count)
	}
}
func (s *Stage) databaseOutput(ordinal int) {
	if s.physicalScan && ordinal >= s.statsFrontier {
		s.databaseFetched(1, false)
		s.statsFrontier = ordinal + 1
	}
}
func recordDatabaseWorkers(source *Source, planned, launched int) {
	if h, ok := source.LiveHost().(statisticsHost); ok {
		h.RecordDatabaseStatistics(statistics.DatabaseFact{WorkersPlanned: int64(planned), WorkersLaunched: int64(launched)})
	}
}
func mergeDatabaseWorker(source *Source, fact statistics.DatabaseFact) {
	if h, ok := source.LiveHost().(statisticsHost); ok {
		h.RecordDatabaseStatistics(fact)
	}
}

// Real local cell access timing, in contrast to tuple demand counts, includes
// repeated accesses made by expression evaluation. Clocks are never read off.
func (s *Source) startDatabaseRead() time.Time {
	if !s.stats.counts || !s.stats.timing {
		return time.Time{}
	}
	return time.Now()
}
func (s *Source) finishDatabaseRead(start time.Time) {
	if !start.IsZero() {
		s.stats.database.ReadTime += time.Since(start)
	}
}

// ReadSequentialVersion is the physical target fetch used by DML scanners
// which do not pull an exec.Stage. Candidate replay uses VersionAt instead.
// Facts stay on the owning source and drain with its existing Close lifetime.
func (s *Source) ReadSequentialVersion(index int) storage.RowVersion {
	physical := s
	if s.Inheritance.Segments != nil {
		segment, ordinal := s.inheritanceSegment(index)
		physical, index = segment.Prefix, ordinal
	}
	if physical.Anonymous != nil {
		// Computed rows have values and no version.
		return storage.RowVersion{Values: physical.Row(index)}
	}
	if physical.View == nil || physical.Kind == SourceMaterialized || physical.Foreign != nil || physical.Kind == SourceSingleton {
		return physical.VersionAt(physical.RawIndex(index))
	}
	s.prepareDatabaseStatistics()
	start := s.startDatabaseRead()
	version := physical.VersionAt(physical.RawIndex(index))
	s.finishDatabaseRead(start)
	if s.stats.counts {
		s.stats.database.Returned++
		s.stats.database.BlocksHit++
	}
	return version
}

// countIndexedFetch marks a row as found through an index. ReadSequentialVersion
// counts its read.
func (s *Source) countIndexedFetch() {
	s.prepareDatabaseStatistics()
	if s.stats.counts {
		s.stats.database.Fetched++
	}
}
