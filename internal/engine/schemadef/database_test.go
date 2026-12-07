package schemadef

import (
	"errors"
	"testing"

	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// CheckCreateDatabase resolves nonbuiltin sources before validating options,
// and checks for a duplicate target only after every option check passes.
func TestCheckCreateDatabaseOrder(t *testing.T) {
	valid := CreateDatabaseOptions{Template: "template1", Encoding: 6, Collate: "C", CType: "POSIX", AllowConnections: true, ConnectionLimit: -1}
	registered := func(names ...string) func(string) bool {
		return func(name string) bool {
			for _, n := range names {
				if n == name {
					return true
				}
			}
			return false
		}
	}
	withTemplate := func(name string) CreateDatabaseOptions { o := valid; o.Template = name; return o }
	cases := []struct {
		label   string
		name    string
		options CreateDatabaseOptions
		exists  func(string) bool
		code    string
		message string
	}{
		{"valid", "fresh", valid, registered("template1"), "", ""},
		{"missing template", "fresh", withTemplate("absent"), registered(), "3D000", ""},
		{"registered template", "fresh", withTemplate("postgres"), registered("postgres"), "", ""},
		{"builtin template0", "fresh", withTemplate("template0"), registered(), "", ""},
		{"template0 unsupported encoding", "fresh", func() CreateDatabaseOptions { o := withTemplate("template0"); o.Encoding = 0; return o }(), registered(), "0A000", "CREATE DATABASE with ENCODING other than UTF8 is not supported"},
		{"encoding before duplicate", "taken", func() CreateDatabaseOptions { o := valid; o.Encoding = 0; return o }(), registered("taken"), "22023", ""},
		{"locale before duplicate", "taken", func() CreateDatabaseOptions { o := valid; o.CType = "en_US"; return o }(), registered("taken"), "0A000", ""},
		{"capability before duplicate", "taken", func() CreateDatabaseOptions { o := valid; o.Capability = "STRATEGY"; return o }(), registered("taken"), "0A000", ""},
		{"encoding before reserved template0", "template0", func() CreateDatabaseOptions { o := valid; o.Encoding = 0; return o }(), registered(), "22023", ""},
		{"reserved template0", "template0", valid, registered(), "42P04", `database "template0" already exists`},
		{"duplicate", "taken", valid, registered("taken"), "42P04", ""},
	}
	for _, c := range cases {
		err := CheckCreateDatabase(c.name, c.options, c.exists)
		var got *sqlstate.Error
		switch {
		case c.code == "" && err != nil:
			t.Fatal(c.label, err)
		case c.code != "" && (!errors.As(err, &got) || got.Code != c.code):
			t.Fatal(c.label, err)
		case c.message != "" && (got.Message != c.message || got.Hint != ""):
			t.Fatalf("%s: got message %q and hint %q, want %q without a hint", c.label, got.Message, got.Hint, c.message)
		}
	}
}

func TestParseCreateDatabaseAdmissionPolicy(t *testing.T) {
	for _, tc := range []struct {
		name    string
		options []parser.DatabaseOption
		allow   bool
		limit   int32
	}{
		{"defaults", nil, true, -1},
		{"disabled", []parser.DatabaseOption{{Name: "allow_connections", Value: "off"}}, false, -1},
		{"one", []parser.DatabaseOption{{Name: "allow_connections", Value: "yes"}, {Name: "connection_limit", Value: "1", Numeric: true}}, true, 1},
		{"zero", []parser.DatabaseOption{{Name: "connection_limit", Value: "0", Numeric: true}}, true, 0},
		{"explicit defaults", []parser.DatabaseOption{{Name: "allow_connections", Default: true}, {Name: "connection_limit", Default: true}}, true, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options, err := ParseCreateDatabaseOptions(tc.options)
			if err != nil || options.Capability != "" || options.AllowConnections != tc.allow || options.ConnectionLimit != tc.limit {
				t.Fatal("normalization lost admission policy", options, err)
			}
		})
	}
}

func TestParseCreateDatabaseTemplateOptions(t *testing.T) {
	for _, value := range []string{"true", "on", "yes", "1"} {
		options, err := ParseCreateDatabaseOptions([]parser.DatabaseOption{{Name: "is_template", Value: value}, {Name: "strategy", Value: "FiLe_CoPy"}, {Name: "template", Value: "actual_source"}})
		if err != nil || !options.IsTemplate || options.Capability != "" || options.Template != "actual_source" {
			t.Fatal(options, err)
		}
	}
	options, err := ParseCreateDatabaseOptions(nil)
	if err != nil || options.IsTemplate || options.Template != "template1" {
		t.Fatal(options, err)
	}
	for _, tc := range []struct {
		options []parser.DatabaseOption
		code    string
	}{
		{[]parser.DatabaseOption{{Name: "is_template", Value: "bad"}}, "22023"},
		{[]parser.DatabaseOption{{Name: "strategy", Value: "bad"}}, "22023"},
		{[]parser.DatabaseOption{{Name: "strategy", Value: "bad"}, {Name: "strategy", Value: "wal_log"}}, "42601"},
	} {
		_, err := ParseCreateDatabaseOptions(tc.options)
		var d *sqlstate.Error
		if !errors.As(err, &d) || d.Code != tc.code {
			t.Fatal(err)
		}
	}
}
