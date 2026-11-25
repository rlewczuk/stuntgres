/* Private EXEC proof link; forced includes target only the frozen EXEC owner, the shipped
 * converter and the shipped utility at their actual call sites. */
#include <stdarg.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "sjni.h"

/* Resource ordinals and the wire layout must match ExecFaultFixture's decoder. */
enum resource { NONE, SQL, RESULT, NAMES, META, STAGE, INDEX, PACKED };

/* Typed hooks reached from the three force-included objects. */
void *exec_fixture_malloc(size_t size);
void exec_fixture_helper_free(void *ptr);
void exec_fixture_owner_free(void *ptr);
void exec_fixture_region(JNIEnv *env, jsize start, jsize len, const jbyte *buf);
void exec_fixture_report(jclass cls);
const sjni_pgresult *exec_fixture_field(const sjni_pgresult *res);
void *exec_fixture_alloc(JNIEnv *env, size_t size, const char *site);
bool exec_fixture_guard(const char *site, bool raised);
void exec_fixture_construct(jobject result);
void exec_fixture_ints(JNIEnv *env, jsize start, jsize len, const jint *buf);
sjni_conn *exec_fixture_conn_of(JNIEnv *env, jlong handle);
char *exec_fixture_dup(JNIEnv *env, jbyteArray array, jsize *len);
jobject exec_fixture_convert(JNIEnv *env, sjni_conn *conn, sjni_pgresult *res);
extern const struct sjni_api exec_fixture_exec_api, exec_fixture_result_api;

#if !defined(EXEC_FIXTURE_UTIL) && !defined(EXEC_FIXTURE_RESULT)
#include "org_stuntgres_pq_ConnExec.h"
/* The renamed frozen bodies keep their source JNIEXPORT; the link map localizes them. */
JNIEXPORT jint JNICALL exec_fixture_send_body(JNIEnv *, jclass, jlong, jbyteArray);
JNIEXPORT jobject JNICALL exec_fixture_get_body(JNIEnv *, jclass, jlong);
#endif

#if defined(EXEC_FIXTURE_UTIL)
/* sjni_util.c: the SQL/temporary malloc (:84), the helper free (:108), the input region
 * (:105), the reporter lookup (:34) and packing's accessor (:171). */
#define malloc(size) exec_fixture_malloc(size)
#define free(ptr) exec_fixture_helper_free(ptr)
#define GetByteArrayRegion(env, array, start, len, buf) \
    GetByteArrayRegion(env, array, start, len, buf), exec_fixture_region(env, start, len, buf)
#define FindClass(env, name) FindClass(env, name), exec_fixture_report(cls)
#define resultErrorField(res, code) resultErrorField(exec_fixture_field(res), code)
#elif defined(EXEC_FIXTURE_RESULT)
/* sjni_result.c: provider accessors/clear, temporaries, guard, constructor, int regions.
 * Each original predicate and assignment still executes its JNI call exactly once. */
#define sjni_pq exec_fixture_result_api
#define free(ptr) exec_fixture_owner_free(ptr)
#define sjni_alloc(env, size) exec_fixture_alloc(env, size, __func__)
#define ExceptionCheck(env) ExceptionCheck(env) ? exec_fixture_guard(__func__, true) \
    : exec_fixture_guard(__func__, false)
#define NewObject(...) NewObject(__VA_ARGS__); exec_fixture_construct(result)
#define SetIntArrayRegion(env, array, start, len, buf) \
    SetIntArrayRegion(env, array, start, len, buf), exec_fixture_ints(env, start, len, buf)
#elif defined(EXEC_FIXTURE_EXEC)
/* sjni_exec.c (frozen 5.4 copy): borrowed handle, SQL copy, provider send/get, caller
 * free, converter admission; the JNI names become the local bodies wrapped below. */
#define sjni_pq exec_fixture_exec_api
#define free(ptr) exec_fixture_owner_free(ptr)
#define sjni_conn_of exec_fixture_conn_of
#define sjni_dup_bytes exec_fixture_dup
#define sjni_result_to_java exec_fixture_convert
#define Java_org_stuntgres_pq_ConnExec_sendQuery0 exec_fixture_send_body
#define Java_org_stuntgres_pq_ConnExec_getResult0 exec_fixture_get_body
#else
#include "org_stuntgres_pq_ExecFaultFixture.h"

/* Ordinals shared with ExecFaultFixture.Action and ExecFaultFixture.Scenario. */
enum action {
    SEND_ENTER, GET_ENTER, ACQUIRE, COPIED_PENDING, ALLOC_FAIL, REPORT, SEND_PROVIDER,
    GET_NULL, GET_RESULT, GUARD, ASSEMBLE, REGION_PENDING, CONSTRUCT, HELPER_FREE,
    OWNER_FREE, CLEAR, PENDING, SEND_RETURN, GET_RETURN
};
enum scenario {
    SEND_ACCEPT, SEND_REFUSE, SEND_ENTRY, SEND_REGION, SEND_OOM, SEND_REPORT_NULL,
    TWO_ROWS, EMPTY, RESULT_PENDING, RESULT_TWO_NULL, RESULT_REGION, END, SCENARIOS
};
enum guard { UNCHECKED, CLEAN, RAISED };
enum { HEADER = 3, WIDTH = 4, ROWS = 64, CALLS = 5 };

/* Admission serializes intervals; live pointers stay in the owner thread's ledger. */
static atomic_bool admitted, foreign;
static jlong generation;
static _Thread_local struct interval {
    jlong wire[HEADER + WIDTH * ROWS], handle;
    struct slot { const void *ptr; jlong token; size_t size; } live[PACKED + 1];
    sjni_pgconn *pg;
    JNIEnv *env;
    enum resource allocating;
    enum guard guard;
    int rows, tokens, scenario;
    bool invalid, sent, got, converting, assembled;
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

static const sjni_conn *bound(void) { return (const sjni_conn *) (intptr_t) ledger.handle; }

/* ptr is a plain (non-const) address: only stored, never read, so fresh memory is fine. */
static void acquire(enum action action, enum resource resource, void *ptr, size_t size)
{
    struct slot *slot = &ledger.live[resource];
    if (!require(slot->ptr == NULL && slot->token == 0)) return;
    *slot = (struct slot) { ptr, ++ledger.tokens, size };
    record(action, resource, slot->token, action == ACQUIRE ? (jlong) size : 0);
}

/* The fixed statement text of each scenario's send (NULL: the scenario sends nothing). */
static const char *statement(int scenario)
{
    switch (scenario) {
    case SEND_REFUSE: return "SELECT 2";
    case SEND_ACCEPT: case SEND_ENTRY: case SEND_REGION: case SEND_OOM: case SEND_REPORT_NULL:
        return "SELECT 1";
    case TWO_ROWS: case RESULT_TWO_NULL: return "SELECT 11 AS a; SELECT 22 AS b";
    case EMPTY: return "";
    case RESULT_PENDING: case RESULT_REGION: return "SELECT 11 AS a";
    default: return NULL;
    }
}

/* ---- sjni_util.c sites ---- */
void *exec_fixture_malloc(size_t size)
{
    if (ledger.env == NULL) return malloc(size);
    enum resource resource = ledger.allocating;
    if (!require(resource != NONE && ledger.live[resource].token == 0)) return malloc(size);
    if (resource == SQL && (ledger.scenario == SEND_OOM || ledger.scenario == SEND_REPORT_NULL)) {
        /* The selected scoped shim allocation fails; nothing is acquired. */
        record(ALLOC_FAIL, SQL, 0, (jlong) size);
        return NULL;
    }
    void *ptr = malloc(size);
    /* Natural allocation failure is not a selected scenario. */
    if (require(ptr != NULL)) acquire(ACQUIRE, resource, ptr, size);
    return ptr;
}

void exec_fixture_region(JNIEnv *env, jsize start, jsize len, const jbyte *buf)
{
    if (ledger.env == NULL) return;
    const struct slot *sql = &ledger.live[SQL];
    const char *text = statement(ledger.scenario);
    bool copied = require(env == ledger.env && ledger.allocating == SQL && sql->ptr != NULL
        && (const void *) buf == sql->ptr && start == 0 && len > 0
        && (size_t) len + 1 == sql->size && text != NULL && strlen(text) == (size_t) len
        && memcmp(buf, text, (size_t) len) == 0);
    /* Only a genuine pending reference after the real valid read marks the phase. */
    if (copied && pending(env)) note(COPIED_PENDING, SQL, 0);
}

void exec_fixture_report(jclass cls)
{
    if (ledger.env != NULL) record(REPORT, NONE, 0, cls != NULL); /* lookup ref or silent */
}

static void access_result(const sjni_pgresult *res)
{
    if (ledger.env == NULL) return;
    if (!require(ledger.converting && ledger.guard == CLEAN && res != NULL
            && res == ledger.live[RESULT].ptr)) return;
    if (!ledger.assembled) { ledger.assembled = true; note(ASSEMBLE, RESULT, 0); }
}

const sjni_pgresult *exec_fixture_field(const sjni_pgresult *res)
{ access_result(res); return res; }

/* Free only a live matching slot in its legal phase; log after the real free completes. */
static void release(void *ptr, enum action action)
{
    if (ledger.env == NULL) { free(ptr); return; }
    enum resource resource = SQL;
    while (resource <= PACKED && (resource == RESULT || ptr == NULL
            || ptr != ledger.live[resource].ptr)) resource++;
    bool legal = resource <= PACKED && (action == HELPER_FREE
        ? resource == SQL && ledger.allocating == SQL && !ledger.sent
        : ledger.allocating == NONE && (resource == SQL ? ledger.sent && !ledger.got
            : ledger.assembled && ledger.live[RESULT].ptr != NULL));
    /* A known invalid retirement is not forwarded, and nothing is swept later. */
    if (!require(legal)) return;
    free(ptr);
    ledger.live[resource].ptr = NULL;
    note(action, resource, pending(ledger.env));
}

void exec_fixture_helper_free(void *ptr) { release(ptr, HELPER_FREE); }
void exec_fixture_owner_free(void *ptr) { release(ptr, OWNER_FREE); }

/* ---- sjni_result.c sites ---- */
void *exec_fixture_alloc(JNIEnv *env, size_t size, const char *site)
{
    if (ledger.env == NULL) return sjni_alloc(env, size);
    /* copy_fields takes names then meta, copy_cells stage then index, build the packing. */
    enum resource resource = strcmp(site, "copy_fields") == 0
        ? (ledger.live[NAMES].token != 0 ? META : NAMES)
        : strcmp(site, "copy_cells") == 0 ? (ledger.live[STAGE].token != 0 ? INDEX : STAGE)
        : strcmp(site, "build") == 0 ? PACKED : NONE;
    (void) require(env == ledger.env && ledger.assembled && ledger.allocating == NONE
        && resource != NONE);
    ledger.allocating = resource;
    void *ptr = sjni_alloc(env, size);
    ledger.allocating = NONE;
    (void) require(ptr == ledger.live[resource].ptr);
    return ptr;
}

bool exec_fixture_guard(const char *site, bool raised)
{
    if (ledger.env != NULL && strcmp(site, "sjni_result_to_java") == 0) {
        (void) require(ledger.converting && ledger.guard == UNCHECKED
            && ledger.live[RESULT].ptr != NULL && released(NAMES, PACKED));
        ledger.guard = raised ? RAISED : CLEAN;
        note(GUARD, RESULT, raised);
    }
    return raised;
}

void exec_fixture_construct(jobject result)
{
    if (ledger.env == NULL) return;
    (void) require(ledger.assembled && ledger.guard == CLEAN && released(NAMES, PACKED));
    note(CONSTRUCT, RESULT, result != NULL);
}

void exec_fixture_ints(JNIEnv *env, jsize start, jsize len, const jint *buf)
{
    if (ledger.env == NULL || buf == NULL) return;
    enum resource resource = (const void *) buf == ledger.live[META].ptr ? META
        : (const void *) buf == ledger.live[INDEX].ptr ? INDEX : NONE;
    if (resource == NONE) return; /* the parameter-type store uses a local value */
    bool stored = require(env == ledger.env && start == 0 && len > 0
        && (size_t) len * sizeof *buf == ledger.live[resource].size);
    if (stored && pending(env)) note(REGION_PENDING, resource, 0);
}

/* Inside an interval only the two ConnExec natives may reach the converter or provider. */
static sjni_pgresult *observed_exec(sjni_pgconn *conn, const char *query)
{
    if (ledger.handle != 0) ledger.invalid = true;
    return sjni_pq.exec(conn, query);
}

static void observed_clear(sjni_pgresult *res)
{
    if (ledger.env == NULL) {
        if (ledger.handle != 0) ledger.invalid = true;
        sjni_pq.clear(res);
        return;
    }
    if (!require(ledger.converting && ledger.guard != UNCHECKED && res != NULL
            && res == ledger.live[RESULT].ptr && released(NAMES, PACKED))) return;
    sjni_pq.clear(res);
    ledger.live[RESULT].ptr = NULL;
    note(CLEAR, RESULT, pending(ledger.env));
}

/* Every accessor the converter uses forwards the same result and arguments unchanged. */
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
#define X(name, type, arg, params, args) static type observed_##name(arg *res params) \
    { access_result(res); return sjni_pq.name(res args); }
RESULT_ACCESSORS(X)
#undef X
#define X(name, type, arg, params, args) .name = observed_##name,
const struct sjni_api exec_fixture_result_api = {
    .exec = observed_exec, .clear = observed_clear, RESULT_ACCESSORS(X)
};
#undef X

/* ---- sjni_exec.c sites ---- */
sjni_conn *exec_fixture_conn_of(JNIEnv *env, jlong handle)
{
    sjni_conn *conn = sjni_conn_of(env, handle);
    if (ledger.env != NULL) (void) require(env == ledger.env && !ledger.sent && !ledger.got
        && (conn == NULL || (conn == bound() && conn->pg == ledger.pg)));
    return conn;
}

char *exec_fixture_dup(JNIEnv *env, jbyteArray array, jsize *len)
{
    if (ledger.env == NULL) return sjni_dup_bytes(env, array, len);
    (void) require(env == ledger.env && len == NULL && ledger.allocating == NONE
        && !ledger.sent && ledger.live[SQL].token == 0);
    ledger.allocating = SQL;
    char *copy = sjni_dup_bytes(env, array, len);
    ledger.allocating = NONE;
    (void) require(copy == ledger.live[SQL].ptr);
    return copy;
}

static int observed_send(sjni_pgconn *conn, const char *query)
{
    if (ledger.env == NULL) return sjni_pq.sendQuery(conn, query);
    const char *text = statement(ledger.scenario);
    (void) require(!ledger.sent && conn == ledger.pg && query != NULL
        && (const void *) query == ledger.live[SQL].ptr && text != NULL
        && strlen(text) + 1 == ledger.live[SQL].size && strcmp(query, text) == 0);
    int ok = sjni_pq.sendQuery(conn, query);
    ledger.sent = true;
    (void) require(ok == 0 || ok == 1);
    note(SEND_PROVIDER, SQL, ok);
    return ok;
}

static sjni_pgresult *observed_get(sjni_pgconn *conn)
{
    if (ledger.env == NULL) return sjni_pq.getResult(conn);
    (void) require(!ledger.got && conn == ledger.pg);
    sjni_pgresult *res = sjni_pq.getResult(conn);
    ledger.got = true;
    if (res == NULL) note(GET_NULL, NONE, 0);
    else acquire(GET_RESULT, RESULT, res, 0);
    return res;
}

const struct sjni_api exec_fixture_exec_api = {
    .sendQuery = observed_send, .getResult = observed_get
};

jobject exec_fixture_convert(JNIEnv *env, sjni_conn *conn, sjni_pgresult *res)
{
    if (ledger.env == NULL) return sjni_result_to_java(env, conn, res);
    /* Admit the same nonnull provider result to the converter exactly once. */
    (void) require(env == ledger.env && conn == bound() && ledger.got && !ledger.converting
        && res != NULL && res == ledger.live[RESULT].ptr);
    ledger.converting = true;
    jobject out = sjni_result_to_java(env, conn, res);
    (void) require(ledger.guard != UNCHECKED && released(RESULT, PACKED));
    return out;
}

/* ---- the actual JNI entries ---- */
static bool enter(JNIEnv *env, jlong handle)
{
    if (ledger.handle == 0) {
        /* A foreign entry cannot belong to the admitted thread's receipt. */
        if (atomic_load_explicit(&admitted, memory_order_acquire))
            atomic_store_explicit(&foreign, true, memory_order_release);
        return false;
    }
    if (ledger.env != NULL) _Exit(EXIT_FAILURE);
    if (ledger.wire[2] < INT32_MAX) ledger.wire[2]++;
    /* The previous invocation must have retired everything; tokens stay monotonic. */
    if (!require(ledger.wire[2] <= CALLS && handle == ledger.handle
            && ledger.allocating == NONE && released(SQL, PACKED))) return false;
    for (enum resource r = NONE; r <= PACKED; r++) ledger.live[r] = (struct slot) {0};
    ledger.guard = UNCHECKED;
    ledger.sent = ledger.got = ledger.converting = ledger.assembled = false;
    ledger.env = env;
    return true;
}

static void leave(JNIEnv *env, enum action action, jlong detail, jlong failure, bool domain)
{
    bool raised = pending(env);
    (void) require(domain && (!raised || detail == failure) && ledger.allocating == NONE
        && released(SQL, PACKED));
    if (raised) record(PENDING, NONE, 0, 0);
    record(action, NONE, 0, detail);
    ledger.env = NULL;
}

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_ConnExec_sendQuery0(JNIEnv *env, jclass cls, jlong handle, jbyteArray jsql)
{
    if (!enter(env, handle)) return exec_fixture_send_body(env, cls, handle, jsql);
    record(SEND_ENTER, NONE, 0, 0);
    jint ok = exec_fixture_send_body(env, cls, handle, jsql);
    leave(env, SEND_RETURN, ok, -1, ok >= -1 && ok <= 1);
    return ok;
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ConnExec_getResult0(JNIEnv *env, jclass cls, jlong handle)
{
    if (!enter(env, handle)) return exec_fixture_get_body(env, cls, handle);
    record(GET_ENTER, NONE, 0, 0);
    jobject out = exec_fixture_get_body(env, cls, handle);
    /* The failure token is the actual declaring-class handle, compared by value. */
    jlong kind = out == NULL ? 0 : out == (jobject) cls ? 2 : 1;
    leave(env, GET_RETURN, kind, 2, true);
    return out;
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
Java_org_stuntgres_pq_ExecFaultFixture_begin0(JNIEnv *env, jclass cls, jint scenario,
                                             jlong handle)
{
    (void) cls;
    /* The child also checks the ordinary loader's PQ prefix before taking its lease. */
    const char *refusal = ledger.handle != 0 ? "nested EXEC receipt interval"
        : handle == 0 || scenario < 0 || scenario >= SCENARIOS ? "invalid EXEC receipt controls"
        : !sjni_is_loaded() || sjni_pq.libVersion() != 180006
            ? "EXEC receipt requires the loaded libpq 18.6 provider"
        : ((const sjni_conn *) (intptr_t) handle)->pg == NULL
            ? "EXEC receipt requires a live borrowed connection"
        : generation == INT64_MAX ? "EXEC receipt generation exhausted"
        : atomic_exchange_explicit(&admitted, true, memory_order_acquire)
            ? "overlapping EXEC receipt interval" : NULL;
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
Java_org_stuntgres_pq_ExecFaultFixture_end0(JNIEnv *env, jclass cls, jboolean abandon)
{
    (void) cls;
    if (ledger.handle == 0 || ledger.env != NULL) {
        assertion(env, "no completed EXEC receipt interval on this thread");
        return NULL;
    }
    /* Live leftovers stay unreleased: freeing them here would hide an owner leak. */
    jlong calls = ledger.wire[2];
    jlong last = ledger.rows == 0 ? -1 : ledger.wire[HEADER + WIDTH * (ledger.rows - 1)];
    bool valid = !ledger.invalid && !atomic_load_explicit(&foreign, memory_order_acquire)
        && ledger.allocating == NONE && released(SQL, PACKED) && calls >= 1 && calls <= CALLS
        && (last == SEND_RETURN || last == GET_RETURN) && !pending(env);
    jlong wire[HEADER + WIDTH * ROWS];
    jsize count = HEADER + WIDTH * ledger.rows;
    memcpy(wire, ledger.wire, (size_t) count * sizeof *wire);
    ledger = (struct interval) {0};
    atomic_store_explicit(&foreign, false, memory_order_release);
    atomic_store_explicit(&admitted, false, memory_order_release);
    /* An abandoned interval never yields a receipt, valid or not. */
    if (abandon) return NULL;
    if (!valid) {
        assertion(env, "invalid EXEC ownership receipt");
        return NULL;
    }
    jlongArray result = (*env)->NewLongArray(env, count);
    if (result != NULL) (*env)->SetLongArrayRegion(env, result, 0, count, wire);
    return result;
}
#endif
