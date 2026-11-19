//go:build linux

package spq

import "testing"

func TestSPQClientEncoding(t *testing.T) {
	c := openTest(t)
	if got := c.ClientEncoding(); got != 6 {
		t.Fatalf("default ClientEncoding = %d, want 6", got)
	}
	sql, ok := ClientEncodingStatement("LATIN1")
	if !ok || sql != "set client_encoding to 'LATIN1'" {
		t.Fatalf("LATIN1 statement = %q, %v", sql, ok)
	}
	if got := c.ClientEncoding(); got != 6 {
		t.Fatalf("builder changed ClientEncoding to %d, want 6", got)
	}
	r := exec(t, c, sql)
	if r == nil {
		t.Fatal("SET LATIN1 returned nil result")
	}
	if r.Status() != CommandOK {
		t.Fatalf("SET LATIN1 status = %v, want CommandOK: %s", r.Status(), r.ErrorMessage())
	}
	if got := c.ClientEncoding(); got != 8 {
		t.Fatalf("after SET LATIN1 ClientEncoding = %d, want 8", got)
	}
	if got, ok := c.ParameterStatus("client_encoding"); !ok || got != "LATIN1" {
		t.Fatalf("after SET client_encoding report = %q, %v, want LATIN1, true", got, ok)
	}

	r = exec(t, c, "select '\xe9'")
	if r == nil {
		t.Fatal("LATIN1 query returned nil result")
	}
	if r.Status() != TuplesOK {
		t.Fatalf("LATIN1 query status = %v, want TuplesOK: %s", r.Status(), r.ErrorMessage())
	}
	if r.NTuples() != 1 || r.NFields() != 1 {
		t.Fatalf("LATIN1 query rows = %d, fields = %d, want 1, 1", r.NTuples(), r.NFields())
	}
	value, null := r.Value(0, 0)
	if null || len(value) != 1 || value[0] != 0xE9 {
		t.Fatalf("LATIN1 value = % X, null = %v, want one byte E9, false", value, null)
	}

	sql, ok = ClientEncodingStatement("not_an_encoding")
	if !ok || sql != "set client_encoding to 'not_an_encoding'" {
		t.Fatalf("invalid-name statement = %q, %v", sql, ok)
	}
	r = exec(t, c, sql)
	if r == nil {
		t.Fatal("invalid encoding returned nil result")
	}
	if r.Status() != FatalError {
		t.Fatalf("invalid encoding status = %v, want FatalError", r.Status())
	}
	if got, ok := r.ErrorField('C'); !ok || got != "22023" {
		t.Fatalf("invalid encoding SQLSTATE = %q, %v, want 22023, true", got, ok)
	}
	if got, ok := r.ErrorField('M'); !ok || got != `invalid value for parameter "client_encoding": "not_an_encoding"` {
		t.Fatalf("invalid encoding primary diagnostic = %q, %v", got, ok)
	}
	if got := c.ClientEncoding(); got != 8 {
		t.Fatalf("failed SET changed ClientEncoding to %d, want 8", got)
	}
	if got, ok := c.ParameterStatus("client_encoding"); !ok || got != "LATIN1" {
		t.Fatalf("failed SET client_encoding report = %q, %v, want LATIN1, true", got, ok)
	}

	startup := Connect("host=" + testHost(t) + " dbname=app user=alice client_encoding=LATIN1")
	t.Cleanup(startup.Close)
	if startup.Status() != ConnectionOK {
		t.Fatalf("LATIN1 startup status = %v: %s", startup.Status(), startup.ErrorMessage())
	}
	if got := startup.ClientEncoding(); got != 8 {
		t.Fatalf("LATIN1 startup ClientEncoding = %d, want 8", got)
	}
	startup.Close()
	if got := startup.ClientEncoding(); got != -1 {
		t.Fatalf("closed ClientEncoding = %d, want -1", got)
	}
}

func TestSPQClientEncodingStatement(t *testing.T) {
	for _, tc := range []struct {
		name     string
		encoding string
		want     string
		ok       bool
	}{
		{"UTF8", "UTF8", "set client_encoding to 'UTF8'", true},
		{"auto", "auto", "set client_encoding to 'UTF8'", true},
		{"uppercase auto", "AUTO", "set client_encoding to 'AUTO'", true},
		{"alias", "utf-8", "set client_encoding to 'utf-8'", true},
		{"empty", "", "set client_encoding to ''", true},
		{"quote", "x'y", "set client_encoding to 'x'y'", true},
		{"100 bytes", "0123456789012345678901234567890123456789012345678901234567890123456789012345678901234567890123456789", "set client_encoding to '0123456789012345678901234567890123456789012345678901234567890123456789012345678901234567890123456789'", true},
		{"101 bytes", "01234567890123456789012345678901234567890123456789012345678901234567890123456789012345678901234567890", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ClientEncodingStatement(tc.encoding)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("ClientEncodingStatement(%q) = %q, %v, want %q, %v", tc.encoding, got, ok, tc.want, tc.ok)
			}
		})
	}
}
