package pgsession

import (
	"context"
	"encoding/binary"
	"errors"

	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

const MaxMessageLength = (1 << 30) - 2

type TextCodec struct {
	encoding sqltype.ClientEncodingPolicy
	ready    bool
}

// Temporary exports, unexported in step 16.
func (c *TextCodec) Set(policy sqltype.ClientEncodingPolicy) { c.encoding, c.ready = policy, true }
func (c *TextCodec) Encoding() sqltype.ClientEncodingPolicy  { return c.encoding }

func (c *TextCodec) AppendText(ctx context.Context, body []byte, value string) ([]byte, error) {
	if !c.ready {
		return appendString(body, value), nil
	}
	start := len(body)
	body, err := c.encoding.Append(ctx, body, value)
	if err != nil {
		return body[:start], err
	}
	if len(body) >= MaxMessageLength-4 {
		return body[:start], &sqlstate.Error{Code: "54000", Message: "message exceeds maximum allowed length"}
	}
	return append(body, 0), nil
}

func (c *TextCodec) ErrorBody(err error, fatal bool) ([]byte, error) {
	d := Diagnostic(err)
	if d == nil {
		return nil, errors.New("cannot send a nil SQL error")
	}
	copy := *d
	if fatal {
		copy.Severity = "FATAL"
		copy.SeverityUnlocalized = "FATAL"
	}
	body, conversionErr := c.encodedDiagnostic(copy, "ERROR")
	if conversionErr == nil {
		return body, nil
	}
	// Discard the unsent original and report its conversion failure. This is
	// SQL diagnostic replacement, not a lossy serialization retry loop.
	replacement := replacementDiagnostic(conversionErr, copy)
	body, recursiveErr := c.encodedDiagnostic(replacement, "ERROR")
	if recursiveErr == nil {
		return body, nil
	}
	// A second failure while reporting a failure is actual depth-three error
	// recursion trouble. Only that mode may use per-high-byte ASCII fallback.
	return asciiDiagnostic(replacementDiagnostic(recursiveErr, replacement), "ERROR"), nil
}

func (c *TextCodec) NoticeBody(d sqlstate.Error) ([]byte, error) {
	return c.encodedDiagnostic(d, "NOTICE")
}

// Normal diagnostics are fallible and staged in full. A conversion failure
// replaces the original, clearing its context; only actual recursive trouble
// uses bytewise ASCII replacement. Pre-initialization output stays raw instead.
func (c *TextCodec) encodedDiagnostic(d sqlstate.Error, severity string) ([]byte, error) {
	if !c.ready {
		return DiagnosticBody(d, severity), nil
	}
	var body []byte
	for _, field := range diagnosticFields(d, severity) {
		if field.value == "" {
			continue
		}
		body = append(body, field.tag)
		var err error
		body, err = c.AppendText(context.Background(), body, field.value)
		if err != nil {
			return nil, err
		}
	}
	return append(body, 0), nil
}
func asciiDiagnostic(d sqlstate.Error, severity string) []byte {
	var body []byte
	for _, field := range diagnosticFields(d, severity) {
		if field.value == "" {
			continue
		}
		body = append(body, field.tag)
		for i := range len(field.value) {
			b := field.value[i]
			if b >= 128 {
				b = '?'
			}
			body = append(body, b)
		}
		body = append(body, 0)
	}
	return append(body, 0)
}

func replacementDiagnostic(err error, previous sqlstate.Error) sqlstate.Error {
	next := *Diagnostic(err)
	if previous.Severity == "FATAL" || previous.Severity == "PANIC" {
		next.Severity, next.SeverityUnlocalized = previous.Severity, previous.SeverityUnlocalized
	}
	return next
}

type diagnosticField struct {
	tag   byte
	value string
}

func diagnosticFields(d sqlstate.Error, defaultSeverity string) [18]diagnosticField {
	if d.Severity == "" {
		d.Severity = defaultSeverity
	}
	if d.SeverityUnlocalized == "" {
		d.SeverityUnlocalized = d.Severity
	}
	return [...]diagnosticField{
		{'S', d.Severity}, {'V', d.SeverityUnlocalized}, {'C', d.Code}, {'M', d.Message},
		{'D', d.Detail}, {'H', d.Hint}, {'P', d.Position}, {'p', d.InternalPosition},
		{'q', d.InternalQuery}, {'W', d.Context}, {'s', d.Schema}, {'t', d.Table},
		{'c', d.Column}, {'d', d.DataType}, {'n', d.Constraint}, {'F', d.File},
		{'L', d.Line}, {'R', d.Routine},
	}
}

func DiagnosticBody(d sqlstate.Error, defaultSeverity string) []byte {
	fields := diagnosticFields(d, defaultSeverity)
	size := 1
	for _, field := range fields {
		if field.value != "" {
			size += len(field.value) + 2
		}
	}
	body := make([]byte, 0, size)
	for _, field := range fields {
		if field.value != "" {
			body = append(body, field.tag)
			body = appendString(body, field.value)
		}
	}
	return append(body, 0)
}

func appendInt16(body []byte, value int16) []byte {
	return binary.BigEndian.AppendUint16(body, uint16(value))
}

func appendInt32(body []byte, value uint32) []byte {
	return binary.BigEndian.AppendUint32(body, value)
}

func appendString(body []byte, value string) []byte {
	body = append(body, value...)
	return append(body, 0)
}
