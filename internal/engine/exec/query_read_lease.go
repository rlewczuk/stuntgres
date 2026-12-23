package exec

import "sort"

// SourceReadLease observes one actually reached storage invocation. Admission
// captures it without opening it. Each Open is a fresh actual invocation;
// the capture's transient session pin remains idempotent until owner Close.
// Implementations may enter engine authority only from Open, never Close.
type SourceReadLease interface {
	Open()
	Close()
}

// JointSourceReadLease opens itself and then other in one engine window.
type JointSourceReadLease interface {
	OpenWith(other SourceReadLease)
}

// openLookupRead opens the read of an index and, if the index proposes rows,
// that of the heap. index is nil if it was not searched.
func (s *Source) openLookupRead(index SourceReadLease, rows bool) {
	heap := s.Heap.ReadLease
	if !rows {
		heap = nil
	}
	if joint, ok := index.(JointSourceReadLease); ok && heap != nil {
		joint.OpenWith(heap)
		return
	}
	if index != nil {
		index.Open()
	}
	if heap != nil {
		heap.Open()
	}
}

// ParallelSourceReadLease captures immutable admission on the coordinator.
// Workers own private outcomes; MergeWorker runs once after join. Worker Close
// never releases the original capture's shared pin.
type ParallelSourceReadLease interface {
	CaptureWorker() SourceReadLease
	MergeWorker(SourceReadLease)
}

func captureWorkerRead(source *Source) SourceReadLease {
	if lease, ok := source.Heap.ReadLease.(ParallelSourceReadLease); ok {
		return lease.CaptureWorker()
	}
	return nil
}

func mergeWorkerRead(source *Source, worker SourceReadLease) {
	if lease, ok := source.Heap.ReadLease.(ParallelSourceReadLease); ok && worker != nil {
		lease.MergeWorker(worker)
	}
}

func (s *Source) beginRead() {
	if s != nil && s.Heap.ReadLease != nil && s.Count() != 0 {
		s.Heap.ReadLease.Open()
	}
}

// Ordinary scans activate on opening; a sampler activates only when it consumes
// its initialized child. Rewind preserves this once-per-opened-stage frontier.
func (s *Stage) beginRead() {
	if s.readSource && s.Source != nil && s.Source.Inheritance.Segments == nil {
		s.Source.beginRead()
		s.readSource = false
	}
}
func (s *Stage) readSegment(index int) {
	segment := s.Source.Inheritance.Segments[index].Prefix
	if segment.Heap.ReadLease == nil || segment.Count() == 0 {
		return
	}
	if s.readSegments == nil {
		s.readSegments = make([]bool, len(s.Source.Inheritance.Segments))
	}
	if !s.readSegments[index] {
		segment.beginRead()
		s.readSegments[index] = true
	}
}
func (s *Stage) readOrdinal(index int) {
	if !s.readSource || s.Source == nil || s.Source.Inheritance.Segments == nil || index < 0 || index >= s.Source.Count() {
		return
	}
	s.readSegment(sort.SearchInts(s.Source.Inheritance.Ends, index+1))
}
func (s *Source) finishReadLeases() {
	if s.Heap.ReadLease != nil {
		s.Heap.ReadLease.Close()
	}
	for _, index := range s.Heap.HashIndexes {
		if index.ReadLease != nil {
			index.ReadLease.Close()
		}
	}
	for _, index := range s.Heap.BloomIndexes {
		if index.ReadLease != nil {
			index.ReadLease.Close()
		}
	}
	s.finishBtreeReadLeases()
}

func (s *Source) finishBtreeReadLeases() {
	for _, index := range s.BtreeGiSTIndexes {
		if index.ReadLease != nil {
			index.ReadLease.Close()
		}
	}
	for _, index := range s.Heap.BtreeXIDIndexes {
		if index.ReadLease != nil {
			index.ReadLease.Close()
		}
	}
	for _, index := range s.Heap.BtreeLookup.Indexes {
		if index.ReadLease != nil {
			index.ReadLease.Close()
		}
	}
	for _, index := range s.TrigramIndexes {
		if index.ReadLease != nil {
			index.ReadLease.Close()
		}
	}
	s.finishIntarrayGiSTReadLeases()
	for _, index := range s.LtreeArrayGiSTIndexes {
		if index.ReadLease != nil {
			index.ReadLease.Close()
		}
	}
}
func (s *Stage) drainReadLeases() {
	if !s.readSource || s.Source == nil || s.Source.Inheritance.Segments == nil {
		return
	}
	if s.Selection == nil && !s.scanRange {
		for i := range s.Source.Inheritance.Segments {
			s.readSegment(i)
		}
	} else {
		for i := range s.Count() {
			s.readOrdinal(s.Index(i))
		}
	}
}
