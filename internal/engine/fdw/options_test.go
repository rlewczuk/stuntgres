package fdw

import (
	"errors"
	"reflect"
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

func TestFDWOptionsTransform(t *testing.T) {
	old := []catalog.ForeignOption{{Name: "a", Value: "1"}, {Name: "b", Value: "2"}}
	change := func(action parser.ForeignOptionAction, name, value string) parser.ForeignOption {
		return parser.ForeignOption{Action: action, Name: parser.Identifier{Text: name}, Value: value}
	}
	got, err := transformOptions(old, []parser.ForeignOption{change(parser.ForeignOptionActionSet, "a", "3"), change(parser.ForeignOptionActionDrop, "b", ""), change(parser.ForeignOptionActionAdd, "c", "4")})
	if err != nil || !reflect.DeepEqual(got, []catalog.ForeignOption{{Name: "a", Value: "3"}, {Name: "c", Value: "4"}}) || !reflect.DeepEqual(old, []catalog.ForeignOption{{Name: "a", Value: "1"}, {Name: "b", Value: "2"}}) {
		t.Fatal(got, old, err)
	}
	for _, tc := range []struct {
		changes []parser.ForeignOption
		code    string
	}{
		{[]parser.ForeignOption{change(parser.ForeignOptionActionSet, "a", "bad"), change(parser.ForeignOptionActionAdd, "b", "duplicate")}, "42710"},
		{[]parser.ForeignOption{change(parser.ForeignOptionActionDrop, "absent", "")}, "42704"},
		{[]parser.ForeignOption{change(parser.ForeignOptionActionDrop, "x=y", "")}, "42704"},
		{[]parser.ForeignOption{change(parser.ForeignOptionActionAdd, "x=y", "v"), change(parser.ForeignOptionActionAdd, "b", "duplicate")}, "42710"},
		{[]parser.ForeignOption{change(parser.ForeignOptionActionAdd, "x=y", "v")}, "22023"},
	} {
		got, err = transformOptions(old, tc.changes)
		var diagnostic *sqlstate.Error
		if got != nil || !errors.As(err, &diagnostic) || diagnostic.Code != tc.code || old[0].Value != "1" {
			t.Fatal(got, err, old)
		}
	}
	got, err = transformOptions(nil, nil)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatal("empty validator list", got, err)
	}
	got, err = transformOptions(nil, []parser.ForeignOption{change(parser.ForeignOptionActionAdd, "x", "1"), change(parser.ForeignOptionActionSet, "x", "2"), change(parser.ForeignOptionActionDrop, "x", ""), change(parser.ForeignOptionActionAdd, "x", "3")})
	if err != nil || !reflect.DeepEqual(got, []catalog.ForeignOption{{Name: "x", Value: "3"}}) {
		t.Fatal(got, err)
	}
	got, err = transformOptions(old, []parser.ForeignOption{change(parser.ForeignOptionActionAdd, "x=y", "v"), change(parser.ForeignOptionActionDrop, "x=y", ""), change(parser.ForeignOptionActionSet, "a", "3"), change(parser.ForeignOptionActionSet, "a", "4"), change(parser.ForeignOptionActionDrop, "a", ""), change(parser.ForeignOptionActionAdd, "a", "")})
	if err != nil || !reflect.DeepEqual(got, []catalog.ForeignOption{{Name: "b", Value: "2"}, {Name: "a", Value: ""}}) || !reflect.DeepEqual(old, []catalog.ForeignOption{{Name: "a", Value: "1"}, {Name: "b", Value: "2"}}) {
		t.Fatal("ordered surviving options", got, old, err)
	}
}
