/* Private RESULT-COPY proof link; forced includes target only the frozen call sites. */
#include <stdbool.h>
#include <stdlib.h>
#include <string.h>

#include "sjni.h"

/* Resource codes and the wire layout must match ResultCopyFaultFixture's decoder. */
enum resource { NONE, SQL, RESULT, NAMES, META, STAGE, INDEX, PACKED };
void result_fixture_region(JNIEnv *env, enum resource resource, const void *buf);

#if !defined(RESULT_FIXTURE_UTIL)
#include "org_stuntgres_pq_ResultCopy.h"
JNIEXPORT jobject JNICALL result_fixture_exec_body(JNIEnv *, jclass, jlong, jbyteArray);
#endif

#if defined(RESULT_FIXTURE_UTIL)
void *result_fixture_malloc(size_t size);
void result_fixture_helper_free(void *ptr);
#define malloc result_fixture_malloc
#define free result_fixture_helper_free
#define GetByteArrayRegion(env, array, start, len, buf) \
    GetByteArrayRegion(env, array, start, len, buf), result_fixture_region(env, SQL, buf)
#define SetByteArrayRegion(env, array, start, len, buf) \
    SetByteArrayRegion(env, array, start, len, buf), result_fixture_region(env, NONE, buf)
#elif defined(RESULT_FIXTURE_OWNER)
extern const struct sjni_api result_fixture_api;
void result_fixture_owner_free(void *ptr);
char *result_fixture_dup(JNIEnv *env, jbyteArray array, jsize *len);
void *result_fixture_alloc(JNIEnv *env, size_t size, const char *site);
size_t result_fixture_pack(const sjni_pgresult *res, char *out);
void result_fixture_report(JNIEnv *env, sjni_conn *conn, const char *what);
bool result_fixture_guard(const char *site, bool raised);
void result_fixture_construct(bool nonnull);
#define sjni_pq result_fixture_api
#define free result_fixture_owner_free
#define sjni_dup_bytes result_fixture_dup
#define sjni_alloc(env, size) result_fixture_alloc(env, size, __func__)
#define sjni_pack_fields result_fixture_pack
#define sjni_throw_conn result_fixture_report
#define Java_org_stuntgres_pq_ResultCopy_exec0 result_fixture_exec_body
/* Each original predicate and assignment still executes its JNI call exactly once. */
#define ExceptionCheck(env) ExceptionCheck(env) ? result_fixture_guard(__func__, true) \
    : result_fixture_guard(__func__, false)
#define NewObject(...) NewObject(__VA_ARGS__); result_fixture_construct(result != NULL)
#define SetByteArrayRegion(env, ...) \
    SetByteArrayRegion(env, __VA_ARGS__), result_fixture_region(env, STAGE, NULL)
#define SetIntArrayRegion(env, ...) SetIntArrayRegion(env, __VA_ARGS__), \
    result_fixture_region(env, strcmp(__func__, "copy_fields") == 0 ? META \
        : strcmp(__func__, "copy_cells") == 0 ? INDEX : NONE, NULL)
#else
#include "org_stuntgres_pq_ResultCopyFaultFixture.h"
enum action {
    ENTER, ACQUIRE, EXEC_NULL, EXEC_RESULT, GUARD, ASSEMBLE, REPORT, HELPER_FREE, OWNER_FREE,
    CLEAR, CONSTRUCT, RETURN, REGION
};
enum guard { UNCHECKED, CLEAN, PENDING };
enum { HEADER = 3, WIDTH = 4, ROWS = 32, MAX_SCENARIO = 255 };

/* Admission serializes intervals across threads; live pointers stay in the owner's TLS. */
static atomic_bool admitted;
static jlong generation;
static _Thread_local struct interval {
    jlong wire[HEADER + WIDTH * ROWS], handle;
    struct slot { const void *ptr; jlong token; } live[PACKED + 1];
    JNIEnv *env;
    size_t packed_len;
    enum resource allocating;
    enum guard guard;
    int rows, tokens;
    bool invalid, executed, assembled, packed_sized;
} ledger;

static bool require(bool condition)
{
    if (!condition) ledger.invalid = true;
    return condition;
}

static void record(enum action action, enum resource resource, int detail)
{
    if (!require(ledger.rows < ROWS)) return;
    jlong *row = ledger.wire + HEADER + WIDTH * ledger.rows++;
    row[0] = action;
    row[1] = resource;
    row[2] = ledger.live[resource].token;
    row[3] = detail;
}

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
    for (enum resource r = first; r <= last; r++) {
        if (ledger.live[r].ptr != NULL) return false;
    }
    return true;
}

static const sjni_conn *bound(void)
{
    return (const sjni_conn *) (intptr_t) ledger.handle;
}

static void acquire(enum action action, enum resource resource, const void *ptr, int detail)
{
    if (!require(ledger.live[resource].token == 0)) return;
    ledger.live[resource] = (struct slot) { ptr, ++ledger.tokens };
    record(action, resource, detail);
}

void result_fixture_region(JNIEnv *env, enum resource resource, const void *buf)
{
    if (ledger.env == NULL) return;
    if (resource == NONE && buf != NULL) {
        if (buf == ledger.live[NAMES].ptr) resource = NAMES;
        else if (buf == ledger.live[PACKED].ptr) resource = PACKED;
    }
    /* Only a genuine pending reference after the real call marks the phase. */
    if (resource == NONE || !pending(env)) return;
    if (require(env == ledger.env && ledger.live[resource].ptr != NULL
            && (buf == NULL || buf == ledger.live[resource].ptr))) {
        record(REGION, resource, 1);
    }
}

bool result_fixture_guard(const char *site, bool raised)
{
    if (ledger.env != NULL && strcmp(site, "sjni_result_to_java") == 0) {
        (void) require(ledger.executed && ledger.guard == UNCHECKED && released(SQL, SQL));
        ledger.guard = raised ? PENDING : CLEAN;
        record(GUARD, NONE, raised);
    }
    return raised;
}

void result_fixture_construct(bool nonnull)
{
    if (ledger.env == NULL) return;
    (void) require(ledger.assembled && ledger.guard == CLEAN && released(NAMES, PACKED));
    record(CONSTRUCT, NONE, nonnull);
}

void *result_fixture_malloc(size_t size)
{
    void *ptr = malloc(size);
    if (ledger.env == NULL) return ptr;
    /* Natural allocation failure is not an armed fault. */
    if (require(ptr != NULL && ledger.allocating != NONE)) {
        acquire(ACQUIRE, ledger.allocating, ptr,
            ledger.allocating == PACKED && ledger.packed_len != 0);
    }
    return ptr;
}

char *result_fixture_dup(JNIEnv *env, jbyteArray array, jsize *len)
{
    if (ledger.env == NULL) return sjni_dup_bytes(env, array, len);
    (void) require(env == ledger.env && len == NULL && ledger.allocating == NONE
        && !ledger.executed && ledger.live[SQL].token == 0);
    ledger.allocating = SQL;
    char *copy = sjni_dup_bytes(env, array, len);
    ledger.allocating = NONE;
    (void) require(copy == ledger.live[SQL].ptr);
    return copy;
}

void *result_fixture_alloc(JNIEnv *env, size_t size, const char *site)
{
    if (ledger.env == NULL) return sjni_alloc(env, size);
    enum resource resource = NONE;
    if (strcmp(site, "copy_fields") == 0) {
        resource = ledger.live[NAMES].token != 0 ? META : NAMES;
    } else if (strcmp(site, "copy_cells") == 0) {
        resource = ledger.live[STAGE].token != 0 ? INDEX : STAGE;
    } else if (strcmp(site, "build") == 0 && ledger.packed_sized && size == ledger.packed_len) {
        resource = PACKED;
    }
    (void) require(env == ledger.env && ledger.assembled && ledger.allocating == NONE
        && resource != NONE);
    ledger.allocating = resource;
    void *ptr = sjni_alloc(env, size);
    ledger.allocating = NONE;
    (void) require(ptr == ledger.live[resource].ptr);
    return ptr;
}

/* Free only a live matching slot in its legal phase; log after the real free completes. */
static void release(void *ptr, enum action action)
{
    if (ledger.env == NULL) {
        free(ptr);
        return;
    }
    enum resource resource = SQL;
    while (resource <= PACKED && (resource == RESULT || ptr == NULL
            || ptr != ledger.live[resource].ptr)) {
        resource++;
    }
    bool legal = resource <= PACKED && (action == HELPER_FREE
        ? resource == SQL && ledger.allocating == SQL && !ledger.executed
        : ledger.allocating == NONE && (resource == SQL
            ? ledger.executed && ledger.guard == UNCHECKED : ledger.assembled));
    if (!require(legal)) return;
    free(ptr);
    ledger.live[resource].ptr = NULL;
    record(action, resource, pending(ledger.env));
}

void result_fixture_helper_free(void *ptr)
{
    release(ptr, HELPER_FREE);
}

void result_fixture_owner_free(void *ptr)
{
    release(ptr, OWNER_FREE);
}

static sjni_pgresult *observed_exec(sjni_pgconn *conn, const char *query)
{
    if (ledger.env == NULL) return sjni_pq.exec(conn, query);
    (void) require(!ledger.executed && conn != NULL && conn == bound()->pg && query != NULL
        && query == ledger.live[SQL].ptr);
    /* Read-only provider status of the exact bound connection, before the real exec. */
    bool bad = conn != NULL && sjni_pq.status(conn) == SJNI_CONNECTION_BAD;
    sjni_pgresult *res = sjni_pq.exec(conn, query);
    ledger.executed = true;
    if (res == NULL) record(EXEC_NULL, NONE, bad);
    else acquire(EXEC_RESULT, RESULT, res, 0);
    return res;
}

static void observed_clear(sjni_pgresult *res)
{
    if (ledger.env == NULL) {
        sjni_pq.clear(res);
        return;
    }
    /* A known invalid retirement is not forwarded to the provider. */
    if (!require(ledger.guard != UNCHECKED && res != NULL && res == ledger.live[RESULT].ptr
            && released(NAMES, PACKED))) return;
    sjni_pq.clear(res);
    ledger.live[RESULT].ptr = NULL;
    record(CLEAR, RESULT, pending(ledger.env));
}

void result_fixture_report(JNIEnv *env, sjni_conn *conn, const char *what)
{
    if (ledger.env != NULL) {
        (void) require(env == ledger.env && conn == bound() && ledger.executed
            && ledger.guard == CLEAN && ledger.live[RESULT].token == 0);
        record(REPORT, NONE, 0);
    }
    sjni_throw_conn(env, conn, what);
}

static void access_result(const sjni_pgresult *res)
{
    if (ledger.env == NULL) return;
    (void) require(ledger.guard == CLEAN && res != NULL && res == ledger.live[RESULT].ptr);
    if (!ledger.assembled) {
        ledger.assembled = true;
        record(ASSEMBLE, NONE, 0);
    }
}

size_t result_fixture_pack(const sjni_pgresult *res, char *out)
{
    access_result(res);
    if (ledger.env == NULL) return sjni_pack_fields(res, out);
    (void) require(out == NULL ? !ledger.packed_sized
        : ledger.packed_sized && out == ledger.live[PACKED].ptr);
    size_t size = sjni_pack_fields(res, out);
    if (out == NULL) {
        ledger.packed_len = size;
        ledger.packed_sized = true;
    } else {
        (void) require(size == ledger.packed_len);
    }
    return size;
}

/* Every accessor the owner uses forwards the same result and arguments unchanged. */
#define RESULT_ACCESSORS(X) \
    X(ntuples, int, const sjni_pgresult, , ) \
    X(nfields, int, const sjni_pgresult, , ) \
    X(nparams, int, const sjni_pgresult, , ) \
    X(resultErrorMessage, char *, const sjni_pgresult, , ) \
    X(resultStatus, int, const sjni_pgresult, , ) \
    X(oidValue, sjni_oid, const sjni_pgresult, , ) \
    X(cmdStatus, char *, sjni_pgresult, , ) \
    X(cmdTuples, char *, sjni_pgresult, , ) \
    X(fname, char *, const sjni_pgresult, FIELD, COL) \
    X(ftable, sjni_oid, const sjni_pgresult, FIELD, COL) \
    X(ftablecol, int, const sjni_pgresult, FIELD, COL) \
    X(ftype, sjni_oid, const sjni_pgresult, FIELD, COL) \
    X(fsize, int, const sjni_pgresult, FIELD, COL) \
    X(fmod, int, const sjni_pgresult, FIELD, COL) \
    X(fformat, int, const sjni_pgresult, FIELD, COL) \
    X(paramtype, sjni_oid, const sjni_pgresult, FIELD, COL) \
    X(getisnull, int, const sjni_pgresult, CELL, ROW_COL) \
    X(getlength, int, const sjni_pgresult, CELL, ROW_COL) \
    X(getvalue, char *, const sjni_pgresult, CELL, ROW_COL)
#define FIELD , int col
#define COL , col
#define CELL , int row, int col
#define ROW_COL , row, col
#define X(name, type, arg, params, args) \
    static type observed_##name(arg *res params) \
    { \
        access_result(res); \
        return sjni_pq.name(res args); \
    }
RESULT_ACCESSORS(X)
#undef X
#define X(name, type, arg, params, args) .name = observed_##name,
const struct sjni_api result_fixture_api = {
    .exec = observed_exec, .clear = observed_clear, RESULT_ACCESSORS(X)
};
#undef X

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ResultCopy_exec0(JNIEnv *env, jclass cls, jlong handle, jbyteArray sql)
{
    if (ledger.handle == 0) {
        /* A foreign entry cannot belong to the admitted thread's receipt. */
        if (atomic_load_explicit(&admitted, memory_order_acquire)) _Exit(EXIT_FAILURE);
        return result_fixture_exec_body(env, cls, handle, sql);
    }
    if (ledger.env != NULL) _Exit(EXIT_FAILURE);
    if (ledger.wire[2] < INT32_MAX) ledger.wire[2]++;
    if (!require(ledger.wire[2] == 1 && handle == ledger.handle)) {
        return result_fixture_exec_body(env, cls, handle, sql);
    }
    ledger.env = env;
    record(ENTER, NONE, 0);
    jobject result = result_fixture_exec_body(env, cls, handle, sql);
    (void) require(ledger.allocating == NONE && released(SQL, PACKED));
    record(RETURN, NONE, (result != NULL) + 2 * pending(env));
    ledger.env = NULL;
    return result;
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
Java_org_stuntgres_pq_ResultCopyFaultFixture_begin0(JNIEnv *env, jclass cls, jint scenario,
                                                   jlong handle)
{
    (void) cls;
    if (ledger.handle != 0) {
        ledger.invalid = true;
        assertion(env, "nested RESULT-COPY receipt interval");
        return;
    }
    if (handle == 0 || scenario < 0 || scenario > MAX_SCENARIO) {
        assertion(env, "invalid RESULT-COPY receipt controls");
        return;
    }
    /* The child also checks the ordinary loader's PQ prefix before taking its lease. */
    if (!sjni_is_loaded() || sjni_pq.libVersion() != 180006) {
        assertion(env, "RESULT-COPY receipt requires the loaded libpq 18.6 provider");
        return;
    }
    if (atomic_exchange_explicit(&admitted, true, memory_order_acquire)) {
        assertion(env, "overlapping RESULT-COPY receipt interval");
        return;
    }
    if (generation == INT64_MAX) {
        atomic_store_explicit(&admitted, false, memory_order_release);
        assertion(env, "RESULT-COPY receipt generation exhausted");
        return;
    }
    ledger = (struct interval) { .wire = { ++generation, scenario, 0 }, .handle = handle };
}

JNIEXPORT jlongArray JNICALL
Java_org_stuntgres_pq_ResultCopyFaultFixture_end0(JNIEnv *env, jclass cls, jboolean abandon)
{
    (void) cls;
    if (ledger.handle == 0 || ledger.env != NULL) {
        assertion(env, "no completed RESULT-COPY receipt interval on this thread");
        return NULL;
    }
    /* Live leftovers stay unreleased: freeing them here would hide an owner leak. */
    bool valid = !ledger.invalid && ledger.allocating == NONE && released(SQL, PACKED)
        && (abandon ? ledger.wire[2] == 0 && ledger.rows == 0
            : ledger.wire[2] == 1 && ledger.rows > 1
                && ledger.wire[HEADER + WIDTH * (ledger.rows - 1)] == RETURN);
    jlong wire[HEADER + WIDTH * ROWS];
    jsize count = HEADER + WIDTH * ledger.rows;
    memcpy(wire, ledger.wire, (size_t) count * sizeof *wire);
    ledger = (struct interval) {0};
    atomic_store_explicit(&admitted, false, memory_order_release);
    if (!valid) {
        assertion(env, "invalid RESULT-COPY ownership receipt");
        return NULL;
    }
    if (abandon) return NULL;
    jlongArray result = (*env)->NewLongArray(env, count);
    if (result != NULL) (*env)->SetLongArrayRegion(env, result, 0, count, wire);
    return result;
}
#endif
