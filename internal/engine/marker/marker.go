// Package marker encodes and decodes dump-script marker envelopes.
package marker

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

var errTrailingJSON = errors.New("trailing JSON data")

// Line returns the dump-script comment line for one marker record.
func Line(kind string, record any) (string, error) {
	data, err := json.Marshal(record)
	if err != nil {
		return "", err
	}
	return "-- " + kind + " " + base64.StdEncoding.EncodeToString(data) + "\n", nil
}

// Payload recognizes a family, validates its envelope, and decodes its JSON bytes.
// fields selects two Unicode-whitespace fields rather than a first ASCII-space cut.
func Payload(comment, familyPrefix, kind string, fields bool) (data []byte, matched bool, versionOK bool, err error) {
	text := strings.TrimSpace(comment)
	if !strings.HasPrefix(text, familyPrefix) {
		return nil, false, false, nil
	}
	var name, payload string
	if fields {
		count := 0
		for field := range strings.FieldsSeq(text) {
			count++
			switch count {
			case 1:
				name = field
			case 2:
				payload = field
			default:
				return nil, true, false, nil
			}
		}
		if count != 2 || name != kind {
			return nil, true, false, nil
		}
	} else {
		var ok bool
		name, payload, ok = strings.Cut(text, " ")
		if !ok || name != kind {
			return nil, true, false, nil
		}
	}
	data, err = base64.StdEncoding.Strict().DecodeString(payload)
	return data, true, true, err
}

// DecodeStrict unmarshals data into out, rejecting unknown fields and trailing data.
func DecodeStrict(data []byte, out any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return err
	}
	_, err := decoder.Token()
	if err == io.EOF {
		return nil
	}
	if err != nil {
		return err
	}
	return errTrailingJSON
}
