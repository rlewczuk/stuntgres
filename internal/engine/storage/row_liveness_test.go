package storage

import (
	"testing"

	"stuntgres/internal/engine/ids"
)

func TestRowLiveness(t *testing.T) {
	const frontier ids.CommitSeq = 10
	rowsEnds := func(row ids.RowID, version ids.VersionID, end ids.CommitSeq) *DeletionRoot {
		return &DeletionRoot{Rows: map[ids.RowID]RowEnd{row: {Row: row, Version: version, End: end}}}
	}
	versionsEnds := func(row ids.RowID, version ids.VersionID, end ids.CommitSeq) *DeletionRoot {
		return &DeletionRoot{Versions: map[ids.VersionID]RowEnd{version: {Row: row, Version: version, End: end}}}
	}
	base := RowVersion{Row: 1, Version: 10, Born: 5}
	frozen := RowVersion{Row: 1, Version: 10, Born: 5, ForcedFrozen: true}
	cases := []struct {
		name         string
		row          RowVersion
		frontier     ids.CommitSeq
		ends         *DeletionRoot
		class        RowLiveness
		live         bool
		vacuumEnded  bool
		snapshotLive bool
	}{
		{
			name: "ordinary live with nil ends", row: base, frontier: frontier, ends: nil,
			class: RowLiveness{Live: true}, live: true, vacuumEnded: false, snapshotLive: true,
		},
		{
			name: "killed", row: RowVersion{Row: 1, Version: 10, Born: 5, HeapKilled: true}, frontier: frontier,
			class: RowLiveness{Killed: true}, live: false, vacuumEnded: true, snapshotLive: false,
		},
		{
			name: "born zero", row: RowVersion{Row: 1, Version: 10, Born: 0}, frontier: frontier,
			class: RowLiveness{BornZero: true, Live: true}, live: true, vacuumEnded: false, snapshotLive: false,
		},
		{
			name: "future born", row: RowVersion{Row: 1, Version: 10, Born: 11}, frontier: frontier,
			class: RowLiveness{FutureBorn: true}, live: false, vacuumEnded: false, snapshotLive: false,
		},
		{
			name: "born at frontier", row: RowVersion{Row: 1, Version: 10, Born: 10}, frontier: frontier,
			class: RowLiveness{Live: true}, live: true, vacuumEnded: false, snapshotLive: true,
		},
		{
			name: "forced frozen without forced end", row: frozen, frontier: frontier,
			class: RowLiveness{ForcedFrozen: true, Live: true}, live: true, vacuumEnded: false, snapshotLive: true,
		},
		{
			name: "forced frozen with forced end before frontier",
			row:  RowVersion{Row: 1, Version: 10, Born: 5, ForcedFrozen: true, ForcedEnd: 9}, frontier: frontier,
			class: RowLiveness{ForcedFrozen: true, ForcedEnded: true}, live: false, vacuumEnded: true, snapshotLive: false,
		},
		{
			name: "forced frozen with forced end at frontier",
			row:  RowVersion{Row: 1, Version: 10, Born: 5, ForcedFrozen: true, ForcedEnd: 10}, frontier: frontier,
			class: RowLiveness{ForcedFrozen: true, ForcedEnded: true}, live: false, vacuumEnded: true, snapshotLive: false,
		},
		{
			name: "forced frozen with forced end after frontier",
			row:  RowVersion{Row: 1, Version: 10, Born: 5, ForcedFrozen: true, ForcedEnd: 11}, frontier: frontier,
			class: RowLiveness{ForcedFrozen: true, Live: true}, live: true, vacuumEnded: false, snapshotLive: true,
		},
		{
			name: "forced frozen ignores deletion end in frontier",
			row:  frozen, frontier: frontier, ends: rowsEnds(1, 10, 9),
			class: RowLiveness{ForcedFrozen: true, Ended: true, End: 9, EndedInFrontier: true, Live: true},
			live:  true, vacuumEnded: false, snapshotLive: true,
		},
		{
			name: "born zero with end in frontier",
			row:  RowVersion{Row: 1, Version: 10, Born: 0}, frontier: frontier, ends: rowsEnds(1, 10, 9),
			class: RowLiveness{BornZero: true, Ended: true, End: 9, EndedInFrontier: true, Live: true},
			live:  true, vacuumEnded: false, snapshotLive: false,
		},
		{
			name: "future born with end in frontier",
			row:  RowVersion{Row: 1, Version: 10, Born: 11}, frontier: frontier, ends: rowsEnds(1, 10, 9),
			class: RowLiveness{FutureBorn: true, Ended: true, End: 9, EndedInFrontier: true},
			live:  false, vacuumEnded: false, snapshotLive: false,
		},
		{
			name: "forced frozen with future born", row: RowVersion{Row: 1, Version: 10, Born: 11, ForcedFrozen: true}, frontier: frontier,
			class: RowLiveness{ForcedFrozen: true, FutureBorn: true, Live: true},
			live:  true, vacuumEnded: false, snapshotLive: true,
		},
		{
			name: "forced end without forced frozen",
			row:  RowVersion{Row: 1, Version: 10, Born: 5, ForcedEnd: 9}, frontier: frontier,
			class: RowLiveness{ForcedEnded: true}, live: false, vacuumEnded: false, snapshotLive: true,
		},
		{
			name: "forced end after frontier without forced frozen",
			row:  RowVersion{Row: 1, Version: 10, Born: 5, ForcedEnd: 11}, frontier: frontier,
			class: RowLiveness{Live: true}, live: true, vacuumEnded: false, snapshotLive: true,
		},
		{
			name: "killed forced frozen", row: RowVersion{Row: 1, Version: 10, Born: 5, HeapKilled: true, ForcedFrozen: true, ForcedEnd: 11}, frontier: frontier,
			class: RowLiveness{Killed: true, ForcedFrozen: true}, live: false, vacuumEnded: true, snapshotLive: false,
		},
		{
			name: "end before frontier via rows lookup", row: base, frontier: frontier, ends: rowsEnds(1, 10, 9),
			class: RowLiveness{Ended: true, End: 9, EndedInFrontier: true},
			live:  false, vacuumEnded: true, snapshotLive: false,
		},
		{
			name: "end at frontier via versions lookup", row: base, frontier: frontier, ends: versionsEnds(1, 10, 10),
			class: RowLiveness{Ended: true, End: 10, EndedInFrontier: true},
			live:  false, vacuumEnded: true, snapshotLive: false,
		},
		{
			name: "end after frontier via rows lookup", row: base, frontier: frontier, ends: rowsEnds(1, 10, 11),
			class: RowLiveness{Ended: true, End: 11, Live: true},
			live:  true, vacuumEnded: false, snapshotLive: true,
		},
		{
			name: "zero end", row: base, frontier: frontier, ends: rowsEnds(1, 10, 0),
			class: RowLiveness{Ended: true, End: 0},
			live:  false, vacuumEnded: false, snapshotLive: true,
		},
		{
			name: "rows entry for another version misses", row: base, frontier: frontier, ends: rowsEnds(1, 11, 9),
			class: RowLiveness{Live: true}, live: true, vacuumEnded: false, snapshotLive: true,
		},
		{
			name: "versions entry for another row misses", row: base, frontier: frontier, ends: versionsEnds(2, 10, 9),
			class: RowLiveness{Live: true}, live: true, vacuumEnded: false, snapshotLive: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			gotClass := ClassifyRowLiveness(c.row, c.frontier, c.ends)
			if gotClass != c.class {
				t.Errorf("ClassifyRowLiveness = %#v, want %#v", gotClass, c.class)
			}
			if got := RowLive(c.row, c.frontier, c.ends); got != c.live {
				t.Errorf("RowLive = %v, want %v", got, c.live)
			}
			if got := gotClass.Live; got != c.live {
				t.Errorf("ClassifyRowLiveness.Live = %v, want %v", got, c.live)
			}
			if got := RowVacuumEnded(c.row, c.frontier, c.ends); got != c.vacuumEnded {
				t.Errorf("RowVacuumEnded = %v, want %v", got, c.vacuumEnded)
			}
			if got := RowSnapshotLive(c.row, c.frontier, c.ends); got != c.snapshotLive {
				t.Errorf("RowSnapshotLive = %v, want %v", got, c.snapshotLive)
			}
		})
	}
}
