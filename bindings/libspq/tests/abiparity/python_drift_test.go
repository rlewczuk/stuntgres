package abiparity

import (
	"bytes"
	"testing"
)

// Keep the isolated witnesses independent of the tracked inputs: the baseline
// fault proof exercises the whole package with several checkout inputs drifted.
const pythonWitnessFFI = `
from ctypes import CFUNCTYPE, POINTER, c_char_p, c_int, c_size_t, c_void_p
from typing import Any, NamedTuple

P = c_void_p
S = c_char_p
I = c_int
Z = c_size_t
NoticeReceiver = CFUNCTYPE(None, P, P)
REQUIRED, OPTIONAL = True, False
RELEASED, HELD = "released", "held"

class Decl(NamedTuple):
    name: str
    restype: Any
    argtypes: tuple[Any, ...]
    required: bool = REQUIRED
    gil: str = RELEASED

DECLARATIONS: tuple[Decl, ...] = (
    Decl("PQconnectdb", P, (S,)),
    Decl("PQconnectStart", P, (S,)),
    Decl("PQerrorMessage", S, (P,)),
    Decl("PQescapeLiteral", P, (P, S, Z)),
    Decl("PQXversion", S, (), OPTIONAL),
    Decl("PQXreset", I, (P,), OPTIONAL),
)
`

func pythonWitnessABI(t *testing.T) *abi {
	t.Helper()
	const fe = `
typedef void (*SPQnoticeReceiver) (void *arg, const SPGresult *res);
SPQ_API extern SPGconn *SPQconnectdb(const char *conninfo);
SPQ_API extern SPGconn *SPQconnectStart(const char *conninfo);
SPQ_API extern char *SPQerrorMessage(const SPGconn *conn);
SPQ_API extern char *SPQescapeLiteral(SPGconn *conn, const char *str, size_t len);
`
	const ext = `
SPQ_API extern const char *SPQXversion(void);
SPQ_API extern int SPQXreset(SPGconn *conn);
`
	return parseABI(t, []byte(fe), []byte(ext))
}

func mutatePythonFFI(t *testing.T, src []byte, old, new string) []byte {
	t.Helper()
	if n := bytes.Count(src, []byte(old)); n != 1 {
		t.Fatalf("_ffi.py: mutation target %q occurs %d times, want one", old, n)
	}
	return bytes.Replace(src, []byte(old), []byte(new), 1)
}

func TestCorrectedPythonRuntimeNames(t *testing.T) {
	a := pythonWitnessABI(t)
	src := []byte(pythonWitnessFFI)
	t.Run("libpq spelling and optional extension convention", func(t *testing.T) {
		var d diagnosticLog
		checkCPythonFunctions(&d, a, parsePyFFI(&d, src))
		assertDiagnostic(t, d, "")
	})
	t.Run("unprefixed declaration", func(t *testing.T) {
		var d diagnosticLog
		candidate := mutatePythonFFI(t, src, `Decl("PQconnectdb",`, `Decl("connectdb",`)
		checkCPythonFunctions(&d, a, parsePyFFI(&d, candidate))
		assertDiagnostic(t, d, "_ffi.py connectdb: runtime symbol mismatch: libspq looks up sconnectdb, want SPQconnectdb; libpq looks up connectdb, want PQconnectdb")
	})
	t.Run("unsupported row cannot disappear", func(t *testing.T) {
		var parsed, funcs diagnosticLog
		candidate := mutatePythonFFI(t, src, `Decl("PQconnectdb", P, (S,)),`, `make_decl("PQconnectdb", P, (S,)),`)
		checkCPythonFunctions(&funcs, a, parsePyFFI(&parsed, candidate))
		assertDiagnostic(t, parsed, `_ffi.py DECLARATIONS row 1: unsupported declaration make_decl("PQconnectdb"`)
		assertDiagnostic(t, funcs, "")
	})
}

func TestCorrectedPythonRequiredFlags(t *testing.T) {
	a := pythonWitnessABI(t)
	const jniInput = `
#define SJNI_REQUIRED_FUNCTIONS(X) \
    X(connectStart, sjni_pgconn *, (const char *conninfo))
#define SJNI_OPTIONAL_FUNCTIONS(X) \
    X(Xreset, int, (sjni_pgconn *conn))
#define SJNI_DIAG_FIELDS(X) \
    X(SQLSTATE, 'C')
`
	jni := parseJNI(t, []byte(jniInput))
	src := []byte(pythonWitnessFFI)
	const flags = "REQUIRED, OPTIONAL = True, False"
	const defaultField = "required: bool = REQUIRED"
	for _, tc := range []struct {
		name, old, new    string
		parse, funcs, jni string
	}{
		{name: "standard assignments and default"},
		{
			name: "optional assignment is true", old: flags, new: "REQUIRED, OPTIONAL = True, True",
			funcs: "_ffi.py PQXversion: an SPQX extension must be OPTIONAL",
			jni:   "SPQXreset: required=true in _ffi.py, false in sjni.h",
		},
		{
			name: "different class default", old: defaultField, new: "required: bool = OPTIONAL",
			jni: "SPQconnectStart: required=false in _ffi.py, true in sjni.h",
		},
		{
			name: "individual boolean assignments with aliases", old: flags,
			new: "ALWAYS = True\nNEVER = False\nREQUIRED = ALWAYS\nOPTIONAL = NEVER",
		},
		{
			name: "keyword flag uses source assignment", old: `Decl("PQXreset", I, (P,), OPTIONAL)`,
			new: `Decl("PQXreset", I, (P,), required=OPTIONAL)`,
		},
		{
			name: "keyword flag is required", old: `Decl("PQXreset", I, (P,), OPTIONAL)`,
			new:   `Decl("PQXreset", I, (P,), required=True)`,
			funcs: "_ffi.py PQXreset: an SPQX extension must be OPTIONAL",
			jni:   "SPQXreset: required=true in _ffi.py, false in sjni.h",
		},
		{
			name: "class default captured before reassignment", old: "\n\nDECLARATIONS:",
			new: "\n\nREQUIRED = False\n\nDECLARATIONS:",
		},
		{
			name: "unbound class default", old: defaultField, new: "required: bool = MISSING",
			parse: "_ffi.py Decl.required: unsupported or unresolved boolean MISSING",
		},
		{
			name: "unsupported explicit expression", old: `Decl("PQXreset", I, (P,), OPTIONAL)`,
			new:   `Decl("PQXreset", I, (P,), required=not REQUIRED)`,
			parse: "_ffi.py PQXreset.required: unsupported or unresolved boolean",
		},
		{
			name: "duplicate explicit flag", old: `Decl("PQXreset", I, (P,), OPTIONAL)`,
			new:   `Decl("PQXreset", I, (P,), OPTIONAL, required=True)`,
			parse: "_ffi.py PQXreset: duplicate Decl field required",
		},
		{
			name: "unknown flag field", old: `Decl("PQXreset", I, (P,), OPTIONAL)`,
			new:   `Decl("PQXreset", I, (P,), requird=OPTIONAL)`,
			parse: "_ffi.py PQXreset: unknown Decl field requird",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := src
			if tc.old != "" {
				candidate = mutatePythonFFI(t, src, tc.old, tc.new)
			}
			var parsed, funcs, overlap diagnosticLog
			py := parsePyFFI(&parsed, candidate)
			checkCPythonFunctions(&funcs, a, py)
			checkOptionalAgreement(&overlap, py, jni)
			assertDiagnostic(t, parsed, tc.parse)
			assertDiagnostic(t, funcs, tc.funcs)
			assertDiagnostic(t, overlap, tc.jni)
		})
	}
}

func TestCorrectedPythonDeclarationImports(t *testing.T) {
	a := pythonWitnessABI(t)
	src := []byte(pythonWitnessFFI)
	for _, tc := range []struct {
		name, old, new, want string
	}{
		{
			name: "converting ctypes type disguised as an owned pointer",
			old:  "c_size_t, c_void_p",
			new:  "c_size_t, c_char_p as c_void_p",
			want: "_ffi.py: unsupported import binding c_char_p as c_void_p in from ctypes import",
		},
		{
			name: "import rebinds the required default",
			old:  "class Decl(NamedTuple):",
			new:  "from typing import TYPE_CHECKING as REQUIRED\n\nclass Decl(NamedTuple):",
			want: "_ffi.py: unsupported import binding TYPE_CHECKING as REQUIRED in from typing import",
		},
		{
			name: "allowlisted import overwrites a flag",
			old:  "REQUIRED, OPTIONAL = True, False",
			new:  "threading = False\nimport threading\nREQUIRED, OPTIONAL = True, threading",
			want: "_ffi.py threading: import overwrites a declaration binding",
		},
		{
			name: "allowlisted import overwrites a ctypes alias",
			old:  "P = c_void_p",
			new:  "e = c_void_p\nfrom .. import errors as e\nP = e",
			want: "_ffi.py e: import overwrites a declaration binding",
		},
		{
			name: "same name from an unknown provider",
			old:  ", c_void_p",
			new:  "\nfrom other_types import c_void_p",
			want: "_ffi.py: unsupported import binding c_void_p in from other_types import",
		},
		{
			name: "missing scalar import",
			old:  ", c_void_p",
			want: "_ffi.py P: unsupported or unresolved assignment c_void_p",
		},
		{
			name: "missing callback constructor import",
			old:  "CFUNCTYPE, ",
			want: "_ffi.py NoticeReceiver: unsupported or unresolved assignment CFUNCTYPE",
		},
		{
			name: "qualified name with module import",
			old:  "P = c_void_p",
			new:  "import ctypes\nP = ctypes.c_void_p",
		},
		{
			name: "qualified name without module import",
			old:  "P = c_void_p",
			new:  "P = ctypes.c_void_p",
			want: "_ffi.py P: unsupported or unresolved assignment ctypes.c_void_p",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var parsed diagnosticLog
			py := parsePyFFI(&parsed, mutatePythonFFI(t, src, tc.old, tc.new))
			assertDiagnostic(t, parsed, tc.want)
			if tc.want == "" {
				var funcs diagnosticLog
				checkCPythonFunctions(&funcs, a, py)
				assertDiagnostic(t, funcs, "")
			}
		})
	}
}

func TestCorrectedPythonOwnedReturns(t *testing.T) {
	a := pythonWitnessABI(t)
	src := []byte(pythonWitnessFFI)
	const escape = `Decl("PQescapeLiteral", P,`
	const aliases = "\n\nDECLARATIONS:"
	for _, tc := range []struct {
		name, alias, ret string
		parse, ownership string
	}{
		{name: "address-preserving owned and converting borrowed returns"},
		{name: "void pointer alias", alias: "Owned = P", ret: "Owned"},
		{name: "typed pointer alias", alias: "from ctypes import c_char\nOwned = POINTER(c_char)", ret: "Owned"},
		{
			name: "converting ctypes type", ret: "c_char_p",
			ownership: "_ffi.py PQescapeLiteral: restype c_char_p must preserve the allocation address for PQfreemem",
		},
		{
			name: "converting alias chain", alias: "Text = S\nOwned = Text", ret: "Owned",
			ownership: "_ffi.py PQescapeLiteral: restype Owned must preserve the allocation address for PQfreemem",
		},
		{
			name: "unsupported ctypes factory", alias: "Owned = choose(P, S)", ret: "Owned",
			parse: "_ffi.py PQescapeLiteral.restype: unsupported or unresolved ctypes type Owned",
		},
		{
			name: "cyclic ctypes aliases", alias: "Owned = Text\nText = Owned", ret: "Owned",
			parse: "_ffi.py PQescapeLiteral.restype: unsupported or unresolved ctypes type Owned",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := src
			if tc.alias != "" {
				candidate = mutatePythonFFI(t, candidate, aliases, "\n\n"+tc.alias+aliases)
			}
			if tc.ret != "" {
				candidate = mutatePythonFFI(t, candidate, escape, `Decl("PQescapeLiteral", `+tc.ret+",")
			}
			var parsed, funcs diagnosticLog
			checkCPythonFunctions(&funcs, a, parsePyFFI(&parsed, candidate))
			assertDiagnostic(t, parsed, tc.parse)
			assertDiagnostic(t, funcs, tc.ownership)
			if tc.ownership != "" && len(funcs) != 1 {
				t.Errorf("the C pointer shape should still match, got %q", []string(funcs))
			}
		})
	}
}
