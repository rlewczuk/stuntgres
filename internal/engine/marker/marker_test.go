package marker

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

type failingRecord struct {
	err error
}

func (r failingRecord) MarshalJSON() ([]byte, error) {
	return nil, r.err
}

func TestLine(t *testing.T) {
	for _, tc := range []struct {
		name   string
		record any
		want   string
	}{
		{"tagged", struct {
			N int `json:"n"`
		}{1}, "-- test-v1 eyJuIjoxfQ==\n"},
		{"nil", nil, "-- test-v1 bnVsbA==\n"},
		{"unicode and escaping", "é<>&\n", "-- test-v1 IsOpXHUwMDNjXHUwMDNlXHUwMDI2XG4i\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Line("test-v1", tc.record)
			if err != nil || got != tc.want {
				t.Fatalf("Line = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
	sentinel := errors.New("marshal failure")
	got, err := Line("test-v1", failingRecord{err: sentinel})
	var marshalerError *json.MarshalerError
	if got != "" || !errors.Is(err, sentinel) || !errors.As(err, &marshalerError) {
		t.Fatalf("marshal failure = %q, %v", got, err)
	}
	got, err = Line("test-v1", make(chan int))
	var unsupported *json.UnsupportedTypeError
	if got != "" || !errors.As(err, &unsupported) {
		t.Fatalf("unsupported = %q, %v", got, err)
	}
}

func TestPayload(t *testing.T) {
	for _, fields := range []bool{false, true} {
		for _, tc := range []struct {
			name, text, prefix, want  string
			matched, version, corrupt bool
			corruptAt                 base64.CorruptInputError
		}{
			{"empty", "", "test-", "", false, false, false, 0},
			{"unrelated", "other-v1 Zg==", "test-", "", false, false, false, 0},
			{"whole line", "-- test-v1 Zg==\n", "test-", "", false, false, false, 0},
			{"missing separator", "test-v1", "test-", "", true, false, false, 0},
			{"empty payload", "test-v1 \t", "test-", "", true, false, false, 0},
			{"version", "test-v2 !!!", "test-", "", true, false, false, 0},
			{"wrong kind", "test-other !!!", "test-", "", true, false, false, 0},
			{"valid JSON", "test-v1 e30=", "test-", "{}", true, true, false, 0},
			{"trim", " \t test-v1 Zg== \n", "test-", "f", true, true, false, 0},
			{"alphabet", "test-v1 !!!!", "test-", "", true, true, true, 0},
			{"raw", "test-v1 Zg", "test-", "", true, true, true, 0},
			{"pad bits", "test-v1 Zh==", "test-", "", true, true, true, 2},
			{"canonical", "test-v1 Zg==", "test-", "f", true, true, false, 0},
			{"zero fields", "", "", "", true, false, false, 0},
		} {
			t.Run(tc.name+map[bool]string{false: "/cut", true: "/fields"}[fields], func(t *testing.T) {
				data, matched, version, err := Payload(tc.text, tc.prefix, "test-v1", fields)
				if matched != tc.matched || version != tc.version || (err != nil) != tc.corrupt || string(data) != tc.want {
					t.Fatalf("Payload = %q,%v,%v,%v; want %q,%v,%v,corrupt=%v", data, matched, version, err, tc.want, tc.matched, tc.version, tc.corrupt)
				}
				if !version && data != nil {
					t.Fatalf("invalid envelope returned data %v", data)
				}
				if tc.corrupt {
					var corrupt base64.CorruptInputError
					if !errors.As(err, &corrupt) || corrupt != tc.corruptAt {
						t.Fatalf("base64 error identity/type = %T %v", err, err)
					}
				}
			})
		}
	}
}

func TestPayloadWhitespace(t *testing.T) {
	for _, tc := range []struct {
		name, text   string
		fields       bool
		version, bad bool
		want         string
	}{
		{"cut repeated", "test-v1  Zg==", false, true, true, ""},
		{"fields repeated", "test-v1  Zg==", true, true, false, "f"},
		{"cut tab", "test-v1\tZg==", false, false, false, ""},
		{"fields tab", "test-v1\tZg==", true, true, false, "f"},
		{"cut tab payload", "test-v1 \tZg==", false, true, true, ""},
		{"cut unicode", "test-v1\u2003Zg==", false, false, false, ""},
		{"fields unicode", "test-v1\u2003Zg==", true, true, false, "f"},
		{"fields third", "test-v1 Zg== extra", true, false, false, ""},
		{"cut third", "test-v1 Zg== extra", false, true, true, "f"},
		{"cut CRLF", "test-v1 Z\r\ng==", false, true, false, "f"},
		{"fields CRLF", "test-v1 Z\r\ng==", true, false, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, matched, version, err := Payload(tc.text, "test-", "test-v1", tc.fields)
			if !matched || version != tc.version || (err != nil) != tc.bad || string(data) != tc.want {
				t.Fatalf("Payload = %q,%v,%v,%v", data, matched, version, err)
			}
		})
	}
}

func TestRoundTrip(t *testing.T) {
	type record struct {
		N    int    `json:"n"`
		Text string `json:"text"`
	}
	want := record{7, "é<\n"}
	line, err := Line("test-v1", want)
	if err != nil {
		t.Fatal(err)
	}
	for _, fields := range []bool{false, true} {
		data, matched, version, err := Payload(strings.TrimPrefix(line, "-- "), "test-", "test-v1", fields)
		if err != nil || !matched || !version {
			t.Fatalf("envelope: %v,%v,%v", matched, version, err)
		}
		var got record
		if err := DecodeStrict(data, &got); err != nil || got != want {
			t.Fatalf("round trip = %#v, %v", got, err)
		}
	}
}

func TestDecodeStrictSuccess(t *testing.T) {
	type nested struct {
		Value int `json:"value"`
	}
	type record struct {
		N      int    `json:"n"`
		Nested nested `json:"nested"`
		Text   string `json:"text"`
	}
	for _, tc := range []struct {
		name, data string
		want       record
	}{
		{"object", `{"n":1}`, record{N: 1}},
		{"whitespace", "{\"n\":1} \r\n\t", record{N: 1}},
		{"nested", `{"nested":{"value":2}}`, record{Nested: nested{2}}},
		{"duplicate standard semantics", `{"n":1,"n":2}`, record{N: 2}},
		{"null standard semantics", `null`, record{}},
		{"field null", `{"n":null}`, record{}},
		{"invalid UTF8 replacement", "{\"text\":\"\xff\"}", record{Text: "\ufffd"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got record
			if err := DecodeStrict([]byte(tc.data), &got); err != nil || got != tc.want {
				t.Fatalf("decode = %#v, %v; want %#v", got, err, tc.want)
			}
		})
	}
	var scalar int
	if err := DecodeStrict([]byte("42"), &scalar); err != nil || scalar != 42 {
		t.Fatalf("scalar = %d, %v", scalar, err)
	}
}

func TestDecodeStrictFirstErrors(t *testing.T) {
	type nested struct {
		Value int `json:"value"`
	}
	type record struct {
		N      int    `json:"n"`
		Nested nested `json:"nested"`
	}
	for _, data := range []string{"", "{", `{"n":}`, `{"unknown":1}`, `{"nested":{"unknown":1}}`, `{"n":"bad"}`, `{"n":7,"nested":{"value":"bad"}}`} {
		t.Run(data, func(t *testing.T) {
			var got, want record
			decoder := json.NewDecoder(strings.NewReader(data))
			decoder.DisallowUnknownFields()
			expected := decoder.Decode(&want)
			err := DecodeStrict([]byte(data), &got)
			if err == nil || expected == nil || err.Error() != expected.Error() || reflect.TypeOf(err) != reflect.TypeOf(expected) || got != want {
				t.Fatalf("decode = %#v,%T:%v; want %#v,%T:%v", got, err, err, want, expected, expected)
			}
			if strings.HasPrefix(data, `{"n":7,`) && got.N != 7 {
				t.Fatal("lost partial result")
			}
			if data == "" && err != io.EOF {
				t.Fatalf("empty error = %v", err)
			}
		})
	}
	var nilRecord *record
	for _, out := range []any{nil, nilRecord, record{}} {
		err := DecodeStrict([]byte(`{}`), out)
		var invalid *json.InvalidUnmarshalError
		if !errors.As(err, &invalid) {
			t.Fatalf("invalid destination error = %T:%v", err, err)
		}
	}
}

func TestDecodeStrictTrailing(t *testing.T) {
	for _, extra := range []string{`{}`, `[]`, `42`, `"text"`, `true`, `null`} {
		t.Run(extra, func(t *testing.T) {
			var got struct{}
			err := DecodeStrict([]byte("{} "+extra), &got)
			if err == nil || reflect.TypeOf(err).String() != "*errors.errorString" || err.Error() != "trailing JSON data" {
				t.Fatalf("trailing token error = %T:%v", err, err)
			}
		})
	}
	for _, extra := range []string{"!", "}", "]", "tru"} {
		t.Run(extra, func(t *testing.T) {
			data := "{} " + extra
			decoder := json.NewDecoder(strings.NewReader(data))
			var want, got struct{}
			if err := decoder.Decode(&want); err != nil {
				t.Fatal(err)
			}
			_, expected := decoder.Token()
			err := DecodeStrict([]byte(data), &got)
			if expected == nil || err == nil || err.Error() != expected.Error() || reflect.TypeOf(err) != reflect.TypeOf(expected) {
				t.Fatalf("trailing error = %T:%v; want %T:%v", err, err, expected, expected)
			}
		})
	}
}
