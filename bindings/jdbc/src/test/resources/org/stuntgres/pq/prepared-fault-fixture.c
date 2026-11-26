/* Private PREPARED proof link: forced includes observe only actual sites of the frozen owner,
 * the shared parameter loader, the shipped converter and utility; the default mode is the
 * ledger, the four entries and the controls. */
#include <dlfcn.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

#include "sjni.h"

/* Resource ordinals and the wire layout must match PreparedFaultFixture's decoder. */
enum resource { NONE, NAME, SQL, TYPES, VALUES, LENGTHS, ARENA, FORMATS, RESULT };

/* Typed hooks reached from the four force-included objects. */
void prepared_fixture_report(jclass cls);
void prepared_fixture_free(void *ptr, bool helper);
sjni_conn *prepared_fixture_conn_of(JNIEnv *env, jlong handle);
char *prepared_fixture_dup(JNIEnv *env, jbyteArray array, jsize *len);
void *prepared_fixture_alloc(JNIEnv *env, size_t size, const char *site);
void prepared_fixture_bytes(jsize start, jsize len, const jbyte *buf);
void prepared_fixture_ints(jsize start, jsize len, const jint *buf);
bool prepared_fixture_raised(void);
jobject prepared_fixture_convert(JNIEnv *env, sjni_conn *conn, sjni_pgresult *res);
bool prepared_fixture_guard(const char *site, bool raised);
void prepared_fixture_construct(jobject result);
const struct sjni_api *prepared_fixture_view(void);

#if !defined(PREPARED_FIXTURE_UTIL) && !defined(PREPARED_FIXTURE_RESULT) \
    && !defined(PREPARED_FIXTURE_PARAMS)
#include "org_stuntgres_pq_ConnPrepared.h"
/* The renamed frozen bodies keep their source JNIEXPORT; the link map localizes them. */
JNIEXPORT jobject JNICALL prepared_fixture_prepare(JNIEnv *, jclass, jlong, jbyteArray,
                                                   jbyteArray, jintArray);
JNIEXPORT jobject JNICALL prepared_fixture_exec(JNIEnv *, jclass, jlong, jbyteArray,
                                                jobjectArray, jintArray);
JNIEXPORT jobject JNICALL prepared_fixture_describe(JNIEnv *, jclass, jlong, jbyteArray);
JNIEXPORT jobject JNICALL prepared_fixture_close(JNIEnv *, jclass, jlong, jbyteArray);
#endif

#if defined(PREPARED_FIXTURE_UTIL)
/* sjni_util.c: the reporter lookup (:34). */
#define FindClass(env, name) FindClass(env, name), prepared_fixture_report(cls)
#elif defined(PREPARED_FIXTURE_RESULT)
/* sjni_result.c: private provider view, guard and constructor; each JNI call runs once. */
#define sjni_pq (*prepared_fixture_view())
#define ExceptionCheck(env) ExceptionCheck(env) ? prepared_fixture_guard(__func__, true) \
    : prepared_fixture_guard(__func__, false)
#define NewObject(...) NewObject(__VA_ARGS__); prepared_fixture_construct(result)
#elif defined(PREPARED_FIXTURE_PARAMS) || defined(PREPARED_FIXTURE_OWNER)
/* Allocations are named by their size expressions; a pending predicate is observed only
 * when it is true. */
#define sjni_alloc(env, size) prepared_fixture_alloc(env, size, #size)
#define GetIntArrayRegion(env, array, start, len, buf) \
    GetIntArrayRegion(env, array, start, len, buf), prepared_fixture_ints(start, len, buf)
#define ExceptionCheck(env) ExceptionCheck(env) && prepared_fixture_raised()
#if defined(PREPARED_FIXTURE_PARAMS)
/* sjni_params.c (integrated 5.5): the loader's sites; its frees are sjni_params_free's. */
#define free(ptr) prepared_fixture_free(ptr, true)
#define GetByteArrayRegion(env, array, start, len, buf) \
    GetByteArrayRegion(env, array, start, len, buf), prepared_fixture_bytes(start, len, buf)
#else
/* sjni_prepared.c (frozen 5.6 copy): every owner site of the four bodies. */
#define sjni_pq (*prepared_fixture_view())
#define free(ptr) prepared_fixture_free(ptr, false)
#define sjni_conn_of prepared_fixture_conn_of
#define sjni_dup_bytes prepared_fixture_dup
#define sjni_result_to_java prepared_fixture_convert
#define Java_org_stuntgres_pq_ConnPrepared_prepare0 prepared_fixture_prepare
#define Java_org_stuntgres_pq_ConnPrepared_execPrepared0 prepared_fixture_exec
#define Java_org_stuntgres_pq_ConnPrepared_describePrepared0 prepared_fixture_describe
#define Java_org_stuntgres_pq_ConnPrepared_closePrepared0 prepared_fixture_close
#endif
#else
#include "org_stuntgres_pq_PreparedFaultFixture.h"

/* Ordinals shared with PreparedFaultFixture.Action and PreparedFaultFixture.Entry. */
enum action {
    ENTER, ACQUIRE, COPY, FAULT, REPORT, DISPATCH, PROVIDER_NULL, PROVIDER_RESULT, HELPER_FREE,
    OWNER_FREE, CONVERT, GUARD, ASSEMBLE, CONSTRUCT, CLEAR, PENDING, RETURN
};
enum entry { PREPARE, EXEC, DESCRIBE, CLOSE, ENTRIES };
enum guard { UNCHECKED, CLEAN, RAISED };
enum { HEADER = 4, WIDTH = 4, ROWS = 32, COUNT = 4, ARENA_SIZE = 9, SCENARIOS = 28 };

/* The fixed statement, its name and the exact native argument vectors. */
static const char NAME_TEXT[] = "sg_prep", MIXED_SQL[] =
    "SELECT $1::int4+1 AS t,$2::int4+1 AS b,$3::text AS n,$4::text AS e";
static const char ARENA_BYTES[ARENA_SIZE] = { '4', '1', 0, 0, 0, 1, 0, 0, 0 };
static const int LENGTHS_WANT[COUNT] = { 2, 4, 0, 0 }, FORMATS_WANT[COUNT] = { 0, 1, 0, 0 };
static const sjni_oid TYPES_WANT[COUNT] = { 23, 23, 25, 25 };

/* Admission serializes intervals; live pointers stay in the owner thread's ledger. */
static atomic_bool admitted, foreign;
static jlong generation;
static _Thread_local struct interval {
    jlong wire[HEADER + WIDTH * ROWS], handle;
    struct slot { void *ptr; jlong token; size_t size; } live[RESULT + 1];
    sjni_pgconn *pg;
    JNIEnv *env;
    enum resource last;
    enum guard guard;
    int rows, tokens, entry, dups;
    bool invalid, failed, dispatched, converting, assembled, constructed;
} ledger;

static bool require(bool ok) { if (!ok) ledger.invalid = true; return ok; }

static void record(enum action action, enum resource resource, jlong token, jlong detail)
{
    if (!require(ledger.rows < ROWS)) return;
    jlong *row = ledger.wire + HEADER + WIDTH * ledger.rows++;
    row[0] = action, row[1] = resource, row[2] = token, row[3] = detail;
}

static void note(enum action action, enum resource resource, jlong detail)
{ record(action, resource, resource == NONE ? 0 : ledger.live[resource].token, detail); }

/* ExceptionOccurred is not the agent's occurrence-counted ExceptionCheck. */
static bool pending(JNIEnv *env)
{
    jthrowable exc = (*env)->ExceptionOccurred(env);
    if (exc != NULL) (*env)->DeleteLocalRef(env, exc);
    return exc != NULL;
}

static bool released(enum resource first, enum resource last)
{
    for (enum resource r = first; r <= last; r++) if (ledger.live[r].ptr != NULL) return false;
    return true;
}

/* Only a real successful acquisition takes the next token, whatever its address; VALUES
 * records its pointer slots, the other inputs their requested bytes. */
static void acquire(enum action a, enum resource r, void *ptr, size_t size)
{
    struct slot *slot = &ledger.live[r];
    size_t unit = r == VALUES ? sizeof(const char *) : 1;
    if (!require(ptr != NULL && slot->token == 0 && size % unit == 0)) return;
    *slot = (struct slot) { ptr, ++ledger.tokens, size };
    note(a, r, r == RESULT ? 0 : (jlong) (size / unit));
}

void prepared_fixture_report(jclass cls) /* the found class reference, or a silent lookup */
{ if (ledger.env != NULL) record(REPORT, NONE, 0, cls != NULL); }

/* Free a live matching input in its legal phase, then log; a NULL free is not a retirement.
 * sjni_params_free retires only parameter vectors; the owner frees name, SQL and types,
 * in execPrepared0 only after the helper has retired every parameter vector. */
void prepared_fixture_free(void *ptr, bool helper)
{
    enum action action = helper ? HELPER_FREE : OWNER_FREE;
    if (ledger.env == NULL || ptr == NULL) { free(ptr); return; }
    enum resource r = NAME;
    while (r < RESULT && ptr != ledger.live[r].ptr) r++;
    bool vector = r >= VALUES && r <= FORMATS;
    bool legal = r < RESULT && !ledger.converting && (ledger.dispatched || ledger.failed)
        && (action == HELPER_FREE ? vector : !vector && released(VALUES, FORMATS));
    /* A known invalid retirement is not forwarded, and nothing is swept later. */
    if (!require(legal)) return;
    free(ptr);
    ledger.live[r].ptr = NULL;
    note(action, r, 0);
}

sjni_conn *prepared_fixture_conn_of(JNIEnv *env, jlong handle)
{
    sjni_conn *conn = sjni_conn_of(env, handle);
    if (ledger.env != NULL) (void) require(env == ledger.env && ledger.rows == 1
        && conn != NULL && (intptr_t) conn == ledger.handle && conn->pg == ledger.pg);
    return conn;
}

/* The first copy is the statement name; only prepare0 copies the SQL second. The real
 * terminated copy at the actual destination is checked before its events. */
char *prepared_fixture_dup(JNIEnv *env, jbyteArray array, jsize *len)
{
    if (ledger.env == NULL) return sjni_dup_bytes(env, array, len);
    enum resource r = ledger.dups++ == 0 ? NAME : SQL;
    (void) require(env == ledger.env && len == NULL
        && (r == NAME ? ledger.tokens == 0 : ledger.entry == PREPARE && ledger.tokens == 1));
    char *copy = sjni_dup_bytes(env, array, len);
    const char *text = r == NAME ? NAME_TEXT : MIXED_SQL;
    size_t n = strlen(text);
    if (require(copy != NULL && memcmp(copy, text, n + 1) == 0)) {
        acquire(ACQUIRE, r, copy, n + 1);
        note(COPY, r, (jlong) n);
    }
    return copy;
}

void *prepared_fixture_alloc(JNIEnv *env, size_t size, const char *site)
{
    if (ledger.env == NULL) return sjni_alloc(env, size);
    enum resource r = strcmp(site, "total") == 0 ? ARENA
        : strstr(site, "*p->values") != NULL ? VALUES
        : strstr(site, "*p->lengths") != NULL ? LENGTHS
        : strstr(site, "*p->formats") != NULL ? FORMATS
        : strstr(site, "sizeof *types") != NULL ? TYPES : NONE;
    (void) require(env == ledger.env && r != NONE && ledger.live[NAME].ptr != NULL
        && !ledger.dispatched && !ledger.failed && (r == TYPES
            ? ledger.entry == PREPARE && ledger.live[SQL].ptr != NULL
            : ledger.entry == EXEC && (r == VALUES) == (ledger.live[VALUES].ptr == NULL)));
    void *ptr = sjni_alloc(env, size);
    if (r != NONE) acquire(ACQUIRE, r, ptr, size);
    return ptr;
}

/* After the real arena region: text at offset 0, binary at offset 3. */
void prepared_fixture_bytes(jsize start, jsize len, const jbyte *buf)
{
    if (ledger.env == NULL) return;
    const struct slot *arena = &ledger.live[ARENA];
    uintptr_t offset = (uintptr_t) buf - (uintptr_t) arena->ptr;
    bool binary = offset == 3 && len == 4;
    if (require(arena->ptr != NULL && start == 0 && (binary || (offset == 0 && len == 2))
            && memcmp(buf, ARENA_BYTES + offset, (size_t) len) == 0))
        note(COPY, ARENA, len);
    ledger.last = ARENA;
}

/* After the real types (prepare0) or formats (shared loader) region into its live vector. */
void prepared_fixture_ints(jsize start, jsize len, const jint *buf)
{
    if (ledger.env == NULL) return;
    enum resource r = (const void *) buf == ledger.live[TYPES].ptr ? TYPES
        : (const void *) buf == ledger.live[FORMATS].ptr ? FORMATS : NONE;
    const void *want = r == TYPES ? (const void *) TYPES_WANT : (const void *) FORMATS_WANT;
    if (require(r != NONE && start == 0 && len == COUNT
            && memcmp(buf, want, sizeof TYPES_WANT) == 0))
        note(COPY, r, len);
    ledger.last = r;
}

/* Reached only after an original ExceptionCheck returned true; preserves that true. */
bool prepared_fixture_raised(void)
{
    if (ledger.env != NULL) {
        if (require(ledger.last != NONE && !ledger.failed && !ledger.dispatched))
            note(FAULT, ledger.last, 0);
        ledger.failed = true;
    }
    return true;
}

/* The exact admitted connection, name and token count of each entry, by identity with the
 * live acquisitions, plus the entry's own argument facts. */
static void dispatch(int entry, sjni_pgconn *conn, const char *name, int tokens,
                     bool authentic, int n)
{
    if (ledger.env == NULL) return;
    (void) require(ledger.entry == entry && !ledger.dispatched && !ledger.failed
        && conn == ledger.pg && name != NULL && ledger.tokens == tokens
        && (const void *) name == ledger.live[NAME].ptr && strcmp(name, NAME_TEXT) == 0
        && authentic);
    ledger.dispatched = true;
    note(DISPATCH, NAME, n);
}

/* Genuine provider NULL, or the real returned result as a new symbolic token. */
static sjni_pgresult *returned(sjni_pgresult *res)
{
    if (ledger.env == NULL) return res;
    if (res == NULL) record(PROVIDER_NULL, NONE, 0, 0);
    else acquire(PROVIDER_RESULT, RESULT, res, 0);
    return res;
}

static sjni_pgresult *observed_prepare(sjni_pgconn *conn, const char *name, const char *sql,
                                       int n, const sjni_oid *types)
{
    const struct slot *s = ledger.live;
    dispatch(PREPARE, conn, name, 3, (const void *) sql == s[SQL].ptr
        && strcmp(sql, MIXED_SQL) == 0 && n == COUNT && (const void *) types == s[TYPES].ptr
        && memcmp(types, TYPES_WANT, sizeof TYPES_WANT) == 0, n);
    return returned(sjni_pq.prepare(conn, name, sql, n, types));
}

/* The exact mixed vectors: arena identities, NULL, nonnull empty and owned terminators. */
static sjni_pgresult *observed_exec(sjni_pgconn *conn, const char *name, int n,
                                    const char *const *values, const int *lengths,
                                    const int *formats, int format)
{
    const struct slot *s = ledger.live;
    const char *arena = s[ARENA].ptr;
    dispatch(EXEC, conn, name, 5, n == COUNT && format == 0 && arena != NULL
        && s[ARENA].size == ARENA_SIZE && (const void *) values == s[VALUES].ptr
        && (const void *) lengths == s[LENGTHS].ptr && (const void *) formats == s[FORMATS].ptr
        && values[0] == arena && values[1] == arena + 3 && values[2] == NULL
        && values[3] == arena + 8 && memcmp(arena, ARENA_BYTES, ARENA_SIZE) == 0
        && memcmp(lengths, LENGTHS_WANT, sizeof LENGTHS_WANT) == 0
        && memcmp(formats, FORMATS_WANT, sizeof FORMATS_WANT) == 0, n);
    return returned(sjni_pq.execPrepared(conn, name, n, values, lengths, formats, format));
}

static sjni_pgresult *observed_describe(sjni_pgconn *conn, const char *name)
{
    dispatch(DESCRIBE, conn, name, 1, true, 0);
    return returned(sjni_pq.describePrepared(conn, name));
}

static sjni_pgresult *observed_close(sjni_pgconn *conn, const char *name)
{
    dispatch(CLOSE, conn, name, 1, true, 0);
    return returned(sjni_pq.closePrepared(conn, name));
}

jobject prepared_fixture_convert(JNIEnv *env, sjni_conn *conn, sjni_pgresult *res)
{
    if (ledger.env == NULL) return sjni_result_to_java(env, conn, res);
    /* Admit the same result or actual provider NULL once, after every input retired. */
    (void) require(env == ledger.env && (intptr_t) conn == ledger.handle && ledger.dispatched
        && !ledger.converting && (void *) res == ledger.live[RESULT].ptr
        && (res != NULL || ledger.live[RESULT].token == 0) && released(NAME, FORMATS));
    ledger.converting = true;
    note(CONVERT, res == NULL ? NONE : RESULT, 0);
    jobject out = sjni_result_to_java(env, conn, res);
    (void) require(ledger.guard != UNCHECKED && ledger.live[RESULT].ptr == NULL);
    return out;
}

bool prepared_fixture_guard(const char *site, bool raised)
{
    if (ledger.env != NULL && strcmp(site, "sjni_result_to_java") == 0) {
        (void) require(ledger.converting && ledger.guard == UNCHECKED);
        ledger.guard = raised ? RAISED : CLEAN;
        note(GUARD, ledger.live[RESULT].ptr != NULL ? RESULT : NONE, raised);
    }
    return raised;
}

void prepared_fixture_construct(jobject result)
{
    if (ledger.env == NULL) return;
    (void) require(ledger.assembled && ledger.guard == CLEAN && !ledger.constructed);
    ledger.constructed = true;
    note(CONSTRUCT, RESULT, result != NULL);
}

/* The first real ntuples starts the assembly of the admitted clean result. */
static int observed_ntuples(const sjni_pgresult *res)
{
    if (ledger.env != NULL && !ledger.assembled) {
        (void) require(ledger.converting && ledger.guard == CLEAN && res != NULL
            && (const void *) res == ledger.live[RESULT].ptr);
        ledger.assembled = true;
        note(ASSEMBLE, RESULT, 0);
    }
    return sjni_pq.ntuples(res);
}

static void observed_clear(sjni_pgresult *res)
{
    if (ledger.env == NULL) {
        if (ledger.handle != 0) ledger.invalid = true;
        sjni_pq.clear(res);
        return;
    }
    if (!require(ledger.converting && ledger.guard != UNCHECKED && res != NULL
            && (void *) res == ledger.live[RESULT].ptr)) return;
    sjni_pq.clear(res);
    ledger.live[RESULT].ptr = NULL;
    note(CLEAR, RESULT, 0);
}

/* The private typed view of the owner and converter objects: a thread-local table copy
 * with the four observed entries, clear and ntuples; the live table never changes. */
const struct sjni_api *prepared_fixture_view(void)
{
    static _Thread_local struct sjni_api view;
    view = sjni_pq;
    view.prepare = observed_prepare;
    view.execPrepared = observed_exec;
    view.describePrepared = observed_describe;
    if (sjni_pq.closePrepared != NULL) view.closePrepared = observed_close;
    view.clear = observed_clear;
    view.ntuples = observed_ntuples;
    return &view;
}

static bool enter(JNIEnv *env, jlong handle, int entry)
{
    if (ledger.handle == 0) {
        /* A foreign entry cannot belong to the admitted thread's receipt. */
        if (atomic_load_explicit(&admitted, memory_order_acquire))
            atomic_store_explicit(&foreign, true, memory_order_release);
        return false;
    }
    if (ledger.env != NULL) _Exit(EXIT_FAILURE);
    /* An extra or wrong-entry invocation is delegated unobserved and invalidates. */
    if (!require(++ledger.wire[3] == 1 && handle == ledger.handle && entry == ledger.entry))
        return false;
    ledger.env = env;
    record(ENTER, NONE, 0, entry);
    return true;
}

static jobject leave(JNIEnv *env, jobject out)
{
    bool raised = pending(env);
    (void) require(released(NAME, RESULT) && (!raised || out == NULL));
    if (raised) record(PENDING, NONE, 0, 0);
    record(RETURN, NONE, 0, out != NULL); /* 1: an actual PqResult reference, 0: native NULL */
    ledger.env = NULL;
    return out;
}

/* Each original generated JNI entry wraps its renamed frozen body exactly once. */
#define ENTRY(method, which, body, params, args) \
    JNIEXPORT jobject JNICALL Java_org_stuntgres_pq_ConnPrepared_##method params \
    { return enter(env, handle, which) ? leave(env, body args) : body args; }
ENTRY(prepare0, PREPARE, prepared_fixture_prepare, (JNIEnv *env, jclass cls, jlong handle,
    jbyteArray jname, jbyteArray jsql, jintArray jtypes), (env, cls, handle, jname, jsql, jtypes))
ENTRY(execPrepared0, EXEC, prepared_fixture_exec, (JNIEnv *env, jclass cls, jlong handle,
    jbyteArray jname, jobjectArray jvalues, jintArray jformats),
    (env, cls, handle, jname, jvalues, jformats))
ENTRY(describePrepared0, DESCRIBE, prepared_fixture_describe,
    (JNIEnv *env, jclass cls, jlong handle, jbyteArray jname), (env, cls, handle, jname))
ENTRY(closePrepared0, CLOSE, prepared_fixture_close,
    (JNIEnv *env, jclass cls, jlong handle, jbyteArray jname), (env, cls, handle, jname))

/* The private object exports the original and loader entries, never a body or a hook. */
static bool exports(void)
{
    static const char *const hidden[] = { "prepared_fixture_prepare", "prepared_fixture_exec",
        "prepared_fixture_describe", "prepared_fixture_close", "prepared_fixture_view" };
    Dl_info self = {0};
    void *pin = dladdr((void *) exports, &self)
        ? dlopen(self.dli_fname, RTLD_NOW | RTLD_NOLOAD) : NULL;
#define SHOWN(method) && dlsym(pin, "Java_org_stuntgres_pq_ConnPrepared_" #method) \
        == (void *) Java_org_stuntgres_pq_ConnPrepared_##method
    bool ok = pin != NULL && dlsym(pin, "Java_org_stuntgres_pq_PqLibrary_load0") != NULL
        && dlsym(pin, "Java_org_stuntgres_pq_ConnParams_execParams0") != NULL
        SHOWN(prepare0) SHOWN(execPrepared0) SHOWN(describePrepared0) SHOWN(closePrepared0);
#undef SHOWN
    for (size_t h = 0; ok && h < sizeof hidden / sizeof *hidden; h++)
        ok = dlsym(pin, hidden[h]) == NULL;
    if (pin != NULL) (void) dlclose(pin);
    return ok;
}

static void assertion(JNIEnv *env, const char *message)
{
    if ((*env)->ExceptionCheck(env)) return;
    jclass cls = (*env)->FindClass(env, "java/lang/AssertionError");
    if (cls != NULL) {
        (void) (*env)->ThrowNew(env, cls, message);
        (*env)->DeleteLocalRef(env, cls);
    }
}

JNIEXPORT void JNICALL
Java_org_stuntgres_pq_PreparedFaultFixture_begin0(JNIEnv *env, jclass cls, jint scenario,
                                                 jint entry, jlong handle)
{
    (void) cls;
    const char *refusal = ledger.handle != 0 ? "nested PREPARED receipt interval"
        : handle == 0 || scenario < 0 || scenario >= SCENARIOS || entry < 0 || entry >= ENTRIES
            ? "invalid PREPARED receipt controls"
        : !sjni_is_loaded() || sjni_pq.libVersion() != 180006 || sjni_pq.closePrepared == NULL
            ? "PREPARED receipt requires the loaded libpq 18.6 provider"
        : ((const sjni_conn *) (intptr_t) handle)->pg == NULL
            ? "PREPARED receipt requires a live borrowed connection"
        : !exports() ? "PREPARED private link exports the wrong symbols"
        : generation == INT64_MAX ? "PREPARED receipt generation exhausted"
        : atomic_exchange_explicit(&admitted, true, memory_order_acquire)
            ? "overlapping PREPARED receipt interval" : NULL;
    if (refusal != NULL) {
        if (ledger.handle != 0) ledger.invalid = true;
        assertion(env, refusal);
        return;
    }
    atomic_store_explicit(&foreign, false, memory_order_release);
    ledger = (struct interval) { .wire = { ++generation, scenario, entry, 0 },
        .handle = handle, .pg = ((const sjni_conn *) (intptr_t) handle)->pg, .entry = entry };
}

JNIEXPORT jlongArray JNICALL
Java_org_stuntgres_pq_PreparedFaultFixture_end0(JNIEnv *env, jclass cls, jboolean abandon)
{
    (void) cls;
    if (ledger.handle == 0 || ledger.env != NULL) {
        assertion(env, "no completed PREPARED receipt interval on this thread");
        return NULL;
    }
    /* Live leftovers stay unreleased: freeing them here would hide an owner leak. */
    jlong last = ledger.rows == 0 ? -1 : ledger.wire[HEADER + WIDTH * (ledger.rows - 1)];
    bool valid = !ledger.invalid && !atomic_load_explicit(&foreign, memory_order_acquire)
        && released(NAME, RESULT) && ledger.wire[3] == 1 && last == RETURN && !pending(env);
    jsize count = HEADER + WIDTH * ledger.rows;
    /* An abandoned interval never yields a receipt, valid or not. */
    jlongArray result = abandon || !valid ? NULL : (*env)->NewLongArray(env, count);
    if (result != NULL) (*env)->SetLongArrayRegion(env, result, 0, count, ledger.wire);
    ledger = (struct interval) {0};
    atomic_store_explicit(&foreign, false, memory_order_release);
    atomic_store_explicit(&admitted, false, memory_order_release);
    if (!abandon && !valid) assertion(env, "invalid PREPARED ownership receipt");
    return result;
}
#endif
