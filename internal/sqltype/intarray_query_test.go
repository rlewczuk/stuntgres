package sqltype

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"stuntgres/internal/sqlstate"
	"stuntgres/internal/util"
)

func TestIntarrayQueryEvaluation(t *testing.T) {
	types := testTypes()
	array, boolean := types[1007], types[Bool]
	query, err := QueryInt(90000, "query_int", "public.query_int")
	if err != nil {
		t.Fatal(err)
	}
	foreignQuery, err := QueryInt(query.ID(), query.Name(), query.SQLName())
	if err != nil {
		t.Fatal(err)
	}
	foreignArray := *array
	input := func(typ *Descriptor, text string) Value {
		t.Helper()
		v, err := typ.Input(t.Context(), text, -1)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	eval := func(ctx context.Context, op IntarrayQueryOperation, a, q Value) (Value, error) {
		if op == IntarrayQueryReverse {
			return op.Eval(ctx, q, a, query, array, boolean)
		}
		return op.Eval(ctx, a, q, array, query, boolean)
	}
	assertBool := func(t *testing.T, value Value, err error, want bool) {
		t.Helper()
		if err != nil || value.Type() != boolean || value.IsNull() || value.boolean != want {
			t.Fatalf("query result = %v, type %p, error %v; want %v of type %p", value.boolean, value.Type(), err, want, boolean)
		}
	}
	for _, tc := range []struct {
		array, query string
		want         bool
	}{
		{"{1,2}", "1&2", true},
		{"{1,2}", "1&!2", false},
		{"{1}", "1|2&3", true},
		{"{1}", "(1|2)&3", false},
		{"{1}", "!1&2", false},
		{"{1}", "!(1&2)", true},
		{"{1,3}", "1&(2|3)", true},
		{"{1,3}", "!!1", true},
		{"{}", "1", false},
		{"{}", "!1", true},
		{"{}", "1|!2", true},
		{"[0:1][5:6]={{4,2},{1,2}}", "1&2&!3", true},
		{"{-2147483648,0,2147483647}", "-2147483648&2147483647&!(-1)", true},
		{"{-2147483648,0,2147483647}", "-2147483647|2147483646", false},
	} {
		t.Run(tc.array+"/"+tc.query, func(t *testing.T) {
			a, q := input(array, tc.array), input(query, tc.query)
			beforeElements, beforeDimensions := slices.Clone(a.arrayPayload().elements), slices.Clone(a.arrayPayload().dimensions)
			beforeNodes, beforeRoot := slices.Clone(q.queryIntPayload().nodes), q.queryIntPayload().root
			for op := IntarrayQueryForward; op < IntarrayQueryOperationCount; op++ {
				v, err := eval(t.Context(), op, a, q)
				assertBool(t, v, err, tc.want)
			}
			if !slices.Equal(a.arrayPayload().elements, beforeElements) || !slices.Equal(a.arrayPayload().dimensions, beforeDimensions) || !slices.Equal(q.queryIntPayload().nodes, beforeNodes) || q.queryIntPayload().root != beforeRoot {
				t.Fatal("evaluation changed immutable operand backing")
			}
		})
	}

	t.Run("strictness-and-generations", func(t *testing.T) {
		a, q := input(array, "{1,2}"), input(query, "1|2")
		withNull := input(array, "{{1,2},{3,NULL}}")
		for op := IntarrayQueryForward; op < IntarrayQueryOperationCount; op++ {
			for _, args := range [][2]Value{{Null(array), q}, {a, Null(query)}, {withNull, Null(query)}, {Null(array), Null(query)}} {
				v, err := eval(t.Context(), op, args[0], args[1])
				if err != nil || !v.IsNull() || v.Type() != boolean {
					t.Fatalf("typed NULL: operation %d returned %v, %v", op, v, err)
				}
			}
			_, err := eval(t.Context(), op, withNull, q)
			var diagnostic *sqlstate.Error
			if !errors.As(err, &diagnostic) || diagnostic.Code != "22004" || diagnostic.Message != "array must not contain nulls" {
				t.Fatalf("NULL element behind an early match: %v", err)
			}

			foreignElement := *array.Element()
			invalidArray := Value{typ: array, payload: &arrayPayload{elements: []Value{{typ: &foreignElement}}}}
			invalidDescendant := Value{typ: query, payload: &queryIntPayload{nodes: []queryIntNode{{op: '?'}, {op: '!', right: 0}}, root: 1}}
			for _, args := range [][2]Value{
				{input(&foreignArray, "{1,2}"), q}, {a, input(foreignQuery, "1|2")},
				{Null(&foreignArray), Null(query)}, {Null(array), Null(foreignQuery)},
				{Value{typ: array}, q}, {invalidArray, q}, {a, Value{typ: query}}, {a, invalidDescendant},
			} {
				if v, err := eval(t.Context(), op, args[0], args[1]); err == nil || v.Type() != nil {
					t.Fatalf("operation %d accepted a foreign generation or invalid payload: %v, %v", op, v, err)
				}
			}
			left, right := array, query
			if op == IntarrayQueryReverse {
				left, right = right, left
			}
			for _, signature := range [][3]*Descriptor{{nil, right, boolean}, {left, nil, boolean}, {right, left, boolean}, {left, left, boolean}, {left, right, nil}, {left, right, array}} {
				if op.Validate(signature[0], signature[1], signature[2]) == nil {
					t.Fatalf("operation %d accepted invalid signature %v", op, signature)
				}
			}
		}
		if IntarrayQueryOperationCount.Validate(array, query, boolean) == nil {
			t.Fatal("accepted an unknown operation")
		}
	})

	t.Run("bounded-work", func(t *testing.T) {
		const size = 2048
		var arrayText, queryText strings.Builder
		arrayText.WriteByte('{')
		for i := 1; i <= size; i++ {
			if i != 1 {
				arrayText.WriteByte(',')
			}
			arrayText.WriteString(strconv.Itoa(i))
			if i > size/2 {
				if queryText.Len() != 0 {
					queryText.WriteByte('&')
				}
				queryText.WriteString(strconv.Itoa(i))
			}
		}
		arrayText.WriteByte('}')
		a, q := input(array, arrayText.String()), input(query, queryText.String())
		// Enough checks for full array validation and bounded probes/indexing,
		// but not for polling during a full scan for every late matching leaf.
		for op := IntarrayQueryForward; op < IntarrayQueryOperationCount; op++ {
			ctx := &intarrayQueryCheckBudget{Context: t.Context(), remaining: size + 128}
			v, err := eval(ctx, op, a, q)
			assertBool(t, v, err, true)
		}

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := eval(ctx, IntarrayQueryForward, a, q); !errors.Is(err, context.Canceled) {
			t.Fatalf("pre-canceled evaluation: %v", err)
		}
		for _, tc := range []struct {
			name      string
			a, q      Value
			remaining int
		}{
			{"array validation", a, q, 12},
			{"membership scan", a, input(query, "90000"), size + 4},
			{"deep traversal", input(array, "{}"), q, 4},
		} {
			ctx := &intarrayQueryCheckBudget{Context: t.Context(), remaining: tc.remaining}
			if v, err := eval(ctx, IntarrayQueryForward, tc.a, tc.q); !errors.Is(err, context.Canceled) || v.Type() != nil {
				t.Fatalf("%s did not stop on cancellation: %v, %v", tc.name, v, err)
			}
		}

		// The skipped subtree is much deeper than the inline traversal stack.
		// A single leaf and a near-root short circuit must not allocate an index
		// or stack storage even though both operands could justify them.
		shortCircuit := input(query, strings.Repeat("1|(", 128)+"90000"+strings.Repeat(")", 128))
		for _, tc := range []struct {
			q    Value
			want bool
		}{{input(query, "90000"), false}, {shortCircuit, true}} {
			ctx := t.Context()
			allocations, bytes := util.AllocationsPerCall(12, func() {
				v, err := eval(ctx, IntarrayQueryForward, a, tc.q)
				assertBool(t, v, err, tc.want)
			})
			if allocations != 0 || bytes != 0 {
				t.Fatalf("short predicate allocated %d objects, %d bytes", allocations, bytes)
			}
		}
	})
}

type intarrayQueryCheckBudget struct {
	context.Context
	remaining int
}

func (c *intarrayQueryCheckBudget) Err() error {
	if c.remaining == 0 {
		return context.Canceled
	}
	c.remaining--
	return c.Context.Err()
}
