package sqltype

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// infoDomainArrayChecks is the generic constraint-evaluation seam around element
// input, not the YES/NO or nonnegative semantics themselves.
type infoDomainArrayChecks struct {
	t      *testing.T
	target *Descriptor
	reject string
	seen   int
}

func (o *infoDomainArrayChecks) CheckDomain(_ context.Context, target *Descriptor, value Value) error {
	o.t.Helper()
	if target != o.target || value.Type() != o.target.BaseType() && !(value.IsNull() && value.Type() == o.target) {
		o.t.Fatal("foreign domain check authority", target, value.Type())
	}
	o.seen++
	if value.IsNull() {
		return nil
	}
	text, err := value.Type().Output(context.Background(), value)
	if err != nil {
		return err
	}
	if text == o.reject {
		return fmt.Errorf("domain check rejected %q", text)
	}
	return nil
}

func TestInfoDomainArrayCompanions(t *testing.T) {
	types := testTypes()
	ctx := context.Background()
	for _, tc := range []struct {
		id, element ID
		name        string
		database    string
		collation   uint32
		alignment   string
		check       string
		rejected    string
		cases       []struct{ input, output string }
	}{
		{
			13247, 13248, "_sql_identifier", "_SQL_IDENTIFIER", 950, "i", "", "",
			[]struct{ input, output string }{
				{"{}", "{}"},
				{`{a,b}`, `{a,b}`},
				{`{NULL,"NULL","",alpha}`, `{NULL,"NULL","",alpha}`},
				{`{{a,b},{c,NULL}}`, `{{a,b},{c,NULL}}`},
				{`{ alpha , "a,b", "a{b}", "a\\b", "a\"b", " a " }`, `{alpha,"a,b","a{b}","a\\b","a\"b"," a "}`},
				{"{" + strings.Repeat("é", 32) + "}", "{" + strings.Repeat("é", 31) + "}"},
				{"{" + strings.Repeat("a", 64) + "}", "{" + strings.Repeat("a", 63) + "}"},
				{`{{}}`, `{}`},
				{`{{},{}}`, `{}`},
			},
		},
		{
			13245, 13246, "_character_data", "_CHARACTER_DATA", 950, "i", "", "",
			[]struct{ input, output string }{
				{"{}", "{}"},
				{`{"",MiXeD,"O'Brien\\tail"}`, `{"",MiXeD,"O'Brien\\tail"}`},
				{`{ alpha , "a,b", "a{b}", "a\\b", "a\"b", " a " }`, `{alpha,"a,b","a{b}","a\\b","a\"b"," a "}`},
				{`{{a,b},{c,NULL}}`, `{{a,b},{c,NULL}}`},
				{"{" + strings.Repeat("x", 80) + "}", "{" + strings.Repeat("x", 80) + "}"},
			},
		},
		{
			13242, 13243, "_cardinal_number", "_CARDINAL_NUMBER", 0, "i", "-1", "{-1}",
			[]struct{ input, output string }{
				{"{}", "{}"},
				{`{1,2}`, `{1,2}`},
				{`{NULL,2}`, `{NULL,2}`},
				{`{{1,2},{3,4}}`, `{{1,2},{3,4}}`},
				{`[0:1]={1,2}`, `[0:1]={1,2}`},
			},
		},
		{
			13255, 13256, "_yes_or_no", "_YES_OR_NO", 950, "i", "YEA", "{YEA}",
			[]struct{ input, output string }{
				{"{}", "{}"},
				{`{YES,NO}`, `{YES,NO}`},
				{`{NULL,YES}`, `{NULL,YES}`},
				{`{{YES,NO},{NO,YES}}`, `{{YES,NO},{NO,YES}}`},
			},
		},
		{
			13253, 13254, "_time_stamp", "_TIME_STAMP", 0, "d", "", "",
			[]struct{ input, output string }{
				{"{}", "{}"},
				{`{"2004-10-19 10:23:54.126+02"}`, `{"2004-10-19 08:23:54.13+00"}`},
				{`{"2004-10-19 23:59:59.999+00",NULL}`, `{"2004-10-20 00:00:00+00",NULL}`},
				{`{{"2004-10-19 10:23:54+02"},{"2004-10-19 23:59:59+00"}}`, `{{"2004-10-19 08:23:54+00"},{"2004-10-19 23:59:59+00"}}`},
			},
		},
	} {
		d, element := types[tc.id], types[tc.element]
		if d == nil || element == nil || !d.Concrete() || !d.IsArray() || d.IsDomain() || d.Element() != element || !element.Concrete() || !element.IsDomain() || element.AssociatedArray() != tc.id {
			t.Fatalf("%s: companion admission %v element %v", tc.name, d, element)
		}
		if d.Name() != tc.name || d.DatabaseName() != tc.database || d.SQLName() != element.SQLName()+"[]" || d.ID() != tc.id {
			t.Fatalf("%s: companion identity %q %q %q", tc.name, d.Name(), d.DatabaseName(), d.SQLName())
		}
		usage := d.Usage()
		if !usage.Valid() || usage.Type != d || usage.Typmod != -1 || usage.Collation != element.Usage().Collation {
			t.Fatalf("%s: element usage %v element %v", tc.name, usage, element.Usage())
		}
		if d.Delimiter() != ',' {
			t.Fatalf("%s: delimiter %q", tc.name, d.Delimiter())
		}
		facts, ok := d.PGTypeMetadata()
		want := PGTypeMetadata{
			PostgreSQLAttributeFacts: PostgreSQLAttributeFacts{Length: -1, Alignment: tc.alignment, Storage: "x"},
			Kind:                     "b",
			Category:                 "A",
			Element:                  tc.element,
			Subscript:                6179,
			Input:                    750,
			Output:                   751,
			Receive:                  2400,
			Send:                     2401,
			Analyze:                  3816,
			Modifier:                 -1,
			Collation:                tc.collation,
		}
		if !ok || facts != want {
			t.Fatalf("%s: catalog metadata %+v ok=%t want %+v", tc.name, facts, ok, want)
		}
		env := InputEnvironment{}
		if tc.check != "" {
			env.DomainChecks = &infoDomainArrayChecks{t: t, target: element, reject: "\x00never"}
		}
		for _, one := range tc.cases {
			value, err := d.InputWithEnvironment(ctx, one.input, -1, env)
			if err != nil {
				t.Fatalf("%s: input %q: %v", tc.name, one.input, err)
			}
			if value.Type() != d || value.IsNull() {
				t.Fatalf("%s: value type %v", tc.name, value.Type())
			}
			if value.ArrayLen() > 0 {
				for i := range value.ArrayLen() {
					if value.ArrayElement(i).Type() != element {
						t.Fatalf("%s: element %d type %v", tc.name, i, value.ArrayElement(i).Type())
					}
				}
			}
			out, err := d.Output(ctx, value)
			if err != nil || out != one.output {
				t.Fatalf("%s: round trip %q got %q want %q: %v", tc.name, one.input, out, one.output, err)
			}
		}
		if tc.rejected != "" {
			checks := &infoDomainArrayChecks{t: t, target: element, reject: tc.check}
			if _, err := d.InputWithEnvironment(ctx, tc.rejected, -1, InputEnvironment{DomainChecks: checks}); err == nil {
				t.Fatalf("%s: element constraint bypassed by %q", tc.name, tc.rejected)
			} else if checks.seen == 0 {
				t.Fatalf("%s: element constraint evaluator never ran: %v", tc.name, err)
			}
		}
	}
}
