package enginetests_test

import (
	"bytes"
	"context"
	"errors"
	"math"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func pgTrgmGinFixture(t *testing.T) (*core.Engine, *catalog.Relation, *storage.IndexRoot) {
	t.Helper()
	e := engine.New()
	for _, q := range []string{
		"CREATE EXTENSION pg_trgm",
		"CREATE TABLE trgm_private (id int CHECK (id > 0), s text)",
		"INSERT INTO trgm_private VALUES (1,'cat'),(2,'dog'),(3,''),(4,NULL),(5,'catalog')",
		"CREATE INDEX trgm_private_gin ON trgm_private USING gin(s gin_trgm_ops)",
		"INSERT INTO trgm_private VALUES (6,'CAT'),(7,'cat cat'),(8,'scatter'),(9,'!'),(12,'a')",
	} {
		enginetest.Run(t, e, q)
	}
	idx, root := ginInstalledRoot(t, e, "trgm_private_gin")
	if len(root.Gin.Pending) != 1 || len(root.Gin.Columns[0].Tokens) == 0 || len(root.Gin.Pending[0].Tokens) == 0 {
		t.Fatal("fixture lost real bulk or pending dictionary")
	}
	return e, idx, root
}

func pgTrgmProbe(t *testing.T, strategy int16, query sqltype.Value, collation sqltype.CollationRef, threshold float64) sqltype.TrigramProbe {
	t.Helper()
	probe, err := sqltype.BindTrigramProbe(t.Context(), strategy, query, collation, threshold)
	if err != nil {
		t.Fatal(err)
	}
	return probe
}

func pgTrgmPostings(t *testing.T, root *storage.IndexRoot, probe sqltype.TrigramProbe) []storage.GinPosting {
	t.Helper()
	got, err := storage.GinTrigramCandidates(t.Context(), root.Gin, 0, probe, sqltype.InputEnvironment{})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestPgTrgmGinCandidates(t *testing.T) {
	e, idx, root := pgTrgmGinFixture(t)
	view := e.CatalogRead()
	text, _ := view.LookupType(sqltype.Text)
	integer, _ := view.LookupType(sqltype.Int4)
	collation := text.Usage().Collation
	for _, column := range []*storage.GinColumn{&root.Gin.Columns[0], &root.Gin.Pending[0]} {
		foundCat := false
		for _, list := range column.Tokens {
			token := list.Token
			if token.Kind != sqltype.GinOrdinary {
				continue
			}
			key, err := token.Element.Integer()
			if err != nil || token.Element.Type() != integer || token.Lexeme != "" {
				t.Fatal("dictionary key is not a destination int4 datum", token, err)
			}
			if key == 0x636174 {
				foundCat = true
				want := []int64{1, 5}
				if column == &root.Gin.Pending[0] {
					want = []int64{6, 7, 8}
				}
				if got := ginPostingID(t, e, idx, list.Postings); !slices.Equal(got, want) {
					t.Fatal("cat token did not retain actual row occurrences", got, want)
				}
			}
		}
		if !foundCat {
			t.Fatal("packed cat key missing")
		}
	}
	for _, tc := range []struct {
		column *storage.GinColumn
		kind   sqltype.GinTokenKind
		want   []int64
	}{
		{&root.Gin.Columns[0], sqltype.GinEmptyItem, []int64{3}},
		{&root.Gin.Pending[0], sqltype.GinEmptyItem, []int64{9}},
		{&root.Gin.Columns[0], sqltype.GinNullItem, []int64{4}},
	} {
		postings := ginLookup(t, *tc.column, sqltype.GinToken{Kind: tc.kind})
		if got := ginPostingID(t, e, idx, postings); !slices.Equal(got, tc.want) {
			t.Fatal(tc.kind, got, tc.want)
		}
	}

	allNonNull := []int64{1, 2, 3, 5, 6, 7, 8, 9, 12}
	catLiteral := []int64{1, 5, 6, 7, 8}
	for _, tc := range []struct {
		strategy  int16
		query     string
		threshold float64
		want      []int64
	}{
		{1, "cat", .75, []int64{1, 5, 6, 7}},
		{1, "cat", math.Nextafter(.75, 1), []int64{1, 6, 7}},
		{7, "cat", .75, []int64{1, 5, 6, 7}},
		{9, "cat", .75, []int64{1, 5, 6, 7}},
		{1, "aa", float64(float32(1.0 / 3)), []int64{12}},
		{1, "aa", math.Nextafter(float64(float32(1.0/3)), 1), nil},
		{1, "", .25, nil},
		{7, "zzz", 0, allNonNull},
		{9, "", 0, allNonNull},
		{3, "%cat%", 0, catLiteral},
		{4, "%CAT%", 0, catLiteral},
		{3, "%zzz%", 0, nil},
		{3, "%ca_t%", 0, allNonNull},
		{3, "%cat%dog%", 0, nil},
		{3, `%cat\_dog%`, 0, nil},
		{3, `%cat\`, 0, allNonNull},
		{4, "%", 0, allNonNull},
		{5, "^cat$", 0, catLiteral},
		{6, "^CAT$", 0, catLiteral},
		{5, "^(cat|dog)$", 0, allNonNull},
		{5, "[", 0, allNonNull},
		{11, "cat", 0, []int64{1, 6, 7}},
		{11, "", 0, allNonNull},
	} {
		probe := pgTrgmProbe(t, tc.strategy, sqltype.String(text, tc.query), collation, tc.threshold)
		postings := pgTrgmPostings(t, root, probe)
		if got := ginPostingID(t, e, idx, postings); !slices.Equal(got, tc.want) {
			t.Fatalf("strategy %d %q threshold %g: got %v, want %v", tc.strategy, tc.query, tc.threshold, got, tc.want)
		}
	}
	unicode, err := sqltype.RegisteredCollation(811, 811)
	if err != nil {
		t.Fatal(err)
	}
	probe := pgTrgmProbe(t, 6, sqltype.String(text, "^cat$"), unicode, 0)
	if got := ginPostingID(t, e, idx, pgTrgmPostings(t, root, probe)); !slices.Equal(got, allNonNull) {
		t.Fatal("alternate collation was used to certify absence", got)
	}
	probe = pgTrgmProbe(t, 11, sqltype.Null(text), collation, 0)
	if len(pgTrgmPostings(t, root, probe)) != 0 {
		t.Fatal("NULL query returned candidates")
	}
	if _, err := sqltype.BindTrigramProbe(t.Context(), 2, sqltype.Null(text), collation, 0); err == nil {
		t.Fatal("NULL query bypassed strategy validation")
	}
	bad := *root.Gin
	bad.Pending = slices.Clone(bad.Pending)
	bad.Pending[0].Binding = sqltype.GinBinding{}
	if _, err := storage.GinTrigramCandidates(t.Context(), &bad, 0, probe, sqltype.InputEnvironment{}); err == nil {
		t.Fatal("NULL query bypassed pending authority")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := storage.GinTrigramCandidates(ctx, root.Gin, 0, probe, sqltype.InputEnvironment{}); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation lost at a null boundary", err)
	}

	query := sqltype.String(text, "cat")
	probe = pgTrgmProbe(t, 11, query, collation, 0)
	postings := pgTrgmPostings(t, root, probe)
	store := e.Storage.Relations[idx.SQLIndex.Parent]
	var matches []int64
	for _, posting := range postings {
		row := store.Versions[posting.Position]
		if posting.Row != row.Row || posting.Version != row.Version {
			t.Fatal("lossy posting detached from its actual row version", posting)
		}
		key, err := row.Values[1].Text()
		if err != nil {
			t.Fatal(err)
		}
		q, _ := query.Text()
		match, err := collation.EqualText(t.Context(), key, q)
		if err != nil {
			t.Fatal(err)
		}
		if match {
			id, _ := row.Values[0].Integer()
			matches = append(matches, id)
		}
	}
	if !slices.Equal(matches, []int64{1}) || len(postings) != 3 {
		t.Fatal("real equality did not distinguish true row from collisions", matches, postings)
	}
	if _, err := enginetest.Execute(e, t.Context(), enginetest.Statement(t, "INSERT INTO trgm_private VALUES (10,'cat'),(-1,'cat')"), nil); err == nil {
		t.Fatal("failed later row unexpectedly committed")
	}
	if _, current := ginInstalledRoot(t, e, idx.Name()); current != root {
		t.Fatal("failed write published a posting root")
	}
	enginetest.Run(t, e, "UPDATE trgm_private SET s='dog' WHERE id=1")
	enginetest.Run(t, e, "SELECT gin_clean_pending_list('trgm_private_gin')")
	currentIndex, current := ginInstalledRoot(t, e, idx.Name())
	if len(current.Gin.Pending) != 0 || !slices.Equal(ginPostingID(t, e, currentIndex, pgTrgmPostings(t, current, probe)), []int64{6, 7}) {
		t.Fatal("cleanup lost real candidates or preserved superseded version")
	}
	if old := pgTrgmPostings(t, root, probe); !slices.Equal(old, postings) {
		t.Fatal("cleanup or update mutated the retained root", old, postings)
	}
}

func TestPgTrgmGinBindingAuthority(t *testing.T) {
	e, idx, root := pgTrgmGinFixture(t)
	view := e.CatalogRead()
	class := idx.SQLIndex.Keys[0].Class
	if !class.IsTrigramGin() || root.Gin.Columns[0].Binding.IsScalar() || class.Support(1).Routine != 351 || class.Support(5) != (sqltype.IndexSupport{}) {
		t.Fatal("not a dedicated installed trigram binding")
	}
	for ordinal, strategy := range []int16{1, 3, 4, 5, 6, 7, 9, 11} {
		capture := class.Search(ordinal + 1)
		member, ok := view.FamilyOperator(ids.OID(class.FamilyOID()), 25, 25, strategy, 's')
		if !ok || capture.Member != uint32(member.Address().ObjectID) || capture.MemberRevision != uint64(member.Revision()) ||
			capture.Operator != uint32(member.Operator) || capture.Routine == 0 {
			t.Fatal("uncaptured true strategy", strategy, capture)
		}
	}
	foreign, foreignIdx, foreignRoot := pgTrgmGinFixture(t)
	if foreignIdx.SQLIndex.Keys[0].Class.OID() != class.OID() {
		t.Fatal("independent fixture must share numeric identities")
	}
	if _, err := routine.BindClassSupport(foreign.CatalogRead(), class); err == nil {
		t.Fatal("equal numeric IDs transferred a foreign installation")
	}
	binding := root.Gin.Columns[0].Binding
	ownToken := root.Gin.Columns[0].Tokens[0].Token
	foreignToken := foreignRoot.Gin.Columns[0].Tokens[0].Token
	if _, err := binding.Compare(t.Context(), ownToken, foreignToken, sqltype.InputEnvironment{}); err == nil {
		t.Fatal("foreign installed token passed comparison")
	}
	if _, err := binding.Compare(t.Context(), ownToken, sqltype.GinToken{Element: ownToken.Element}, sqltype.InputEnvironment{}); err == nil {
		t.Fatal("ordinary int4 token passed as a trigram")
	}
	foreignCodec := ownToken
	foreignCodec.Element = foreignToken.Element
	if _, err := binding.Compare(t.Context(), ownToken, foreignCodec, sqltype.InputEnvironment{}); err == nil {
		t.Fatal("foreign int4 generation passed with a genuine provider stamp")
	}
	state := catalog.CloneState(view.State())
	member, _ := view.FamilyOperator(ids.OID(class.FamilyOID()), 25, 25, 11, 's')
	wrong := *member
	wrong.Operator = 1209 // a real text search operator with the wrong strategy
	wrong.ObjectRevision = member.Revision() + 1
	state.SetDescriptor(wrong.Address(), &wrong)
	unbound, _ := view.IndexClass(ids.OID(class.OID()))
	bound, err := routine.BindClassSupport(view.WithState(state), unbound)
	if err != nil {
		t.Fatal("substituted loose strategy broke class binding:", err)
	}
	if bound.Search(8) != (sqltype.IndexSearch{}) || bound.Search(1) != class.Search(1) {
		t.Fatal("authentic class name accepted a substituted family strategy", bound.Search(8))
	}
	if _, err := routine.BindClassSupport(view.WithState(state), class); err == nil {
		t.Fatal("existing capture accepted a substituted family strategy")
	}

	enginetest.Run(t, e, "CREATE INDEX trgm_private_gist ON trgm_private USING gist(s gist_trgm_ops)")
	view = e.CatalogRead()
	gist := gistCopyRelation(t, e, "trgm_private_gist")
	gistKey := gist.SQLIndex.Keys[0]
	if options := gistKey.ClassOptions; options.Explicit || options.Text != "" || options.EffectiveSiglen() != 12 {
		t.Fatal("implicit GiST default was not retained without option text", options)
	}
	state = catalog.CloneState(view.State())
	fact, _ := view.OperatorClass(ids.OID(gistKey.Class.OID()))
	shadow := *fact
	shadow.Origin, shadow.Extension = nil, ids.ObjectAddress{}
	state.SetDescriptor(shadow.Address(), &shadow)
	if _, err := index.BindClassOptions(view.WithState(state), gistKey.Class, []parser.ViewOption{{Name: parser.Identifier{Text: "siglen"}, Value: "12", HasValue: true}}); err == nil {
		t.Fatal("siglen was authorized by spelling without the original installed class")
	}
}

func TestPgTrgmGinPresentation(t *testing.T) {
	e, prior, root := pgTrgmGinFixture(t)
	enginetest.Run(t, e, "CREATE SCHEMA trgm_private_dest")
	enginetest.Run(t, e, "ALTER EXTENSION pg_trgm SET SCHEMA trgm_private_dest")
	view := e.CatalogRead()
	current, next := ginInstalledRoot(t, e, prior.Name())
	oldClass, newClass := prior.SQLIndex.Keys[0].Class, current.SQLIndex.Keys[0].Class
	if _, err := routine.BindClassSupport(view, oldClass); err == nil {
		t.Fatal("detached predecessor refreshed across relocation")
	}
	if next == root || newClass != next.Gin.Columns[0].Binding.Class || newClass.Support(2).Authority != oldClass.Support(2).Authority ||
		newClass.Support(2).RoutineRevision == oldClass.Support(2).RoutineRevision ||
		newClass.Search(1).RoutineRevision == oldClass.Search(1).RoutineRevision {
		t.Fatal("relocation did not refresh the actual support and search generations")
	}
	if &next.Gin.Columns[0].Tokens[0] != &root.Gin.Columns[0].Tokens[0] || &next.Gin.Pending[0].Tokens[0] != &root.Gin.Pending[0].Tokens[0] {
		t.Fatal("metadata-only relocation copied or rebuilt the existing posting dictionaries")
	}

	// A changed eighth capture cannot masquerade as an otherwise permissible
	// presentation transition, even though both families still bind freshly.
	state := catalog.CloneState(view.State())
	member, _ := view.FamilyOperator(ids.OID(newClass.FamilyOID()), 25, 25, 11, 's')
	later := *member
	later.ObjectRevision = member.Revision() + 1
	state.SetDescriptor(later.Address(), &later)
	changed := view.WithState(state)
	unbound, _ := changed.IndexClass(ids.OID(newClass.OID()))
	fresh, err := routine.BindClassSupport(changed, unbound)
	if err != nil {
		t.Fatal("revised family fixture", err)
	}
	candidate, definition := *current, *current.SQLIndex
	definition.Keys = slices.Clone(definition.Keys)
	definition.Keys[0].Class = fresh
	candidate.SQLIndex = &definition
	parent := view.MustRelation(current.SQLIndex.Parent)
	if actual, err := index.RebindGinPresentationRoot(view, changed, parent, parent, current, &candidate, next); err == nil || actual != nil {
		t.Fatal("eighth strategy authority laundered through presentation", actual, err)
	}
	enginetest.Run(t, e, "INSERT INTO trgm_private VALUES (10,'cat')")
	updatedIndex, updated := ginInstalledRoot(t, e, current.Name())
	text, _ := view.LookupType(sqltype.Text)
	probe := pgTrgmProbe(t, 11, sqltype.String(text, "cat"), text.Usage().Collation, 0)
	if got := ginPostingID(t, e, updatedIndex, pgTrgmPostings(t, updated, probe)); !slices.Equal(got, []int64{1, 6, 7, 10}) {
		t.Fatal("relocated class lost live postings", got)
	}
}

func TestPgTrgmGinReplay(t *testing.T) {
	source, prior, original := pgTrgmGinFixture(t)
	var dump bytes.Buffer
	if err := engine.Dump(t.Context(), source, &dump); err != nil {
		t.Fatal(err)
	}
	target := engine.New()
	enginetest.Run(t, target, "CREATE SCHEMA trgm_restore_padding")
	enginetest.Run(t, target, "CREATE EXTENSION pg_trgm")
	if err := engine.Restore(t.Context(), target, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal(err)
	}
	index, rebuilt := ginInstalledRoot(t, target, prior.Name())
	view := target.CatalogRead()
	class := index.SQLIndex.Keys[0].Class
	if len(rebuilt.Gin.Pending) != 1 || class != rebuilt.Gin.Columns[0].Binding.Class || class != rebuilt.Gin.Pending[0].Binding.Class ||
		class.Support(2).Authority == original.Gin.Columns[0].Binding.Class.Support(2).Authority {
		t.Fatal("replacement retained source GIN authority or lost its pending membership")
	}
	bound, err := routine.BindClassSupport(view, class)
	if err != nil || bound != class {
		t.Fatal("replayed key does not bind its actual destination declarations", err)
	}
	integer, _ := view.LookupType(sqltype.Int4)
	if token := rebuilt.Gin.Columns[0].Tokens[0].Token; token.Element.Type() != integer {
		t.Fatal("replay kept a foreign storage datum", token)
	}
	text, _ := view.LookupType(sqltype.Text)
	probe := pgTrgmProbe(t, 11, sqltype.String(text, "cat"), text.Usage().Collation, 0)
	if got := ginPostingID(t, target, index, pgTrgmPostings(t, rebuilt, probe)); !slices.Equal(got, []int64{1, 6, 7}) {
		t.Fatal("replay lost real candidates", got)
	}
}
