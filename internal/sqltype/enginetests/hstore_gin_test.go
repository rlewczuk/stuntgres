package enginetests

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/sqltype"
)

type hstoreGinTrace struct {
	t             *testing.T
	class         sqltype.IndexClass
	entered, left []uint16
	active        uint16
	fail          error
}

func (r *hstoreGinTrace) EnterIndexSupport(support sqltype.IndexSupport, slot uint16) (sqltype.RoutineBodyToken, error) {
	r.t.Helper()
	if r.active != 0 || support != r.class.Support(int(slot)) || support.Member == 0 || support.Routine == 0 || support.Authority == nil {
		r.t.Fatalf("slot %d entered with wrong authority or another callback active (%d): %v", slot, r.active, support)
	}
	r.entered = append(r.entered, slot)
	if r.fail != nil {
		return sqltype.RoutineBodyToken{}, r.fail
	}
	r.active = slot
	return sqltype.NewRoutineBodyToken(r, int(slot), uint64(support.Routine)), nil
}

func (r *hstoreGinTrace) LeaveRoutineBody(depth int, stamp uint64) {
	r.t.Helper()
	if depth != int(r.active) || stamp != uint64(r.class.Support(depth).Routine) {
		r.t.Fatalf("wrong callback release: depth %d, stamp %d, active %d", depth, stamp, r.active)
	}
	r.left = append(r.left, r.active)
	r.active = 0
}

func (r *hstoreGinTrace) want(slots ...uint16) {
	r.t.Helper()
	if r.active != 0 || !slices.Equal(r.entered, slots) || !slices.Equal(r.left, slots) {
		r.t.Fatalf("callback trace entered=%v left=%v active=%d, want %v", r.entered, r.left, r.active, slots)
	}
	r.entered, r.left = nil, nil
}

func TestHstoreGinTokens(t *testing.T) {
	ctx := context.Background()
	e := engine.New()
	enginetest.Run(t, e, "CREATE EXTENSION hstore")
	enginetest.Run(t, e, "CREATE DOMAIN gin_hstore_domain AS hstore")
	view := e.CatalogRead()
	typeByName := func(name string) *sqltype.Descriptor {
		t.Helper()
		ns := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID}
		a, ok := view.LookupName(ids.NameKey{ClassID: ids.TypeClassID, Namespace: ns, Name: name})
		if !ok {
			t.Fatal("missing fixture type", name)
		}
		d, ok := view.LookupType(sqltype.ID(a.ObjectID))
		if !ok {
			t.Fatal("missing fixture descriptor", name)
		}
		return d
	}
	base, domain := typeByName("hstore"), typeByName("gin_hstore_domain")
	text, _ := view.LookupType(sqltype.Text)
	array, _ := view.LookupArray(text)
	bindClass := func(typ *sqltype.Descriptor) sqltype.IndexClass {
		t.Helper()
		class, ok, err := view.DefaultIndexClass(2742, typ)
		if err != nil || !ok {
			t.Fatal("default GIN class", typ, class, err)
		}
		class, err = routine.BindClassSupport(view, class)
		if err != nil {
			t.Fatal(err)
		}
		return class
	}
	class := bindClass(base)
	if got, texts := class.HstoreGinTypes(); got != base || texts != array || texts.Element() != text {
		t.Fatal("capture lost the installed hstore or native text operand generations")
	}
	for slot := 1; slot <= 4; slot++ {
		s := class.Support(slot)
		if s.Provider != sqltype.HstoreGinSupport || s.Authority == nil || s.Authority != class.Support(1).Authority || s.Left != uint32(base.ID()) || s.Right != s.Left || s.Revision == 0 || s.RoutineRevision == 0 {
			t.Fatalf("invalid authenticated slot %d: %v", slot, s)
		}
		bad := s
		bad.Provider = sqltype.BuiltinIndexSupport
		if _, err := sqltype.BindGinTokens(base.Usage(), class.WithSupport(slot, bad)); err == nil {
			t.Fatalf("slot %d admitted a lookalike support provider", slot)
		}
	}
	if class.Support(1).Routine != 360 {
		t.Fatal("hstore dictionary did not bind pg_catalog.bttextcmp", class.Support(1))
	}
	for ordinal := 1; ordinal <= 4; ordinal++ {
		s := class.Search(ordinal)
		if s.Member == 0 || s.OperatorRevision == 0 || s.RoutineRevision == 0 {
			t.Fatal("missing declared search ordinal", ordinal, s)
		}
	}
	if class.Search(7) != (sqltype.IndexSearch{}) {
		t.Fatal("strategy 7 was captured as an ordinal")
	}
	binding, err := sqltype.BindGinTokens(base.Usage(), class)
	if err != nil {
		t.Fatal(err)
	}
	domainBinding, err := sqltype.BindGinTokens(domain.Usage(), class)
	if err != nil {
		t.Fatal(err)
	}
	trace := &hstoreGinTrace{t: t, class: class}
	input := sqltype.InputEnvironment{IndexSupport: trace}
	k := func(payload string) sqltype.GinToken { return sqltype.GinToken{Tag: 'K', Lexeme: payload} }
	v := func(payload string) sqltype.GinToken { return sqltype.GinToken{Tag: 'V', Lexeme: payload} }
	n := sqltype.GinToken{Tag: 'N'}
	literal := `""=>"", a=>NULL, A=>"NULL", K=>V, V=>N, "é"=>x, N=>V`
	value := hstoreComparisonValue(t, base, literal)
	domainValue, err := value.DomainValue(domain)
	if err != nil {
		t.Fatal(err)
	}
	wantValue := map[sqltype.GinToken]int{
		k(""): 1, k("a"): 1, k("A"): 1, k("K"): 1, k("V"): 1, k("é"): 1, k("N"): 1,
		v(""): 1, n: 1, v("NULL"): 1, v("V"): 2, v("N"): 1, v("x"): 1,
	}
	for _, tc := range []struct {
		binding sqltype.GinBinding
		value   sqltype.Value
		want    map[sqltype.GinToken]int
		role    []uint16
	}{
		{binding, value, wantValue, []uint16{2}},
		{domainBinding, domainValue, wantValue, []uint16{2}},
		{binding, hstoreComparisonValue(t, base, ""), map[sqltype.GinToken]int{{Kind: sqltype.GinEmptyItem}: 1}, []uint16{2}},
		{binding, sqltype.Null(base), map[sqltype.GinToken]int{{Kind: sqltype.GinNullItem}: 1}, nil},
	} {
		got := make(map[sqltype.GinToken]int)
		err := tc.binding.ExtractWithEnvironment(ctx, tc.value, func(token sqltype.GinToken) error {
			if trace.active != 0 {
				t.Fatal("value token retained callback scope", trace.active)
			}
			got[token]++
			return nil
		}, input)
		if err != nil || !maps.Equal(got, tc.want) {
			t.Fatal("value extraction tokens", got, tc.want, err)
		}
		trace.want(tc.role...)
	}

	arrayInput := func(value string) sqltype.Value {
		t.Helper()
		a, err := array.Input(ctx, value, -1)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	for _, tc := range []struct {
		binding  sqltype.GinBinding
		strategy int16
		query    sqltype.Value
		want     []sqltype.GinToken
		all      bool
	}{
		{binding, 7, hstoreComparisonValue(t, base, `a=>NULL`), []sqltype.GinToken{k("a"), n}, false},
		{domainBinding, 7, hstoreComparisonValue(t, base, `K=>V`), []sqltype.GinToken{k("K"), v("V")}, false},
		{binding, 7, hstoreComparisonValue(t, base, ""), nil, true},
		{binding, 9, sqltype.String(text, ""), []sqltype.GinToken{k("")}, false},
		{binding, 9, sqltype.String(text, "N"), []sqltype.GinToken{k("N")}, false},
		{binding, 10, arrayInput(`[0:1][3:4]={{A,NULL},{é,""}}`), []sqltype.GinToken{k("A"), k("é"), k("")}, false},
		{binding, 11, arrayInput(`{a,NULL,V}`), []sqltype.GinToken{k("a"), k("V")}, false},
		{binding, 10, arrayInput(`{NULL}`), nil, false},
		{binding, 11, arrayInput(`{NULL}`), nil, true},
		{binding, 11, arrayInput(`{}`), nil, true},
		{binding, 7, sqltype.Null(base), nil, false},
		{binding, 9, sqltype.Null(text), nil, false},
		{binding, 10, sqltype.Null(array), nil, false},
		{binding, 11, sqltype.Null(array), nil, false},
	} {
		var got []sqltype.GinToken
		all, err := tc.binding.ExtractHstoreQueryWithEnvironment(ctx, tc.strategy, tc.query, func(token sqltype.GinToken) error {
			got = append(got, token)
			return nil
		}, input)
		if err != nil || all != tc.all || !slices.Equal(got, tc.want) {
			t.Fatalf("strategy %d query: tokens %v, all %v, err %v; want %v/%v", tc.strategy, got, all, err, tc.want, tc.all)
		}
		if tc.query.IsNull() {
			trace.want()
		} else {
			trace.want(3)
		}
	}

	for _, tc := range []struct {
		a, b sqltype.GinToken
		want int
	}{
		{k(""), k(""), 0}, {k("A"), k("a"), -1}, {k("é"), k("a"), 1},
		{k("V"), v("V"), -1}, {k("N"), n, -1}, {n, v(""), -1},
		{n, v("NULL"), -1}, {n, n, 0}, {v(""), v("N"), -1},
	} {
		got, err := binding.Compare(ctx, tc.a, tc.b, input)
		if err != nil || got != tc.want {
			t.Fatal("bytewise tag/payload comparison", tc, got, err)
		}
		trace.want(1)
	}
	for _, category := range []sqltype.GinToken{{Kind: sqltype.GinEmptyItem}, {Kind: sqltype.GinNullItem}} {
		if got, err := binding.Compare(ctx, n, category, input); err != nil || got >= 0 {
			t.Fatal("pair NULL aliased a whole-item category", category, got, err)
		}
		trace.want()
	}
	for _, bad := range []sqltype.GinToken{
		{}, {Lexeme: "Ka"}, {Tag: 'X', Lexeme: "a"}, {Tag: 'N', Lexeme: "payload"},
		{Kind: sqltype.GinNullItem, Tag: 'N'}, {Tag: 'K', Element: sqltype.String(text, "wrong carrier")},
	} {
		for _, other := range []sqltype.GinToken{k("a"), {Kind: sqltype.GinNullItem}} {
			if _, err := binding.Compare(ctx, bad, other, sqltype.InputEnvironment{}); err == nil {
				t.Fatal("malformed token compared as legitimate", bad, other)
			}
		}
	}
	vector, _ := view.LookupType(sqltype.TSVector)
	other, err := sqltype.BindGinTokens(vector.Usage(), bindClass(vector))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Compare(ctx, k("a"), sqltype.GinToken{Lexeme: "a"}, sqltype.InputEnvironment{}); err == nil {
		t.Fatal("hstore dictionary token acquired tsvector authority")
	}

	foreign := hstoreUnitType(t, base.ID())
	if foreign == base || foreign.ID() != base.ID() {
		t.Fatal("missing same-OID foreign hstore generation")
	}
	if _, err := sqltype.BindGinTokens(foreign.Usage(), class); err == nil {
		t.Fatal("same-OID foreign hstore acquired dictionary authority")
	}
	var foreignText, foreignArray *sqltype.Descriptor
	for _, typ := range sqltype.Builtins() {
		switch typ.ID() {
		case sqltype.Text:
			foreignText = typ
		case array.ID():
			foreignArray = typ
		}
	}
	if foreignText == nil || foreignArray == nil || foreignText == text || foreignArray == array {
		t.Fatal("missing structurally identical foreign text operands")
	}
	foreignKeys, err := foreignArray.Input(ctx, "{a}", -1)
	if err != nil {
		t.Fatal(err)
	}
	noEmit := func(token sqltype.GinToken) error {
		t.Fatal("invalid or canceled input emitted token", token)
		return nil
	}
	for _, bad := range []sqltype.Value{hstoreComparisonValue(t, foreign, "a=>NULL"), sqltype.Null(foreign), domainValue, sqltype.Null(domain), sqltype.Null(text), {}} {
		if err := binding.ExtractWithEnvironment(ctx, bad, noEmit, input); err == nil {
			t.Fatal("foreign value generation admitted", bad.Type())
		}
		trace.want()
	}
	if err := domainBinding.ExtractWithEnvironment(ctx, value, noEmit, input); err == nil {
		t.Fatal("domain key extraction admitted base-typed datum")
	}
	for _, tc := range []struct {
		strategy int16
		query    sqltype.Value
	}{
		{7, hstoreComparisonValue(t, foreign, "a=>NULL")}, {7, sqltype.Null(foreign)},
		{7, domainValue}, {7, sqltype.Null(domain)}, {7, sqltype.Null(text)},
		{9, value}, {9, sqltype.Null(base)}, {10, sqltype.Null(text)}, {11, sqltype.Null(base)}, {8, sqltype.Null(base)},
		{9, sqltype.String(foreignText, "a")}, {9, sqltype.Null(foreignText)},
		{10, foreignKeys}, {11, sqltype.Null(foreignArray)},
	} {
		if all, err := binding.ExtractHstoreQueryWithEnvironment(ctx, tc.strategy, tc.query, noEmit, input); all || err == nil {
			t.Fatal("foreign query shape or strategy admitted", tc.strategy, tc.query.Type(), all, err)
		}
		trace.want()
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := binding.ExtractWithEnvironment(canceled, value, noEmit, input); !errors.Is(err, context.Canceled) {
		t.Fatal("pre-canceled value extraction", err)
	}
	if _, err := binding.ExtractHstoreQueryWithEnvironment(canceled, 11, arrayInput(`{}`), noEmit, input); !errors.Is(err, context.Canceled) {
		t.Fatal("pre-canceled empty/all query extraction", err)
	}
	if _, err := binding.Compare(canceled, n, n, input); !errors.Is(err, context.Canceled) {
		t.Fatal("pre-canceled comparison", err)
	}
	trace.want()

	canceled, cancel = context.WithCancel(ctx)
	defer cancel()
	emitted := 0
	if all, err := binding.ExtractHstoreQueryWithEnvironment(canceled, 10, arrayInput(`{a,b,c}`), func(sqltype.GinToken) error {
		emitted++
		cancel()
		return nil
	}, input); !errors.Is(err, context.Canceled) || all || emitted != 1 {
		t.Fatal("in-walk cancellation did not stop query extraction", emitted, all, err)
	}
	trace.want(3)

	emitErr := errors.New("reject emitted token")
	if err := binding.ExtractWithEnvironment(ctx, value, func(sqltype.GinToken) error { return emitErr }, input); !errors.Is(err, emitErr) {
		t.Fatal("extract swallowed consumer error", err)
	}
	trace.want(2)
	trace.fail = errors.New("reject selected support callback")
	if _, err := binding.ExtractHstoreQueryWithEnvironment(ctx, 7, value, noEmit, input); !errors.Is(err, trace.fail) || !slices.Equal(trace.entered, []uint16{3}) || len(trace.left) != 0 || trace.active != 0 {
		t.Fatal("query ignored selected callback failure", err, trace.entered, trace.left, trace.active)
	}
}
