package dml_test

import (
	"testing"

	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/sqltype"
)

func TestLatestRowPhysicalHints(t *testing.T) {
	payload := make([]sqltype.Value, 1)
	original := storage.RowVersion{Row: 7, Version: 11, Born: 1, InsertFullXID: 31, Values: payload}
	sibling := storage.RowVersion{Row: 7, Version: 12, Born: 1, InsertFullXID: 32, Values: payload}
	successor := storage.RowVersion{Row: 7, Version: 20, Born: 2, InsertFullXID: 40, Values: payload, PrivateHistory: storage.RetainHeapPredecessor(original)}
	headers := storage.ReplaceHeapHeaders(nil, []storage.RowVersion{successor}, 40)
	headers = storage.CommitHeapEnds(headers, []storage.RowVersion{original}, 40, 2)
	successor.PrivateHistory = nil
	store := &storage.Relation{
		Versions: []storage.RowVersion{{Row: 8, Version: 8, Born: 1}, sibling, successor},
		Retained: &storage.HeapPredecessor{Version: original},
		Headers:  headers,
	}
	capture := storage.Relation{Versions: []storage.RowVersion{original, sibling}}
	readers := []struct {
		name string
		read func(dml.LatestRowSource, ids.VersionID, int, *storage.Relation) (dml.LatestRow, error)
	}{
		{"update", func(src dml.LatestRowSource, version ids.VersionID, hint int, _ *storage.Relation) (dml.LatestRow, error) {
			return dml.LatestUpdateRow(src, dml.UpdateRowRequest{RowLookup: dml.RowLookup{Row: 7, Physical: version, Hint: hint}})
		}},
		{"delete", func(src dml.LatestRowSource, version ids.VersionID, hint int, store *storage.Relation) (dml.LatestRow, error) {
			return dml.LatestDeleteRow(src, dml.DeleteRowRequest{RowLookup: dml.RowLookup{Row: 7, Physical: version, Hint: hint}, Storage: store})
		}},
		{"merge", func(src dml.LatestRowSource, version ids.VersionID, hint int, _ *storage.Relation) (dml.LatestRow, error) {
			return dml.LatestMergeRow(src, dml.MergeRowRequest{RowLookup: dml.RowLookup{Row: 7, Physical: version, Hint: hint}})
		}},
	}
	for _, reader := range readers {
		t.Run(reader.name, func(t *testing.T) {
			source := dml.LatestRowSource{Store: store, CommitSeq: 2}
			for _, tc := range []struct {
				name    string
				version ids.VersionID
				hint    int
				want    storage.RowVersion
				slot    int
			}{
				{"known", successor.Version, 2, successor, 2},
				{"stale_same_row", successor.Version, 1, successor, 2},
				{"successor_position", original.Version, 1, successor, 2},
				{"exact_sibling", sibling.Version, 2, sibling, 1},
			} {
				t.Run(tc.name, func(t *testing.T) {
					latest, err := reader.read(source, tc.version, tc.hint, store)
					if err != nil || !latest.Live || latest.Version.Version != tc.want.Version || latest.Version.Row != tc.want.Row || latest.Hint != tc.slot || &latest.Version.Values[0] != &payload[0] {
						t.Fatal("latest lookup lost exact identity, current ordinal or payload backing", latest, err)
					}
				})
			}
			old, err := reader.read(dml.LatestRowSource{Store: &capture, CommitSeq: 1}, original.Version, 0, &capture)
			if err != nil || !old.Live || old.Version.Version != original.Version || old.Hint != 0 || old.Version.HeapXmax() != 0 || capture.Headers != nil || capture.Versions[0].DeleteFullXID != 0 {
				t.Fatal("current lookup changed old capture authority", old, err)
			}
			additionalHeaders, err := storage.RepairHeapHeaders(nil, []storage.RowVersion{original})
			if err != nil {
				t.Fatal(err)
			}
			additional := storage.Relation{Versions: []storage.RowVersion{sibling}, Headers: additionalHeaders}
			latest, err := reader.read(dml.LatestRowSource{Store: &additional, CommitSeq: 2}, original.Version, 0, &additional)
			if err != nil || !latest.Live || latest.Version.Version != original.Version || latest.Version.HeapXmin() != 2 || latest.Hint != -1 {
				t.Fatal("additional physical version acquired a fabricated head ordinal", latest, err)
			}
			allocations := testing.AllocsPerRun(100, func() {
				latest, err := reader.read(source, successor.Version, 2, store)
				if err != nil || !latest.Live || latest.Version.Version != successor.Version || latest.Hint != 2 {
					t.Fatal("known latest lookup failed", latest, err)
				}
			})
			if allocations != 0 {
				t.Fatal("known latest lookup allocated", allocations)
			}
		})
	}
}

// A rolled-back UPDATE leaves a successor link that no version answers to. It
// must not be followed, neither from the live row nor once it is deleted.
func TestLatestRowDeadSuccessor(t *testing.T) {
	const running, nested = uint64(3), uint64(4)
	original := storage.RowVersion{Row: 7, Version: 11, Born: 1}
	dead := storage.RowVersion{Row: 7, Version: 12, PrivateHistory: storage.RetainHeapPredecessor(original)}
	store := &storage.Relation{Versions: []storage.RowVersion{original}}
	store.Headers = storage.ReplaceHeapHeaders(nil, []storage.RowVersion{dead}, 40)
	deletes := &visibility.PrivateDeletes{}
	deletes.Set(visibility.DeleteCandidate{Row: 7, Version: original.Version, EndCommand: nested})
	for _, deleted := range []bool{false, true} {
		source := dml.LatestRowSource{Store: store, CommitSeq: 1, Command: running}
		if deleted {
			source.StagedDeletes = deletes
		}
		lookup := dml.RowLookup{Row: 7, Physical: original.Version, Snapshot: true}
		update, err := dml.LatestUpdateRow(source, dml.UpdateRowRequest{RowLookup: lookup})
		if err != nil {
			t.Fatal(err)
		}
		deletion, err := dml.LatestDeleteRow(source, dml.DeleteRowRequest{RowLookup: lookup, Storage: store})
		if err != nil {
			t.Fatal(err)
		}
		for reader, latest := range map[string]dml.LatestRow{"update": update, "delete": deletion} {
			if latest.Version.Version != original.Version || latest.Live == deleted || latest.Triggered != deleted {
				t.Errorf("%s deleted=%v: %+v", reader, deleted, latest)
			}
		}
	}
}

// Once another session's DELETE has ended the row, only a successor that
// committed replaced it. A dead one is still discarded, frozen by pg_surgery or gone.
func TestLatestRowCommittedEnd(t *testing.T) {
	original := storage.RowVersion{Row: 7, Version: 11, Born: 1}
	dead := storage.RowVersion{Row: 7, Version: 12, PrivateHistory: storage.RetainHeapPredecessor(original)}
	middle := dead
	middle.Born = 2
	last := storage.RowVersion{Row: 7, Version: 13, Born: 2, PrivateHistory: storage.RetainHeapPredecessor(middle)}
	deadLink := storage.ReplaceHeapHeaders(nil, []storage.RowVersion{dead}, 40)
	frozenLink, err := storage.RepairHeapHeaders(deadLink, []storage.RowVersion{dead})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		store storage.Relation
		want  ids.VersionID
		live  bool
	}{
		{"discarded", storage.Relation{Retained: storage.RetainHeapPredecessor(original), Discarded: storage.RetainHeapPredecessor(dead), Headers: deadLink}, original.Version, false},
		{"frozen", storage.Relation{Retained: storage.RetainHeapPredecessor(original), Discarded: storage.RetainHeapPredecessor(dead), Headers: frozenLink}, original.Version, false},
		{"missing", storage.Relation{Retained: storage.RetainHeapPredecessor(original), Headers: deadLink}, original.Version, false},
		{"replaced twice", storage.Relation{Versions: []storage.RowVersion{last}, Retained: storage.RetainHeapPredecessor(middle),
			Headers: storage.ReplaceHeapHeaders(deadLink, []storage.RowVersion{last}, 40)}, last.Version, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &tc.store
			store.Ends = &storage.DeletionRoot{Versions: map[ids.VersionID]storage.RowEnd{
				original.Version: {Row: 7, Version: original.Version, End: 2},
				middle.Version:   {Row: 7, Version: middle.Version, End: 2},
			}}
			source := dml.LatestRowSource{Store: store, CommitSeq: 2}
			lookup := dml.RowLookup{Row: 7, Physical: original.Version, Hint: -1}
			check := func(reader string, latest dml.LatestRow, err error) {
				t.Helper()
				if err != nil || latest.Version.Version != tc.want || latest.Live != tc.live {
					t.Errorf("%s: %+v, error %v, want version %d live=%v", reader, latest, err, tc.want, tc.live)
				}
			}
			latest, err := dml.LatestUpdateRow(source, dml.UpdateRowRequest{RowLookup: lookup})
			check("update", latest, err)
			latest, err = dml.LatestDeleteRow(source, dml.DeleteRowRequest{RowLookup: lookup, Storage: store})
			check("delete", latest, err)
			latest, err = dml.LatestMergeRow(source, dml.MergeRowRequest{RowLookup: lookup})
			check("merge", latest, err)
		})
	}
}

// A command of the candidate selection that ran after the candidate qualified
// is followed; one that ran before that, or after the selection, is an error.
func TestLatestRowSelection(t *testing.T) {
	const nested = uint64(4)
	original := storage.RowVersion{Row: 7, Version: 11, Born: 1}
	store := &storage.Relation{Versions: []storage.RowVersion{original}}
	deletes := &visibility.PrivateDeletes{}
	deletes.Set(visibility.DeleteCandidate{Row: 7, Version: original.Version, EndCommand: nested})
	source := dml.LatestRowSource{Store: store, CommitSeq: 1, StagedDeletes: deletes}
	for _, tc := range []struct {
		selection dml.CommandWindow
		triggered bool
	}{
		{dml.CommandWindow{}, true},
		{dml.CommandWindow{After: 4, Until: 5}, true},
		{dml.CommandWindow{After: 3, Until: 4}, false},
		{dml.CommandWindow{After: 2, Until: 3}, true},
	} {
		lookup := dml.RowLookup{Row: 7, Physical: original.Version, Snapshot: true, Selection: tc.selection}
		latest, err := dml.LatestUpdateRow(source, dml.UpdateRowRequest{RowLookup: lookup})
		if err != nil || latest.Live || latest.Triggered != tc.triggered {
			t.Errorf("%+v: %+v %v, want triggered=%v", tc.selection, latest, err, tc.triggered)
		}
	}
}

// A candidate from the command's snapshot whose version this transaction has
// ended since is Triggered when another command ended it.
func TestLatestRowEndedBySameTransaction(t *testing.T) {
	const running, nested = uint64(3), uint64(4)
	original := storage.RowVersion{Row: 7, Version: 11, Born: 1}
	store := &storage.Relation{Versions: []storage.RowVersion{original}}
	replace := func(commands ...uint64) dml.LatestRowSource {
		head := original
		headers := store.Headers
		for i, command := range commands {
			next := storage.RowVersion{Row: 7, Version: original.Version + ids.VersionID(i) + 1, PrivateHistory: storage.RetainHeapPredecessor(head)}
			next.PrivateHistory.EndCommand = command
			headers = storage.ReplaceHeapHeaders(headers, []storage.RowVersion{next}, 40)
			head = next
		}
		relation := *store
		relation.Headers = headers
		return dml.LatestRowSource{Store: &relation, StagedWrites: []storage.RowVersion{head}}
	}
	remove := func(command uint64) dml.LatestRowSource {
		deletes := &visibility.PrivateDeletes{}
		deletes.Set(visibility.DeleteCandidate{Row: 7, Version: original.Version, EndCommand: command})
		return dml.LatestRowSource{Store: store, StagedDeletes: deletes}
	}
	for _, tc := range []struct {
		name            string
		source          dml.LatestRowSource
		live, triggered bool
		version         ids.VersionID // Of a live row.
	}{
		{"replaced by the command", replace(running), true, false, 12},
		{"replaced by a nested command", replace(nested), false, true, 0},
		{"replaced again by a nested command", replace(running, nested), false, true, 0},
		{"deleted by the command", remove(running), false, false, 0},
		{"deleted by a nested command", remove(nested), false, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := tc.source
			source.Command = running
			for _, snapshot := range []bool{true, false} {
				lookup := dml.RowLookup{Row: 7, Physical: original.Version, Snapshot: snapshot}
				update, err := dml.LatestUpdateRow(source, dml.UpdateRowRequest{RowLookup: lookup})
				if err != nil {
					t.Fatal(err)
				}
				deletion, err := dml.LatestDeleteRow(source, dml.DeleteRowRequest{RowLookup: lookup, Storage: source.Store})
				if err != nil {
					t.Fatal(err)
				}
				live, triggered := tc.live, tc.triggered
				if !snapshot {
					// A caller following its own successor sees it, whoever wrote it.
					live, triggered = len(source.StagedWrites) != 0, false
				}
				for reader, latest := range map[string]dml.LatestRow{"update": update, "delete": deletion} {
					if latest.Live != live || latest.Triggered != triggered || snapshot && live && latest.Version.Version != tc.version {
						t.Errorf("%s snapshot=%v: %+v, want live=%v triggered=%v", reader, snapshot, latest, live, triggered)
					}
				}
			}
		})
	}
}
