package sqltype

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"

	"stuntgres/internal/sqlstate"
)

var catalogVectorCompanionCases = []struct {
	id, vector, number          ID
	name, declaration, database string
}{
	{1006, Int2Vector, Int2, "_int2vector", "INT2VECTOR[]", "_INT2VECTOR"},
	{1013, OidVector, Oid, "_oidvector", "OIDVECTOR[]", "_OIDVECTOR"},
}

func TestCatalogVectorCompanionAuthority(t *testing.T) {
	types, fresh := testTypes(), testTypes()
	for _, tc := range catalogVectorCompanionCases {
		t.Run(tc.name, func(t *testing.T) {
			d, vector, number := types[tc.id], types[tc.vector], types[tc.number]
			if d.ID() != tc.id || d.Name() != tc.name || d.SQLName() != tc.declaration || d.DatabaseName() != tc.database || !d.IsBuiltin() || !d.IsArray() || d.IsCatalogVector() || d.IsDomain() || d.Element() != vector || vector.Element() != number || vector.AssociatedArray() != tc.id || !vector.IsCatalogVector() {
				t.Fatal("companion authority chain", tc, d)
			}
			if fresh[tc.id] == d || fresh[tc.vector] == vector || fresh[tc.number] == number || fresh[tc.id].Element() != fresh[tc.vector] || fresh[tc.vector].Element() != fresh[tc.number] {
				t.Fatal("foreign or shared generation")
			}
			facts, ok := d.PGTypeMetadata()
			want := PGTypeMetadata{PostgreSQLAttributeFacts: PostgreSQLAttributeFacts{-1, false, "i", "x"}, Kind: "b", Category: "A", Element: tc.vector, Subscript: 6179, Input: 750, Output: 751, Receive: 2400, Send: 2401, Analyze: 3816, Modifier: -1}
			if !ok || facts != want {
				t.Fatal("ordinary array metadata", facts, want)
			}
			constructed, err := Array(tc.id, tc.name, vector)
			if err != nil || constructed.Element() != vector || constructed.SQLName() != tc.declaration || constructed.DatabaseName() != tc.database {
				t.Fatal("checked descriptor", constructed, err)
			}
			same, err := d.RebindCatalogVectorArray(vector)
			if err != nil || same != d {
				t.Fatal("unchanged companion rebind allocated or lost authority", err)
			}
			rebound, err := d.RebindCatalogVectorArray(fresh[tc.vector])
			if err != nil || rebound == d || rebound.Element() != fresh[tc.vector] || rebound.NamespaceName() != "pg_catalog" || !rebound.IsBuiltin() || rebound.Name() != d.Name() || rebound.SQLName() != d.SQLName() || rebound.DatabaseName() != d.DatabaseName() {
				t.Fatal("companion rebind lost builtin metadata/generation", err)
			}
			if metadata, ok := rebound.PGTypeMetadata(); !ok || metadata != want {
				t.Fatal("companion rebind changed catalog facts", metadata)
			}
			otherVector := types[Int2Vector]
			if tc.vector == Int2Vector {
				otherVector = types[OidVector]
			}
			for _, invalid := range []*Descriptor{nil, types[Int4], otherVector} {
				if _, err := d.RebindCatalogVectorArray(invalid); err == nil {
					t.Fatal("foreign companion element admitted")
				}
			}
			for _, invalid := range []*Descriptor{nil, constructed, types[1007], LookupArray(tc.id, tc.name, vector)} {
				if _, err := invalid.RebindCatalogVectorArray(fresh[tc.vector]); err == nil {
					t.Fatal("non-genuine companion rebind admitted")
				}
			}
			leaf := vectorUnitInput(t, vector, "7 8")
			for _, outer := range []*Descriptor{d, constructed} {
				value, err := ArrayValue(outer, []ArrayDimension{{Lower: 1, Length: 1}}, []Value{leaf})
				if err != nil || value.Type() != outer || value.ArrayElement(0) != leaf || !value.ValidResult(outer.Usage()) {
					t.Fatal("checked descriptor consumer", value, err)
				}
				if text, err := outer.Output(t.Context(), value); err != nil || text != `{"7 8"}` {
					t.Fatal("descriptor codec consumer", text, err)
				}
			}
		})
	}
	// Keep the entire existing lookup-only boundary inventory independently
	// executable here; catalog names and metadata never grant value authority.
	forbidden := "_cstring _pg_lsn _macaddr8 _tsquery _pg_snapshot _txid_snapshot _cid _regoper _regoperator datemultirange tsmultirange tstzmultirange"
	for _, name := range strings.Fields(forbidden) {
		var d *Descriptor
		for _, candidate := range types {
			if candidate.Name() == name {
				d = candidate
				break
			}
		}
		if d == nil {
			t.Fatal("missing forbidden identity", name)
		}
		t.Run("guard/"+name, func(t *testing.T) {
			if d.Concrete() {
				t.Fatal("lookup-only guard widened")
			}
			if _, err := Array(900001, "_forbidden", d); err == nil {
				t.Fatal("lookup-only descriptor admitted as element")
			}
			if value, err := ArrayValue(d, nil, nil); err == nil || value.Type() != nil {
				t.Fatal("lookup-only empty value published", err)
			}
			if value, err := d.Input(t.Context(), "{}", -1); err == nil || value.Type() != nil {
				t.Fatal("lookup-only input published", err)
			}
			for _, mode := range []CoercionContext{Implicit, Assignment, Explicit} {
				if _, err := PlanCoercion(d.Usage(), d.Usage(), mode); err == nil {
					t.Fatal("lookup-only identity coercion admitted", mode)
				}
			}
			defer func() {
				if recover() == nil {
					t.Error("lookup-only NULL admitted")
				}
			}()
			Null(d)
		})
	}
}

func TestCatalogVectorCompanionValues(t *testing.T) {
	types := testTypes()
	for _, tc := range catalogVectorCompanionCases {
		t.Run(tc.name, func(t *testing.T) {
			d, vector := types[tc.id], types[tc.vector]
			for _, example := range []struct {
				text   string
				dims   []ArrayDimension
				leaves []string
				nulls  []bool
			}{
				{`{"7 8",9}`, []ArrayDimension{{1, 2}}, []string{"7 8", "9"}, []bool{false, false}},
				{`{"",NULL}`, []ArrayDimension{{1, 2}}, []string{"", ""}, []bool{false, true}},
				{`{}`, nil, nil, nil},
				{`[-2:-1]={"7 8",9}`, []ArrayDimension{{-2, 2}}, []string{"7 8", "9"}, []bool{false, false}},
				{`{{"7 8",9},{"",NULL}}`, []ArrayDimension{{1, 2}, {1, 2}}, []string{"7 8", "9", "", ""}, []bool{false, false, false, true}},
			} {
				value := vectorUnitInput(t, d, example.text)
				if value.IsNull() || value.ArrayRank() != len(example.dims) || !slices.Equal(value.ArrayDimensions(), example.dims) || value.ArrayLen() != len(example.leaves) {
					t.Fatal("outer shape", example.text, value.ArrayDimensions())
				}
				for i, text := range example.leaves {
					leaf := value.ArrayElement(i)
					if leaf.Type() != vector || leaf.IsNull() != example.nulls[i] {
						t.Fatal("vector identity/NULL", example.text, i)
					}
					if leaf.IsNull() {
						if leaf.arrayPayload() != nil {
							t.Fatal("NULL vector carries payload")
						}
						continue
					}
					wantLength := len(strings.Fields(text))
					if leaf.ArrayRank() != 1 || leaf.ArrayDimension(0) != (ArrayDimension{Lower: 0, Length: int32(wantLength)}) || leaf.ArrayLen() != wantLength {
						t.Fatal("scalar vector header", example.text, i)
					}
					if output, err := vector.Output(t.Context(), leaf); err != nil || output != text {
						t.Fatal("ordered vector content", output, err)
					}
					for j := range leaf.ArrayLen() {
						if leaf.ArrayElement(j).Type() != types[tc.number] || leaf.ArrayElement(j).IsNull() {
							t.Fatal("numeric generation", i, j)
						}
					}
				}
				output, err := d.Output(t.Context(), value)
				if err != nil || output != example.text {
					t.Fatal("canonical output", example.text, output, err)
				}
				literal, err := d.SQLLiteral(t.Context(), value)
				if err != nil || literal != "'"+example.text+"'" {
					t.Fatal("SQL literal", literal, err)
				}
				if !SameDatum(value, vectorUnitInput(t, d, output)) {
					t.Fatal("canonical input roundtrip")
				}
			}
			null := Null(d)
			empty := vectorUnitInput(t, d, "{}")
			emptyLeaf := vectorUnitInput(t, d, `{""}`)
			nullLeaf := vectorUnitInput(t, d, `{NULL}`)
			for _, pair := range [][2]Value{{null, empty}, {empty, emptyLeaf}, {emptyLeaf, nullLeaf}, {null, nullLeaf}} {
				if SameDatum(pair[0], pair[1]) {
					t.Fatal("NULL/empty framing conflated")
				}
			}
			if text, err := d.SQLLiteral(t.Context(), null); err != nil || text != "NULL" || null.arrayPayload() != nil {
				t.Fatal("whole NULL framing", text, err)
			}
			children := []Value{vectorUnitInput(t, vector, "7 8"), vectorUnitInput(t, vector, "9"), vectorUnitInput(t, vector, ""), Null(vector)}
			constructed, err := ConstructArray(t.Context(), d, children, false)
			if err != nil || constructed.ArrayRank() != 1 || constructed.ArrayDimension(0) != (ArrayDimension{1, 4}) || constructed.ArrayLen() != 4 {
				t.Fatal("vectors are scalar constructor leaves", constructed, err)
			}
			if text, err := d.Output(t.Context(), constructed); err != nil || text != `{"7 8",9,"",NULL}` {
				t.Fatal("constructor did not preserve leaf order/lengths", text, err)
			}
			// Generic binary framing can carry no demanded vector payload, but
			// a nonNULL leaf must still reach the existing explicit refusal.
			for _, value := range []Value{empty, nullLeaf} {
				encoded, err := d.AppendBinaryWithEnvironment(t.Context(), nil, value, OutputEnvironment{})
				if err != nil {
					t.Fatal("generic empty/NULL binary framing", err)
				}
				decoded, err := d.BinaryInputWithEnvironment(t.Context(), encoded, -1, InputEnvironment{})
				if err != nil || !SameDatum(value, decoded) {
					t.Fatal("generic binary frame roundtrip", err)
				}
			}
			_, err = d.AppendBinaryWithEnvironment(t.Context(), nil, emptyLeaf, OutputEnvironment{})
			assertCompanionBinaryRefusal(t, err, "output", vector.Name())
			encoded := make([]byte, 24)
			for i, word := range []uint32{1, 0, uint32(tc.vector), 1, 1, 0} {
				binary.BigEndian.PutUint32(encoded[4*i:], word)
			}
			_, err = d.BinaryInputWithEnvironment(t.Context(), encoded, -1, InputEnvironment{})
			assertCompanionBinaryRefusal(t, err, "input", vector.Name())
		})
	}
}

func assertCompanionBinaryRefusal(t *testing.T, err error, direction, name string) {
	t.Helper()
	var got *sqlstate.Error
	want := sqlstate.New("0A000", "binary "+direction+" is not supported for type "+name)
	var state interface{ SQLState() string }
	if !errors.As(err, &got) || !reflect.DeepEqual(got, want) || !errors.As(err, &state) || state.SQLState() != "0A000" {
		t.Fatalf("binary leaf refusal: got %#v want %#v", err, want)
	}
}

func companionMalformedLeaves(t *testing.T, vector, foreign *Descriptor) map[string]Value {
	t.Helper()
	valid := vectorUnitInput(t, vector, "7 8")
	leaves := map[string]Value{
		"missing":           {typ: vector},
		"foreign":           vectorUnitInput(t, foreign, "7 8"),
		"foreign-NULL":      Null(foreign),
		"NULL-with-payload": {typ: vector, null: true, payload: valid.arrayPayload()},
		"NULL-with-datum":   {typ: vector, null: true, integer: 7},
		"rank-zero":         {typ: vector, payload: &arrayPayload{elements: valid.arrayPayload().elements}},
		"rank-two":          {typ: vector, payload: &arrayPayload{dimensions: []ArrayDimension{{0, 1}, {0, 2}}, elements: valid.arrayPayload().elements}},
		"lower-one":         {typ: vector, payload: &arrayPayload{dimensions: []ArrayDimension{{1, 2}}, elements: valid.arrayPayload().elements}},
		"wrong-length":      {typ: vector, payload: &arrayPayload{dimensions: []ArrayDimension{{0, 1}}, elements: valid.arrayPayload().elements}},
		"negative-length":   {typ: vector, payload: &arrayPayload{dimensions: []ArrayDimension{{0, -1}}, elements: valid.arrayPayload().elements}},
		"NULL-number":       {typ: vector, payload: &arrayPayload{dimensions: []ArrayDimension{{0, 2}}, elements: []Value{valid.ArrayElement(0), Null(vector.Element())}}},
		"foreign-number":    {typ: vector, payload: &arrayPayload{dimensions: []ArrayDimension{{0, 2}}, elements: []Value{valid.ArrayElement(0), vectorUnitInput(t, foreign.Element(), "8")}}},
	}
	if vector.ID() == Int2Vector {
		for name, n := range map[string]int64{"smallint-high": 32768, "smallint-low": -32769} {
			leaves[name] = Value{typ: vector, payload: &arrayPayload{dimensions: []ArrayDimension{{0, 2}}, elements: []Value{valid.ArrayElement(0), {typ: vector.Element(), integer: n}}}}
		}
	}
	return leaves
}

func TestCatalogVectorCompanionValidation(t *testing.T) {
	types, foreign := testTypes(), testTypes()
	for _, tc := range catalogVectorCompanionCases {
		t.Run(tc.name, func(t *testing.T) {
			d, vector := types[tc.id], types[tc.vector]
			good := vectorUnitInput(t, vector, "7 8")
			for _, dims := range [][]ArrayDimension{
				nil, {{1, 0}}, {{1, -1}}, {{math.MaxInt32, 1}}, {{1, 2}},
				{{1, 1}, {1, 1}, {1, 1}, {1, 1}, {1, 1}, {1, 1}, {1, 1}},
				{{0, math.MaxInt32}, {1, 2}},
			} {
				for _, build := range []func(*Descriptor, []ArrayDimension, []Value) (Value, error){ArrayValue, OwnedArrayValue} {
					elements := []Value{good}
					before := slices.Clone(dims)
					value, err := build(d, dims, elements)
					if err == nil || value.Type() != nil || value.arrayPayload() != nil || elements[0] != good || !slices.Equal(dims, before) {
						t.Fatal("invalid outer shape published or mutated", dims, value, err)
					}
				}
			}
			for name, bad := range companionMalformedLeaves(t, vector, foreign[tc.vector]) {
				t.Run(name, func(t *testing.T) {
					for _, build := range []func(*Descriptor, []ArrayDimension, []Value) (Value, error){ArrayValue, OwnedArrayValue} {
						dims, elements := []ArrayDimension{{-2, 2}}, []Value{good, bad}
						value, err := build(d, dims, elements)
						if err == nil || value.Type() != nil || value.arrayPayload() != nil || elements[0] != good || elements[1] != bad || dims[0] != (ArrayDimension{-2, 2}) {
							t.Fatal("malformed late vector leaf published or changed inputs", value, err)
						}
					}
					children := []Value{good, bad}
					value, err := ConstructArray(t.Context(), d, children, false)
					if err == nil || value.Type() != nil || value.arrayPayload() != nil || children[0] != good || children[1] != bad {
						t.Fatal("constructor admitted malformed vector leaf", value, err)
					}
				})
			}
		})
	}
}

func TestCatalogVectorCompanionOwnership(t *testing.T) {
	types := testTypes()
	for _, tc := range catalogVectorCompanionCases {
		t.Run(tc.name, func(t *testing.T) {
			d, vector := types[tc.id], types[tc.vector]
			leaf, empty := vectorUnitInput(t, vector, "7 8"), vectorUnitInput(t, vector, "")
			dims, elements := []ArrayDimension{{-2, 2}}, []Value{leaf, empty}
			borrowed, err := ArrayValue(d, dims, elements)
			if err != nil || &borrowed.arrayPayload().dimensions[0] == &dims[0] || &borrowed.arrayPayload().elements[0] == &elements[0] || borrowed.ArrayElement(0).arrayPayload() != leaf.arrayPayload() || borrowed.ArrayElement(1).arrayPayload() != empty.arrayPayload() {
				t.Fatal("borrowed outer copy / nested sharing", err)
			}
			dims[0] = ArrayDimension{99, 2}
			elements[0] = Null(vector)
			exposed := borrowed.ArrayDimensions()
			exposed[0] = ArrayDimension{88, 2}
			if borrowed.ArrayDimension(0) != (ArrayDimension{-2, 2}) || borrowed.ArrayElement(0) != leaf {
				t.Fatal("borrowed/accessor aliases escaped")
			}
			ownedDims, ownedElements := []ArrayDimension{{3, 2}}, []Value{leaf, empty}
			dimensionBacking, elementBacking := &ownedDims[0], &ownedElements[0]
			owned, err := OwnedArrayValue(d, ownedDims, ownedElements)
			if err != nil || &owned.arrayPayload().dimensions[0] != dimensionBacking || &owned.arrayPayload().elements[0] != elementBacking || owned.ArrayElement(0).arrayPayload() != leaf.arrayPayload() || owned.ArrayElement(1).arrayPayload() != empty.arrayPayload() {
				t.Fatal("owned buffers not transferred once", err)
			}
			children := []Value{leaf, empty, Null(vector)}
			childBacking := &children[0]
			constructed, err := ConstructArray(t.Context(), d, children, false)
			if err != nil || &constructed.arrayPayload().elements[0] != childBacking || constructed.ArrayElement(0).arrayPayload() != leaf.arrayPayload() || constructed.ArrayElement(1).arrayPayload() != empty.arrayPayload() || constructed.ArrayDimension(0) != (ArrayDimension{1, 3}) {
				t.Fatal("constructor transfer / nested sharing", err)
			}
			canceled, cancel := context.WithCancel(t.Context())
			cancel()
			untransferred := []Value{leaf, empty, Null(vector)}
			before := slices.Clone(untransferred)
			result, err := ConstructArray(canceled, d, untransferred, false)
			if !errors.Is(err, context.Canceled) || result.Type() != nil || result.arrayPayload() != nil || !slices.Equal(untransferred, before) || untransferred[0].arrayPayload() != leaf.arrayPayload() || untransferred[1].arrayPayload() != empty.arrayPayload() {
				t.Fatal("canceled constructor published or consumed children", err)
			}
			if text, err := d.Output(t.Context(), borrowed); err != nil || text != `[-2:-1]={"7 8",""}` {
				t.Fatal("borrowed source mutation reached payload", text, err)
			}
		})
	}
}

func TestCatalogVectorCompanionGeneration(t *testing.T) {
	old, next := testTypes(), testTypes()
	for _, tc := range catalogVectorCompanionCases {
		t.Run(tc.name, func(t *testing.T) {
			for _, input := range []string{`[-2:1]={"7 8",9,"",NULL}`, `{{"7 8",9},{"",NULL}}`, `{}`} {
				value := vectorUnitInput(t, old[tc.id], input)
				oldPayload := value.arrayPayload()
				oldDims, oldElements := slices.Clone(value.arrayPayload().dimensions), slices.Clone(value.arrayPayload().elements)
				same, err := value.MapArray(old[tc.id], func(v Value, _ *Descriptor) (Value, error) { return v, nil })
				if err != nil || same.arrayPayload() != oldPayload || same.Type() != old[tc.id] {
					t.Fatal("identity map copied payload", err)
				}
				mapped, err := value.Retag(next[tc.id])
				if err != nil || mapped.Type() != next[tc.id] || !slices.Equal(mapped.ArrayDimensions(), oldDims) || mapped.ArrayLen() != value.ArrayLen() {
					t.Fatal("outer generation/shape", mapped, err)
				}
				if value.ArrayLen() > 0 && (&mapped.arrayPayload().elements[0] == &value.arrayPayload().elements[0] || mapped.arrayPayload() == oldPayload) {
					t.Fatal("generation remint reused old element buffer")
				}
				for i := range mapped.ArrayLen() {
					leaf, previous := mapped.ArrayElement(i), value.ArrayElement(i)
					if leaf.Type() != next[tc.vector] || leaf.IsNull() != previous.IsNull() {
						t.Fatal("vector generation/NULL", i)
					}
					if leaf.IsNull() {
						if leaf.arrayPayload() != nil {
							t.Fatal("reminted NULL acquired payload")
						}
						continue
					}
					if leaf.ArrayRank() != 1 || leaf.ArrayDimension(0) != previous.ArrayDimension(0) || leaf.ArrayDimension(0).Lower != 0 {
						t.Fatal("vector generation header", i)
					}
					for j := range leaf.ArrayLen() {
						if leaf.ArrayElement(j).Type() != next[tc.number] || leaf.ArrayElement(j).Type() == previous.ArrayElement(j).Type() || leaf.ArrayElement(j).IsNull() {
							t.Fatal("numeric generation closure", i, j)
						}
					}
					if leaf.ArrayLen() > 0 && &leaf.arrayPayload().elements[0] == &previous.arrayPayload().elements[0] {
						t.Fatal("numeric remint reused old backing")
					}
				}
				back, err := mapped.Retag(old[tc.id])
				if err != nil || !SameDatum(value, back) || value.arrayPayload() != oldPayload || !slices.Equal(value.arrayPayload().dimensions, oldDims) || !slices.Equal(value.arrayPayload().elements, oldElements) {
					t.Fatal("remint changed original or roundtrip", err)
				}
				if output, err := next[tc.id].Output(t.Context(), mapped); err != nil || output != input {
					t.Fatal("reminted canonical payload", output, err)
				}
			}
			wholeNull, err := Null(old[tc.id]).Retag(next[tc.id])
			if err != nil || wholeNull.Type() != next[tc.id] || !wholeNull.IsNull() || wholeNull.arrayPayload() != nil {
				t.Fatal("whole NULL generation", err)
			}
			value := vectorUnitInput(t, old[tc.id], `{"7 8",9,"",NULL}`)
			replacement := vectorUnitInput(t, old[tc.vector], "2 3 4")
			changed, err := value.MapArray(old[tc.id], func(v Value, _ *Descriptor) (Value, error) {
				if v == value.ArrayElement(0) {
					return replacement, nil
				}
				return v, nil
			})
			if err != nil || changed.arrayPayload() == value.arrayPayload() || &changed.arrayPayload().elements[0] == &value.arrayPayload().elements[0] || &changed.arrayPayload().dimensions[0] != &value.arrayPayload().dimensions[0] || changed.ArrayElement(0).arrayPayload() != replacement.arrayPayload() {
				t.Fatal("changed map ownership", err)
			}
			for i := 1; i < value.ArrayLen(); i++ {
				if changed.ArrayElement(i) != value.ArrayElement(i) || changed.ArrayElement(i).arrayPayload() != value.ArrayElement(i).arrayPayload() {
					t.Fatal("unchanged immutable leaf cloned", i)
				}
			}
			if output, err := old[tc.id].Output(t.Context(), value); err != nil || output != `{"7 8",9,"",NULL}` {
				t.Fatal("changed map mutated original", output, err)
			}
		})
	}
}

func TestCatalogVectorCompanionMappingFailure(t *testing.T) {
	types, foreign := testTypes(), testTypes()
	for _, tc := range catalogVectorCompanionCases {
		t.Run(tc.name, func(t *testing.T) {
			d, vector := types[tc.id], types[tc.vector]
			value := vectorUnitInput(t, d, `{"7 8",9}`)
			payload := value.arrayPayload()
			dims, elements := slices.Clone(payload.dimensions), slices.Clone(payload.elements)
			replacement := vectorUnitInput(t, vector, "2 3 4")
			failure := errors.New("late vector mapping failure")
			for _, changeFirst := range []bool{false, true} {
				result, err := value.MapArray(d, func(v Value, _ *Descriptor) (Value, error) {
					if v == elements[1] {
						return Value{}, failure
					}
					if changeFirst {
						return replacement, nil
					}
					return v, nil
				})
				if !errors.Is(err, failure) || result.Type() != nil || result.arrayPayload() != nil {
					t.Fatal("late callback failure published", result, err)
				}
				for name, bad := range companionMalformedLeaves(t, vector, foreign[tc.vector]) {
					t.Run(name+"/changed="+map[bool]string{false: "false", true: "true"}[changeFirst], func(t *testing.T) {
						result, err := value.MapArray(d, func(v Value, _ *Descriptor) (Value, error) {
							if v == elements[1] {
								return bad, nil
							}
							if changeFirst {
								return replacement, nil
							}
							return v, nil
						})
						if err == nil || result.Type() != nil || result.arrayPayload() != nil {
							t.Fatal("malformed callback leaf published", result, err)
						}
						// A forged source with an identity callback must not use
						// SameDatum or the unchanged-map fast path to bypass checks.
						forged := Value{typ: d, payload: &arrayPayload{dimensions: []ArrayDimension{{1, 2}}, elements: []Value{elements[0], bad}}}
						result, err = forged.MapArray(d, func(v Value, _ *Descriptor) (Value, error) { return v, nil })
						if err == nil || result.Type() != nil || result.arrayPayload() != nil || forged.ArrayElement(0) != elements[0] || forged.ArrayElement(1) != bad {
							t.Fatal("identity map admitted malformed nested payload", err)
						}
					})
				}
			}
			if value.arrayPayload() != payload || !slices.Equal(payload.dimensions, dims) || !slices.Equal(payload.elements, elements) {
				t.Fatal("failed mapping mutated source backing")
			}
			if output, err := d.Output(t.Context(), value); err != nil || output != `{"7 8",9}` {
				t.Fatal("failed mapping changed original payload", output, err)
			}
		})
	}
}
