package core_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// plTemplateFixture is a running body that assigns one expression over
// a integer, t text, l integer[] and r record.
type plTemplateFixture struct {
	t     testing.TB
	s     *core.StatementScope
	d     *catalog.Procedure
	frame *proc.PLFrame
	site  *core.PLSite
	query *parser.Select
	shape *sqltype.Descriptor // Of the last record, which an equal one shares.
}

func newPLTemplateFixture(t *testing.T, expression string) *plTemplateFixture {
	t.Helper()
	e, s := plExceptionUnitScope(t)
	source := "DECLARE a integer; t text; l integer[]; r record; o text; BEGIN o := " + expression + "; END"
	d := plTemplateRoutine(t, e, s, source)
	x := &plTemplateFixture{t: t, s: s, d: d}
	x.enter(0)
	x.set(3, "three", 30)
	return x
}

// declare gives the routine a catalog identity, so that the session owns its
// analyses, and enters it again.
func (x *plTemplateFixture) declare() {
	x.d.ObjectAddress = ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 90001}
	x.enter(0)
	x.set(3, "three", 30)
}

func plTemplateRoutine(t testing.TB, e *core.Engine, s *core.StatementScope, source string) *catalog.Procedure {
	t.Helper()
	read := e.CatalogRead()
	void, _ := read.LookupType(sqltype.Void)
	language, err := catalog.LookupLanguage(read, "plpgsql")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := parser.ParsePLpgSQL(source, proc.PLReturnPolicy(void.Usage(), 0, false))
	if err != nil {
		t.Fatal(err)
	}
	d := &catalog.Procedure{ObjectName: "f", Language: language.Address(), SQL: &proc.Definition{Kind: proc.PLpgSQLBody, Name: "f", Source: source, Result: void.Usage(), PLSyntax: raw}}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	auth, err := e.AuthorizationLocked(s.Op)
	if err == nil {
		err = e.CompilePLRoutineLocked(s.Op, auth, d)
	}
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (x *plTemplateFixture) enter(trigger uint32) {
	program := x.d.SQL.PL
	x.frame = proc.NewPLFrame(program, x.d.SQL, &proc.Frame{}, sqltype.CollationRef{})
	x.t.(*testing.T).Cleanup(x.frame.Close)
	block := program.Root
	x.frame.Enter(block)
	for block.Statements[0].Block != nil {
		block = block.Statements[0].Block
		x.frame.Enter(block)
	}
	x.site = core.NewPLSite(x.s, x.d, x.frame, trigger, x.s.Engine().CatalogRead())
	x.t.(*testing.T).Cleanup(x.site.Leave)
	x.query = block.Statements[0].Query
}

func (x *plTemplateFixture) assign(name string, value sqltype.Value) {
	for slot, variable := range x.frame.Program.Variables {
		if variable.Name == name {
			x.frame.Values[slot] = value
		}
	}
}

func (x *plTemplateFixture) typ(id sqltype.ID) *sqltype.Descriptor {
	typ, _ := x.s.Engine().CatalogRead().LookupType(id)
	return typ
}

func (x *plTemplateFixture) integer(v int64) sqltype.Value {
	value, err := sqltype.Integer(x.typ(sqltype.Int4), v)
	if err != nil {
		x.t.Fatal(err)
	}
	return value
}

func (x *plTemplateFixture) set(a int64, text string, field int64) {
	x.assign("a", x.integer(a))
	x.assign("t", sqltype.String(x.typ(sqltype.Text), text))
	array, err := sqltype.ArrayValue(x.typ(sqltype.Int4Array), []sqltype.ArrayDimension{{Lower: 1, Length: 2}}, []sqltype.Value{x.integer(a), x.integer(field)})
	if err != nil {
		x.t.Fatal(err)
	}
	x.assign("l", array)
	x.record("x", x.integer(field))
}

func (x *plTemplateFixture) record(field string, value sqltype.Value) {
	member := sqltype.CompositeMember{Attribute: 1, Name: field, Usage: value.Type().Usage()}
	if x.shape == nil || x.shape.CompositeMember(0) != member {
		shape, err := sqltype.RecordShape([]sqltype.CompositeMember{member})
		if err != nil {
			x.t.Fatal(err)
		}
		x.shape = shape
	}
	row, err := sqltype.OwnedCompositeValue(x.shape, []sqltype.Value{value})
	if err != nil {
		x.t.Fatal(err)
	}
	x.assign("r", row)
}

func (x *plTemplateFixture) evaluate() sqltype.Value {
	x.t.Helper()
	value, err := x.site.Evaluate(x.query, "at assignment")
	if err != nil {
		x.t.Fatal(err)
	}
	return value
}

func (x *plTemplateFixture) value(want string) {
	x.t.Helper()
	if got, err := x.evaluate().Text(); err != nil || got != want {
		x.t.Fatalf("got %q %v, want %q", got, err, want)
	}
}

func (x *plTemplateFixture) diagnostic(code, message string) {
	x.t.Helper()
	_, err := x.site.Evaluate(x.query, "at assignment")
	var diagnostic *sqlstate.Error
	if !errors.As(err, &diagnostic) || diagnostic.Code != code || diagnostic.Message != message {
		x.t.Fatalf("got %v, want %s %s", err, code, message)
	}
}

// holdsPLValue finds the value of a lexical input anywhere in a bound tree, also
// in analysis data that expression walkers do not visit.
func holdsPLValue(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Interface:
		return !v.IsNil() && holdsPLValue(v.Elem())
	case reflect.Pointer:
		// Other pointers lead to syntax and immutable catalog descriptors.
		return !v.IsNil() && v.Type().Implements(reflect.TypeFor[expr.Expr]()) && holdsPLValue(v.Elem())
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			if holdsPLValue(v.Index(i)) {
				return true
			}
		}
	case reflect.Map:
		for entries := v.MapRange(); entries.Next(); {
			if holdsPLValue(entries.Value()) {
				return true
			}
		}
	case reflect.Struct:
		if v.Type() == reflect.TypeFor[plan.PLLocalExpr]() {
			return !v.FieldByName("Value").IsZero()
		}
		for i := range v.NumField() {
			if holdsPLValue(v.Field(i)) {
				return true
			}
		}
	}
	return false
}

// A filled template is the tree a fresh analysis would bind, and what it
// retains does not depend on the values it was built from.
func TestPLExpressionTemplateFill(t *testing.T) {
	for _, tc := range []struct {
		expression string
		direct     bool
	}{
		{"a + 1", true},
		{"-a * a - 7 % a", true},
		{"a & 6 | 1", true},
		{"a::numeric / 7", true},
		{"a::text || t", true},
		{"a = 1 OR NOT a > 2 AND t <> 'x'", true},
		{"a IS NOT NULL", true},
		{"(a = 1) IS NOT TRUE", true},
		{"a IS DISTINCT FROM 4", true},
		{"CASE WHEN a = 1 THEN t ELSE 'none' END", true},
		{"CASE a WHEN 3 THEN 'three' WHEN 4 THEN t END", true},
		{"COALESCE(NULLIF(a, 3), 9)", true},
		{"GREATEST(a, 7)", true},
		{"a IN (3, 5)", true},
		{"a = ANY (l)", true},
		{"l[2] + l[a - a + 1]", true},
		{"l || a", true},
		{"ARRAY[a, 2]", true},
		{"t LIKE 'th%'", true},
		{"t COLLATE \"C\" < 'b'", true},
		{"substr(t, 2, a)", true},
		{"regexp_replace(t, 'e', 'E')", true},
		{"upper(t)", true},
		{"length(t) + abs(a)", true},
		{"(a, t) = (3, 'x')", true},
		{"(r).x", true},
		{"ROW(a, t)", false},
		{"ROW((r).*, a)::text", false},
		{"random() + a", false},
		{"to_char(a, '999')", false},
	} {
		t.Run(tc.expression, func(t *testing.T) {
			x := newPLTemplateFixture(t, tc.expression)
			x.evaluate()
			first, direct := x.site.Retained(x.query)
			if first == nil {
				t.Fatal("not retained")
			}
			if direct != tc.direct {
				t.Fatalf("direct %t, want %t", direct, tc.direct)
			}
			if holdsPLValue(reflect.ValueOf(first)) {
				t.Fatal("template holds a value")
			}
			x.set(4, "four", 40)
			filled, err := x.site.Fill(x.query)
			if err != nil {
				t.Fatal(err)
			}
			fresh, err := x.site.Bind(x.query)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(filled, fresh) {
				t.Fatalf("filled\n%#v\nfresh\n%#v", filled, fresh)
			}
		})
	}
}

// Both paths give the same value, and the fresh analysis agrees.
func TestPLExpressionTemplatePaths(t *testing.T) {
	for _, tc := range []struct{ expression, want string }{
		{"(a + r.x)::text", "44"},
		{"CASE WHEN r.x > 30 THEN t ELSE 'low' END", "four"},
		{"substr(t, a - 2)", "our"},
		{"(l[2] / l[1])::text", "10"},
	} {
		x := newPLTemplateFixture(t, tc.expression)
		x.evaluate()
		x.set(4, "four", 40)
		for _, direct := range []bool{true, false} {
			if _, got := x.site.Retained(x.query); got != direct {
				t.Fatalf("%s: direct %t, want %t", tc.expression, got, direct)
			}
			text, err := x.evaluate().Text()
			if err != nil || text != tc.want {
				t.Fatalf("%s: got %q %v, want %q", tc.expression, text, err, tc.want)
			}
			x.site.RequireStatement(x.query)
		}
	}
}

// A record field of another type, a missing field and an unassigned record are
// analyzed again, on both paths.
func TestPLExpressionTemplateRecordField(t *testing.T) {
	x := newPLTemplateFixture(t, "r.x::text")
	for range 2 {
		x.record("x", x.integer(1))
		x.value("1")
		first := x.site.Analysis(x.query)
		x.record("x", x.integer(2))
		x.value("2")
		if x.site.Analysis(x.query) != first {
			t.Fatal("equal field type was analyzed again")
		}
		x.record("x", sqltype.String(x.typ(sqltype.Text), "z"))
		x.value("z")
		if x.site.Analysis(x.query) == first {
			t.Fatal("changed field type was not analyzed again")
		}
		x.record("y", x.integer(1))
		x.diagnostic("42703", `record "r" has no field "x"`)
		x.assign("r", sqltype.Value{})
		x.diagnostic("55000", `record "r" is not assigned yet`)
		x.site.RequireStatement(x.query)
	}
}

// A failure carries the same diagnostic and callback policy on both paths.
func TestPLExpressionTemplateErrors(t *testing.T) {
	for _, tc := range []struct {
		expression string
		cancel     bool
	}{
		{"1 / (a - 4)", false},
		{"t::integer", false},
		{"a + 1", true},
	} {
		t.Run(tc.expression, func(t *testing.T) {
			var got [2]string
			for i := range got {
				x := newPLTemplateFixture(t, tc.expression)
				x.assign("t", sqltype.String(x.typ(sqltype.Text), "3"))
				x.evaluate()
				if i == 1 {
					x.site.RequireStatement(x.query)
				}
				x.set(4, "four", 40)
				if tc.cancel {
					ctx, cancel := context.WithCancel(x.s.Op.Context())
					cancel()
					core.SetScopeContext(x.s, ctx)
				}
				_, err := x.site.Evaluate(x.query, "at assignment")
				if err == nil {
					t.Fatal("evaluation succeeded")
				}
				var execution *proc.PLExpressionExecutionError
				got[i] = err.Error()
				if errors.As(err, &execution) && execution.Simple {
					got[i] += " (simple)"
				}
			}
			if got[0] != got[1] {
				t.Fatalf("direct %q, statement %q", got[0], got[1])
			}
			if !tc.cancel && got[0][len(got[0])-9:] != " (simple)" {
				t.Fatalf("query callback on %q", got[0])
			}
		})
	}
}

func TestPLExpressionTemplateAllocations(t *testing.T) {
	x := newPLTemplateFixture(t, "a + 1")
	x.evaluate()
	if got := testing.AllocsPerRun(100, func() { x.evaluate() }); got > 20 {
		t.Fatalf("%v allocations per evaluation", got)
	}
}

// One compiled program keeps its analyses per trigger. DISCARD PLANS makes a
// running body analyze again.
func TestPLExpressionTemplateOwner(t *testing.T) {
	x := newPLTemplateFixture(t, "a + 1")
	x.declare()
	x.evaluate()
	first := x.site

	x.enter(0)
	x.set(4, "four", 40)
	x.evaluate()
	if !first.SameTemplates(x.site) {
		t.Fatal("second invocation analyzed again")
	}
	x.enter(7)
	x.set(4, "four", 40)
	x.evaluate()
	if first.SameTemplates(x.site) {
		t.Fatal("trigger shares the function's analyses")
	}

	retained := x.site.Analysis(x.query)
	x.evaluate()
	if x.site.Analysis(x.query) != retained {
		t.Fatal("valid analysis was replaced")
	}
	x.s.Op.Session.DiscardPlansGeneration++
	x.evaluate()
	if x.site.Analysis(x.query) == retained {
		t.Fatal("analysis survived DISCARD PLANS")
	}
}

func TestPLExpressionTemplateDiscard(t *testing.T) {
	for _, category := range []parser.DiscardCategory{parser.DiscardPlans, parser.DiscardAll} {
		e := engine.New()
		sess := enginetest.StartSession(t, e, nil)
		op, err := sess.Acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		s, err := e.StartStatement(op)
		if err != nil {
			t.Fatal(err)
		}
		x := &plTemplateFixture{t: t, s: s, d: plTemplateRoutine(t, e, s, "DECLARE a integer; t text; l integer[]; r record; o text; BEGIN o := a + 1; END")}
		x.declare()
		x.evaluate()
		err = s.Finish(nil)
		op.Done()
		if err != nil {
			t.Fatal(err)
		}
		if !core.SessionRetainsPLTemplates(sess) {
			t.Fatal("session retains no analysis")
		}
		if op, err = sess.Acquire(t.Context()); err != nil {
			t.Fatal(err)
		}
		_, err = e.Execute(op, &parser.Discard{Category: category}, 0, nil)
		op.Done()
		if err != nil {
			t.Fatal(err)
		}
		if core.SessionRetainsPLTemplates(sess) {
			t.Fatalf("analysis survived DISCARD %v", category)
		}
	}
}
