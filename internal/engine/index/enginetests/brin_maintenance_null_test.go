package enginetests_test

import (
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/sqltype"
)

func TestBrinMaintenanceNullMembers(t *testing.T) {
	f := newBrinFixture(t, 2)
	for i := range f.store.Versions {
		for key := range f.store.Versions[i].Values {
			f.store.Versions[i].Values[key] = sqltype.Null(f.typ)
		}
	}
	root := f.build(t)
	for block := int64(0); block < 5; block += 2 {
		var err error
		root, _, err = index.MaintainBrin(f.evaluation, f.parent, f.descriptor, f.store, root, functions.BrinDesummarizeRange, block)
		if err != nil {
			t.Fatal(err)
		}
	}
	next, count, err := index.MaintainBrin(f.evaluation, f.parent, f.descriptor, f.store, root, functions.BrinSummarizeNew, 0)
	if err != nil || count != 3 {
		t.Fatal(count, err)
	}
	for _, r := range next.Brin.Ranges {
		for _, key := range r.Keys {
			if !r.Summarized || !key.HasNull || key.HasNonNull || key.Min.Type() != nil || key.Max.Type() != nil {
				t.Fatal("invented all-NULL extrema", r)
			}
		}
	}
	// The public expression/predicate owners supply a real zero-member range.
	e := engine.New()
	for _, q := range []string{"CREATE TABLE t(n INT)", "INSERT INTO t VALUES(1),(2)", "CREATE INDEX bx ON t USING brin(n) WITH(pages_per_range=2) WHERE n<0", "SELECT brin_desummarize_range('bx',0)", "SELECT brin_summarize_range('bx',0)"} {
		enginetest.Run(t, e, q)
	}
	ref := enginetest.CatalogRef(t, e, e.CatalogRead(), "bx")
	actual := e.Storage.IndexRoots[ref.Address].Brin.Ranges[0]
	if !actual.Summarized || len(actual.Keys) != 1 || actual.Keys[0].HasNull || actual.Keys[0].HasNonNull || actual.Keys[0].Min.Type() != nil || actual.Keys[0].Max.Type() != nil {
		t.Fatal("zero-member range is not a real empty summary", actual)
	}
}
