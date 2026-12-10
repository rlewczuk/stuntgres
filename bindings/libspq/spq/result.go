package spq

import "strings"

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
