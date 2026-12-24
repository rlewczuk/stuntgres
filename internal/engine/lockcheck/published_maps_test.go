package lockcheck

import (
	"go/ast"
	"go/parser"
	"go/types"
	"maps"
	"slices"
	"strings"
	"testing"
)

// TestPublishedMapsAreNotChangedInPlace fails when code under internal/engine
// may write to a map that is installed in a storage.Store, or assigns a map of
// a Store outside its setters.
func TestPublishedMapsAreNotChangedInPlace(t *testing.T) {
	w := engineWorld(t)
	m := newMapFlow(w)
	for _, p := range w.l.pkgs {
		if p.bodies {
			m.add(p)
		}
	}
	for _, f := range m.check() {
		file, line := w.rel(f.pos)
		t.Errorf("%s:%d: %s", file, line, f.msg)
	}
	// The setters themselves are the least that the scan must see.
	if len(m.store) == 0 || len(m.writes) == 0 {
		t.Errorf("the scan found %d maps in storage.Store and %d writes of such maps", len(m.store), len(m.writes))
	}
}

// Each line of the sample with a "want" comment must be reported, and no other.
func TestPublishedMapWritesAreFound(t *testing.T) {
	const sample = `package sample

import (
	"maps"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/storage"
)

type roots = map[ids.ObjectAddress]*storage.IndexRoot

type holder struct{ borrowed, owned roots }

type source interface{ roots() roots }

func (h holder) roots() roots { return h.borrowed }

func direct(s *storage.Store, a ids.ObjectAddress, root *storage.IndexRoot) {
	s.IndexRoots[a] = root                     // want
	s.IndexRoots[a], s.IndexRoots = root, nil  // want
	delete(s.Relations, a)                     // want
	clear(s.Sequences)                         // want
	maps.Copy(s.IndexRoots, roots{a: root})    // want
	maps.DeleteFunc(s.RelationMetadata, func(ids.ObjectAddress, *storage.RelationMetadata) bool { return true }) // want
	s.RelationMetadata = nil                   // want
	_ = storage.Store{IndexRoots: roots{}}     // want
	_ = &s.IndexRoots                          // want
}

func alias(s *storage.Store, a ids.ObjectAddress) {
	first := s.IndexRoots
	second := first
	second[a] = nil // want
	func() { delete(first, a) }() // want
	var maybe roots
	if a.SubID == 0 {
		maybe = make(roots)
	} else {
		maybe = s.IndexRoots
	}
	maybe[a] = nil // want
}

func field(s *storage.Store, a ids.ObjectAddress) {
	h := &holder{borrowed: s.IndexRoots, owned: maps.Clone(s.IndexRoots)}
	h.borrowed[a] = nil // want
	h.owned[a] = nil
	var i source = h
	i.roots()[a] = nil // want
}

func parameter(s *storage.Store, a ids.ObjectAddress) {
	change(s.IndexRoots, a)
	changeOwn(maps.Clone(s.IndexRoots), a)
	local := func(m roots) { m[a] = nil } // want
	local(s.IndexRoots)
}

func change(m roots, a ids.ObjectAddress)    { m[a] = nil } // want
func changeOwn(m roots, a ids.ObjectAddress) { m[a] = nil }

func result(s *storage.Store, a ids.ObjectAddress) {
	m, _ := captured(s)
	m[a] = nil // want
}

func captured(s *storage.Store) (roots, error) { return s.IndexRoots, nil }

func container(s *storage.Store, a ids.ObjectAddress) {
	for _, m := range []roots{s.IndexRoots} {
		m[a] = nil // want
	}
}

func functionValue(s *storage.Store, f func(roots)) {
	f(s.IndexRoots) // want
	f(maps.Clone(s.IndexRoots))
}

func afterInstall(s *storage.Store, a ids.ObjectAddress) {
	next := maps.Clone(s.IndexRoots)
	next[a] = nil
	s.ReplaceIndexRootsLocked(next)
	next[a] = nil // want
}

type relations = map[ids.ObjectAddress]*storage.Relation

type metadata = map[ids.ObjectAddress]*storage.RelationMetadata

// candidate reaches the setters through installCandidate, unused does not.
type candidate struct {
	relations relations
	metadata  metadata
}

type unused struct{ relations relations }

type replacement struct {
	relations relations
	sequences map[ids.ObjectAddress]*storage.SequenceGenerator
}

type run struct{ next relations }

func installCandidate(s *storage.Store, in candidate) {
	installRelations(s, in.relations)
	s.ReplaceRelationMetadataLocked(in.metadata)
}

func installRelations(s *storage.Store, next relations) { s.ReplaceRelationsLocked(next) }

func count(m relations) int { return len(m) }

func afterWrapper(s *storage.Store, a ids.ObjectAddress) {
	next, roots := maps.Clone(s.Relations), maps.Clone(s.IndexRoots)
	delete(next, a)
	_ = count(next)
	delete(next, a)
	installRelations(s, next)
	s.ReplaceIndexRootsLocked(roots)
	delete(next, a)  // want
	delete(roots, a) // want
}

func afterStructWrapper(s *storage.Store, a ids.ObjectAddress) {
	next, meta := maps.Clone(s.Relations), maps.Clone(s.RelationMetadata)
	_ = unused{relations: next}
	delete(next, a)
	delete(meta, a)
	installCandidate(s, candidate{relations: next, metadata: meta})
	delete(next, a) // want
	delete(meta, a) // want
}

func afterPositionalStruct(s *storage.Store, a ids.ObjectAddress) {
	next, meta := maps.Clone(s.Relations), maps.Clone(s.RelationMetadata)
	installCandidate(s, candidate{next, meta})
	delete(next, a) // want
	delete(meta, a) // want
}

func (r *run) afterStructWrapper(s *storage.Store, a ids.ObjectAddress) {
	r.next = maps.Clone(s.Relations)
	delete(r.next, a)
	installCandidate(s, candidate{relations: r.next})
	delete(r.next, a) // want
}

func afterNestedStruct(s *storage.Store, in replacement, a ids.ObjectAddress) {
	delete(in.relations, a)
	installCandidate(s, candidate{relations: in.relations})
	s.ReplaceSequencesLocked(in.sequences)
	delete(in.relations, a) // want
	delete(in.sequences, a) // want
}

func allowed(s *storage.Store, a ids.ObjectAddress, root *storage.IndexRoot) {
	next := maps.Clone(s.IndexRoots)
	if next == nil {
		next = make(roots)
	}
	next[a] = root
	delete(next, a)
	maps.Copy(next, s.IndexRoots)
	s.ReplaceIndexRootsLocked(next)
	s.InstallIndexRootLocked(a, root)
	others := map[ids.ObjectAddress]bool{}
	others[a] = true
}
`
	w := engineWorld(t)
	file, err := parser.ParseFile(w.l.fset, "sample.go", sample, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	p := &pkg{path: "sample", files: []*ast.File{file}, info: &types.Info{
		Uses: map[*ast.Ident]types.Object{}, Defs: map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{}, Types: map[ast.Expr]types.TypeAndValue{},
	}}
	conf := types.Config{Importer: w.l}
	if p.types, err = conf.Check("sample", w.l.fset, p.files, p.info); err != nil {
		t.Fatal(err)
	}
	m := newMapFlow(w)
	m.add(w.l.pkgs[analyzedPath+"/storage"])
	m.add(p)
	got := map[int]string{}
	for _, f := range m.check() {
		_, line := w.rel(f.pos)
		got[line] = f.msg
	}
	lines := strings.Split(sample, "\n")
	for i, line := range lines {
		if want := strings.Contains(line, "// want"); want != (got[i+1] != "") {
			t.Errorf("sample line %d: %s\nreported %q, want a report: %v", i+1, strings.TrimSpace(line), got[i+1], want)
		}
		delete(got, i+1)
	}
	for _, line := range slices.Sorted(maps.Keys(got)) {
		t.Errorf("report outside the sample, line %d: %s", line, got[line])
	}
}
