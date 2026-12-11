package enginetests_test

import (
	"bytes"
	"context"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/sqltype"
)

func TestHstoreGinRetainedTemporary(t *testing.T) {
	ctx := context.Background()
	e := engine.New()
	enginetest.Run(t, e, "CREATE EXTENSION hstore")
	s := enginetest.StartSession(t, e, nil)
	for _, q := range []string{
		"CREATE TEMP TABLE hs_retained(id integer, h hstore)",
		"INSERT INTO hs_retained VALUES(1,'a=>NULL,b=>2')",
		"CREATE INDEX hs_retained_i ON hs_retained USING gin(h)",
		"INSERT INTO hs_retained VALUES(2,'a=>2,b=>NULL')",
	} {
		enginetest.SessionSQL(t, s, q)
	}
	old := ginTemporaryIndex(t, e, s, "hs_retained")
	prior := e.Storage.IndexRoots[old.Address()]
	heap := e.Storage.Relations[old.SQLIndex.Parent]
	ginAssertOwners(t, prior, heap)
	key := sqltype.GinToken{Tag: 'K', Lexeme: "a"}
	main := ginLookup(t, prior.Gin.Columns[0], key)
	pending := ginLookup(t, prior.Gin.Pending[0], key)
	if len(main) != 1 || len(pending) != 1 {
		t.Fatal("fixture lacks one main and one pending posting", main, pending)
	}
	rows := enginetest.SessionSQL(t, s, "SELECT h FROM hs_retained").Rows.(*exec.FinalRows)
	reader, err := exec.CaptureSource(ctx, rows.Source.View, rows.Source.Ref)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	var dump bytes.Buffer
	if err := engine.Dump(ctx, e, &dump); err != nil {
		t.Fatal(err)
	}
	if err := engine.Restore(ctx, e, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal(err)
	}
	current := ginTemporaryIndex(t, e, s, "hs_retained")
	next := e.Storage.IndexRoots[current.Address()]
	beforeClass, afterClass := old.SQLIndex.Keys[0].Class, current.SQLIndex.Keys[0].Class
	if current.Address() != old.Address() || e.Storage.Relations[current.SQLIndex.Parent] != heap ||
		next == prior || &next.Entries[0] != &prior.Entries[0] ||
		&ginLookup(t, next.Gin.Columns[0], key)[0] != &main[0] || &ginLookup(t, next.Gin.Pending[0], key)[0] != &pending[0] {
		t.Fatal("replacement lost TEMP identity or rebuilt heap/index backing")
	}
	if afterClass.Support(2).Authority == beforeClass.Support(2).Authority ||
		!next.Gin.Columns[0].Binding.Same(next.Gin.Pending[0].Binding) || next.Gin.Columns[0].Binding.Class != afterClass ||
		next.Gin.Columns[0].Binding.Usage.Type != prior.Gin.Columns[0].Binding.Usage.Type {
		t.Fatal("replacement failed to recapture current callbacks on stable TEMP type")
	}
	if _, err := routine.BindClassSupport(e.CatalogRead(), beforeClass); err == nil {
		t.Fatal("replacement let a detached predecessor capture bind")
	}
	enginetest.SessionSQL(t, s, "INSERT INTO hs_retained VALUES(3,'a=>NULL,b=>2')")
	maintained := e.Storage.IndexRoots[current.Address()]
	typ := maintained.Gin.Columns[0].Binding.Usage.Type
	postings, recheck, err := index.GinHstoreCandidates(ctx, maintained.Gin, 0, 7, ginInput(t, typ, "a=>NULL,b=>2"), sqltype.InputEnvironment{})
	if err != nil || !recheck || !slices.Equal(ginPostingID(t, e, current, postings), []int64{1, 2, 3}) {
		t.Fatal("wrong retained/new containment candidates", postings, recheck, err)
	}
	if next.Gin.Columns[0].Binding.Class != afterClass || prior.Gin.Columns[0].Binding.Class != beforeClass {
		t.Fatal("post-replacement insertion mutated an earlier root")
	}
	read := reader.View.Data()
	for _, p := range append(slices.Clone(main), pending...) {
		row := read.Committed[reader.Ref.Address][p.Position]
		if row.Row != p.Row || row.Version != p.Version || row.Values[1].Type() != typ {
			t.Fatal("retained snapshot lost predecessor row/type authority", row)
		}
	}
	if err := engine.Restore(ctx, e, bytes.NewBufferString("CREATE TABLE incompatible_restore(i integer);")); err == nil {
		t.Fatal("replacement without the installed hstore recipe was admitted")
	}
	if e.Storage.IndexRoots[current.Address()] != maintained || e.Storage.Relations[current.SQLIndex.Parent] != heap {
		t.Fatal("incompatible replacement published storage")
	}
}