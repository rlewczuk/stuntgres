package plan

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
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

func boundTestColumn(d *sqltype.Descriptor, attnum int32) ColumnExpr {
	return ColumnExpr{
		Info:   expr.Info{Usage: d.Usage()},
		Origin: ids.ObjectRef{Address: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 1, SubID: attnum}},
	}
}

func wantBoundTree(u sqltype.Usage, body string, children ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "{type %d typmod %d collation %d derivation %d node %s", u.Type.ID(), u.Typmod, u.Collation.ID, u.Collation.Derivation, body)
	for _, child := range children {
		b.WriteByte(' ')
		b.WriteString(child)
	}
	b.WriteByte('}')
	return b.String()
}

func TestInstalledBoundTree(t *testing.T) {
	textType := testBuiltinType(t, sqltype.Text)
	int4Type := testBuiltinType(t, sqltype.Int4)
	int8Type := testBuiltinType(t, sqltype.Int8)
	float8Type := testBuiltinType(t, sqltype.Float8)
	boolType := testBuiltinType(t, sqltype.Bool)
	uuidType := testBuiltinType(t, sqltype.UUID)
	pointType := testBuiltinType(t, sqltype.Point)
	oidType := testBuiltinType(t, sqltype.Oid)
	regdictType := testBuiltinType(t, sqltype.Regdictionary)
	timestamptzType := testBuiltinType(t, sqltype.Timestamptz)

	colText1 := boundTestColumn(textType, 1)
	colText2 := boundTestColumn(textType, 2)
	colInt1 := boundTestColumn(int4Type, 1)
	colInt2 := boundTestColumn(int4Type, 2)
	colFloat1 := boundTestColumn(float8Type, 1)
	colFloat2 := boundTestColumn(float8Type, 2)
	colBool1 := boundTestColumn(boolType, 1)
	colUUID1 := boundTestColumn(uuidType, 1)
	colPoint1 := boundTestColumn(pointType, 1)
	colPoint2 := boundTestColumn(pointType, 2)
	colOid1 := boundTestColumn(oidType, 1)
	colOid2 := boundTestColumn(oidType, 2)
	colInt8_3 := boundTestColumn(int8Type, 3)
	colBool4 := boundTestColumn(boolType, 4)
	colDict1 := boundTestColumn(regdictType, 1)

	wantText1 := wantBoundTree(textType.Usage(), "Var attnum 1")
	wantText2 := wantBoundTree(textType.Usage(), "Var attnum 2")
	wantInt1 := wantBoundTree(int4Type.Usage(), "Var attnum 1")
	wantInt2 := wantBoundTree(int4Type.Usage(), "Var attnum 2")
	wantFloat1 := wantBoundTree(float8Type.Usage(), "Var attnum 1")
	wantFloat2 := wantBoundTree(float8Type.Usage(), "Var attnum 2")
	wantBool1 := wantBoundTree(boolType.Usage(), "Var attnum 1")
	wantUUID1 := wantBoundTree(uuidType.Usage(), "Var attnum 1")
	wantPoint1 := wantBoundTree(pointType.Usage(), "Var attnum 1")
	wantPoint2 := wantBoundTree(pointType.Usage(), "Var attnum 2")
	wantOid1 := wantBoundTree(oidType.Usage(), "Var attnum 1")
	wantOid2 := wantBoundTree(oidType.Usage(), "Var attnum 2")
	wantInt8_3 := wantBoundTree(int8Type.Usage(), "Var attnum 3")
	wantBool4 := wantBoundTree(boolType.Usage(), "Var attnum 4")
	wantDict1 := wantBoundTree(regdictType.Usage(), "Var attnum 1")

	ref := ids.ObjectRef{Epoch: 3, Address: ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 42}}
	sigProc := &catalog.Procedure{
		ObjectAddress:  ref.Address,
		ObjectRevision: 1,
		Signature:      "25,25",
	}
	capture := RoutineCapture{Procedure: sigProc, Ref: ref}

	earthRef := ids.ObjectRef{Epoch: 3, Address: ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 101}}
	earthProc := &catalog.Procedure{
		ObjectAddress:  earthRef.Address,
		ObjectRevision: 1,
		Signature:      "701",
		Result:         ids.OID(sqltype.Float8),
	}
	earthCall, err := functions.NewEarthCoordinate(
		expr.Info{Usage: float8Type.Usage(), RoutineReference: earthProc},
		sqltype.EarthSecToGC,
		nil,
		[]expr.Expr{colFloat1},
	)
	if err != nil {
		t.Fatal(err)
	}
	earthExpr := InstalledEarthExpr{
		EarthCoordinate: earthCall,
		RoutineCapture:  RoutineCapture{Procedure: earthProc, Ref: earthRef},
	}

	soundexCall, err := functions.NewSoundex(
		expr.Info{Usage: int4Type.Usage(), RoutineReference: sigProc},
		"difference",
		[]expr.Expr{colText1, colText2},
	)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		node expr.Expr
		want string
	}{
		{
			name: "InstalledEarth",
			node: earthExpr,
			want: wantBoundTree(float8Type.Usage(), "InstalledEarth 101 701", wantFloat1),
		},
		{
			name: "InstalledCube",
			node: InstalledCubeExpr{
				Cube:           functions.Cube{Info: expr.Info{Usage: int4Type.Usage()}, Args: []expr.Expr{colFloat1}},
				RoutineCapture: capture,
			},
			want: wantBoundTree(int4Type.Usage(), "InstalledCube 42 25,25", wantFloat1),
		},
		{
			name: "InstalledSoundex",
			node: InstalledSoundexExpr{Soundex: soundexCall, RoutineCapture: capture},
			want: wantBoundTree(int4Type.Usage(), "InstalledSoundex 42 25,25", wantText1, wantText2),
		},
		{
			name: "InstalledMetaphone",
			node: InstalledMetaphoneExpr{
				Metaphone:      functions.Metaphone{Info: expr.Info{Usage: textType.Usage()}, Function: "metaphone", Args: []expr.Expr{colText1, colInt2}},
				RoutineCapture: capture,
			},
			want: wantBoundTree(textType.Usage(), "InstalledMetaphone 42 25,25", wantText1, wantInt2),
		},
		{
			name: "InstalledLevenshtein",
			node: InstalledLevenshteinExpr{
				Levenshtein:    functions.Levenshtein{Info: expr.Info{Usage: int4Type.Usage()}, Function: "levenshtein", Args: []expr.Expr{colText1, colText2}},
				RoutineCapture: capture,
			},
			want: wantBoundTree(int4Type.Usage(), "InstalledLevenshtein 42 25,25", wantText1, wantText2),
		},
		{
			name: "InstalledXML2PrecedenceOverRenderable",
			node: InstalledXML2Expr{
				// Unregistered name would fail functions.XML2.Validate() if expr.Renderable ran.
				XML2:           functions.XML2{Info: expr.Info{Usage: textType.Usage()}, Name: "custom_xml2", Args: []expr.Expr{colText1, colText2}},
				RoutineCapture: capture,
			},
			want: wantBoundTree(textType.Usage(), "InstalledXML2 42 custom_xml2", wantText1, wantText2),
		},
		{
			name: "InstalledSSLInfoPrecedenceOverRenderable",
			node: InstalledSSLInfoExpr{
				SSLInfo:        functions.SSLInfo{Info: expr.Info{Usage: textType.Usage()}, Name: "ssl_client_dn_field", Arg: colText1},
				RoutineCapture: capture,
			},
			want: wantBoundTree(textType.Usage(), "InstalledSSLInfo 42 ssl_client_dn_field", wantText1),
		},
		{
			name: "InstalledUUIDOsspPrecedenceOverRenderable",
			node: InstalledUUIDOsspExpr{
				UUIDGeneration: functions.UUIDGeneration{Info: expr.Info{Usage: uuidType.Usage()}, Name: "uuid_generate_v5", Args: []expr.Expr{colUUID1, colText2}},
				RoutineCapture: capture,
			},
			want: wantBoundTree(uuidType.Usage(), "InstalledUUIDOssp 42", wantUUID1, wantText2),
		},
		{
			name: "InstalledCrypto",
			node: InstalledCryptoExpr{
				Pgcrypto:       functions.Pgcrypto{Info: expr.Info{Usage: textType.Usage()}, Args: []expr.Expr{colText1}},
				RoutineCapture: capture,
			},
			want: wantBoundTree(textType.Usage(), "InstalledCrypto 42 25,25", wantText1),
		},
		{
			name: "InstalledEarthPointPrecedenceOverRenderable",
			node: InstalledEarthPointExpr{
				EarthPoint:     functions.EarthPoint{Info: expr.Info{Usage: float8Type.Usage()}, Args: [2]expr.Expr{colPoint1, colPoint2}},
				RoutineCapture: capture,
			},
			want: wantBoundTree(float8Type.Usage(), "InstalledEarthPoint 42 25,25", wantPoint1, wantPoint2),
		},
		{
			name: "InstalledBtreeGiST",
			node: InstalledBtreeGiSTExpr{
				Info: expr.Info{Usage: int4Type.Usage()},
				Ref:  ref,
				Args: [2]expr.Expr{colInt1, colInt2},
			},
			want: wantBoundTree(int4Type.Usage(), "InstalledBtreeGiST 42", wantInt1, wantInt2),
		},
		{
			name: "InstalledCubeSpatialPrecedenceOverRenderable",
			node: InstalledCubeSpatialExpr{
				CubeSpatial:    functions.CubeSpatial{Info: expr.Info{Usage: float8Type.Usage()}, Args: [2]expr.Expr{colFloat1, colFloat2}},
				RoutineCapture: capture,
			},
			want: wantBoundTree(float8Type.Usage(), "InstalledCubeSpatial 42 25,25", wantFloat1, wantFloat2),
		},
		{
			name: "InstalledSegIntervalPrecedenceOverRenderable",
			node: InstalledSegIntervalExpr{
				SegInterval:    functions.SegInterval{Info: expr.Info{Usage: boolType.Usage()}, Args: [2]expr.Expr{colFloat1, colFloat2}},
				RoutineCapture: capture,
			},
			want: wantBoundTree(boolType.Usage(), "InstalledSegInterval 42 25,25", wantFloat1, wantFloat2),
		},
		{
			name: "RangeConstructor",
			node: RangeConstructorExpr{
				Info:      expr.Info{Usage: int4Type.Usage()},
				Procedure: sigProc,
				Ref:       ref,
				Args:      []expr.Expr{colInt1, colInt2},
			},
			want: wantBoundTree(int4Type.Usage(), "RangeConstructor 42 25,25", wantInt1, wantInt2),
		},
		{
			name: "SQLRoutine",
			node: SQLRoutineExpr{
				Info:      expr.Info{Usage: int4Type.Usage()},
				Procedure: sigProc,
				Ref:       ref,
				Args:      []expr.Expr{colInt1},
			},
			want: wantBoundTree(int4Type.Usage(), "SQLRoutine 42 25,25", wantInt1),
		},
		{
			name: "InstalledTextTwoArg",
			node: InstalledTextExpr{
				InstalledText: functions.InstalledText{
					Info:       expr.Info{Usage: textType.Usage(), RoutineReference: sigProc},
					Dictionary: colDict1,
					Arg:        colText2,
					Function:   "unaccent",
				},
				RoutineCapture: capture,
				textType:       textType,
				dictionaryType: regdictType,
				resultType:     textType,
			},
			want: wantBoundTree(textType.Usage(), "InstalledFunction 42", wantDict1, wantText2),
		},
		{
			name: "InstalledTextOneArg",
			node: InstalledTextExpr{
				InstalledText: functions.InstalledText{
					Info:     expr.Info{Usage: textType.Usage(), RoutineReference: sigProc},
					Arg:      colText1,
					Function: "unaccent",
				},
				RoutineCapture: capture,
				textType:       textType,
				resultType:     textType,
			},
			want: wantBoundTree(textType.Usage(), "InstalledFunction 42", wantText1),
		},
		{
			name: "InstalledPgStatStatements",
			node: InstalledPgStatStatementsExpr{
				PgStatStatements: functions.PgStatStatements{Info: expr.Info{Usage: boolType.Usage()}, ShowText: colBool1},
				RoutineCapture:   capture,
			},
			want: wantBoundTree(boolType.Usage(), "InstalledPgStatStatements 42", wantBool1),
		},
		{
			name: "InstalledPgStatStatementsReset",
			node: InstalledPgStatStatementsResetExpr{
				PgStatStatementsReset: functions.PgStatStatementsReset{
					Info: expr.Info{Usage: timestamptzType.Usage()},
					Args: [4]expr.Expr{colOid1, colOid2, colInt8_3, colBool4},
				},
				RoutineCapture: capture,
			},
			want: wantBoundTree(timestamptzType.Usage(), "InstalledPgStatStatementsReset 42", wantOid1, wantOid2, wantInt8_3, wantBool4),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := BoundTree{Expression: tc.node}.StructuralOutput(context.Background())
			if err != nil {
				t.Fatalf("StructuralOutput error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("StructuralOutput =\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

func TestInstalledBoundTreeValidationErrors(t *testing.T) {
	int4Type := testBuiltinType(t, sqltype.Int4)
	float8Type := testBuiltinType(t, sqltype.Float8)
	colInt1 := boundTestColumn(int4Type, 1)
	colFloat1 := boundTestColumn(float8Type, 1)
	ref := ids.ObjectRef{Epoch: 3, Address: ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 42}}

	validEarthCall, err := functions.NewEarthCoordinate(
		expr.Info{Usage: float8Type.Usage()},
		sqltype.EarthSecToGC,
		nil,
		[]expr.Expr{colFloat1},
	)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		node    expr.Expr
		wantErr string
	}{
		{
			name: "InstalledEarthInvalidCoordinate",
			node: InstalledEarthExpr{
				EarthCoordinate: functions.EarthCoordinate{Info: expr.Info{Usage: float8Type.Usage()}},
				RoutineCapture:  RoutineCapture{Ref: ref},
			},
			wantErr: "invalid earth coordinate expression",
		},
		{
			name: "InstalledEarthInvalidIdentity",
			node: InstalledEarthExpr{
				EarthCoordinate: validEarthCall,
				RoutineCapture:  RoutineCapture{Ref: ref},
			},
			wantErr: "invalid captured earth coordinate identity",
		},
		{
			name: "InstalledCubeNilProcedure",
			node: InstalledCubeExpr{
				Cube:           functions.Cube{Info: expr.Info{Usage: int4Type.Usage()}},
				RoutineCapture: RoutineCapture{Ref: ref},
			},
			wantErr: "stuntgres: missing cube procedure",
		},
		{
			name: "ExtensionPathsInvalidState",
			node: ExtensionPathsExpr{
				Info: expr.Info{Usage: int4Type.Usage()},
				Arg:  colInt1,
			},
			wantErr: "stuntgres: invalid extension path signature",
		},
		{
			name: "UnsupportedInstalledWrapper",
			node: InstalledPgFreespaceExpr{
				PgFreespace:    functions.PgFreespace{Info: expr.Info{Usage: int4Type.Usage()}, Args: []expr.Expr{colInt1}},
				RoutineCapture: RoutineCapture{Ref: ref},
			},
			wantErr: "stuntgres: unsupported structural node plan.InstalledPgFreespaceExpr",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := BoundTree{Expression: tc.node}.StructuralOutput(context.Background())
			if err == nil {
				t.Fatalf("StructuralOutput succeeded, want error %q", tc.wantErr)
			}
			if err.Error() != tc.wantErr {
				t.Fatalf("StructuralOutput error = %q, want %q", err.Error(), tc.wantErr)
			}
		})
	}
}
