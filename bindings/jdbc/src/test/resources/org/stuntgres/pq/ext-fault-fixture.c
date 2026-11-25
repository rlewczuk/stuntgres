/* Private EXT proof link. The forced includes touch only the frozen owner and sjni_util.c. */
#include <stdarg.h>
#include <stdbool.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "sjni.h"

#if !defined(EXT_FIXTURE_UTIL)
struct ext_dispatch {
    int (*Xreset)(sjni_pgconn *);
    int (*Xdump)(sjni_pgconn *, char **, size_t *);
    int (*Xrestore)(sjni_pgconn *, const char *, size_t);
    void (*freemem)(void *);
};
extern const struct ext_dispatch ext_fixture_pq;
jint JNICALL ext_fixture_reset_body(JNIEnv *, jclass, jlong);
jobject JNICALL ext_fixture_dump_body(JNIEnv *, jclass, jlong);
jint JNICALL ext_fixture_restore_body(JNIEnv *, jclass, jlong, jbyteArray);
#endif

#if defined(EXT_FIXTURE_UTIL)
void *ext_fixture_malloc(size_t);
void ext_fixture_helper_free(void *);
void ext_fixture_region(JNIEnv *, jbyteArray, jsize, jsize, const jbyte *);
void ext_fixture_report(JNIEnv *, jclass);
void ext_fixture_array_new(const char *, JNIEnv *, jsize, jbyteArray);
void ext_fixture_array_store(const char *, JNIEnv *, jbyteArray, jsize, jsize, const jbyte *);
jobject ext_fixture_array_releasing(const char *, JNIEnv *, jobject);
void ext_fixture_array_released(JNIEnv *);
#define malloc(size) ext_fixture_malloc(size)
#define free(ptr) ext_fixture_helper_free(ptr)
#define GetByteArrayRegion(env, a, start, n, buf) \
    GetByteArrayRegion(env, a, start, n, buf), ext_fixture_region(env, a, start, n, buf)
#define FindClass(env, name) FindClass(env, name), ext_fixture_report(env, cls)
/* Unify the two local spellings so the observer sees the actual assignment result. */
#define bytes array
#define NewByteArray(env, n) NewByteArray(env, n); ext_fixture_array_new(__func__, env, n, array)
#define SetByteArrayRegion(env, a, start, n, buf) \
    SetByteArrayRegion(env, a, start, n, buf), \
        ext_fixture_array_store(__func__, env, a, start, n, buf)
#define DeleteLocalRef(env, ref) \
    DeleteLocalRef(env, ext_fixture_array_releasing(__func__, env, ref)), \
        ext_fixture_array_released(env)
#elif defined(EXT_FIXTURE_EXT)
#undef JNIEXPORT
#define JNIEXPORT __attribute__((visibility("hidden")))
#define Java_org_stuntgres_pq_PqExt_reset0 ext_fixture_reset_body
#define Java_org_stuntgres_pq_PqExt_dump0 ext_fixture_dump_body
#define Java_org_stuntgres_pq_PqExt_restore0 ext_fixture_restore_body
#define sjni_pq ext_fixture_pq
#define sjni_dup_bytes ext_fixture_dup
#define sjni_new_bytes ext_fixture_convert
#define free(ptr) ext_fixture_owner_free(ptr)
char *ext_fixture_dup(JNIEnv *, jbyteArray, jsize *);
jbyteArray ext_fixture_convert(JNIEnv *, const char *, size_t);
void ext_fixture_owner_free(void *);
#else
#include "org_stuntgres_pq_PqExt.h"
#include "org_stuntgres_pq_ExtFaultFixture.h"

/* Ordinals and wire widths are shared with the Java companion. */
enum operation { RESET, DUMP, RESTORE };
enum scenario {
    RESET_OK, RESET_REFUSED, RESET_ENTRY, DUMP_EMPTY, DUMP_OK, DUMP_REFUSED,
    DUMP_NEW_NULL, DUMP_STORE_PENDING, RESTORE_EMPTY, RESTORE_OK, RESTORE_REFUSED,
    RESTORE_REGION_PENDING, RESTORE_OOM, RESTORE_REPORT_NULL
};
enum action {
    ENTER, RESET_PROVIDER, DUMP_PROVIDER, DUMP_ACQUIRE, CONVERT, ARRAY_NEW, ARRAY_STORE,
    ARRAY_RELEASE, ARRAY_HANDOFF, DUMP_FREE, INPUT_ACQUIRE, ALLOC_FAIL, INPUT_REGION,
    INPUT_READY, HELPER_FREE, RESTORE_PROVIDER, OWNER_FREE, REPORT, RETURN
};
enum token { NO_TOKEN, BUFFER, ARRAY };
enum { HEADER = 3, WIDTH = 4, ROWS = 12, MAX_INPUT = 16384 };
enum { IDLE, ADMITTED, TAINTED };
enum scope { NO_SCOPE, COPYING, CONVERTING };

static atomic_int admission;
static jlong generation;
static _Thread_local jlong wire[HEADER + WIDTH * ROWS];
static _Thread_local jbyte snapshot[MAX_INPUT];
static _Thread_local struct interval {
    jlong handle;
    sjni_pgconn *pg;
    JNIEnv *env;
    jbyteArray incoming, array, handed;
    void *buffer;
    size_t extent;
    jsize input_length, captured;
    enum scenario scenario;
    enum operation operation;
    enum action last;
    enum scope scope;
    int rows, invoked, provider_rc;
    bool invalid, deny, retiring_array;
} ledger;

static bool require(bool ok) { if (!ok) ledger.invalid = true; return ok; }

static void record(enum action action, enum token token, jlong detail, bool raised)
{
    if (!require(ledger.rows < ROWS)) return;
    jlong *row = wire + HEADER + WIDTH * ledger.rows++;
    row[0] = action, row[1] = token, row[2] = detail, row[3] = raised;
    ledger.last = action;
}

/* Do not advance the agent's occurrence-counted ExceptionCheck. */
static bool pending(JNIEnv *env)
{
    jthrowable exc = (*env)->ExceptionOccurred(env);
    if (exc == NULL) return false;
    (*env)->DeleteLocalRef(env, exc);
    return true;
}

static bool observing(enum scope scope)
{
    return ledger.env != NULL && ledger.scope == scope;
}

void *ext_fixture_malloc(size_t size)
{
    if (!observing(COPYING) || !require(ledger.last == ENTER && ledger.buffer == NULL
            && size == (size_t) ledger.input_length + 1)) return malloc(size);
    if (ledger.deny) {
        record(ALLOC_FAIL, NO_TOKEN, (jlong) size, false);
        return NULL;
    }
    void *copy = malloc(size);
    if (require(copy != NULL)) {
        ledger.buffer = copy;
        ledger.extent = size;
        record(INPUT_ACQUIRE, BUFFER, (jlong) size, false);
    }
    return copy;
}

void ext_fixture_region(JNIEnv *env, jbyteArray array, jsize start, jsize n, const jbyte *buf)
{
    if (!observing(COPYING) || !require(env == ledger.env && ledger.last == INPUT_ACQUIRE
            && array == ledger.incoming && buf == ledger.buffer && start == 0 && n > 0
            && n == ledger.input_length && (size_t) n + 1 == ledger.extent)) return;
    memcpy(snapshot, buf, (size_t) n);
    ledger.captured = n;
    bool raised = pending(env);
    (void) require(raised == (ledger.scenario == RESTORE_REGION_PENDING));
    record(INPUT_REGION, BUFFER, n, raised);
}

void ext_fixture_report(JNIEnv *env, jclass cls)
{
    if (!observing(COPYING) || !ledger.deny || !require(env == ledger.env
            && ledger.last == ALLOC_FAIL)) return;
    bool raised = pending(env);
    (void) require(!raised && (cls == NULL) == (ledger.scenario == RESTORE_REPORT_NULL));
    record(REPORT, NO_TOKEN, cls != NULL, raised);
}

static bool same_copy(const void *copy, size_t n)
{
    return copy != NULL && copy == ledger.buffer && n == (size_t) ledger.input_length
        && n + 1 == ledger.extent && n == (size_t) ledger.captured;
}

static void release_copy(void *copy, enum action action)
{
    if (ledger.env == NULL) {
        free(copy);
        return;
    }
    bool helper = action == HELPER_FREE;
    if (!require(same_copy(copy, (size_t) ledger.input_length)
            && (helper ? ledger.scope == COPYING && ledger.last == INPUT_REGION
                       : ledger.scope == NO_SCOPE && ledger.last == RESTORE_PROVIDER))) return;
    free(copy);
    ledger.buffer = NULL;
    bool raised = pending(ledger.env);
    (void) require(raised == helper);
    record(action, BUFFER, 0, raised);
}
void ext_fixture_helper_free(void *copy) { release_copy(copy, HELPER_FREE); }
void ext_fixture_owner_free(void *copy) { release_copy(copy, OWNER_FREE); }

char *ext_fixture_dup(JNIEnv *env, jbyteArray array, jsize *len)
{
    if (ledger.env == NULL) return sjni_dup_bytes(env, array, len);
    (void) require(env == ledger.env && ledger.operation == RESTORE && ledger.last == ENTER
        && ledger.scope == NO_SCOPE && array == ledger.incoming && len != NULL);
    ledger.scope = COPYING;
    char *copy = sjni_dup_bytes(env, array, len);
    ledger.scope = NO_SCOPE;
    if (copy != NULL && require(len != NULL && *len >= 0 && same_copy(copy, (size_t) *len)
            && copy[*len] == '\0' && !pending(env)
            && ledger.last == (*len == 0 ? INPUT_ACQUIRE : INPUT_REGION))) {
        record(INPUT_READY, BUFFER, *len, false);
    }
    return copy;
}

void ext_fixture_array_new(const char *site, JNIEnv *env, jsize n, jbyteArray array)
{
    if (!observing(CONVERTING) || strcmp(site, "sjni_new_bytes") != 0) return;
    if (!require(env == ledger.env && ledger.last == CONVERT && ledger.array == NULL
            && n >= 0 && (size_t) n == ledger.extent)) return;
    ledger.array = array;
    bool raised = pending(env);
    (void) require(!raised && (array == NULL) == (ledger.scenario == DUMP_NEW_NULL));
    record(ARRAY_NEW, array == NULL ? NO_TOKEN : ARRAY, array != NULL, raised);
}

void ext_fixture_array_store(const char *site, JNIEnv *env, jbyteArray array,
                             jsize start, jsize n, const jbyte *buf)
{
    if (!observing(CONVERTING) || strcmp(site, "sjni_new_bytes") != 0) return;
    if (!require(env == ledger.env && ledger.last == ARRAY_NEW && array != NULL
            && array == ledger.array && buf == ledger.buffer && start == 0 && n > 0
            && (size_t) n == ledger.extent)) return;
    bool raised = pending(env);
    (void) require(raised == (ledger.scenario == DUMP_STORE_PENDING));
    record(ARRAY_STORE, ARRAY, n, raised);
}

jobject ext_fixture_array_releasing(const char *site, JNIEnv *env, jobject ref)
{
    if (!observing(CONVERTING) || strcmp(site, "sjni_new_bytes") != 0) return ref;
    ledger.retiring_array = require(env == ledger.env && ledger.last == ARRAY_STORE
        && ref != NULL && ref == ledger.array && !ledger.retiring_array);
    return ledger.retiring_array ? ref : NULL;
}

void ext_fixture_array_released(JNIEnv *env)
{
    if (!ledger.retiring_array) return;
    ledger.array = NULL;
    ledger.retiring_array = false;
    bool raised = pending(env);
    (void) require(raised);
    record(ARRAY_RELEASE, ARRAY, 0, raised);
}

jbyteArray ext_fixture_convert(JNIEnv *env, const char *data, size_t len)
{
    if (ledger.env == NULL) return sjni_new_bytes(env, data, len);
    if (require(env == ledger.env && ledger.scope == NO_SCOPE && ledger.last == DUMP_ACQUIRE
            && data != NULL && data == ledger.buffer && len == ledger.extent)) {
        record(CONVERT, BUFFER, (jlong) len, false);
    }
    ledger.scope = CONVERTING;
    jbyteArray array = sjni_new_bytes(env, data, len);
    ledger.scope = NO_SCOPE;
    if (array != NULL && require(array == ledger.array && !pending(env)
            && ledger.last == (len == 0 ? ARRAY_NEW : ARRAY_STORE))) {
        ledger.array = NULL;
        ledger.handed = array;
        record(ARRAY_HANDOFF, ARRAY, 0, false);
    }
    return array;
}

static bool provider_at(enum operation operation, sjni_pgconn *pg, enum action last)
{
    return require(ledger.operation == operation && pg == ledger.pg && ledger.scope == NO_SCOPE
        && ledger.last == last);
}

static void provider_row(enum action action, enum token token, int rc, bool refused)
{
    (void) require(rc == (refused ? 0 : 1));
    ledger.provider_rc = rc;
    record(action, token, rc, false);
}

static int reset(sjni_pgconn *pg)
{
    if (ledger.env == NULL) return sjni_pq.Xreset(pg);
    (void) provider_at(RESET, pg, ENTER);
    (void) require(ledger.scenario != RESET_ENTRY);
    int rc = sjni_pq.Xreset(pg);
    provider_row(RESET_PROVIDER, NO_TOKEN, rc, ledger.scenario == RESET_REFUSED);
    return rc;
}

static int dump(sjni_pgconn *pg, char **buffer, size_t *length)
{
    if (ledger.env == NULL) return sjni_pq.Xdump(pg, buffer, length);
    (void) provider_at(DUMP, pg, ENTER);
    int rc = sjni_pq.Xdump(pg, buffer, length);
    provider_row(DUMP_PROVIDER, NO_TOKEN, rc, ledger.scenario == DUMP_REFUSED);
    if (rc == 1 && require(*buffer != NULL && *length <= SJNI_MAX_ARRAY
            && (*length == 0) == (ledger.scenario == DUMP_EMPTY))) {
        ledger.buffer = *buffer;
        ledger.extent = *length;
        record(DUMP_ACQUIRE, BUFFER, (jlong) *length, false);
    } else if (rc == 0) {
        (void) require(*buffer == NULL && *length == 0);
    }
    return rc;
}

static void dump_free(void *buffer)
{
    if (ledger.env == NULL) {
        sjni_pq.freemem(buffer);
        return;
    }
    enum action last = ledger.scenario == DUMP_NEW_NULL ? ARRAY_NEW
        : ledger.scenario == DUMP_STORE_PENDING ? ARRAY_RELEASE : ARRAY_HANDOFF;
    if (!require(buffer != NULL && buffer == ledger.buffer && ledger.array == NULL
            && ledger.scope == NO_SCOPE && ledger.last == last)) return;
    sjni_pq.freemem(buffer);
    ledger.buffer = NULL;
    bool raised = pending(ledger.env);
    (void) require(raised == (ledger.scenario == DUMP_STORE_PENDING));
    record(DUMP_FREE, BUFFER, 0, raised);
}

static int restore(sjni_pgconn *pg, const char *copy, size_t len)
{
    if (ledger.env == NULL) return sjni_pq.Xrestore(pg, copy, len);
    (void) provider_at(RESTORE, pg, INPUT_READY);
    (void) require(same_copy(copy, len) && copy[len] == '\0'
        && (len == 0 || memcmp(copy, snapshot, len) == 0));
    int rc = sjni_pq.Xrestore(pg, copy, len);
    provider_row(RESTORE_PROVIDER, BUFFER, rc, ledger.scenario == RESTORE_REFUSED);
    return rc;
}

const struct ext_dispatch ext_fixture_pq = { reset, dump, restore, dump_free };

static void reject_foreign(void)
{
    int expected = ADMITTED;
    (void) atomic_compare_exchange_strong(&admission, &expected, TAINTED);
}

static JNIEnv *enter(JNIEnv *env, enum operation op, jlong handle, jbyteArray array)
{
    JNIEnv *outer = ledger.env;
    ledger.env = NULL;
    if (ledger.handle == 0) reject_foreign();
    else if (require(outer == NULL && ledger.invoked == 0 && ledger.operation == op
            && handle == ledger.handle && (op != RESTORE || array != NULL))) {
        ledger.env = env;
        ledger.incoming = array;
        wire[2] = ledger.invoked = 1;
        record(ENTER, NO_TOKEN, op, false);
    }
    return outer;
}

static void finish(jlong detail, bool raised)
{
    (void) require(ledger.scope == NO_SCOPE && ledger.buffer == NULL && ledger.array == NULL
        && !ledger.retiring_array);
    record(RETURN, NO_TOKEN, detail, raised);
    ledger.incoming = ledger.handed = NULL;
}

static void finish_int(jint rc)
{
    enum scenario scenario = ledger.scenario;
    enum action last = RESET_PROVIDER;
    bool raised = pending(ledger.env), expected_pending = false;
    jint expected_rc = ledger.provider_rc;
    switch (scenario) {
    case RESET_ENTRY: last = ENTER; expected_rc = -1; expected_pending = true; break;
    case RESTORE_REGION_PENDING:
        last = HELPER_FREE; expected_rc = -1; expected_pending = true; break;
    case RESTORE_OOM: case RESTORE_REPORT_NULL:
        last = REPORT; expected_rc = -1; expected_pending = scenario == RESTORE_OOM; break;
    default:
        if (ledger.operation == RESTORE) last = OWNER_FREE;
        break;
    }
    (void) require(ledger.last == last && rc == expected_rc && raised == expected_pending);
    finish(rc, raised);
}

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_PqExt_reset0(JNIEnv *env, jclass cls, jlong handle)
{
    JNIEnv *outer = enter(env, RESET, handle, NULL);
    jint rc = ext_fixture_reset_body(env, cls, handle);
    if (ledger.env != NULL) finish_int(rc);
    ledger.env = outer;
    return rc;
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_PqExt_dump0(JNIEnv *env, jclass cls, jlong handle)
{
    JNIEnv *outer = enter(env, DUMP, handle, NULL);
    jobject result = ext_fixture_dump_body(env, cls, handle);
    if (ledger.env != NULL) {
        int detail = result == NULL ? 0 : result == (jobject) cls ? 2 : 1;
        bool raised = pending(env);
        bool refused = ledger.scenario == DUMP_REFUSED;
        bool store = ledger.scenario == DUMP_STORE_PENDING;
        int expected = refused ? 0 : store || ledger.scenario == DUMP_NEW_NULL ? 2 : 1;
        (void) require(detail == expected && raised == store
            && ledger.last == (refused ? DUMP_PROVIDER : DUMP_FREE)
            && (detail != 1 || result == ledger.handed));
        finish(detail, raised);
    }
    ledger.env = outer;
    return result;
}

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_PqExt_restore0(JNIEnv *env, jclass cls, jlong handle, jbyteArray input)
{
    JNIEnv *outer = enter(env, RESTORE, handle, input);
    jint rc = ext_fixture_restore_body(env, cls, handle, input);
    if (ledger.env != NULL) finish_int(rc);
    ledger.env = outer;
    return rc;
}

static void assertion(JNIEnv *env, const char *message)
{
    if (pending(env)) return;
    jclass cls = (*env)->FindClass(env, "java/lang/AssertionError");
    if (cls != NULL) {
        (void) (*env)->ThrowNew(env, cls, message);
        (*env)->DeleteLocalRef(env, cls);
    }
}

JNIEXPORT void JNICALL
Java_org_stuntgres_pq_ExtFaultFixture_begin0(JNIEnv *env, jclass cls, jint scenario, jint op,
                                          jlong handle, jint length, jboolean deny)
{
    (void) cls;
    int expected_op = scenario <= RESET_ENTRY ? RESET : scenario <= DUMP_STORE_PENDING ? DUMP
        : RESTORE;
    bool allocation_fails = scenario == RESTORE_OOM || scenario == RESTORE_REPORT_NULL;
    if (scenario < RESET_OK || scenario > RESTORE_REPORT_NULL || op != expected_op || handle == 0
        || length < 0 || length > MAX_INPUT || (op != RESTORE && length != 0)
        || (scenario == RESTORE_EMPTY && length != 0) || (deny != JNI_FALSE) != allocation_fails
        || !sjni_is_loaded() || sjni_pq.Xreset == NULL || sjni_pq.Xdump == NULL
        || sjni_pq.Xrestore == NULL) {
        assertion(env, "invalid EXT receipt controls");
        return;
    }
    int idle = IDLE;
    if (!atomic_compare_exchange_strong(&admission, &idle, ADMITTED)) {
        reject_foreign();
        assertion(env, "overlapping EXT receipt interval");
        return;
    }
    sjni_pgconn *pg = ((sjni_conn *) (intptr_t) handle)->pg;
    if (pg == NULL || generation == INT64_MAX) {
        atomic_store(&admission, IDLE);
        assertion(env, "invalid EXT connection or exhausted generations");
        return;
    }
    ledger = (struct interval) { .handle = handle, .pg = pg, .scenario = scenario,
        .operation = op, .input_length = length, .deny = allocation_fails };
    wire[0] = ++generation;
    wire[1] = scenario;
}

JNIEXPORT jlongArray JNICALL
Java_org_stuntgres_pq_ExtFaultFixture_end0(JNIEnv *env, jclass cls, jboolean abandon,
                                        jbyteArray out)
{
    (void) cls;
    if (ledger.handle == 0 || ledger.env != NULL) {
        reject_foreign();
        assertion(env, "no retireable EXT receipt interval on this thread");
        return NULL;
    }
    bool valid = !ledger.invalid && ledger.invoked == 1 && ledger.last == RETURN
        && atomic_load(&admission) == ADMITTED;
    jlongArray result = NULL;
    if (!abandon) {
        valid = valid && out != NULL && (*env)->GetArrayLength(env, out) == ledger.captured;
        if (valid && ledger.captured != 0)
            (*env)->SetByteArrayRegion(env, out, 0, ledger.captured, snapshot);
        if (valid && !pending(env)) {
            jsize cells = HEADER + WIDTH * ledger.rows;
            result = (*env)->NewLongArray(env, cells);
            if (result != NULL) (*env)->SetLongArrayRegion(env, result, 0, cells, wire);
        }
    }
    /* Forget the interval, never sweep its resources or return a partial receipt. */
    ledger = (struct interval) {0};
    bool uncontested = atomic_exchange(&admission, IDLE) == ADMITTED;
    if (!abandon && (!valid || !uncontested)) {
        assertion(env, "invalid EXT receipt interval");
        return NULL;
    }
    return result;
}
#endif
