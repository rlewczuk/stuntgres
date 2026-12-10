package plan

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

func testBuiltinType(t *testing.T, id sqltype.ID) *sqltype.Descriptor {
	t.Helper()
	for _, d := range sqltype.Builtins() {
		if d.ID() == id {
			return d
		}
	}
	t.Fatalf("missing builtin type %d", id)
	return nil
}

func typedParam(d *sqltype.Descriptor, number int) expr.Expr {
	return ParameterExpr{Info: expr.Info{Usage: d.Usage()}, Number: number}
}

func paramNumber(node expr.Expr) int {
	if node == nil {
		return -1
	}
	return node.(ParameterExpr).Number
}

func paramNumbers(nodes []expr.Expr) []int {
	if nodes == nil {
		return nil
	}
	out := make([]int, len(nodes))
	for i, node := range nodes {
		out[i] = paramNumber(node)
	}
	return out
}

func newInstalledTestNodes(t *testing.T) (
	proc *catalog.Procedure,
	ref ids.ObjectRef,
	soundex InstalledSoundexExpr,
	dblinkInsert InstalledDblinkBuildSQLInsertExpr,
	pgrowlocks InstalledPgrowlocksExpr,
	buffercache InstalledPgBuffercacheExpr,
	buffercacheAgg InstalledPgBuffercacheAggregateExpr,
	verifyHeapam InstalledVerifyHeapamExpr,
	textTwoArg InstalledTextExpr,
	textOneArg InstalledTextExpr,
) {
	t.Helper()
	textType := testBuiltinType(t, sqltype.Text)
	int4Type := testBuiltinType(t, sqltype.Int4)
	int2VecType := testBuiltinType(t, sqltype.Int2Vector)
	textArrType := testBuiltinType(t, sqltype.ID(1009))
	regdictType := testBuiltinType(t, sqltype.Regdictionary)
	regclassType := testBuiltinType(t, sqltype.Regclass)

	proc = &catalog.Procedure{}
	ref = ids.ObjectRef{Epoch: 3, Address: ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 42}}
	capture := RoutineCapture{Procedure: proc, Ref: ref}

	soundexCall, err := functions.NewSoundex(
		expr.Info{Usage: int4Type.Usage(), RoutineReference: proc},
		"difference",
		[]expr.Expr{typedParam(textType, 1), typedParam(textType, 2)},
	)
	if err != nil {
		t.Fatal(err)
	}
	soundex = InstalledSoundexExpr{Soundex: soundexCall, RoutineCapture: capture}

	dblinkInsert = InstalledDblinkBuildSQLInsertExpr{
		DblinkBuildSQLInsert: functions.DblinkBuildSQLInsert{
			Info: expr.Info{Usage: textType.Usage(), RoutineReference: proc},
			Args: [5]expr.Expr{
				typedParam(textType, 1),
				typedParam(int2VecType, 2),
				typedParam(int4Type, 3),
				typedParam(textArrType, 4),
				typedParam(textArrType, 5),
			},
		},
		RoutineCapture: capture,
	}

	pgrowlocks = InstalledPgrowlocksExpr{
		Pgrowlocks: functions.Pgrowlocks{
			Info: expr.Info{Usage: textType.Usage(), RoutineReference: proc},
			Arg:  typedParam(textType, 1),
		},
		RoutineCapture: capture,
	}

	buffercache = InstalledPgBuffercacheExpr{
		PgBuffercache: functions.PgBuffercache{
			Info: expr.Info{RoutineReference: proc},
			Kind: functions.PgBuffercachePages,
		},
		RoutineCapture: capture,
	}

	buffercacheAgg = InstalledPgBuffercacheAggregateExpr{
		PgBuffercacheAggregate: functions.PgBuffercacheAggregate{
			Info: expr.Info{RoutineReference: proc},
			Kind: functions.BuffercacheSummary,
		},
		RoutineCapture: capture,
	}

	verifyHeapam = InstalledVerifyHeapamExpr{
		VerifyHeapam: functions.VerifyHeapam{
			Info: expr.Info{RoutineReference: proc},
			Args: [6]expr.Expr{typedParam(regclassType, 1), nil, nil, nil, nil, nil},
		},
		RoutineCapture: capture,
	}

	textTwoArg = InstalledTextExpr{
		InstalledText: functions.InstalledText{
			Info:       expr.Info{Usage: textType.Usage(), RoutineReference: proc},
			Dictionary: typedParam(regdictType, 1),
			Arg:        typedParam(textType, 2),
			Function:   "unaccent",
		},
		RoutineCapture: capture,
		textType:       textType,
		dictionaryType: regdictType,
		resultType:     textType,
	}

	textOneArg = InstalledTextExpr{
		InstalledText: functions.InstalledText{
			Info:     expr.Info{Usage: textType.Usage(), RoutineReference: proc},
			Arg:      typedParam(textType, 1),
			Function: "unaccent",
		},
		RoutineCapture: capture,
		textType:       textType,
		resultType:     textType,
	}
	return
}

func TestInstalledCapture(t *testing.T) {
	proc, ref, soundex, dblinkInsert, pgrowlocks, buffercache, buffercacheAgg, verifyHeapam, textTwoArg, textOneArg := newInstalledTestNodes(t)
	want := RoutineCapture{Procedure: proc, Ref: ref}

	crypto := InstalledCryptoExpr{
		RoutineCapture: want,
	}

	for name, node := range map[string]expr.Expr{
		"Crypto":               crypto,
		"Soundex":              soundex,
		"DblinkBuildSQLInsert": dblinkInsert,
		"Pgrowlocks":           pgrowlocks,
		"PgBuffercache":        buffercache,
		"PgBuffercacheAgg":     buffercacheAgg,
		"VerifyHeapam":         verifyHeapam,
		"InstalledTextTwoArg":  textTwoArg,
		"InstalledTextOneArg":  textOneArg,
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := InstalledCapture(node)
			if !ok || got != want {
				t.Fatalf("InstalledCapture = (%+v, %v), want (%+v, true)", got, ok, want)
			}
			if allocs := testing.AllocsPerRun(20, func() { _, _ = InstalledCapture(node) }); allocs != 0 {
				t.Fatalf("InstalledCapture allocated %v times", allocs)
			}
		})
	}

	for name, node := range map[string]expr.Expr{
		"BtreeGiST": InstalledBtreeGiSTExpr{Ref: ref, Args: [2]expr.Expr{lexicalLeaf(1), lexicalLeaf(2)}},
		"Parameter": ParameterExpr{Number: 1},
		"Nil":       nil,
	} {
		t.Run("NonInstalled/"+name, func(t *testing.T) {
			got, ok := InstalledCapture(node)
			if ok || got != (RoutineCapture{}) {
				t.Fatalf("InstalledCapture = (%+v, %v), want (zero, false)", got, ok)
			}
		})
	}
}

func TestInstalledChildren(t *testing.T) {
	_, ref, soundex, dblinkInsert, pgrowlocks, buffercache, buffercacheAgg, verifyHeapam, textTwoArg, textOneArg := newInstalledTestNodes(t)

	for name, tc := range map[string]struct {
		node expr.Expr
		want []int
	}{
		"Soundex":              {soundex, []int{1, 2}},
		"DblinkBuildSQLInsert": {dblinkInsert, []int{1, 2, 3, 4, 5}},
		"Pgrowlocks":           {pgrowlocks, []int{1}},
		"PgBuffercache":        {buffercache, nil},
		"PgBuffercacheAgg":     {buffercacheAgg, nil},
		"VerifyHeapam":         {verifyHeapam, []int{1, -1, -1, -1, -1, -1}},
		"InstalledTextTwoArg":  {textTwoArg, []int{1, 2}},
		"InstalledTextOneArg":  {textOneArg, []int{1}},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := InstalledChildren(tc.node)
			if !ok {
				t.Fatalf("InstalledChildren ok = false, want true")
			}
			if tc.want == nil {
				if got != nil {
					t.Fatalf("InstalledChildren = %v, want nil", got)
				}
				return
			}
			if !slices.Equal(paramNumbers(got), tc.want) {
				t.Fatalf("InstalledChildren = %v, want %v", paramNumbers(got), tc.want)
			}
		})
	}

	for name, node := range map[string]expr.Expr{
		"BtreeGiST": InstalledBtreeGiSTExpr{Ref: ref, Args: [2]expr.Expr{lexicalLeaf(1), lexicalLeaf(2)}},
		"Parameter": ParameterExpr{Number: 1},
		"Nil":       nil,
	} {
		t.Run("NonInstalled/"+name, func(t *testing.T) {
			got, ok := InstalledChildren(node)
			if ok || got != nil {
				t.Fatalf("InstalledChildren = (%v, %v), want (nil, false)", got, ok)
			}
		})
	}
}

func TestInstalledMapIdentity(t *testing.T) {
	_, _, soundex, dblinkInsert, pgrowlocks, buffercache, buffercacheAgg, verifyHeapam, textTwoArg, textOneArg := newInstalledTestNodes(t)

	for name, tc := range map[string]struct {
		node      expr.Expr
		zeroAlloc bool
	}{
		"Soundex":              {soundex, true},
		"DblinkBuildSQLInsert": {dblinkInsert, false},
		"Pgrowlocks":           {pgrowlocks, false},
		"PgBuffercache":        {buffercache, true},
		"PgBuffercacheAgg":     {buffercacheAgg, true},
		"VerifyHeapam":         {verifyHeapam, false},
		"InstalledTextTwoArg":  {textTwoArg, true},
		"InstalledTextOneArg":  {textOneArg, true},
	} {
		t.Run(name, func(t *testing.T) {
			wantChildren, _ := InstalledChildren(tc.node)
			var seen []int
			got, changed, err := MapInstalledChildren(tc.node, nil, func(child expr.Expr) (expr.Expr, bool, error) {
				seen = append(seen, paramNumber(child))
				return child, false, nil
			})
			if err != nil || changed || !reflect.DeepEqual(got, tc.node) {
				t.Fatalf("identity: changed=%v err=%v", changed, err)
			}
			if !slices.Equal(seen, paramNumbers(wantChildren)) {
				t.Fatalf("visited %v, want %v", seen, paramNumbers(wantChildren))
			}
			if tc.zeroAlloc {
				if allocs := testing.AllocsPerRun(20, func() { _, _, _ = MapInstalledChildren(tc.node, nil, identityChild) }); allocs != 0 {
					t.Fatalf("identity allocates %v times", allocs)
				}
			}
		})
	}
}

func TestInstalledMapReplaceCopyOnWrite(t *testing.T) {
	proc, ref, soundex, dblinkInsert, pgrowlocks, _, _, _, textTwoArg, textOneArg := newInstalledTestNodes(t)
	wantCapture := RoutineCapture{Procedure: proc, Ref: ref}

	bump := func(child expr.Expr) (expr.Expr, bool, error) {
		p := child.(ParameterExpr)
		p.Number += 100
		return p, true, nil
	}

	for name, tc := range map[string]struct {
		node expr.Expr
		orig []int
		want []int
	}{
		"Soundex":              {soundex, []int{1, 2}, []int{101, 102}},
		"DblinkBuildSQLInsert": {dblinkInsert, []int{1, 2, 3, 4, 5}, []int{101, 102, 103, 104, 105}},
		"Pgrowlocks":           {pgrowlocks, []int{1}, []int{101}},
		"InstalledTextTwoArg":  {textTwoArg, []int{1, 2}, []int{101, 102}},
		"InstalledTextOneArg":  {textOneArg, []int{1}, []int{101}},
	} {
		t.Run(name, func(t *testing.T) {
			got, changed, err := MapInstalledChildren(tc.node, nil, bump)
			if err != nil || !changed {
				t.Fatalf("replace: changed=%v err=%v", changed, err)
			}
			gotCapture, ok := InstalledCapture(got)
			if !ok || gotCapture != wantCapture {
				t.Fatalf("capture = (%+v, %v), want (%+v, true)", gotCapture, ok, wantCapture)
			}
			gotChildren, _ := InstalledChildren(got)
			origChildren, _ := InstalledChildren(tc.node)
			if !slices.Equal(paramNumbers(gotChildren), tc.want) {
				t.Fatalf("mapped children = %v, want %v", paramNumbers(gotChildren), tc.want)
			}
			if !slices.Equal(paramNumbers(origChildren), tc.orig) {
				t.Fatalf("original children mutated: got %v, want %v", paramNumbers(origChildren), tc.orig)
			}
			if textNode, ok := got.(InstalledTextExpr); ok && !textNode.ValidTypes() {
				t.Fatalf("InstalledTextExpr lost cached type descriptors")
			}
		})
	}
}

func TestInstalledMapInfoCallback(t *testing.T) {
	_, _, soundex, dblinkInsert, pgrowlocks, buffercache, _, _, textTwoArg, textOneArg := newInstalledTestNodes(t)
	markStage := func(info expr.Info) expr.Info {
		info.Property.StageDependent = true
		return info
	}

	for name, node := range map[string]expr.Expr{
		"Soundex":              soundex,
		"DblinkBuildSQLInsert": dblinkInsert,
		"Pgrowlocks":           pgrowlocks,
		"PgBuffercache":        buffercache,
		"InstalledTextTwoArg":  textTwoArg,
		"InstalledTextOneArg":  textOneArg,
	} {
		t.Run(name, func(t *testing.T) {
			got, changed, err := MapInstalledChildren(node, markStage, identityChild)
			if err != nil || !changed {
				t.Fatalf("info edit: changed=%v err=%v", changed, err)
			}
			if !expr.InfoOf(got).Property.StageDependent {
				t.Fatalf("updated info not applied")
			}
			if expr.InfoOf(node).Property.StageDependent {
				t.Fatalf("original node info mutated")
			}
			if origSlice, ok := node.(InstalledSoundexExpr); ok {
				gotSlice := got.(InstalledSoundexExpr)
				if &gotSlice.Args[0] == &origSlice.Args[0] {
					t.Fatalf("info-only rebuild aliased original Args slice")
				}
			}
		})
	}
}

func TestInstalledMapFirstErrorStop(t *testing.T) {
	_, _, soundex, _, _, _, _, _, textTwoArg, _ := newInstalledTestNodes(t)
	failure := errors.New("stop")

	for name, node := range map[string]expr.Expr{
		"Soundex":             soundex,
		"InstalledTextTwoArg": textTwoArg,
	} {
		t.Run(name, func(t *testing.T) {
			children, _ := InstalledChildren(node)
			orig := paramNumbers(children)
			for k := range children {
				calls := 0
				got, changed, err := MapInstalledChildren(node, nil, func(child expr.Expr) (expr.Expr, bool, error) {
					calls++
					if calls == k+1 {
						return nil, false, failure
					}
					p := child.(ParameterExpr)
					p.Number += 100
					return p, true, nil
				})
				if err != failure || changed || calls != k+1 || !reflect.DeepEqual(got, node) {
					t.Fatalf("error at %d: calls=%d changed=%v err=%v", k, calls, changed, err)
				}
				after, _ := InstalledChildren(node)
				if !slices.Equal(paramNumbers(after), orig) {
					t.Fatalf("error at %d mutated original children: %v", k, paramNumbers(after))
				}
			}
		})
	}
}

func TestInstalledMapRebuildErrorPropagation(t *testing.T) {
	_, _, _, _, _, buffercache, _, _, _, _ := newInstalledTestNodes(t)

	got, changed, err := MapInstalledChildren(buffercache, func(info expr.Info) expr.Info {
		info.RoutineReference = nil
		return info
	}, identityChild)
	if err == nil || changed || !reflect.DeepEqual(got, buffercache) {
		t.Fatalf("rebuild error: got changed=%v err=%v, want changed=false and non-nil error", changed, err)
	}
}

func TestInstalledMapNonInstalledNodes(t *testing.T) {
	_, ref, _, _, _, _, _, _, _, _ := newInstalledTestNodes(t)

	for name, node := range map[string]expr.Expr{
		"BtreeGiST": InstalledBtreeGiSTExpr{Ref: ref, Args: [2]expr.Expr{lexicalLeaf(1), lexicalLeaf(2)}},
		"Parameter": ParameterExpr{Number: 1},
		"Nil":       nil,
	} {
		t.Run(name, func(t *testing.T) {
			got, changed, err := MapInstalledChildren(node, func(info expr.Info) expr.Info {
				t.Fatalf("info callback called for non-installed node")
				return info
			}, func(expr.Expr) (expr.Expr, bool, error) {
				t.Fatalf("child callback called for non-installed node")
				return nil, false, nil
			})
			if err != nil || changed || !reflect.DeepEqual(got, node) {
				t.Fatalf("non-installed: changed=%v err=%v", changed, err)
			}
		})
	}
}
