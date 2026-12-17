package storage

import "stuntgres/internal/engine/ids"

// RowLiveness carries the committed row facts and the exact end lookup result
// so each caller applies one explicit policy without re-reading headers.
type RowLiveness struct {
	Killed          bool
	ForcedEnded     bool
	ForcedFrozen    bool
	BornZero        bool
	FutureBorn      bool
	Ended           bool
	End             ids.CommitSeq
	EndedInFrontier bool
	// Live is the committed visibility decision without the private overlay.
	Live bool
}

// ClassifyRowLiveness computes the row and deletion-end facts once at frontier.
func ClassifyRowLiveness(row RowVersion, frontier ids.CommitSeq, ends *DeletionRoot) RowLiveness {
	end, ended := ends.Lookup(row.Row, row.Version)
	l := RowLiveness{
		Killed:       row.HeapKilled,
		ForcedEnded:  row.ForcedEnd != 0 && row.ForcedEnd <= frontier,
		ForcedFrozen: row.ForcedFrozen,
		BornZero:     row.Born == 0,
		FutureBorn:   row.Born > frontier,
		Ended:        ended,
		End:          end.End,
	}
	l.EndedInFrontier = l.Ended && l.End != 0 && l.End <= frontier
	l.Live = !l.Killed && !l.ForcedEnded &&
		(l.ForcedFrozen || l.BornZero || (!l.FutureBorn && !(l.Ended && l.End <= frontier)))
	return l
}

// RowLive reports committed visibility without the private overlay: killed or
// forced-ended rows are invisible, forced-frozen and Born 0 rows are visible,
// future Born rows are invisible, and a zero end counts as ended.
func RowLive(row RowVersion, frontier ids.CommitSeq, ends *DeletionRoot) bool {
	return ClassifyRowLiveness(row, frontier, ends).Live
}

// RowVacuumEnded reports whether vacuum may retire a row: killed rows and
// forced-frozen rows with a forced end in frontier are ended, while Born 0,
// future Born and zero ends survive, as do rows ended only after frontier.
func RowVacuumEnded(row RowVersion, frontier ids.CommitSeq, ends *DeletionRoot) bool {
	l := ClassifyRowLiveness(row, frontier, ends)
	if l.Killed {
		return true
	}
	if l.ForcedFrozen {
		return l.ForcedEnded
	}
	if l.BornZero || l.FutureBorn {
		return false
	}
	return l.EndedInFrontier
}

// RowSnapshotLive reports whether a row is current SQL data: killed rows are
// excluded, forced-frozen rows depend only on a forced end in frontier, and
// other rows need a Born in (0, frontier] with no end in frontier.
func RowSnapshotLive(row RowVersion, frontier ids.CommitSeq, ends *DeletionRoot) bool {
	l := ClassifyRowLiveness(row, frontier, ends)
	if l.Killed {
		return false
	}
	if l.ForcedFrozen {
		return !l.ForcedEnded
	}
	return !l.BornZero && !l.FutureBorn && !l.EndedInFrontier
}
