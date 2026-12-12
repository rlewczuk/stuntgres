package enginetests_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

type intarrayGINBoundary struct {
	eval  *exec.Context
	class sqltype.IndexClass
	calls [5]int
	steps []uint16
	open  uint16
	body  sqltype.RoutineBodyToken
	stamp uint64
}

func (b *intarrayGINBoundary) EnterIndexSupport(s sqltype.IndexSupport, slot uint16) (sqltype.RoutineBodyToken, error) {
	if slot < 1 || slot > 4 || b.open != 0 || s != b.class.Support(int(slot)) || s.Authority == nil {
		return sqltype.RoutineBodyToken{}, fmt.Errorf("wrong or nested intarray callback: %d under %d", slot, b.open)
	}
	callback, err := catalog.CaptureIndexRoutineCallback(b.eval.Catalog, s, slot)
	if err != nil {
		return sqltype.RoutineBodyToken{}, err
	}
	if callback.Class.Origin.Installation.IndexAuthority() != s.Authority || callback.Slot != slot ||
		callback.Member.Function != callback.Helper.Address().ObjectID || callback.Reference == callback.Source {
		return sqltype.RoutineBodyToken{}, fmt.Errorf("foreign intarray callback source: %d", slot)
	}
	body, err := b.eval.EnterIndexSupport(s, slot)
	if err != nil {
		return sqltype.RoutineBodyToken{}, err
	}
	b.calls[slot]++
	b.steps = append(b.steps, slot)
	b.open, b.body = slot, body
	b.stamp++
	return sqltype.NewRoutineBodyToken(b, int(slot), b.stamp), nil
}

func (b *intarrayGINBoundary) LeaveRoutineBody(depth int, stamp uint64) {
	if int(b.open) != depth || b.stamp != stamp {
		panic("unbalanced intarray callback")
	}
	b.body.Leave()
	b.open, b.body = 0, sqltype.RoutineBodyToken{}
}

func intarrayGINInput(view catalog.Read, binding sqltype.GinBinding) (*intarrayGINBoundary, sqltype.InputEnvironment) {
	b := &intarrayGINBoundary{
		eval:  &exec.Context{EvalStatement: exec.EvalStatement{Context: context.Background(), Catalog: view}},
		class: binding.Class,
	}
	return b, sqltype.InputEnvironment{IndexSupport: b}
}

func intarrayGINPrepared(t *testing.T, e *core.Engine, s *session.Session, expression string) sqltype.Value {
	t.Helper()
	ast, description := enginetest.PreparedDescription(t, e, s, "SELECT "+expression)
	result, err := enginetest.PreparedExecute(e, s, ast, &description)
	if err != nil {
		t.Fatal(err)
	}
	defer result.Rows.Close()
	var row [1]sqltype.Value
	if ok, err := result.Rows.Next(context.Background(), row[:]); err != nil || !ok {
		t.Fatal("missing prepared query operand", expression, err)
	}
	return row[0]
}

func intarrayGINRows(t *testing.T, versions []storage.RowVersion, postings []storage.GinPosting) []int64 {
	t.Helper()
	var out []int64
	for i, p := range postings {
		if p.Position < 0 || p.Position >= len(versions) || i > 0 && postings[i-1].Row >= p.Row {
			t.Fatal("unsorted, duplicate or invalid physical posting", postings)
		}
		row := versions[p.Position]
		if row.Row != p.Row || row.Version != p.Version {
			t.Fatal("posting lost heap row/version/position", p, row.Row, row.Version)
		}
		id, err := row.Values[0].Integer()
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

func intarrayGINState(t *testing.T, err error, want string) {
	t.Helper()
	var state *sqlstate.Error
	if !errors.As(err, &state) || state.Code != want {
		t.Fatal("wrong SQLSTATE", err, "wanted", want)
	}
	if want == "22004" && (state.Message != "array must not contain nulls" || state.Detail != "" || state.Hint != "" || state.Position != "" || state.Context != "") {
		t.Fatal("wrong intarray NULL boundary diagnostic", state)
	}
}

func TestIntarrayGINProbes(t *testing.T) {
	ctx := context.Background()
	e := engine.New()
	for _, stmt := range []string{
		"CREATE EXTENSION intarray",
		"CREATE TABLE ia_probe(id integer, a integer[])",
		"INSERT INTO ia_probe VALUES (1,'{1,2,2}'),(2,'{2,3}'),(3,'{}'),(4,NULL),(5,'{1}'),(6,'{1,2}'),(7,'{2,1}'),(8,'[0:1]={1,2}')",
		"CREATE INDEX ia_probe_i ON ia_probe USING gin(a gin__int_ops)",
		"CREATE INDEX ia_probe_default ON ia_probe USING gin(a)",
		"CREATE TABLE ia_mix(id integer, a integer[])",
		"INSERT INTO ia_mix VALUES (1,'{2,NULL}'),(2,'{NULL}'),(3,'{}'),(4,NULL),(5,'{9,2}')",
		"CREATE INDEX ia_mix_i ON ia_mix USING gin(a gin__int_ops)",
		"CREATE INDEX ia_empty_i ON ia_mix USING gin(a gin__int_ops) WHERE id<0",
		"CREATE DOMAIN ia_domain AS integer[] CHECK (VALUE IS NOT NULL)",
		"CREATE TABLE ia_domain_rows(id integer, a ia_domain)",
		"INSERT INTO ia_domain_rows VALUES (1,'{-2147483648,2147483647,2,2}'),(2,'{}')",
		"CREATE INDEX ia_domain_i ON ia_domain_rows USING gin(a gin__int_ops)",
	} {
		enginetest.Run(t, e, stmt)
	}
	session := enginetest.StartSession(t, e, nil)
	view := e.CatalogRead()
	boolType, _ := view.LookupType(sqltype.Bool)
	arrayType, _ := view.LookupType(1007)
	arrayEqual, err := sqltype.BindComparison(arrayType, arrayType, arrayType.Usage().Collation, false)
	if err != nil {
		t.Fatal(err)
	}
	idx, root := ginInstalledRoot(t, e, "ia_probe_i")
	versions := e.Storage.Relations[idx.SQLIndex.Parent].Versions
	binding := root.Gin.Columns[0].Binding
	boundary, input := intarrayGINInput(view, binding)
	if binding.Class.GinIntarrayQueryType() == nil || !binding.IsIntarray() || binding.ArrayTokenType() != arrayType.Element() || !binding.Class.SameIdentity(idx.SQLIndex.Keys[0].Class) {
		t.Fatal("missing exact catalog-bound intarray GIN types")
	}
	for _, tc := range []struct {
		strategy int
		text     string
		want     []int64
		recheck  []int64
	}{
		{3, "{2,2}", []int64{1, 2, 6, 7, 8}, nil},
		{3, "{}", nil, nil},
		{6, "{1,2}", []int64{1, 6, 7, 8}, []int64{6}},
		{6, "{}", []int64{3}, []int64{3}},
		{6, "{100}", nil, nil},
		{7, "{1,2,2}", []int64{1, 6, 7, 8}, nil},
		{7, "{}", []int64{1, 2, 3, 5, 6, 7, 8}, nil},
		{7, "{1,100}", nil, nil},
		{8, "{1}", []int64{1, 3, 5, 6, 7, 8}, []int64{3, 5}},
		{8, "{}", []int64{3}, []int64{3}},
		{20, "!2", []int64{3, 5}, []int64{3, 5}},
		{20, "1&!2|3", []int64{2, 5}, []int64{2, 5}},
		{20, "!!2", []int64{1, 2, 6, 7, 8}, []int64{1, 2, 6, 7, 8}},
		{20, "!20|2", []int64{1, 2, 3, 5, 6, 7, 8}, []int64{1, 2, 3, 5, 6, 7, 8}},
		{20, "2&!1", []int64{2}, []int64{2}},
		{20, "2|2&2", []int64{1, 2, 6, 7, 8}, []int64{1, 2, 6, 7, 8}},
		{20, "100", nil, nil},
	} {
		typ := "integer[]"
		if tc.strategy == 20 {
			typ = "query_int"
		}
		query := intarrayGINPrepared(t, e, session, "'"+tc.text+"'::"+typ)
		boundary.steps = nil
		postings, recheck, err := index.GinIntarrayCandidates(ctx, root.Gin, 0, tc.strategy, query, input)
		if err != nil || recheck != (tc.strategy == 6 || tc.strategy == 8) || !slices.Equal(intarrayGINRows(t, versions, postings), tc.want) {
			t.Fatal("physical probe", tc, postings, recheck, err)
		}
		steps := boundary.steps
		if len(steps) == 0 || steps[0] != 3 || boundary.open != 0 || slices.Contains(steps, 2) || slices.Contains(steps[1:], 3) ||
			(len(postings) > 0 && (steps[len(steps)-1] != 4 || slices.Contains(steps[:len(steps)-1], 4))) ||
			(len(postings) == 0 && slices.Contains(steps, 4)) {
			t.Fatal("incorrect probe callback sequence", tc, steps)
		}
		var matched []storage.GinPosting
		for _, p := range postings {
			var ok bool
			var result sqltype.Value
			var err error
			value := versions[p.Position].Values[1]
			switch tc.strategy {
			case 6:
				ok, err = arrayEqual.EqualValues(ctx, value, query, sqltype.InputEnvironment{})
			case 8:
				result, err = sqltype.IntarrayContained.Eval(ctx, value, query, arrayType, arrayType, boolType)
			case 20:
				result, err = sqltype.IntarrayQueryForward.Eval(ctx, value, query, arrayType, query.Type(), boolType)
			}
			if err == nil && result.Type() != nil {
				ok, err = result.Boolean()
			}
			if err != nil {
				t.Fatal("scalar recheck", tc, err)
			}
			if ok {
				matched = append(matched, p)
			}
		}
		if got := intarrayGINRows(t, versions, matched); !slices.Equal(got, tc.recheck) {
			t.Fatal("scalar recheck IDs", tc, got)
		}
	}

	_, empty := ginInstalledRoot(t, e, "ia_empty_i")
	emptyArray := intarrayGINPrepared(t, e, session, "'{}'::integer[]")
	for _, strategy := range []int{6, 8} {
		trace, access := intarrayGINInput(view, empty.Gin.Columns[0].Binding)
		got, check, err := index.GinIntarrayCandidates(ctx, empty.Gin, 0, strategy, emptyArray, access)
		if got != nil || !check || err != nil || !slices.Equal(trace.steps, []uint16{3}) || trace.open != 0 {
			t.Fatal("empty candidate set lost strategy recheck or entered consistency", strategy, got, check, err, trace.steps)
		}
	}
	badArray := intarrayGINPrepared(t, e, session, "'{NULL,2}'::integer[]")
	for _, strategy := range []int{3, 6, 7, 8} {
		boundary.steps = nil
		for _, payload := range []*storage.GinRoot{root.Gin, empty.Gin} {
			trace, access := intarrayGINInput(view, payload.Columns[0].Binding)
			got, check, err := index.GinIntarrayCandidates(ctx, payload, 0, strategy, badArray, access)
			if got != nil || check || !slices.Equal(trace.steps, []uint16{3}) || trace.open != 0 {
				t.Fatal("invalid query escaped slot 3", got, check, trace.steps, trace.open)
			}
			intarrayGINState(t, err, "22004")
		}
		query := intarrayGINPrepared(t, e, session, "NULL::integer[]")
		if got, check, err := index.GinIntarrayCandidates(ctx, root.Gin, 0, strategy, query, input); err != nil || got != nil || check || len(boundary.steps) != 0 {
			t.Fatal("strict array query entered callback", strategy, got, check, err, boundary.steps)
		}
	}
	queryNull := intarrayGINPrepared(t, e, session, "NULL::query_int")
	if got, check, err := index.GinIntarrayCandidates(ctx, root.Gin, 0, 20, queryNull, input); err != nil || got != nil || check || len(boundary.steps) != 0 {
		t.Fatal("strict Boolean query entered callback", got, check, err, boundary.steps)
	}
	_, generic := ginInstalledRoot(t, e, "ia_probe_default")
	foreignQuery := *queryNull.Type()
	foreignArray := *arrayType
	for _, probe := range []struct {
		root     *storage.GinRoot
		ordinal  int
		strategy int
		query    sqltype.Value
	}{
		{root.Gin, -1, 20, queryNull}, {root.Gin, 1, 20, queryNull}, {root.Gin, 0, 4, queryNull},
		{generic.Gin, 0, 20, queryNull}, {root.Gin, 0, 20, sqltype.Null(&foreignQuery)},
		{root.Gin, 0, 20, ginInput(t, &foreignQuery, "!2")}, {root.Gin, 0, 7, sqltype.Null(&foreignArray)},
		{root.Gin, 0, 3, ginInput(t, &foreignArray, "{2}")},
	} {
		if got, check, err := index.GinIntarrayCandidates(ctx, probe.root, probe.ordinal, probe.strategy, probe.query, input); err == nil || got != nil || check {
			t.Fatal("foreign or invalid probe admitted", probe.ordinal, probe.strategy, got, check, err)
		}
	}

	long := intarrayGINPrepared(t, e, session, "'"+strings.Repeat("2|", 256)+"2'::query_int")
	short := intarrayGINPrepared(t, e, session, "'2'::query_int")
	boundary.calls = [5]int{}
	want, _, err := index.GinIntarrayCandidates(ctx, root.Gin, 0, 20, short, input)
	calls := boundary.calls
	if err != nil || calls[1] == 0 || calls[3] != 1 || calls[4] != 1 {
		t.Fatal("missing selected kernels", calls, err)
	}
	boundary.calls = [5]int{}
	got, _, err := index.GinIntarrayCandidates(ctx, root.Gin, 0, 20, long, input)
	if err != nil || boundary.calls != calls || !slices.Equal(got, want) {
		t.Fatal("repeated literals probed the dictionary repeatedly", boundary.calls, calls, err)
	}
	const allowance = 1 << 30
	counted := &spgistInterruptContext{Context: ctx, remaining: allowance}
	if _, _, err := index.GinIntarrayCandidates(counted, root.Gin, 0, 20, long, input); err != nil {
		t.Fatal(err)
	}
	late := &spgistInterruptContext{Context: ctx, remaining: allowance - counted.remaining}
	if got, recheck, err := index.GinIntarrayCandidates(late, root.Gin, 0, 20, long, input); !errors.Is(err, context.Canceled) || got != nil || recheck || boundary.open != 0 {
		t.Fatal("canceled consistency exposed partial result", got, recheck, err)
	}

	mixIdx, mixed := ginInstalledRoot(t, e, "ia_mix_i")
	mixRows := e.Storage.Relations[mixIdx.SQLIndex.Parent].Versions
	_, mixedInput := intarrayGINInput(view, mixed.Gin.Columns[0].Binding)
	for _, tc := range []struct {
		strategy int
		query    string
		ids      []int64
	}{
		{20, "'!2'::query_int", []int64{2, 3}}, {20, "'2'::query_int", []int64{1, 5}},
		{3, "'{2}'::integer[]", []int64{1, 5}}, {7, "'{}'::integer[]", []int64{1, 2, 3, 5}},
		{8, "'{}'::integer[]", []int64{3}}, {6, "'{}'::integer[]", []int64{3}},
		{8, "'{2}'::integer[]", []int64{1, 3, 5}}, {6, "'{2}'::integer[]", []int64{1, 5}},
	} {
		query := intarrayGINPrepared(t, e, session, tc.query)
		p, recheck, err := index.GinIntarrayCandidates(ctx, mixed.Gin, 0, tc.strategy, query, mixedInput)
		if err != nil || recheck != (tc.strategy == 6 || tc.strategy == 8) || !slices.Equal(intarrayGINRows(t, mixRows, p), tc.ids) {
			t.Fatal("mixed-NULL probe", tc, p, recheck, err)
		}
		if tc.query == "'{2}'::integer[]" && tc.strategy == 8 {
			_, err := sqltype.IntarrayContained.Eval(ctx, mixRows[p[0].Position].Values[1], query, arrayType, arrayType, boolType)
			intarrayGINState(t, err, "22004")
		}
		if tc.query == "'{2}'::integer[]" && tc.strategy == 6 {
			for _, posting := range p {
				equal, err := arrayEqual.EqualValues(ctx, mixRows[posting.Position].Values[1], query, sqltype.InputEnvironment{})
				if equal || err != nil {
					t.Fatal("mixed-NULL ordinary equality must not match", posting, err)
				}
			}
		}
	}
	for _, token := range []struct {
		kind sqltype.GinTokenKind
		ids  []int64
	}{{sqltype.GinNullElement, []int64{1, 2}}, {sqltype.GinEmptyItem, []int64{3}}, {sqltype.GinNullItem, []int64{4}}} {
		if got := intarrayGINRows(t, mixRows, ginLookup(t, mixed.Gin.Columns[0], sqltype.GinToken{Kind: token.kind})); !slices.Equal(got, token.ids) {
			t.Fatal("distinct placeholder token postings", token, got)
		}
	}
	if _, err := sqltype.IntarrayQueryForward.Eval(ctx, mixRows[0].Values[1], short, arrayType, short.Type(), boolType); err == nil {
		t.Fatal("exact GIN Boolean probe was confused with the strict scalar predicate")
	} else {
		intarrayGINState(t, err, "22004")
	}

	domainIdx, domain := ginInstalledRoot(t, e, "ia_domain_i")
	domainRows := e.Storage.Relations[domainIdx.SQLIndex.Parent].Versions
	domainBinding := domain.Gin.Columns[0].Binding
	_, domainInput := intarrayGINInput(view, domainBinding)
	if domainBinding.Usage.Type == arrayType || domainBinding.Usage.Type.BaseType() != arrayType {
		t.Fatal("domain key not retained separately from its base-array probe")
	}
	for _, tc := range []struct {
		strategy int
		query    string
		id       int64
	}{{20, "'-2147483648&2147483647'::query_int", 1}, {20, "'!2'::query_int", 2}, {7, "'{-2147483648,2147483647}'::integer[]", 1}} {
		q := intarrayGINPrepared(t, e, session, tc.query)
		p, check, err := index.GinIntarrayCandidates(ctx, domain.Gin, 0, tc.strategy, q, domainInput)
		if err != nil || check || !slices.Equal(intarrayGINRows(t, domainRows, p), []int64{tc.id}) {
			t.Fatal("typed domain probe", tc, p, check, err)
		}
	}
	domainOperand := intarrayGINPrepared(t, e, session, "'{2}'::ia_domain")
	if p, check, err := index.GinIntarrayCandidates(ctx, domain.Gin, 0, 7, domainOperand, domainInput); err == nil || p != nil || check {
		t.Fatal("domain datum substituted for exact base-array RHS", p, check, err)
	}
}
