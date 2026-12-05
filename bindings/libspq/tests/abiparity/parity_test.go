// Package abiparity checks the hand-written copies of the libspq C ABI against the
// public headers: libspq-compat.h, the CPython ctypes table and enums, and the
// private JDBC JNI header. The bindings also load libpq under its original names.
//
// Parity means:
//   - libspq-fe.h and libspq-ext.h are the ABI.
//   - libspq-compat.h maps every name of libspq-fe.h from its libpq spelling (the
//     naming rule of docs/LIBSPQ.md section 2), plus LIBPQ_HAS_* feature macros.
//   - A binding declares a subset of the functions and enumerators; each one exists
//     with the same value and prototype, spelled in the binding's language. An
//     IntEnum of the cpython binding has all members of its C enum.
//   - A function of libspq-ext.h is optional in each binding, and a function that
//     both bindings declare is optional in both or in neither.
package abiparity

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

const (
	feHeader     = "../../include/libspq-fe.h"
	extHeader    = "../../include/libspq-ext.h"
	compatHeader = "../../include/libspq-compat.h"
	pyFFI        = "../../../cpython/stuntgres/pq/_ffi.py"
	pyEnums      = "../../../cpython/stuntgres/pq/_enums.py"
	jniHeader    = "../../../jdbc/src/main/c/sjni.h"
)

// Parsing and comparison use the same sink in checkout tests and isolated drift
// witnesses. Only the checkout tests load fixture files.
type diagnostics interface {
	Errorf(format string, args ...any)
}

type diagnosticLog []string

func (d *diagnosticLog) Errorf(format string, args ...any) {
	*d = append(*d, fmt.Sprintf(format, args...))
}

func assertDiagnostic(t *testing.T, got diagnosticLog, want string) {
	t.Helper()
	if want == "" && len(got) == 0 {
		return
	}
	if want != "" {
		for _, line := range got {
			if strings.Contains(line, want) {
				return
			}
		}
	}
	t.Errorf("diagnostics: want %q, got %q", want, []string(got))
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return src
}

func loadABI(t *testing.T) *abi {
	t.Helper()
	return parseABI(t, read(t, feHeader), read(t, extHeader))
}

// pyEnumPrefixes maps each IntEnum of _enums.py to the prefix of its libspq
// constants; Format has no C counterpart.
var pyEnumPrefixes = map[string]string{
	"ConnStatus":        "SPQ_CONNECTION_",
	"PollingStatus":     "SPGRES_POLLING_",
	"ExecStatus":        "SPGRES_",
	"TransactionStatus": "SPQTRANS_",
	"Ping":              "SPQPING_",
	"DiagnosticField":   "SPG_DIAG_",
	"Format":            "",
}

// pyCallbacks maps the CFUNCTYPE names of _ffi.py to libspq callback typedefs.
var pyCallbacks = map[string]string{"NoticeReceiver": "SPQnoticeReceiver"}

// jniEnumPrefixes maps the enumerator prefixes of sjni.h to libspq prefixes; an
// empty value marks a group private to the shim (sjni_check.c ties it to Java).
var jniEnumPrefixes = map[string]string{
	"SJNI_CONNECTION_": "SPQ_CONNECTION_",
	"SJNI_POLLING_":    "SPGRES_POLLING_",
	"SJNI_RES_":        "SPGRES_",
	"SJNI_TRANS_":      "SPQTRANS_",
	"SJNI_KIND_":       "",
	"SJNI_FEATURE_":    "",
}

// jniTypes maps the type names of sjni.h to libspq type names.
var jniTypes = map[string]string{
	"sjni_pgconn":          "SPGconn",
	"sjni_pgresult":        "SPGresult",
	"sjni_pgcancel":        "SPGcancel",
	"sjni_pgnotify":        "SPGnotify",
	"sjni_notice_receiver": "SPQnoticeReceiver",
	"sjni_oid":             "SPQOid",
}

// These escaping calls return native allocations that _escaping.py copies and
// passes to PQfreemem (docs/LIBSPQ.md §5.8). String contents alone are not enough.
var pyOwnedReturns = map[string]bool{
	"PQescapeLiteral":    true,
	"PQescapeIdentifier": true,
	"PQescapeByteaConn":  true,
	"PQescapeBytea":      true,
	"PQunescapeBytea":    true,
}

func TestCompatNames(t *testing.T) {
	checkCompatNames(t, loadABI(t), parseCompat(t, read(t, compatHeader)))
}

func checkCompatNames(t diagnostics, a *abi, defines []compatDefine) {
	mapped := map[string]bool{}
	for _, def := range defines {
		libpq, target := def.name, def.replacement
		switch {
		case libpq == "LIBSPQ_COMPAT_H":
		case strings.HasPrefix(libpq, "LIBPQ_HAS_"):
			if target != "1" {
				t.Errorf("libspq-compat.h: feature macro %s is %q, want 1", libpq, target)
			}
		case !a.names[target]:
			t.Errorf("libspq-compat.h: %s maps to %s, which libspq-fe.h does not declare", libpq, target)
		case libspqName(libpq) != target:
			t.Errorf("libspq-compat.h: %s maps to %s, the naming rule gives %s", libpq, target, libspqName(libpq))
		default:
			mapped[target] = true
		}
	}
	for _, name := range sortedKeys(a.names) {
		if !mapped[name] {
			t.Errorf("libspq-compat.h: no libpq name maps to %s of libspq-fe.h", name)
		}
	}
}

func TestCPythonFunctions(t *testing.T) {
	checkCPythonFunctions(t, loadABI(t), parsePyFFI(t, read(t, pyFFI)))
}

func checkCPythonFunctions(t diagnostics, a *abi, py *pyFFICopy) {
	for _, d := range py.decls {
		name := pySymbolName(d.name)
		want, ok := a.funcs[name]
		// Invert only the export family's added S/s; libpq uses d.name verbatim.
		// The broader compatibility naming rule below supplies a hint, not a match.
		if !strings.HasPrefix(name, "SPQ") && !strings.HasPrefix(name, "spg_") {
			hint := libspqName(d.name)
			if _, found := a.funcs[hint]; found {
				t.Errorf("_ffi.py %s: runtime symbol mismatch: libspq looks up %s, want %s; libpq looks up %s, want %s",
					d.name, name, hint, d.name, hint[1:])
			} else {
				t.Errorf("_ffi.py %s: runtime symbol mismatch: libspq looks up %s, libpq looks up %s", d.name, name, d.name)
			}
			continue
		}
		if !ok {
			t.Errorf("_ffi.py %s: %s is not declared in libspq-fe.h or libspq-ext.h", d.name, name)
			continue
		}
		if a.ext[name] && d.required {
			t.Errorf("_ffi.py %s: an SPQX extension must be OPTIONAL", d.name)
		}
		if pyOwnedReturns[d.name] && !py.addressPreserving(d.proto.ret) {
			t.Errorf("_ffi.py %s: restype %s must preserve the allocation address for PQfreemem", d.name, d.proto.ret)
		}
		for _, diff := range py.diff(a, d.proto, want) {
			t.Errorf("_ffi.py %s: %s", d.name, diff)
		}
	}
	for name, c := range pyCallbacks {
		got, ok := py.callbacks[name]
		if !ok {
			t.Errorf("_ffi.py: CFUNCTYPE %s not found", name)
			continue
		}
		want, ok := a.callbacks[c]
		if !ok {
			t.Errorf("_ffi.py %s: libspq-fe.h has no callback %s", name, c)
			continue
		}
		for _, diff := range py.diff(a, got, want) {
			t.Errorf("_ffi.py %s (%s): %s", name, c, diff)
		}
	}
}

func TestCPythonStructs(t *testing.T) {
	checkCPythonStructs(t, loadABI(t), parsePyFFI(t, read(t, pyFFI)))
}

func checkCPythonStructs(t diagnostics, a *abi, py *pyFFICopy) {
	if len(py.structs) == 0 {
		t.Errorf("_ffi.py: no Structure classes found")
	}
	for class, got := range py.structs {
		c := libspqName(strings.TrimSuffix(class, "_struct"))
		want, ok := a.structs[c]
		if !ok {
			t.Errorf("_ffi.py %s: libspq-fe.h has no struct %s", class, c)
			continue
		}
		if len(got.names) != len(want.names) {
			t.Errorf("_ffi.py %s: %d fields, %s has %d", class, len(got.names), c, len(want.names))
			continue
		}
		for i := range got.names {
			if got.names[i] != want.names[i] || !py.fits(a, got.types[i], a.resolve(want.types[i])) {
				t.Errorf("_ffi.py %s: field %d (%s, %s), %s has %s %s",
					class, i+1, got.names[i], got.types[i], c, spell(want.types[i]), want.names[i])
			}
		}
	}
}

func TestCPythonEnums(t *testing.T) {
	checkCPythonEnums(t, loadABI(t), parsePyEnums(t, read(t, pyEnums)))
}

func checkCPythonEnums(t diagnostics, a *abi, enums map[string]map[string]int) {
	for _, class := range sortedKeys(enums) {
		prefix, ok := pyEnumPrefixes[class]
		if !ok {
			t.Errorf("_enums.py %s: not listed in pyEnumPrefixes of this test", class)
			continue
		}
		if prefix == "" {
			continue
		}
		got, want := enums[class], a.group(prefix)
		for _, name := range sortedKeys(want) {
			v, ok := got[name]
			switch {
			case !ok:
				t.Errorf("_enums.py %s: lacks %s (%s%s)", class, name, prefix, name)
			case v != want[name]:
				t.Errorf("_enums.py %s.%s = %d, %s%s = %d", class, name, v, prefix, name, want[name])
			}
		}
		for _, name := range sortedKeys(got) {
			if _, ok := want[name]; !ok {
				t.Errorf("_enums.py %s.%s: libspq-fe.h has no %s%s", class, name, prefix, name)
			}
		}
	}
}

func TestJNIFunctions(t *testing.T) {
	checkJNIFunctions(t, loadABI(t), parseJNI(t, read(t, jniHeader)))
}

func checkJNIFunctions(t diagnostics, a *abi, jni *jniHeaderCopy) {
	for _, f := range jni.funcs {
		name := "SPQ" + f.member
		want, ok := a.funcs[name]
		if !ok {
			t.Errorf("sjni.h %s: %s is not declared in libspq-fe.h or libspq-ext.h", f.member, name)
			continue
		}
		if a.ext[name] && f.required {
			t.Errorf("sjni.h %s: an SPQX extension must be in SJNI_OPTIONAL_FUNCTIONS", f.member)
		}
		for _, diff := range a.diff(f.proto, want, jniType) {
			t.Errorf("sjni.h %s: %s", f.member, diff)
		}
	}
	for _, jniName := range sortedKeys(jniTypes) {
		c := jniTypes[jniName]
		gotCallback, jniCallback := jni.callbacks[jniName]
		wantCallback, cCallback := a.callbacks[c]
		switch {
		case jniCallback != cCallback:
			t.Errorf("sjni.h %s: callback declaration missing from one side (libspq-fe.h %s)", jniName, c)
		case jniCallback:
			for _, diff := range a.diff(gotCallback, wantCallback, jniType) {
				t.Errorf("sjni.h %s (%s): %s", jniName, c, diff)
			}
		}
		gotScalar, jniScalar := jni.scalars[jniName]
		_, cScalar := a.scalars[c]
		if cScalar && !jniScalar {
			t.Errorf("sjni.h %s: no scalar typedef corresponding to libspq-fe.h %s", jniName, c)
		}
		if jniScalar && spell(gotScalar) != spell(a.resolve(cType{c})) {
			t.Errorf("sjni.h %s: %s, %s is %s", jniName, spell(gotScalar), c, spell(a.resolve(cType{c})))
		}
		got, jniStruct := jni.structs[jniName]
		want, cStruct := a.structs[c]
		if jniStruct != cStruct {
			t.Errorf("sjni.h %s: struct definition missing from one side (libspq-fe.h %s)", jniName, c)
			continue
		}
		if !jniStruct {
			continue
		}
		if len(got.names) != len(want.names) {
			t.Errorf("sjni.h %s: %d fields, %s has %d", jniName, len(got.names), c, len(want.names))
			continue
		}
		for i := range got.names {
			if got.names[i] != want.names[i] || spell(a.resolve(jniType(got.types[i]))) != spell(a.resolve(want.types[i])) {
				t.Errorf("sjni.h %s: field %d %s %s, %s has %s %s",
					jniName, i+1, spell(got.types[i]), got.names[i], c, spell(want.types[i]), want.names[i])
			}
		}
	}
}

func TestJNIEnums(t *testing.T) {
	checkJNIEnums(t, loadABI(t), parseJNI(t, read(t, jniHeader)))
}

func checkJNIEnums(t diagnostics, a *abi, jni *jniHeaderCopy) {
	for _, name := range sortedKeys(jni.enumerators) {
		prefix, rest := "", ""
		for p := range jniEnumPrefixes {
			if r, ok := strings.CutPrefix(name, p); ok {
				prefix, rest = p, r
			}
		}
		target, ok := jniEnumPrefixes[prefix]
		switch {
		case !ok:
			t.Errorf("sjni.h %s: no prefix of jniEnumPrefixes of this test", name)
		case target == "":
		case !a.hasConst(target + rest):
			t.Errorf("sjni.h %s: libspq-fe.h has no %s%s", name, target, rest)
		case a.consts[target+rest] != jni.enumerators[name]:
			t.Errorf("sjni.h %s = %d, %s%s = %d", name, jni.enumerators[name], target, rest, a.consts[target+rest])
		}
	}
	want := a.group("SPG_DIAG_")
	for _, name := range sortedKeys(want) {
		if got, ok := jni.diagFields[name]; !ok || got != want[name] {
			t.Errorf("sjni.h SJNI_DIAG_FIELDS %s: %q, SPG_DIAG_%s is %q", name, rune(got), name, rune(want[name]))
		}
	}
	for _, name := range sortedKeys(jni.diagFields) {
		if _, ok := want[name]; !ok {
			t.Errorf("sjni.h SJNI_DIAG_FIELDS %s: libspq-fe.h has no SPG_DIAG_%s", name, name)
		}
	}
}

func TestOptionalAgreement(t *testing.T) {
	checkOptionalAgreement(t, parsePyFFI(t, read(t, pyFFI)), parseJNI(t, read(t, jniHeader)))
}

func checkOptionalAgreement(t diagnostics, py *pyFFICopy, jni *jniHeaderCopy) {
	required := map[string]bool{}
	for _, d := range py.decls {
		required[pySymbolName(d.name)] = d.required
	}
	for _, f := range jni.funcs {
		if r, ok := required["SPQ"+f.member]; ok && r != f.required {
			t.Errorf("SPQ%s: required=%v in _ffi.py, %v in sjni.h", f.member, r, f.required)
		}
	}
}
