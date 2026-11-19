package spq

import (
	"encoding/binary"
	"strings"
)

// Result is an immutable command result, readable after its connection closes.
// Slices returned by its accessors are read-only and live as long as the result.
type Result struct {
	status     ExecStatus
	fields     []FieldDesc
	paramTypes []uint32
	cmdStatus  string
	binary     bool
	suspended  bool
	encoding   int
	rows       []byte
	ntuples    int
	errFields  []ErrorField
	errMsg     string
	errQuery   string
}

func newResult(status ExecStatus, encoding int) *Result {
	return &Result{status: status, encoding: encoding}
}

func (r *Result) setFields(fields []FieldDesc) {
	r.fields = fields
	r.binary = len(fields) > 0
	for _, f := range fields {
		if f.Format != 1 {
			r.binary = false
			break
		}
	}
}

func (r *Result) setParamTypes(types []uint32) { r.paramTypes = types }
func (r *Result) setBinary(b bool)             { r.binary = b }
func (r *Result) setSuspended()                { r.suspended = true }

func (r *Result) setCmdStatus(tag string) {
	if len(tag) > 63 {
		tag = tag[:63]
	}
	r.cmdStatus = tag
}

func (r *Result) setError(fields []ErrorField, message, query string) {
	r.errFields, r.errMsg, r.errQuery = fields, message, query
}

// appendRow retains a copy of a body already validated by CheckDataRow.
func (r *Result) appendRow(body []byte) {
	r.rows = append(r.rows, body...)
	r.ntuples++
}

func (r *Result) cloneMeta(status ExecStatus) *Result {
	return &Result{status: status, fields: r.fields, encoding: r.encoding, binary: r.binary}
}

func (r *Result) Status() ExecStatus { return r.status }

// ErrorMessage returns the stored message, or "" for a non-error result.
func (r *Result) ErrorMessage() string {
	if r.status == FatalError || r.status == NonfatalError {
		return r.errMsg
	}
	return ""
}

func (r *Result) ErrorField(code byte) (string, bool) { return field(r.errFields, code) }
func (r *Result) ErrorFields() []ErrorField           { return r.errFields }

// ErrorQuery returns the query text kept for LINE display.
func (r *Result) ErrorQuery() string { return r.errQuery }

func (r *Result) VerboseErrorMessage(v Verbosity, cv ContextVisibility) string {
	if r.status != FatalError && r.status != NonfatalError {
		return "PGresult is not an error result\n"
	}
	if len(r.errFields) != 0 {
		return FormatError(r.errFields, r.errQuery, r.encoding, r.status == FatalError, v, cv)
	}
	if r.errMsg != "" {
		return r.errMsg
	}
	return "no error message available\n"
}

func (r *Result) NTuples() int { return r.ntuples }
func (r *Result) NFields() int { return len(r.fields) }
func (r *Result) Binary() bool { return r.binary }

// Suspended reports whether execution stopped at its requested row limit.
func (r *Result) Suspended() bool { return r.suspended }

func (r *Result) Fields() []FieldDesc  { return r.fields }
func (r *Result) ParamTypes() []uint32 { return r.paramTypes }
func (r *Result) CmdStatus() string    { return r.cmdStatus }
func (r *Result) ClientEncoding() int  { return r.encoding }

// RowData returns the rows as the concatenation of their DataRow message bodies,
// NTuples of them. The C shim indexes it once.
func (r *Result) RowData() []byte { return r.rows }

// Value returns one value. It is for Go tests; C reads RowData.
// Missing coordinates and malformed bodies return nil, true, as does SQL NULL.
func (r *Result) Value(row, col int) (value []byte, null bool) {
	if row < 0 || row >= r.ntuples || col < 0 || col >= len(r.fields) {
		return nil, true
	}
	data := r.rows
	for ri := 0; ri <= row; ri++ {
		if len(data) < 2 {
			return nil, true
		}
		ncols := int(binary.BigEndian.Uint16(data[:2]))
		data = data[2:]
		if ncols != len(r.fields) {
			return nil, true
		}
		for ci := 0; ci < ncols; ci++ {
			if len(data) < 4 {
				return nil, true
			}
			n := int32(binary.BigEndian.Uint32(data[:4]))
			data = data[4:]
			if n == -1 {
				if ri == row && ci == col {
					return nil, true
				}
				continue
			}
			if n < 0 || uint64(n) > uint64(len(data)) {
				return nil, true
			}
			if ri == row && ci == col {
				return data[:int(n)], false
			}
			data = data[int(n):]
		}
	}
	return nil, true
}

// CmdTuples returns the row count as text; ok is false for an uninterpretable tag.
func (r *Result) CmdTuples() (count string, ok bool) {
	tag := r.cmdStatus
	switch {
	case strings.HasPrefix(tag, "INSERT "):
		tag = tag[7:]
		i := strings.IndexByte(tag, ' ')
		if i < 0 {
			return "", false
		}
		count = tag[i+1:]
	case strings.HasPrefix(tag, "SELECT "), strings.HasPrefix(tag, "DELETE "), strings.HasPrefix(tag, "UPDATE "):
		count = tag[7:]
	case strings.HasPrefix(tag, "FETCH "), strings.HasPrefix(tag, "MERGE "):
		count = tag[6:]
	case strings.HasPrefix(tag, "MOVE "), strings.HasPrefix(tag, "COPY "):
		count = tag[5:]
	default:
		return "", true
	}
	if count == "" {
		return "", false
	}
	for i := range count {
		if count[i] < '0' || count[i] > '9' {
			return "", false
		}
	}
	return count, true
}

// OidValue returns the INSERT OID, or zero when the tag has no valid OID.
func (r *Result) OidValue() uint32 {
	if !strings.HasPrefix(r.cmdStatus, "INSERT ") {
		return 0
	}
	token := r.cmdStatus[7:]
	if len(token) == 0 || token[0] < '0' || token[0] > '9' {
		return 0
	}
	// Match unsigned-long saturation on the LP64 reference before Oid truncation.
	const max = ^uint64(0)
	var oid uint64
	for i := range token {
		c := token[i]
		if c == ' ' {
			return uint32(oid)
		}
		if c < '0' || c > '9' {
			return 0
		}
		digit := uint64(c - '0')
		if oid > (max-digit)/10 {
			oid = max
		} else {
			oid = oid*10 + digit
		}
	}
	return uint32(oid)
}

// FieldNumber returns the first matching column index, or -1 when absent.
func (r *Result) FieldNumber(name string) int {
	if name == "" {
		return -1
	}
	for i := range name {
		if name[i] != '"' && (name[i] < 'A' || name[i] > 'Z') {
			continue
		}
		var folded strings.Builder
		folded.Grow(len(name))
		quoted := false
		for j := 0; j < len(name); j++ {
			c := name[j]
			if c == '"' {
				if quoted && j+1 < len(name) && name[j+1] == '"' {
					folded.WriteByte('"')
					j++
				} else {
					quoted = !quoted
				}
				continue
			}
			if !quoted && c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			folded.WriteByte(c)
		}
		name = folded.String()
		break
	}
	for i := range r.fields {
		if r.fields[i].Name == name {
			return i
		}
	}
	return -1
}

var resultStatusNames = [...]string{
	"PGRES_EMPTY_QUERY",
	"PGRES_COMMAND_OK",
	"PGRES_TUPLES_OK",
	"PGRES_COPY_OUT",
	"PGRES_COPY_IN",
	"PGRES_BAD_RESPONSE",
	"PGRES_NONFATAL_ERROR",
	"PGRES_FATAL_ERROR",
	"PGRES_COPY_BOTH",
	"PGRES_SINGLE_TUPLE",
	"PGRES_PIPELINE_SYNC",
	"PGRES_PIPELINE_ABORTED",
	"PGRES_TUPLES_CHUNK",
}

// ResStatus returns libpq's name for a status (SPQresStatus).
func ResStatus(status ExecStatus) string {
	if status < 0 || status >= ExecStatus(len(resultStatusNames)) {
		return "invalid ExecStatusType code"
	}
	return resultStatusNames[status]
}
