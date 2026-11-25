/* Private PARAMS proof link: forced includes observe only actual sites of the frozen owner,
 * the shipped converter and utility; the default mode is the ledger, entry and controls. */
#include <dlfcn.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "sjni.h"

/* Resource ordinals and the wire layout must match ParamsFaultFixture's decoder. */
enum resource { NONE, SQL, VALUES, LENGTHS, ARENA, OIDS, FORMATS, RESULT };

/* Typed hooks reached from the three force-included objects. */
void *params_fixture_malloc(size_t size);
void params_fixture_helper_free(void *ptr);
void params_fixture_owner_free(void *ptr);
void params_fixture_report(jclass cls);
sjni_conn *params_fixture_conn_of(JNIEnv *env, jlong handle);
char *params_fixture_dup(JNIEnv *env, jbyteArray array, jsize *len);
void *params_fixture_alloc(JNIEnv *env, size_t size, const char *site);
jsize params_fixture_element(jsize at);
void params_fixture_bytes(jsize start, jsize len, const jbyte *buf);
void params_fixture_ints(jsize start, jsize len, const jint *buf);
bool params_fixture_raised(void);
jobject params_fixture_convert(JNIEnv *env, sjni_conn *conn, sjni_pgresult *res);
bool params_fixture_guard(const char *site, bool raised);
void params_fixture_construct(jobject result);
extern const struct sjni_api params_fixture_owner_api;
const struct sjni_api *params_fixture_result_view(void);

#if !defined(PARAMS_FIXTURE_UTIL) && !defined(PARAMS_FIXTURE_RESULT)
#include "org_stuntgres_pq_ConnParams.h"
/* The renamed frozen body keeps its source JNIEXPORT; the link map localizes it. */
JNIEXPORT jobject JNICALL params_fixture_body(JNIEnv *, jclass, jlong, jbyteArray, jintArray,
                                              jobjectArray, jintArray);
#endif

#if defined(PARAMS_FIXTURE_UTIL)
/* sjni_util.c: the scoped malloc (:84), SQL helper free (:108) and reporter lookup (:34). */
#define malloc(size) params_fixture_malloc(size)
#define free(ptr) params_fixture_helper_free(ptr)
#define FindClass(env, name) FindClass(env, name), params_fixture_report(cls)
#elif defined(PARAMS_FIXTURE_RESULT)
/* sjni_result.c: private provider view, guard and constructor; each JNI call runs once. */
#define sjni_pq (*params_fixture_result_view())
#define ExceptionCheck(env) ExceptionCheck(env) ? params_fixture_guard(__func__, true) \
    : params_fixture_guard(__func__, false)
#define NewObject(...) NewObject(__VA_ARGS__); params_fixture_construct(result)
#elif defined(PARAMS_FIXTURE_OWNER)
/* sjni_params.c (frozen 5.5 copy): every owner site; the five allocations are named by
 * their size expressions and a pending predicate is observed only when it is true. */
#define sjni_pq params_fixture_owner_api
#define free(ptr) params_fixture_owner_free(ptr)
#define sjni_conn_of params_fixture_conn_of
#define sjni_dup_bytes params_fixture_dup
#define sjni_alloc(env, size) params_fixture_alloc(env, size, #size)
#define sjni_result_to_java params_fixture_convert
#define GetObjectArrayElement(env, array, index) \
    GetObjectArrayElement(env, array, params_fixture_element(index))
#define GetByteArrayRegion(env, array, start, len, buf) \
    GetByteArrayRegion(env, array, start, len, buf), params_fixture_bytes(start, len, buf)
#define GetIntArrayRegion(env, array, start, len, buf) \
    GetIntArrayRegion(env, array, start, len, buf), params_fixture_ints(start, len, buf)
#define ExceptionCheck(env) ExceptionCheck(env) && params_fixture_raised()
#define Java_org_stuntgres_pq_ConnParams_execParams0 params_fixture_body
#else
#include "org_stuntgres_pq_ParamsFaultFixture.h"

/* Ordinals shared with ParamsFaultFixture.Action and ParamsFaultFixture.Scenario. */
enum action {
    ENTER, ACQUIRE, COPY, FAULT, ALLOC_FAIL, REPORT, DISPATCH, PROVIDER_NULL, PROVIDER_RESULT,
    HELPER_FREE, OWNER_FREE, CONVERT, GUARD, ASSEMBLE, CONSTRUCT, CLEAR, PENDING, RETURN
};
enum scenario {
    MIXED, EMPTY, SQL_ERROR, BAD, FIRST_ELEMENT, SECOND_ELEMENT, BYTE_REGION, OID_REGION,
    FORMAT_REGION, OOM, REPORT_NULL, GUARD_PENDING, CONSTRUCT_NULL, SCENARIOS
};
enum guard { UNCHECKED, CLEAN, RAISED };
enum { HEADER = 3, WIDTH = 4, ROWS = 32, COUNT = 4, ARENA_SIZE = 9 };

/* The fixed mixed statement and its exact native argument vectors. */
static const char MIXED_SQL[] =
    "SELECT $1::int4+1 AS t,$2::int4+1 AS b,$3::text AS n,$4::text AS e";
static const char ARENA_BYTES[ARENA_SIZE] = { '4', '1', 0, 0, 0, 1, 0, 0, 0 };
static const int LENGTHS_WANT[COUNT] = { 2, 4, 0, 0 }, FORMATS_WANT[COUNT] = { 0, 1, 0, 0 };
static const sjni_oid OIDS_WANT[COUNT] = { 23, 23, 0, 25 };

/* Admission serializes intervals; live pointers stay in the owner thread's ledger. */
static atomic_bool admitted, foreign;
static jlong generation;
static _Thread_local struct interval {
    jlong wire[HEADER + WIDTH * ROWS], handle;
    struct slot { void *ptr; jlong token; size_t size; } live[RESULT + 1];
    sjni_pgconn *pg;
    JNIEnv *env;
    enum resource allocating;
    enum guard guard;
    int rows, tokens, scenario, site, reads;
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
    if (exc == NULL) return false;
    (*env)->DeleteLocalRef(env, exc);
    return true;
}

static bool released(enum resource first, enum resource last)
{
    for (enum resource r = first; r <= last; r++) if (ledger.live[r].ptr != NULL) return false;
    return true;
}

static const char *statement(void)
{
    return ledger.scenario == EMPTY ? "" : ledger.scenario == SQL_ERROR ? "SELECT 1/0" : MIXED_SQL;
}

/* Only a real successful acquisition takes the next token, whatever its address. */
static void acquire(enum action a, enum resource r, void *ptr, size_t size, jlong detail)
{
    struct slot *slot = &ledger.live[r];
    if (!require(ptr != NULL && slot->token == 0)) return;
    *slot = (struct slot) { ptr, ++ledger.tokens, size };
    note(a, r, detail);
}

void *params_fixture_malloc(size_t size)
{
    enum resource resource = ledger.allocating;
    /* Converter temporaries and outside calls stay ordinary; only the selected scoped format
     * allocation fails, and nothing is acquired then. */
    if (ledger.env == NULL || resource == NONE) return malloc(size);
    if (resource == FORMATS && (ledger.scenario == OOM || ledger.scenario == REPORT_NULL)) {
        ledger.failed = true;
        record(ALLOC_FAIL, FORMATS, 0, (jlong) size);
        return NULL;
    }
    void *ptr = malloc(size);
    /* VALUES records its pointer slots, the others their requested bytes. */
    size_t unit = resource == VALUES ? sizeof(const char *) : 1;
    if (require(ptr != NULL && size % unit == 0))
        acquire(ACQUIRE, resource, ptr, size, (jlong) (size / unit));
    return ptr;
}

void params_fixture_report(jclass cls) /* the found class reference, or a silent lookup */
{ if (ledger.env != NULL) record(REPORT, NONE, 0, cls != NULL); }

/* Free a live matching input in its legal phase, then log; a NULL free is not a retirement. */
static void release(void *ptr, enum action action)
{
    if (ledger.env == NULL || ptr == NULL) { free(ptr); return; }
    enum resource resource = SQL;
    while (resource <= FORMATS && ptr != ledger.live[resource].ptr) resource++;
    bool legal = resource <= FORMATS && (action == HELPER_FREE
        ? resource == SQL && ledger.allocating == SQL && !ledger.dispatched
        : ledger.allocating == NONE && !ledger.converting
            && (ledger.dispatched || ledger.failed)
            && (resource != SQL || released(VALUES, FORMATS)));
    /* A known invalid retirement is not forwarded, and nothing is swept later. */
    if (!require(legal)) return;
    free(ptr);
    ledger.live[resource].ptr = NULL;
    note(action, resource, 0);
}

void params_fixture_helper_free(void *ptr) { release(ptr, HELPER_FREE); }
void params_fixture_owner_free(void *ptr) { release(ptr, OWNER_FREE); }

sjni_conn *params_fixture_conn_of(JNIEnv *env, jlong handle)
{
    sjni_conn *conn = sjni_conn_of(env, handle);
    if (ledger.env != NULL) (void) require(env == ledger.env && ledger.rows == 1
        && conn != NULL && (intptr_t) conn == ledger.handle && conn->pg == ledger.pg);
    return conn;
}

char *params_fixture_dup(JNIEnv *env, jbyteArray array, jsize *len)
{
    if (ledger.env == NULL) return sjni_dup_bytes(env, array, len);
    (void) require(env == ledger.env && len == NULL && ledger.allocating == NONE
        && ledger.tokens == 0);
    ledger.allocating = SQL;
    char *copy = sjni_dup_bytes(env, array, len);
    ledger.allocating = NONE;
    const char *text = statement();
    size_t n = strlen(text);
    /* The real copy at the actual SQL destination is checked before its event. */
    if (require(copy != NULL && copy == ledger.live[SQL].ptr && n + 1 == ledger.live[SQL].size
            && memcmp(copy, text, n + 1) == 0) && n > 0)
        note(COPY, SQL, (jlong) n);
    return copy;
}

void *params_fixture_alloc(JNIEnv *env, size_t size, const char *site)
{
    if (ledger.env == NULL) return sjni_alloc(env, size);
    enum resource resource = strcmp(site, "total") == 0 ? ARENA
        : strstr(site, "*p->values") != NULL ? VALUES
        : strstr(site, "*p->lengths") != NULL ? LENGTHS
        : strstr(site, "*p->types") != NULL ? OIDS
        : strstr(site, "*p->formats") != NULL ? FORMATS : NONE;
    (void) require(env == ledger.env && resource != NONE && ledger.allocating == NONE
        && ledger.live[SQL].ptr != NULL && !ledger.dispatched && !ledger.failed);
    ledger.allocating = resource;
    void *ptr = sjni_alloc(env, size);
    ledger.allocating = NONE;
    (void) require(ptr == ledger.live[resource].ptr);
    return ptr;
}

/* Runs before each real element read: tracks its pass and index (site 1 or 2). */
jsize params_fixture_element(jsize at)
{
    if (ledger.env == NULL) return at;
    bool second = ledger.live[ARENA].token != 0;
    (void) require(ledger.allocating == NONE && ledger.live[LENGTHS].ptr != NULL
        && at >= 0 && at < COUNT && at == ledger.reads - (second ? COUNT : 0));
    ledger.reads++;
    ledger.site = at != 1 ? 0 : second ? 2 : 1;
    return at;
}

/* After the real arena region: text at offset 0, binary at offset 3 (site 3). */
void params_fixture_bytes(jsize start, jsize len, const jbyte *buf)
{
    if (ledger.env == NULL) return;
    const struct slot *arena = &ledger.live[ARENA];
    uintptr_t offset = (uintptr_t) buf - (uintptr_t) arena->ptr;
    bool binary = offset == 3 && len == 4;
    if (require(arena->ptr != NULL && start == 0 && (binary || (offset == 0 && len == 2))
            && ledger.site == (binary ? 2 : 0)
            && memcmp(buf, ARENA_BYTES + offset, (size_t) len) == 0))
        note(COPY, ARENA, len);
    ledger.site = binary ? 3 : 0;
}

/* After the real OID (site 4) or format (site 5) region into its own live vector. */
void params_fixture_ints(jsize start, jsize len, const jint *buf)
{
    if (ledger.env == NULL) return;
    enum resource resource = (const void *) buf == ledger.live[OIDS].ptr ? OIDS
        : (const void *) buf == ledger.live[FORMATS].ptr ? FORMATS : NONE;
    const void *want = resource == OIDS ? (const void *) OIDS_WANT : (const void *) FORMATS_WANT;
    if (require(resource != NONE && start == 0 && len == COUNT
            && memcmp(buf, want, sizeof OIDS_WANT) == 0))
        note(COPY, resource, len);
    ledger.site = resource == OIDS ? 4 : resource == FORMATS ? 5 : 0;
}

/* Reached only after an original ExceptionCheck returned true; preserves that true. */
bool params_fixture_raised(void)
{
    static const enum resource sites[] = { NONE, VALUES, VALUES, ARENA, OIDS, FORMATS };
    if (ledger.env != NULL) {
        int site = ledger.site;
        if (require(site > 0 && !ledger.failed && !ledger.dispatched))
            note(FAULT, sites[site], site);
        ledger.failed = true;
        ledger.site = 0;
    }
    return true;
}

/* The exact mixed vectors: arena identities, NULL, nonnull empty and owned terminators. */
static bool authentic(sjni_pgconn *conn, const char *sql, int n, const sjni_oid *types,
                      const char *const *values, const int *lengths, const int *formats,
                      int format)
{
    const struct slot *s = ledger.live;
    const char *text = statement(), *arena = s[ARENA].ptr;
    if (conn != ledger.pg || format != 0 || sql == NULL || (const void *) sql != s[SQL].ptr
            || strlen(text) + 1 != s[SQL].size || strcmp(sql, text) != 0) return false;
    /* The zero-parameter scenarios send no vectors; every other one sends the mixed four. */
    if (ledger.scenario == EMPTY || ledger.scenario == SQL_ERROR)
        return n == 0 && types == NULL && values == NULL && lengths == NULL && formats == NULL
            && ledger.tokens == 1;
    /* Six acquisitions: the SQL copy and the five vectors. */
    return n == COUNT && ledger.tokens == 6 && arena != NULL && s[ARENA].size == ARENA_SIZE
        && (const void *) types == s[OIDS].ptr && (const void *) values == s[VALUES].ptr
        && (const void *) lengths == s[LENGTHS].ptr && (const void *) formats == s[FORMATS].ptr
        && values[0] == arena && values[1] == arena + 3 && values[2] == NULL
        && values[3] == arena + 8 && memcmp(arena, ARENA_BYTES, ARENA_SIZE) == 0
        && memcmp(lengths, LENGTHS_WANT, sizeof LENGTHS_WANT) == 0
        && memcmp(types, OIDS_WANT, sizeof OIDS_WANT) == 0
        && memcmp(formats, FORMATS_WANT, sizeof FORMATS_WANT) == 0;
}

static sjni_pgresult *observed_exec_params(sjni_pgconn *conn, const char *sql, int n,
                                           const sjni_oid *types, const char *const *values,
                                           const int *lengths, const int *formats, int format)
{
    if (ledger.env != NULL) {
        (void) require(!ledger.dispatched && !ledger.failed && ledger.allocating == NONE
            && authentic(conn, sql, n, types, values, lengths, formats, format));
        ledger.dispatched = true;
        note(DISPATCH, SQL, n);
    }
    sjni_pgresult *res = sjni_pq.execParams(conn, sql, n, types, values, lengths, formats, format);
    if (ledger.env == NULL) return res;
    /* Genuine provider NULL, or the real returned result as a new symbolic token. */
    if (res == NULL) record(PROVIDER_NULL, NONE, 0, 0);
    else acquire(PROVIDER_RESULT, RESULT, res, 0, 0);
    return res;
}

const struct sjni_api params_fixture_owner_api = { .execParams = observed_exec_params };

jobject params_fixture_convert(JNIEnv *env, sjni_conn *conn, sjni_pgresult *res)
{
    if (ledger.env == NULL) return sjni_result_to_java(env, conn, res);
    /* Admit the same result or actual provider NULL once, after every input retired. */
    (void) require(env == ledger.env && (intptr_t) conn == ledger.handle && ledger.dispatched
        && !ledger.converting && (void *) res == ledger.live[RESULT].ptr
        && (res != NULL || ledger.live[RESULT].token == 0) && released(SQL, FORMATS));
    ledger.converting = true;
    note(CONVERT, res == NULL ? NONE : RESULT, 0);
    jobject out = sjni_result_to_java(env, conn, res);
    (void) require(ledger.guard != UNCHECKED && ledger.live[RESULT].ptr == NULL);
    return out;
}

bool params_fixture_guard(const char *site, bool raised)
{
    if (ledger.env != NULL && strcmp(site, "sjni_result_to_java") == 0) {
        (void) require(ledger.converting && ledger.guard == UNCHECKED);
        ledger.guard = raised ? RAISED : CLEAN;
        note(GUARD, ledger.live[RESULT].ptr != NULL ? RESULT : NONE, raised);
    }
    return raised;
}

void params_fixture_construct(jobject result)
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

/* Private typed converter view: a thread-local table copy; the live table never changes. */
const struct sjni_api *params_fixture_result_view(void)
{
    static _Thread_local struct sjni_api view;
    view = sjni_pq;
    view.clear = observed_clear;
    view.ntuples = observed_ntuples;
    return &view;
}

static bool enter(JNIEnv *env, jlong handle)
{
    if (ledger.handle == 0) {
        /* A foreign entry cannot belong to the admitted thread's receipt. */
        if (atomic_load_explicit(&admitted, memory_order_acquire))
            atomic_store_explicit(&foreign, true, memory_order_release);
        return false;
    }
    if (ledger.env != NULL) _Exit(EXIT_FAILURE);
    /* An extra invocation is delegated unobserved and leaves the interval invalid. */
    if (!require(++ledger.wire[2] == 1 && handle == ledger.handle)) return false;
    ledger.env = env;
    return true;
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ConnParams_execParams0(JNIEnv *env, jclass cls, jlong handle,
                                             jbyteArray jsql, jintArray jtypes,
                                             jobjectArray jvalues, jintArray jformats)
{
    if (!enter(env, handle))
        return params_fixture_body(env, cls, handle, jsql, jtypes, jvalues, jformats);
    record(ENTER, NONE, 0, 0);
    jobject out = params_fixture_body(env, cls, handle, jsql, jtypes, jvalues, jformats);
    bool raised = pending(env);
    (void) require(ledger.allocating == NONE && released(SQL, RESULT) && (!raised || out == NULL));
    if (raised) record(PENDING, NONE, 0, 0);
    record(RETURN, NONE, 0, out != NULL); /* 1: an actual PqResult reference, 0: native NULL */
    ledger.env = NULL;
    return out;
}

/* The private object exports the original and loader entries, never the body or a hook. */
static bool exports(void)
{
    Dl_info self = {0};
    void *pin = dladdr((void *) exports, &self)
        ? dlopen(self.dli_fname, RTLD_NOW | RTLD_NOLOAD) : NULL;
    bool ok = pin != NULL && dlsym(pin, "Java_org_stuntgres_pq_PqLibrary_load0") != NULL
        && dlsym(pin, "Java_org_stuntgres_pq_ConnParams_execParams0")
            == (void *) Java_org_stuntgres_pq_ConnParams_execParams0
        && dlsym(pin, "params_fixture_body") == NULL && dlsym(pin, "params_fixture_malloc") == NULL;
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
Java_org_stuntgres_pq_ParamsFaultFixture_begin0(JNIEnv *env, jclass cls, jint scenario,
                                               jlong handle)
{
    (void) cls;
    const char *refusal = ledger.handle != 0 ? "nested PARAMS receipt interval"
        : handle == 0 || scenario < 0 || scenario >= SCENARIOS
            ? "invalid PARAMS receipt controls"
        : !sjni_is_loaded() || sjni_pq.libVersion() != 180006
            ? "PARAMS receipt requires the loaded libpq 18.6 provider"
        : ((const sjni_conn *) (intptr_t) handle)->pg == NULL
            ? "PARAMS receipt requires a live borrowed connection"
        : !exports() ? "PARAMS private link exports the wrong symbols"
        : generation == INT64_MAX ? "PARAMS receipt generation exhausted"
        : atomic_exchange_explicit(&admitted, true, memory_order_acquire)
            ? "overlapping PARAMS receipt interval" : NULL;
    if (refusal != NULL) {
        if (ledger.handle != 0) ledger.invalid = true;
        assertion(env, refusal);
        return;
    }
    atomic_store_explicit(&foreign, false, memory_order_release);
    ledger = (struct interval) { .wire = { ++generation, scenario, 0 }, .handle = handle,
        .pg = ((const sjni_conn *) (intptr_t) handle)->pg, .scenario = scenario };
}

JNIEXPORT jlongArray JNICALL
Java_org_stuntgres_pq_ParamsFaultFixture_end0(JNIEnv *env, jclass cls, jboolean abandon)
{
    (void) cls;
    if (ledger.handle == 0 || ledger.env != NULL) {
        assertion(env, "no completed PARAMS receipt interval on this thread");
        return NULL;
    }
    /* Live leftovers stay unreleased: freeing them here would hide an owner leak. */
    jlong last = ledger.rows == 0 ? -1 : ledger.wire[HEADER + WIDTH * (ledger.rows - 1)];
    bool valid = !ledger.invalid && !atomic_load_explicit(&foreign, memory_order_acquire)
        && ledger.allocating == NONE && released(SQL, RESULT) && ledger.wire[2] == 1
        && last == RETURN && !pending(env);
    jsize count = HEADER + WIDTH * ledger.rows;
    /* An abandoned interval never yields a receipt, valid or not. */
    jlongArray result = abandon || !valid ? NULL : (*env)->NewLongArray(env, count);
    if (result != NULL) (*env)->SetLongArrayRegion(env, result, 0, count, ledger.wire);
    ledger = (struct interval) {0};
    atomic_store_explicit(&foreign, false, memory_order_release);
    atomic_store_explicit(&admitted, false, memory_order_release);
    if (!abandon && !valid) assertion(env, "invalid PARAMS ownership receipt");
    return result;
}
#endif
