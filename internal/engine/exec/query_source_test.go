package exec

import (
	"testing"

	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

func TestSourceVersionAtOutsideStoredVersions(t *testing.T) {
	heap := &Source{Heap: HeapRows{Committed: []storage.RowVersion{{Version: 7}}}}
	catalog := &Source{Kind: SourceAnonymous, Anonymous: [][]sqltype.Value{{}, {}}}
	segments := &Source{Kind: SourceInheritance, Inheritance: InheritanceRows{
		Segments: []InheritanceQuerySegment{{Prefix: heap}, {Prefix: catalog}},
		Ends:     []int{1, 3},
	}}
	visible := &Source{Heap: HeapRows{Committed: heap.Heap.Committed, Visible: []int{0}}}
	for name, c := range map[string]struct {
		source *Source
		index  int
		want   uint64
	}{
		"empty source":                {&Source{}, 0, 0},
		"catalog source":              {catalog, 0, 0},
		"below the first":             {heap, -2, 0},
		"past the end":                {heap, 1, 0},
		"stored":                      {heap, 0, 7},
		"with a selection":            {visible, 0, 7},
		"past a selection's versions": {visible, 1, 0},
		"segment":                     {segments, 0, 7},
		"computed segment":            {segments, 1, 0},
		"past the last segment":       {segments, 3, 0},
		"below the first segment":     {segments, -2, 0},
		"no segment":                  {&Source{Kind: SourceInheritance, Inheritance: InheritanceRows{Segments: []InheritanceQuerySegment{}}}, 0, 0},
	} {
		if got := c.source.VersionAt(c.index); uint64(got.Version) != c.want {
			t.Errorf("%s: version %d, want %d", name, got.Version, c.want)
		}
	}
}

// A scanner reads the values of a computed row, which has no version.
func TestSourceReadSequentialVersionOfComputedRows(t *testing.T) {
	row := []sqltype.Value{{}}
	catalog := &Source{Kind: SourceAnonymous, Anonymous: [][]sqltype.Value{row}}
	segments := &Source{Kind: SourceInheritance, Inheritance: InheritanceRows{
		Segments: []InheritanceQuerySegment{{Prefix: catalog}},
		Ends:     []int{1},
	}}
	for name, source := range map[string]*Source{"source": catalog, "segment": segments} {
		got := source.ReadSequentialVersion(0)
		if got.Version != 0 || len(got.Values) != 1 || &got.Values[0] != &row[0] {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
