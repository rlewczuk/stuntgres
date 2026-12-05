package abiparity

import (
	"strings"
	"testing"
)

func TestCorrectedJNIFunctionRows(t *testing.T) {
	const fe = `
SPQ_API extern int SPQlibVersion(void);
SPQ_API extern int SPQgetlength(const SPGresult *res, int tup_num, int field_num);
SPQ_API extern int SPQsetChunkedRowsMode(SPGconn *conn, int chunkSize);
`
	const ext = `SPQ_API extern int SPQXreset(SPGconn *conn);`
	const valid = `
#define SJNI_REQUIRED_FUNCTIONS(X) \
	X(libVersion,int,(void)) \
	X(getlength,int,(const sjni_pgresult *res,int tup_num,int field_num))
#define SJNI_OPTIONAL_FUNCTIONS(X) \
	X(Xreset,int,(sjni_pgconn *conn)) \
	X(setChunkedRowsMode,int,(sjni_pgconn *conn,int chunkSize))
#define SJNI_DIAG_FIELDS(X) \
	X(SEVERITY,'S') \
	X(SQLSTATE,'C')
`
	for _, tc := range []struct{ name, from, to, want string }{
		{name: "compact rows"},
		{
			name: "wrong return", from: "X(getlength,int,", to: "X(getlength,unsigned short,",
			want: "sjni.h getlength: returns unsigned short, the header int",
		},
		{
			name: "unsupported required row", from: "X(getlength,int,(const sjni_pgresult *res,int tup_num,int field_num))",
			to:   "X(getlength,int,(const sjni_pgresult *res,int tup_num,int field_num),extra)",
			want: "sjni.h SJNI_REQUIRED_FUNCTIONS getlength: unsupported function row",
		},
		{
			name: "unsupported optional row", from: "X(Xreset,int,(sjni_pgconn *conn))",
			to:   "X(Xreset,int,sjni_pgconn *conn)",
			want: "sjni.h SJNI_OPTIONAL_FUNCTIONS Xreset: unsupported function row",
		},
		{
			name: "unsupported diagnostic row", from: "X(SEVERITY,'S')", to: `X(SEVERITY,"S")`,
			want: "sjni.h SJNI_DIAG_FIELDS SEVERITY: unsupported diagnostic row",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var d diagnosticLog
			a := parseABI(&d, []byte(fe), []byte(ext))
			src := replaceCDeclaration(t, valid, tc.from, tc.to)
			checkJNIFunctions(&d, a, parseJNI(&d, src))
			assertDiagnostic(t, d, tc.want)
		})
	}
}

func TestCorrectedCompatFeatureMacros(t *testing.T) {
	const fe = `SPQ_API extern int SPQgetlength(const SPGresult *res, int tup_num, int field_num);`
	const define = `LIBPQ_HAS_CLOSE_PREPARED 1`
	const valid = `
#define LIBPQ_HAS_CLOSE_PREPARED 1
#define PQgetlength SPQgetlength
`
	for _, tc := range []struct{ name, replacement, want string }{
		{name: "integer one", replacement: define},
		{name: "comments and continuation", replacement: "LIBPQ_HAS_CLOSE_PREPARED/**/\\\n\t1 /* supported */"},
		{
			name: "full expression", replacement: "LIBPQ_HAS_CLOSE_PREPARED (0 + 0)",
			want: `libspq-compat.h: feature macro LIBPQ_HAS_CLOSE_PREPARED is "(0 + 0)", want 1`,
		},
		{
			name: "empty replacement", replacement: "LIBPQ_HAS_CLOSE_PREPARED",
			want: `libspq-compat.h: feature macro LIBPQ_HAS_CLOSE_PREPARED is "", want 1`,
		},
		{
			name: "unsupported function-like definition", replacement: "LIBPQ_HAS_CLOSE_PREPARED(x) 1",
			want: "libspq-compat.h LIBPQ_HAS_CLOSE_PREPARED: unsupported function-like macro",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var d diagnosticLog
			a := parseABI(&d, []byte(fe), nil)
			src := replaceCDeclaration(t, valid, define, tc.replacement)
			checkCompatNames(&d, a, parseCompat(&d, src))
			assertDiagnostic(t, d, tc.want)
		})
	}
}

func replaceCDeclaration(t *testing.T, src, old, new string) []byte {
	t.Helper()
	if old == "" {
		return []byte(src)
	}
	if strings.Count(src, old) != 1 {
		t.Fatalf("expected one C declaration containing %q", old)
	}
	return []byte(strings.Replace(src, old, new, 1))
}

func TestCorrectedJNITypeRows(t *testing.T) {
	const fe = `
typedef unsigned int SPQOid;
typedef void (*SPQnoticeReceiver)(void *arg, const SPGresult *res);
typedef struct spgNotify { int be_pid; } SPGnotify;
`
	const valid = `
typedef unsigned int sjni_oid;
typedef void (*sjni_notice_receiver)(void *arg, const sjni_pgresult *res);
typedef struct sjni_notice { int len; char data[]; } sjni_notice;
typedef struct sjni_pgnotify { int be_pid; } sjni_pgnotify;
#define SJNI_REQUIRED_FUNCTIONS(X)
#define SJNI_OPTIONAL_FUNCTIONS(X)
#define SJNI_DIAG_FIELDS(X)
`
	for _, tc := range []struct{ name, from, to, want string }{
		{name: "plain declarations"},
		{
			name: "private flexible array whitespace", from: "char data[];", to: "char data[ ];",
		},
		{
			name: "private nested aggregate", from: "int len;", to: "struct { int len; } meta;",
		},
		{
			name: "cyclic JNI scalar", from: "unsigned int sjni_oid;", to: "sjni_oid sjni_oid;",
			want: "sjni.h sjni_oid: cyclic scalar typedef",
		},
		{
			name: "unsupported scalar", from: "sjni_oid;", to: "sjni_oid[2];",
			want: `sjni.h: unsupported type declaration "typedef unsigned int sjni_oid[2];"`,
		},
		{
			name: "unsupported callback parameter", from: "sjni_pgresult *res", to: "sjni_pgresult *res[1]",
			want: `sjni.h: unsupported type declaration "typedef void (*sjni_notice_receiver)(void *arg, const sjni_pgresult *res[1]);"`,
		},
		{
			name: "unsupported struct field", from: "int be_pid;", to: "int be_pid:16;",
			want: `sjni.h sjni_pgnotify: unsupported field "int be_pid:16"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var d diagnosticLog
			a := parseABI(&d, []byte(fe), nil)
			src := replaceCDeclaration(t, valid, tc.from, tc.to)
			checkJNIFunctions(&d, a, parseJNI(&d, src))
			assertDiagnostic(t, d, tc.want)
		})
	}
}

func TestCorrectedCScalarAliases(t *testing.T) {
	const fe = `
typedef unsigned int oid_base;
typedef const struct oid_storage *oid_storage;
typedef oid_base SPQOid;
SPQ_API extern SPQOid SPQftype(const SPGresult *res, int field_num);
`
	const jni = `
typedef unsigned int sjni_oid;
#define SJNI_REQUIRED_FUNCTIONS(X) X(ftype, sjni_oid, (const sjni_pgresult *res, int field_num))
#define SJNI_OPTIONAL_FUNCTIONS(X)
#define SJNI_DIAG_FIELDS(X)
`
	for _, tc := range []struct{ name, from, to, want string }{
		{name: "resolves alias chain"},
		{
			name: "direct cycle", from: "oid_base SPQOid;", to: "SPQOid SPQOid;",
			want: "libspq-fe.h SPQOid: cyclic scalar typedef",
		},
		{
			name: "indirect cycle", from: "unsigned int oid_base;", to: "SPQOid oid_base;",
			want: "libspq-fe.h SPQOid: cyclic scalar typedef",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var d diagnosticLog
			src := replaceCDeclaration(t, fe, tc.from, tc.to)
			a := parseABI(&d, src, nil)
			checkJNIFunctions(&d, a, parseJNI(&d, []byte(jni)))
			assertDiagnostic(t, d, tc.want)
		})
	}
}
