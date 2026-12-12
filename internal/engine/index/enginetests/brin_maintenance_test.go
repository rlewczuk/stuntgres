package enginetests_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

func TestBrinMaintenanceRanges(t *testing.T) {
	f := newBrinFixture(t, 2)
	original := f.build(t)
	root := original
	apply := func(kind functions.BrinMaintenanceKind, block, want int64) {
		t.Helper()
		before := root
		var err error
		var count int64
		root, count, err = index.MaintainBrin(f.evaluation, f.parent, f.descriptor, f.store, root, kind, block)
		if err != nil || count != want {
			t.Fatal(kind, block, count, want, err)
		}
		if kind != functions.BrinDesummarizeRange && want == 0 && root != before {
			t.Fatal("no-op copied root")
		}
	}
	apply(functions.BrinDesummarizeRange, 1, 0)
	apply(functions.BrinDesummarizeRange, 4, 0)
	if root.Brin.Ranges[0].Summarized || root.Brin.Ranges[2].Summarized || !original.Brin.Ranges[0].Summarized || !original.Brin.Ranges[2].Summarized {
		t.Fatal("immutable unknown publication")
	}
	apply(functions.BrinSummarizeNew, 0, 2)
	apply(functions.BrinSummarizeNew, 0, 0)
	for ordinal, want := range [][2]int64{{1, 9}, {4, 4}, {7, 7}} {
		a, b := brinBounds(t, root.Brin.Ranges[ordinal].Keys[0])
		if [2]int64{a, b} != want {
			t.Fatal(ordinal, a, b)
		}
	}
	if !root.Brin.Ranges[1].Keys[0].HasNull {
		t.Fatal("NULL flag lost")
	}
	apply(functions.BrinDesummarizeRange, 3, 0)
	apply(functions.BrinSummarizeRange, 2, 1)
	apply(functions.BrinSummarizeRange, 3, 0)
	apply(functions.BrinDesummarizeRange, 4, 0)
	apply(functions.BrinSummarizeRange, 5, 1)
	apply(functions.BrinSummarizeRange, 6, 0)
	apply(functions.BrinDesummarizeRange, 0, 0)
	apply(functions.BrinSummarizeRange, 4294967295, 1)
	// Configuration alone must not resize the physical incarnation.
	f.descriptor.StorageOptions.Base[0].Integer = 1
	apply(functions.BrinDesummarizeRange, 1, 0)
	apply(functions.BrinSummarizeRange, 0, 1)
	if root.Brin.EffectivePagesPerRange != 2 {
		t.Fatal("lexical width replaced effective width")
	}
	f.store.Versions = nil
	f.store.Ends = nil
	empty := f.build(t)
	if next, count, err := index.MaintainBrin(f.evaluation, f.parent, f.descriptor, f.store, empty, functions.BrinSummarizeNew, 0); err != nil || count != 0 || next != empty {
		t.Fatal(next, count, err)
	}
}

func TestBrinMaintenanceConservative(t *testing.T) {
	f := newBrinFixture(t, 2)
	original := f.build(t)
	unknown, _, err := index.MaintainBrin(f.evaluation, f.parent, f.descriptor, f.store, original, functions.BrinDesummarizeRange, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Born beyond the building statement's frontier is still an authoritative
	// retained slot. A newest-visible scan would incorrectly exclude its value.
	f.store.Versions[1].Born = 100
	f.store.Ends = &storage.DeletionRoot{Rows: map[ids.RowID]storage.RowEnd{1: {Version: 1, End: 2}}}
	root, count, err := index.MaintainBrin(f.evaluation, f.parent, f.descriptor, f.store, unknown, functions.BrinSummarizeRange, 0)
	if err != nil || count != 1 {
		t.Fatal(count, err)
	}
	a, b := brinBounds(t, root.Brin.Ranges[0].Keys[0])
	if a != 1 || b != 9 {
		t.Fatal("retained extrema omitted", a, b)
	}
	consistent, err := index.BrinConsistent(context.Background(), root.Brin, 0, 0, "=", brinInteger(t, f.typ, 9), sqltype.InputEnvironment{})
	if err != nil || !consistent {
		t.Fatal("false negative", err)
	}
}

func TestBrinMaintenancePrivateIncarnation(t *testing.T) {
	f := newBrinFixture(t, 2)
	original := f.build(t)
	journal := session.NewJournal()
	index.RetainIndexBuild(journal, f.descriptor, f.store, original)
	clone := journal.Indexes.Clone()
	before := index.JournalOf(clone)
	candidate := index.JournalIndexesOrZero(journal).Candidates[f.descriptor.Address()]
	if candidate.Maintenance == nil || candidate.Maintenance != before.Candidates[f.descriptor.Address()].Maintenance {
		t.Fatal("savepoint copied incarnation ownership")
	}
	unknown, _, err := index.MaintainBrin(f.evaluation, f.parent, f.descriptor, f.store, original, functions.BrinDesummarizeRange, 0)
	if err != nil {
		t.Fatal(err)
	}
	candidate.Maintenance.Root = unknown
	candidate.Maintenance.Generation++
	journal.Indexes = clone
	if got := index.EffectiveRoot(nil, journal, f.descriptor.Address()); got != unknown || got == original {
		t.Fatal("savepoint undid completed maintenance")
	}
	if !original.Brin.Ranges[0].Summarized {
		t.Fatal("predecessor mutated")
	}
}

func TestBrinMaintenanceDetachedCancellation(t *testing.T) {
	f := newBrinFixture(t, 2)
	original := f.build(t)
	unknown, _, err := index.MaintainBrin(f.evaluation, f.parent, f.descriptor, f.store, original, functions.BrinDesummarizeRange, 0)
	if err != nil {
		t.Fatal(err)
	}
	retained := append([]storage.BrinRange(nil), unknown.Brin.Ranges...)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f.evaluation.Context = ctx
	root, count, err := index.MaintainBrin(f.evaluation, f.parent, f.descriptor, f.store, unknown, functions.BrinSummarizeNew, 0)
	if root != nil || count != 0 || !errors.Is(err, context.Canceled) || !reflect.DeepEqual(retained, unknown.Brin.Ranges) {
		t.Fatal(root, count, err)
	}
}
