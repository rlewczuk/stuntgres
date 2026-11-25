/* Private COPY proof link. Force-included only into the actual COPY owner (section 7.5)
 * and the live sjni_util.c at their real call sites; compiled alone it is the companion
 * that keeps the receipt. It never clones or alters a JNIEnv table or the provider. */
#include <stdarg.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "sjni.h"

/* Typed hooks reached only from the two force-included objects. */
void *copy_fixture_malloc(size_t size);
void copy_fixture_helper_free(void *ptr), copy_fixture_owner_free(void *ptr);
void copy_fixture_region(JNIEnv *env, jbyteArray array, jsize start, jsize len,
                         const jbyte *buf, bool helper);
void copy_fixture_report(jclass cls);
JNIEnv *copy_fixture_throw(JNIEnv *env, jthrowable exc);
void copy_fixture_new_array(JNIEnv *env, const char *site, jbyteArray array, jsize len);
void copy_fixture_store(JNIEnv *env, const char *site, jbyteArray array, jsize start,
                        jsize len, const jbyte *buf);
void copy_fixture_delete(const char *site, jobject ref);
sjni_conn *copy_fixture_conn_of(JNIEnv *env, jlong handle);
void *copy_fixture_alloc(JNIEnv *env, size_t size);
char *copy_fixture_dup(JNIEnv *env, jbyteArray array, jsize *len);
jbyteArray copy_fixture_new_bytes(JNIEnv *env, const char *data, size_t len);
void copy_fixture_throw_conn(JNIEnv *env, sjni_conn *conn, const char *what);
extern const struct sjni_api copy_fixture_provider;

#ifndef COPY_FIXTURE_UTIL
#include "org_stuntgres_pq_ConnCopy.h"
/* The renamed frozen bodies keep their source JNIEXPORT; the link map localizes them. */
JNIEXPORT jint JNICALL copy_fixture_data_body(JNIEnv *, jclass, jlong, jbyteArray, jint, jint);
JNIEXPORT jint JNICALL copy_fixture_end_body(JNIEnv *, jclass, jlong, jbyteArray);
JNIEXPORT jobject JNICALL copy_fixture_get_body(JNIEnv *, jclass, jlong);
#endif

#if defined(COPY_FIXTURE_OWNER)
/* sjni_copy.c: the borrowed handle, the input copy (DATA region, END helper), the four
 * COPY provider calls, the owner free, row conversion and the GET refusal reporter. */
#define sjni_pq copy_fixture_provider
#define free(ptr) copy_fixture_owner_free(ptr)
#define sjni_conn_of copy_fixture_conn_of
#define sjni_alloc copy_fixture_alloc
#define sjni_dup_bytes copy_fixture_dup
#define sjni_new_bytes copy_fixture_new_bytes
#define sjni_throw_conn copy_fixture_throw_conn
#define GetByteArrayRegion(env, array, start, len, buf) \
    GetByteArrayRegion(env, array, start, len, buf), \
    copy_fixture_region(env, array, start, len, buf, false)
#define Java_org_stuntgres_pq_ConnCopy_putCopyData0 copy_fixture_data_body
#define Java_org_stuntgres_pq_ConnCopy_putCopyEnd0 copy_fixture_end_body
#define Java_org_stuntgres_pq_ConnCopy_getCopyData0 copy_fixture_get_body
#elif defined(COPY_FIXTURE_UTIL)
/* sjni_util.c: the shim malloc (:84), the helper free (:108) and region (:105), the
 * reporter's lookup (:34) and Throw argument (:52), and the row conversion's NewByteArray
 * (:131), store (:136) and local deletion (:139). The utility-only rename of the reporter
 * local `bytes` lets one post-assignment observer name both NewByteArray results; each
 * real JNI call still executes once with the same JNIEnv and arguments. */
#define malloc(size) copy_fixture_malloc(size)
#define free(ptr) copy_fixture_helper_free(ptr)
#define GetByteArrayRegion(env, array, start, len, buf) \
    GetByteArrayRegion(env, array, start, len, buf), \
    copy_fixture_region(env, array, start, len, buf, true)
#define FindClass(env, name) FindClass(env, name), copy_fixture_report(cls)
#define Throw(env, exc) Throw(copy_fixture_throw(env, exc), exc)
#define bytes array
#define NewByteArray(env, len) NewByteArray(env, len), \
    copy_fixture_new_array(env, __func__, array, len)
#define SetByteArrayRegion(env, array, start, len, buf) \
    SetByteArrayRegion(env, array, start, len, buf), \
    copy_fixture_store(env, __func__, array, start, len, buf)
#define DeleteLocalRef(env, ref) DeleteLocalRef(env, ref), copy_fixture_delete(__func__, ref)
#else
#include "org_stuntgres_pq_CopyFaultFixture.h"

/* Codes shared with CopyFaultFixture: Operation and Action are ordinal + 1, the rest
 * ordinal. The wire is [generation, op, fault, invocations, invalid] + (action, token,
 * value) triples; it never carries pointers, references, payload bytes or expectations. */
enum op { DATA = 1, ZERO_DATA, END_NULL, END_TEXT, GET };
enum fault { NONE, DENY, DENY_SILENT, INPUT_PENDING, ARRAY_SILENT, STORE_PENDING, REPORT_SILENT };
enum action {
    ENTER = 1, INPUT_ALLOC, INPUT_DENIED, INPUT_REGION, INPUT_REGION_PENDING, SEND, OWNER_FREE,
    HELPER_FREE, GET_ROW, GET_EOF, GET_ERROR, CONVERT, ROW_ARRAY, ROW_ARRAY_NULL, ROW_STORE,
    ROW_STORE_PENDING, ROW_LOCAL_DELETE, ROW_FREE, REPORT_CLASS, REPORT_THROW, PENDING,
    RETURN_CODE, RETURN_ROW, RETURN_EOF, RETURN_CLASS
};
enum token { T_NONE, T_INPUT, T_ROW };
enum { HEADER = 5, WIDTH = 3, EVENTS = 9, BYTES = 32 };

/* One child-wide admission; live identities stay in the admitted thread's ledger. */
static atomic_bool admitted, foreign;
static jlong generation;
static _Thread_local struct ledger {
    jlong wire[HEADER + WIDTH * EVENTS], handle;
    sjni_pgconn *pg;
    JNIEnv *env;                         /* non-NULL only inside the admitted COPY body */
    jobject array, row_array, converted; /* raw values: compared, never dereferenced */
    void *input;                         /* live shim input allocation */
    char *row;                           /* live provider row */
    size_t input_size;
    int op, fault, offset, n, events, row_len;
    unsigned char expected[BYTES];
    bool invalid, allocating, converting, reporting;
} ledger;

static bool require(bool ok) { if (!ok) ledger.invalid = true; return ok; }
static bool inside(void) { return ledger.env != NULL; }
static bool pending(JNIEnv *env) { return (*env)->ExceptionCheck(env); }
static jlong last(void)
{ return ledger.events == 0 ? 0 : ledger.wire[HEADER + WIDTH * (ledger.events - 1)]; }
static void record(enum action action, enum token token, jlong value)
{
    if (!require(ledger.events < EVENTS)) return;
    jlong *row = ledger.wire + HEADER + WIDTH * ledger.events++;
    row[0] = action, row[1] = token, row[2] = value;
}

/* Actual bytes against the bounded copy taken at begin0, never the other way round. */
static bool matches(const void *data, jsize len)
{
    return data != NULL && len == ledger.n && len > 0 && len <= BYTES
        && memcmp(data, ledger.expected, (size_t) len) == 0;
}
static size_t input_size(void) { return (size_t) ledger.n + (ledger.op == END_TEXT); }

/* ---- sjni_util.c sites ---- */
void *copy_fixture_malloc(size_t size)
{
    /* Inside a COPY body only the selected input allocation reaches the shim malloc. */
    if (!inside() || !require(ledger.allocating && ledger.input == NULL && last() == ENTER
            && size == input_size())) return malloc(size);
    if (ledger.fault == DENY || ledger.fault == DENY_SILENT) {
        record(INPUT_DENIED, T_NONE, (jlong) size); /* the selected shim malloc fails */
        return NULL;
    }
    void *ptr = malloc(size);
    if (require(ptr != NULL)) { /* natural exhaustion is not a selected outcome */
        ledger.input = ptr, ledger.input_size = size;
        record(INPUT_ALLOC, T_INPUT, (jlong) size);
    }
    return ptr;
}

void copy_fixture_region(JNIEnv *env, jbyteArray array, jsize start, jsize len,
                         const jbyte *buf, bool helper)
{
    if (!inside()) return;
    bool raised = pending(env);
    /* The selected array, extent and live destination; contents after the real read. */
    if (require(env == ledger.env && last() == INPUT_ALLOC && ledger.input != NULL
            && (const void *) buf == ledger.input && array == ledger.array
            && (helper ? ledger.op == END_TEXT && start == 0
                : ledger.op == DATA && start == ledger.offset)
            && matches(buf, len) && raised == (ledger.fault == INPUT_PENDING)))
        record(raised ? INPUT_REGION_PENDING : INPUT_REGION, T_INPUT, len);
}

/* Retire only the live matched input in its legal phase: the slot is cleared and the
 * extent kept before the real free; completion is appended only afterwards. */
static void retire_input(void *ptr, enum action action)
{
    if (!require(ptr != NULL && ptr == ledger.input)) return;
    size_t size = ledger.input_size;
    ledger.input = NULL;
    free(ptr);
    record(action, T_INPUT, (jlong) size);
}

void copy_fixture_helper_free(void *ptr)
{
    if (!inside()) { free(ptr); return; }
    /* Only sjni_dup_bytes's early release after a pending real read; others not forwarded. */
    if (require(ledger.op == END_TEXT && last() == INPUT_REGION_PENDING))
        retire_input(ptr, HELPER_FREE);
}

void copy_fixture_report(jclass cls)
{
    /* The reporter lookup after the denied input malloc or inside the GET refusal. */
    if (inside() && require(last() == INPUT_DENIED || (ledger.reporting && last() == GET_ERROR)))
        record(REPORT_CLASS, T_NONE, cls != NULL);
}

JNIEnv *copy_fixture_throw(JNIEnv *env, jthrowable exc)
{
    /* The genuine reporter's PqException argument at the selected JNI Throw. */
    if (inside() && require(env == ledger.env && exc != NULL && last() == REPORT_CLASS
            && ledger.wire[HEADER + WIDTH * (ledger.events - 1) + 2] == 1))
        record(REPORT_THROW, T_NONE, 0);
    return env;
}

static bool converting_site(const char *site)
{ return inside() && strcmp(site, "sjni_new_bytes") == 0; }
void copy_fixture_new_array(JNIEnv *env, const char *site, jbyteArray array, jsize len)
{
    if (!converting_site(site)) return; /* the reporter's message array is not a row */
    bool raised = pending(env);
    if (!require(ledger.converting && last() == CONVERT && len == ledger.row_len && !raised
            && (array == NULL) == (ledger.fault == ARRAY_SILENT))) return;
    ledger.row_array = array;
    record(array != NULL ? ROW_ARRAY : ROW_ARRAY_NULL, T_ROW, len);
}

void copy_fixture_store(JNIEnv *env, const char *site, jbyteArray array, jsize start,
                        jsize len, const jbyte *buf)
{
    if (!converting_site(site)) return;
    bool raised = pending(env);
    if (require(ledger.converting && last() == ROW_ARRAY && array != NULL
            && array == ledger.row_array && start == 0 && len == ledger.row_len
            && (const char *) buf == ledger.row && raised == (ledger.fault == STORE_PENDING)))
        record(raised ? ROW_STORE_PENDING : ROW_STORE, T_ROW, len);
}

void copy_fixture_delete(const char *site, jobject ref)
{
    /* Compares only the raw value of the local reference the real call just deleted. */
    if (converting_site(site) && require(ledger.converting && last() == ROW_STORE_PENDING
            && ref != NULL && ref == ledger.row_array))
        record(ROW_LOCAL_DELETE, T_ROW, ledger.row_len);
}

/* ---- sjni_copy.c sites ---- */
sjni_conn *copy_fixture_conn_of(JNIEnv *env, jlong handle)
{
    sjni_conn *conn = sjni_conn_of(env, handle);
    if (inside()) (void) require(env == ledger.env && last() == ENTER && conn != NULL
        && handle == ledger.handle && conn->pg == ledger.pg);
    return conn;
}

void *copy_fixture_alloc(JNIEnv *env, size_t size)
{
    if (!inside()) return sjni_alloc(env, size);
    (void) require(env == ledger.env && ledger.op == DATA && last() == ENTER
        && !ledger.allocating && size == (size_t) ledger.n);
    ledger.allocating = true;
    void *ptr = sjni_alloc(env, size);
    ledger.allocating = false;
    (void) require(ptr == ledger.input && (ptr != NULL) == (last() == INPUT_ALLOC));
    return ptr;
}

char *copy_fixture_dup(JNIEnv *env, jbyteArray array, jsize *len)
{
    if (!inside()) return sjni_dup_bytes(env, array, len);
    (void) require(env == ledger.env && ledger.op == END_TEXT && last() == ENTER
        && !ledger.allocating && array == ledger.array && len == NULL);
    ledger.allocating = true;
    char *copy = sjni_dup_bytes(env, array, len);
    ledger.allocating = false;
    /* A returned copy is the same live allocation, read and terminated before the send. */
    (void) require((void *) copy == ledger.input
        && (copy == NULL || (last() == INPUT_REGION && copy[ledger.n] == '\0')));
    return copy;
}

jbyteArray copy_fixture_new_bytes(JNIEnv *env, const char *data, size_t len)
{
    if (!inside()) return sjni_new_bytes(env, data, len);
    if (require(env == ledger.env && ledger.op == GET && last() == GET_ROW
            && !ledger.converting && data != NULL && data == ledger.row
            && len == (size_t) ledger.row_len))
        record(CONVERT, T_ROW, (jlong) len);
    ledger.converting = true;
    jbyteArray out = sjni_new_bytes(env, data, len);
    ledger.converting = false;
    /* Success is the stored array; failure retired its local or never had one. */
    (void) require(out == NULL ? last() == ROW_ARRAY_NULL || last() == ROW_LOCAL_DELETE
        : out == ledger.row_array && last() == ROW_STORE);
    ledger.converted = out;
    return out;
}

void copy_fixture_throw_conn(JNIEnv *env, sjni_conn *conn, const char *what)
{
    if (!inside()) { sjni_throw_conn(env, conn, what); return; }
    (void) require(env == ledger.env && ledger.op == GET && last() == GET_ERROR
        && !ledger.reporting && conn != NULL && conn->pg == ledger.pg
        && strcmp(what, "reading COPY data") == 0);
    ledger.reporting = true;
    sjni_throw_conn(env, conn, what);
    ledger.reporting = false;
}

void copy_fixture_owner_free(void *ptr)
{
    if (!inside()) { free(ptr); return; }
    if (ptr == NULL) { /* null completion owns nothing: forward free(NULL), record nothing */
        (void) require(ledger.op == END_NULL && last() == SEND);
        free(ptr);
    } else if (require(last() == SEND || (ledger.op == DATA && last() == INPUT_REGION_PENDING))) {
        retire_input(ptr, OWNER_FREE);
    }
}

/* COPY-only forwarding: each matched call reaches the loader-populated sjni_pq once with
 * unchanged arguments and result; a mismatched one is not forwarded. */
static int observed_put_data(sjni_pgconn *conn, const char *buffer, int nbytes)
{
    if (!inside()) return sjni_pq.putCopyData(conn, buffer, nbytes);
    if (!require(ledger.op == DATA && last() == INPUT_REGION && conn == ledger.pg
            && (const void *) buffer == ledger.input && matches(buffer, nbytes))) return -1;
    int rc = sjni_pq.putCopyData(conn, buffer, nbytes);
    (void) require(rc == 1 || rc == -1);
    record(SEND, T_INPUT, rc);
    return rc;
}

static int observed_put_end(sjni_pgconn *conn, const char *errormsg)
{
    if (!inside()) return sjni_pq.putCopyEnd(conn, errormsg);
    bool ok = conn == ledger.pg && (errormsg == NULL
        ? ledger.op == END_NULL && last() == ENTER
        : ledger.op == END_TEXT && last() == INPUT_REGION
            && (const void *) errormsg == ledger.input && matches(errormsg, ledger.n)
            && errormsg[ledger.n] == '\0');
    if (!require(ok)) return -1;
    int rc = sjni_pq.putCopyEnd(conn, errormsg);
    (void) require(rc == 1 || rc == -1);
    record(SEND, errormsg == NULL ? T_NONE : T_INPUT, rc);
    return rc;
}

static int observed_get(sjni_pgconn *conn, char **buffer, int async)
{
    if (!inside()) return sjni_pq.getCopyData(conn, buffer, async);
    if (!require(ledger.op == GET && last() == ENTER && conn == ledger.pg && buffer != NULL
            && *buffer == NULL && async == 0)) return -2;
    int n = sjni_pq.getCopyData(conn, buffer, async);
    if (n > 0 && *buffer != NULL) {
        ledger.row = *buffer, ledger.row_len = n;
        (void) require(matches(*buffer, n));
        record(GET_ROW, T_ROW, n);
    } else if (require(*buffer == NULL && ledger.n == 0 && (n == -1 || n == -2))) {
        record(n == -1 ? GET_EOF : GET_ERROR, T_NONE, n);
    }
    return n;
}

static void observed_freemem(void *ptr)
{
    if (!inside()) { sjni_pq.freemem(ptr); return; }
    jlong prior = last();
    if (!require(ledger.op == GET && ptr != NULL && ptr == ledger.row && !ledger.converting
            && (prior == ROW_STORE || prior == ROW_ARRAY_NULL || prior == ROW_LOCAL_DELETE)))
        return;
    ledger.row = NULL;
    sjni_pq.freemem(ptr);
    record(ROW_FREE, T_ROW, ledger.row_len);
}

const struct sjni_api copy_fixture_provider = {
    .putCopyData = observed_put_data, .putCopyEnd = observed_put_end,
    .getCopyData = observed_get, .freemem = observed_freemem
};

/* ---- the actual JNI entries ---- */
static bool enter(JNIEnv *env, int op, jlong handle, jobject array, jint offset, jint length)
{
    if (ledger.handle == 0) {
        /* A COPY entry outside the admitted thread's interval cannot join its receipt. */
        if (atomic_load_explicit(&admitted, memory_order_acquire))
            atomic_store_explicit(&foreign, true, memory_order_release);
        return false;
    }
    if (ledger.wire[3] < INT32_MAX) ledger.wire[3]++;
    if (!require(!inside() && ledger.wire[3] == 1 && ledger.events == 0 && op == ledger.op
            && handle == ledger.handle && offset == (op == DATA ? ledger.offset : 0)
            && length == (op == DATA ? ledger.n : 0))) return false;
    ledger.env = env, ledger.array = array;
    record(ENTER, T_NONE, 0);
    return true;
}

/* The actual native result and pending bit; pending is admitted only with a failure. */
static void leave(JNIEnv *env, enum action action, enum token token, jlong value, bool valid,
                  bool failure)
{
    bool raised = pending(env);
    (void) require(valid && (!raised || failure) && env == ledger.env && ledger.input == NULL
        && ledger.row == NULL && !ledger.allocating && !ledger.converting && !ledger.reporting);
    record(PENDING, T_NONE, raised);
    record(action, token, value);
    ledger.env = NULL;
}

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_ConnCopy_putCopyData0(JNIEnv *env, jclass cls, jlong handle,
                                            jbyteArray jbuffer, jint offset, jint length)
{
    if (!enter(env, DATA, handle, jbuffer, offset, length))
        return copy_fixture_data_body(env, cls, handle, jbuffer, offset, length);
    jint rc = copy_fixture_data_body(env, cls, handle, jbuffer, offset, length);
    leave(env, RETURN_CODE, T_NONE, rc, rc == 1 || rc == -1 || rc == -2, rc == -2);
    return rc;
}

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_ConnCopy_putCopyEnd0(JNIEnv *env, jclass cls, jlong handle,
                                           jbyteArray jerror)
{
    if (!enter(env, jerror == NULL ? END_NULL : END_TEXT, handle, jerror, 0, 0))
        return copy_fixture_end_body(env, cls, handle, jerror);
    jint rc = copy_fixture_end_body(env, cls, handle, jerror);
    leave(env, RETURN_CODE, T_NONE, rc, rc == 1 || rc == -1 || rc == -2, rc == -2);
    return rc;
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ConnCopy_getCopyData0(JNIEnv *env, jclass cls, jlong handle)
{
    if (!enter(env, GET, handle, NULL, 0, 0)) return copy_fixture_get_body(env, cls, handle);
    jobject out = copy_fixture_get_body(env, cls, handle);
    /* The class marker is the actual incoming declaring class, compared by value. */
    enum action action = out == NULL ? RETURN_EOF : out == (jobject) cls ? RETURN_CLASS
        : RETURN_ROW;
    bool row = action == RETURN_ROW;
    leave(env, action, row ? T_ROW : T_NONE, row ? ledger.row_len : 0,
        !row || out == ledger.converted, action == RETURN_CLASS);
    return out;
}

/* Only outside the COPY body and with the agent disarmed: begin0 and end0. */
static void assertion(JNIEnv *env, const char *message)
{
    jclass cls = pending(env) ? NULL : (*env)->FindClass(env, "java/lang/AssertionError");
    if (cls != NULL) (void) (*env)->ThrowNew(env, cls, message);
    if (cls != NULL) (*env)->DeleteLocalRef(env, cls);
}

JNIEXPORT void JNICALL
Java_org_stuntgres_pq_CopyFaultFixture_begin0(JNIEnv *env, jclass cls, jint op, jint fault,
                                             jlong handle, jint offset, jbyteArray expected)
{
    (void) cls;
    jsize n = expected == NULL ? 0 : (*env)->GetArrayLength(env, expected);
    const sjni_conn *conn = (const sjni_conn *) (intptr_t) handle;
    /* The child also checks the ordinary loader's PQ prefix and path before its lease. */
    const char *refusal = ledger.handle != 0 ? "nested COPY receipt interval"
        : op < DATA || op > GET || fault < NONE || fault > REPORT_SILENT || handle == 0
            || offset < 0 || n < 0 || n > BYTES ? "invalid COPY receipt controls"
        : !sjni_is_loaded() || sjni_pq.libVersion() != 180006
            ? "COPY receipt requires the loaded libpq 18.6 provider"
        : conn->pg == NULL ? "COPY receipt requires a live borrowed connection"
        : generation == INT64_MAX ? "COPY receipt generation exhausted"
        : atomic_exchange_explicit(&admitted, true, memory_order_acq_rel)
            ? "overlapping COPY receipt interval" : NULL;
    if (refusal != NULL) {
        if (ledger.handle != 0) ledger.invalid = true;
        assertion(env, refusal);
        return;
    }
    atomic_store_explicit(&foreign, false, memory_order_release);
    ledger = (struct ledger) { .wire = { ++generation, op, fault, 0, 0 }, .handle = handle,
        .pg = conn->pg, .op = op, .fault = fault, .offset = offset, .n = n };
    /* Expected bytes are copied into bounded native storage before any fault is armed. */
    if (n > 0) (*env)->GetByteArrayRegion(env, expected, 0, n, (jbyte *) ledger.expected);
    if ((*env)->ExceptionCheck(env)) {
        ledger = (struct ledger) {0};
        atomic_store_explicit(&admitted, false, memory_order_release);
    }
}

JNIEXPORT jlongArray JNICALL
Java_org_stuntgres_pq_CopyFaultFixture_end0(JNIEnv *env, jclass cls)
{
    (void) cls;
    if (ledger.handle == 0 || inside()) {
        assertion(env, "no completed COPY receipt interval on this thread");
        return NULL;
    }
    jlong calls = ledger.wire[3], tail = last();
    /* Live leftovers stay unreleased: freeing them here would hide an owner leak. */
    bool valid = !ledger.invalid && !atomic_load_explicit(&foreign, memory_order_acquire)
        && ledger.input == NULL && ledger.row == NULL && !ledger.allocating
        && !ledger.converting && !ledger.reporting
        && (ledger.op == ZERO_DATA ? calls == 0 && ledger.events == 0
            : calls == 1 && ledger.events >= 4 && tail >= RETURN_CODE);
    jlong wire[HEADER + WIDTH * EVENTS];
    jsize count = HEADER + WIDTH * ledger.events;
    memcpy(wire, ledger.wire, (size_t) count * sizeof *wire);
    /* Admission is released before any JNI allocation, including a failed translation. */
    ledger = (struct ledger) {0};
    atomic_store_explicit(&foreign, false, memory_order_release);
    atomic_store_explicit(&admitted, false, memory_order_release);
    if (!valid) {
        assertion(env, "invalid COPY ownership receipt");
        return NULL;
    }
    jlongArray result = (*env)->NewLongArray(env, count);
    if (result != NULL) (*env)->SetLongArrayRegion(env, result, 0, count, wire);
    return result;
}
#endif
