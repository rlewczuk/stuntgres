package enginetests_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

func TestHstoreGinRepeatedProbeCost(t *testing.T) {
	ctx := context.Background()
	e := hstoreIndexEngine(t)
	enginetest.Run(t, e, "CREATE TABLE hstore_probe_cost (h hs_idx.hstore)")
	enginetest.Run(t, e, "INSERT INTO hstore_probe_cost VALUES ('a=>a,b=>NULL,c=>NULL'),('b=>b')")
	enginetest.Run(t, e, "CREATE INDEX hstore_probe_cost_gin ON hstore_probe_cost USING gin(h)")
	relation := gistCopyRelation(t, e, "hstore_probe_cost_gin")
	root := func() *storage.IndexRoot {
		e.Mu.Lock()
		defer e.Mu.Unlock()
		r := e.Storage.IndexRoots[relation.Address()]
		if r == nil || r.Gin == nil || len(r.Gin.Columns) != 1 {
			t.Fatal("missing native GIN root")
		}
		return r
	}
	main := root().Gin
	enginetest.Run(t, e, "INSERT INTO hstore_probe_cost VALUES ('a=>a,b=>NULL,c=>NULL'),('c=>c'),('a=>z,b=>NULL,c=>NULL')")
	mixedRoot := root()
	mixed := mixedRoot.Gin
	if len(main.Pending) != 0 || len(mixed.Columns[0].Tokens) == 0 || storage.GinPendingIncidences(mixed) == 0 || len(mixedRoot.Entries) != 5 {
		t.Fatal("expected five live versions split across main and pending dictionaries")
	}
	text, _ := e.CatalogRead().LookupType(sqltype.Text)
	array, _ := e.CatalogRead().LookupArray(text)
	arrayQuery := func(keys string) sqltype.Value { return ginInput(t, array, "{"+keys+"}") }
	want := func(positions ...int) []storage.GinPosting {
		var postings []storage.GinPosting
		for _, entry := range mixedRoot.Entries {
			if slices.Contains(positions, entry.Position) {
				postings = append(postings, storage.GinPosting{Row: entry.Row, Version: entry.Version, Position: entry.Position})
			}
		}
		return postings
	}
	probe := func(strategy int, query sqltype.Value, expected []storage.GinPosting) int {
		t.Helper()
		trace := &hstoreProbeTrace{t: t, class: mixed.Columns[0].Binding.Class}
		postings, recheck, err := index.GinHstoreCandidates(ctx, mixed, 0, strategy, query, sqltype.InputEnvironment{IndexSupport: trace})
		if err != nil || recheck != (strategy == 7) || trace.calls[3] != 1 || !slices.Equal(postings, expected) {
			t.Fatalf("strategy %d: postings=%v want %v; recheck=%t calls=%v err=%v", strategy, postings, expected, recheck, trace.calls, err)
		}
		return trace.calls[1]
	}
	for _, tc := range []struct {
		strategy int
		want     []storage.GinPosting
	}{
		{10, want(0, 1, 2, 3, 4)},
		{11, want(0, 2, 4)},
	} {
		unique := probe(tc.strategy, arrayQuery("a,b,c"), tc.want)
		repeated := probe(tc.strategy, arrayQuery(strings.Repeat("a,b,c,NULL,", 64)+"a"), tc.want)
		if unique == 0 || repeated != unique {
			t.Fatalf("strategy %d: repeated keys made %d comparisons; distinct keys made %d", tc.strategy, repeated, unique)
		}
	}
	if miss, prefix := probe(11, arrayQuery("missing"), nil), probe(11, arrayQuery("missing,a,b,c"), nil); miss != prefix {
		t.Fatalf("empty intersection made %d comparisons; its missing first key made %d", prefix, miss)
	}

	// The pair query emits N twice. Its V(a) must still be looked up separately
	// from K(a), excluding the last pending row even before exact pair recheck.
	hstore := mixed.Columns[0].Binding.Usage.Type
	pair := ginInput(t, hstore, "a=>a,b=>NULL,c=>NULL")
	trace := &hstoreProbeTrace{t: t, class: mixed.Columns[0].Binding.Class}
	for _, column := range []storage.GinColumn{mixed.Columns[0], mixed.Pending[0]} {
		for _, token := range []sqltype.GinToken{{Tag: 'K', Lexeme: "a"}, {Tag: 'V', Lexeme: "a"}, {Tag: 'K', Lexeme: "b"}, {Tag: 'N'}, {Tag: 'K', Lexeme: "c"}} {
			if _, err := column.Lookup(ctx, token, sqltype.InputEnvironment{IndexSupport: trace}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if comparisons := probe(7, pair, want(0, 2)); comparisons != trace.calls[1] {
		t.Fatalf("containment query made %d comparisons; distinct K/V/N lookups made %d", comparisons, trace.calls[1])
	}

	borrowed := ginLookup(t, main.Columns[0], sqltype.GinToken{Tag: 'K', Lexeme: "a"})
	for _, keys := range []string{"", "a", strings.Repeat("a,", 64) + "a"} {
		query := arrayQuery(keys)
		if allocs := testing.AllocsPerRun(10, func() {
			p, recheck, err := index.GinHstoreCandidates(ctx, main, 0, 10, query, sqltype.InputEnvironment{})
			if err != nil || recheck || (keys == "" && len(p) != 0) || (keys != "" && (len(p) != 1 || &p[0] != &borrowed[0])) {
				t.Fatalf("single-list borrowing or empty result changed: %v, %t, %v", p, recheck, err)
			}
		}); allocs != 0 {
			t.Fatalf("zero/one distinct token probe allocated %v times", allocs)
		}
	}
}
