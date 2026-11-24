/* Forced include for the connection owner; ordinary definitions in the private child link. */
#include <errno.h>
#include <limits.h>
#include <poll.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>

#include "sjni.h"

#ifdef CONN_FIXTURE_OWNER
#undef JNIEXPORT
#define JNIEXPORT __attribute__((visibility("hidden")))
#define Java_org_stuntgres_pq_ConnBase_connect0 fixture_connect0
#define Java_org_stuntgres_pq_ConnBase_status0 fixture_status0
#define Java_org_stuntgres_pq_ConnBase_errorMessage0 fixture_errorMessage0
#define Java_org_stuntgres_pq_ConnBase_finish0 fixture_finish0
#include "org_stuntgres_pq_ConnBase.h"

char *fixture_dup(JNIEnv *, jbyteArray, jsize *);
void *fixture_alloc(JNIEnv *, size_t);
void fixture_free(void *);
sjni_conn *fixture_guard(JNIEnv *, jlong);
jbyteArray fixture_bytes(JNIEnv *, const char *, size_t);
void fixture_install(sjni_conn *);
void fixture_discard(sjni_conn *);
const struct sjni_api *fixture_api(void);
void fixture_report(void);

#define sjni_dup_bytes fixture_dup
#define sjni_alloc fixture_alloc
#define free fixture_free
#define sjni_conn_of fixture_guard
#define sjni_new_bytes fixture_bytes
#define sjni_notice_install fixture_install
#define sjni_notice_discard fixture_discard
#define sjni_pq (*fixture_api())
#define sjni_throw(...) (fixture_report(), sjni_throw(__VA_ARGS__))
#else
#include <stdatomic.h>

#include "org_stuntgres_pq_ConnBase.h"
#define BODY(name) __typeof__(Java_org_stuntgres_pq_ConnBase_##name) fixture_##name
BODY(connect0);
BODY(status0);
BODY(errorMessage0);
BODY(finish0);
#undef BODY

/* Ordinals mirror LoaderProbe's private wire format. */
enum fault { NO_FAULT, STATUS_SILENT, STATUS_PENDING, MESSAGE_NULL, MESSAGE_PENDING,
             TIMEOUT_THROW, TIMEOUT_PENDING, ZERO_STATUS_THROW };
enum stage { CONNECT, STATUS, MESSAGE, FINISH };
enum object { NONE, CONNINFO, WRAPPER, PGCONN };
enum action { ENTER, ACQUIRE, CONNECT_INPUT, FREE, NOTICE_INSTALL, PROVIDER_STATUS,
              EARLY_BAD_SOCKET, GUARD_OK, GUARD_NULL, GUARD_SILENT, PROVIDER_MESSAGE,
              MESSAGE_COPY, PQFINISH, NOTICE_DISCARD, REPORT, RETURN };
enum { MAX_ROWS = 128, HEADER = 4, COLUMNS = 7, PENDING = 64 };

/* Only generation allocation is shared across threads of the private link. */
static _Atomic int64_t last_generation;

/* Only live identities are retained, and only here. The detached rows contain scalars. */
struct owned { uintptr_t address; int token; };
static _Thread_local struct {
    bool active, invalid, started, installed, discarded, handed_off;
    enum fault fault;
    int rows, invocation, hits, tokens;
    struct owned objects[PGCONN + 1];
} scope;
static _Thread_local jlong generation, rows[MAX_ROWS][COLUMNS];
static _Thread_local struct {
    bool active, ready, checked, blocked, status_read, early_bad, message_read, copied;
    enum stage stage;
    struct sjni_api api;
} frame;

static bool require(bool ok)
{
    if (!ok) scope.invalid = true;
    return ok;
}

static void record(enum action action, enum object object, int detail)
{
    if (!require(scope.rows < MAX_ROWS)) return;
    jlong *row = rows[scope.rows++];
    row[0] = generation;
    row[1] = scope.invocation;
    row[2] = frame.stage;
    row[3] = action;
    row[4] = object;
    row[5] = scope.objects[object].token;
    row[6] = detail;
}

static bool matches(enum object kind, uintptr_t address)
{
    return address != 0 && scope.objects[kind].address == address;
}

static void acquire(enum object kind, const void *ptr)
{
    if (ptr != NULL && require(scope.objects[kind].token == 0)) {
        scope.objects[kind] = (struct owned) {(uintptr_t) ptr, ++scope.tokens};
        record(ACQUIRE, kind, 0);
    }
}

static bool bound(const sjni_conn *conn)
{
    return matches(WRAPPER, (uintptr_t) conn) && scope.objects[PGCONN].address
        && matches(PGCONN, (uintptr_t) conn->pg);
}

char *fixture_dup(JNIEnv *env, jbyteArray array, jsize *len)
{
    if (scope.active && !require(frame.stage == CONNECT && !scope.objects[CONNINFO].token))
        return NULL;
    char *copy = sjni_dup_bytes(env, array, len);
    if (scope.active) acquire(CONNINFO, copy);
    return copy;
}

void *fixture_alloc(JNIEnv *env, size_t size)
{
    if (scope.active && !require(frame.stage == CONNECT && scope.objects[CONNINFO].address
            && !scope.objects[WRAPPER].token)) return NULL;
    void *ptr = sjni_alloc(env, size);
    if (scope.active) acquire(WRAPPER, ptr);
    return ptr;
}

static bool retiring(void)
{
    return frame.stage == (scope.handed_off ? FINISH : CONNECT);
}

void fixture_free(void *ptr)
{
    if (!scope.active) {
        free(ptr);
        return;
    }
    uintptr_t address = (uintptr_t) ptr;
    enum object object;
    if (matches(CONNINFO, address)) {
        if (!require(frame.stage == CONNECT && (scope.started || !scope.objects[WRAPPER].token)))
            return;
        object = CONNINFO;
    } else {
        if (!require(retiring() && matches(WRAPPER, address) && !scope.objects[PGCONN].address
                && !scope.objects[CONNINFO].address
                && (scope.discarded || (frame.stage == CONNECT && !scope.objects[PGCONN].token))))
            return;
        object = WRAPPER;
    }
    scope.objects[object].address = 0;
    free(ptr);
    record(FREE, object, 0);
}

void fixture_install(sjni_conn *conn)
{
    if (scope.active && !require(frame.stage == CONNECT && !scope.installed
            && !scope.objects[CONNINFO].address && bound(conn))) return;
    sjni_notice_install(conn);
    if (scope.active) {
        scope.installed = true;
        record(NOTICE_INSTALL, WRAPPER, 0);
    }
}

void fixture_discard(sjni_conn *conn)
{
    if (scope.active) {
        if (!require(retiring() && scope.installed
                && !scope.discarded && !scope.objects[PGCONN].address
                && matches(WRAPPER, (uintptr_t) conn))) return;
        scope.discarded = true;
    }
    sjni_notice_discard(conn);
    if (scope.active) record(NOTICE_DISCARD, WRAPPER, 0);
}

sjni_conn *fixture_guard(JNIEnv *env, jlong handle)
{
    /* The real helper's own entry check is the first opportunity to inject EntryPending. */
    sjni_conn *conn = sjni_conn_of(env, handle);
    if (!scope.active) return conn;
    if (conn == NULL) {
        frame.blocked = true;
        record(GUARD_NULL, NONE, 0);
        return NULL;
    }
    if (!require(!(*env)->ExceptionCheck(env) && (uintptr_t) conn == (uintptr_t) handle
            && bound(conn))) {
        frame.blocked = true;
        return NULL;
    }
    frame.checked = true;
    record(GUARD_OK, WRAPPER, 0);
    if (frame.stage == STATUS && scope.fault == STATUS_SILENT && scope.hits == 0) {
        scope.hits++;
        frame.blocked = true;
        record(GUARD_SILENT, WRAPPER, 0);
        return NULL;
    }
    return conn;
}

jbyteArray fixture_bytes(JNIEnv *env, const char *data, size_t len)
{
    if (scope.active && !require(frame.stage == MESSAGE && frame.checked && !frame.blocked
            && frame.message_read && !frame.copied)) return NULL;
    jbyteArray array = sjni_new_bytes(env, data, len);
    if (scope.active) {
        frame.copied = true;
        frame.blocked = (*env)->ExceptionCheck(env) || array == NULL;
        record(MESSAGE_COPY, WRAPPER, array != NULL);
    }
    return array;
}

void fixture_report(void)
{
    if (scope.active && require(frame.stage == CONNECT && !scope.objects[CONNINFO].address
            && !scope.objects[PGCONN].address && !scope.objects[WRAPPER].address))
        record(REPORT, NONE, 0);
}

static sjni_pgconn *provider_start(const char *input)
{
    if (!require(frame.stage == CONNECT && !scope.started && scope.objects[WRAPPER].address
            && matches(CONNINFO, (uintptr_t) input))) return NULL;
    scope.started = true;
    record(CONNECT_INPUT, CONNINFO, 0);
    sjni_pgconn *pg = sjni_pq.connectStart(input);
    acquire(PGCONN, pg);
    return pg;
}

static bool live(const sjni_pgconn *pg)
{
    return !frame.blocked && scope.installed && matches(PGCONN, (uintptr_t) pg);
}

static int provider_status(const sjni_pgconn *pg)
{
    if (!require(live(pg) && !frame.status_read
            && (frame.stage == CONNECT || (frame.stage == STATUS && frame.checked)))) return -1;
    frame.status_read = true;
    int status = sjni_pq.status(pg);
    /* ConnStatusType in the admitted libpq 18 ABI: OK through AUTHENTICATING. */
    if (!require(status >= 0 && status <= 15)) return -1;
    record(PROVIDER_STATUS, PGCONN, status);
    if (frame.stage == CONNECT && status == SJNI_CONNECTION_BAD) {
        frame.early_bad = true;
        record(EARLY_BAD_SOCKET, PGCONN, sjni_pq.socket(pg) < 0 ? -1 : 1);
    }
    return status;
}

static bool polling(const sjni_pgconn *pg)
{
    return require(live(pg) && frame.stage == CONNECT && frame.status_read && !frame.early_bad);
}

static int provider_socket(const sjni_pgconn *pg)
{
    return polling(pg) ? sjni_pq.socket(pg) : -1;
}

static int provider_poll(sjni_pgconn *pg)
{
    return polling(pg) ? sjni_pq.connectPoll(pg) : SJNI_POLLING_FAILED;
}

static char *provider_message(const sjni_pgconn *pg)
{
    if (!require(live(pg) && frame.stage == MESSAGE && frame.checked && !frame.message_read))
        return NULL;
    frame.message_read = true;
    char *message = sjni_pq.errorMessage(pg);
    record(PROVIDER_MESSAGE, PGCONN, 0);
    return message;
}

static void provider_finish(sjni_pgconn *pg)
{
    if (!require(retiring() && live(pg) && !scope.objects[CONNINFO].address)) return;
    scope.objects[PGCONN].address = 0;
    sjni_pq.finish(pg);
    record(PQFINISH, PGCONN, 0);
}

const struct sjni_api *fixture_api(void)
{
    if (!scope.active) return &sjni_pq;
    if (!frame.ready) {
        /* Begin requires publication; the exact owner still runs its own loaded guard. */
        frame.api = sjni_pq;
        frame.api.connectStart = provider_start;
        frame.api.status = provider_status;
        frame.api.socket = provider_socket;
        frame.api.connectPoll = provider_poll;
        frame.api.errorMessage = provider_message;
        frame.api.finish = provider_finish;
        frame.ready = true;
    }
    return &frame.api;
}

static bool enter(enum stage stage)
{
    if (!require(!frame.active && scope.invocation < MAX_ROWS)) return false;
    frame.active = true;
    frame.stage = stage;
    scope.invocation++;
    record(ENTER, NONE, 0);
    return true;
}

static void leave(enum object object, int detail)
{
    record(RETURN, object, detail);
    frame.active = frame.ready = frame.checked = frame.blocked = false;
    frame.status_read = frame.early_bad = frame.message_read = frame.copied = false;
}

static int pending(JNIEnv *env)
{
    return (*env)->ExceptionCheck(env) ? PENDING : 0;
}

JNIEXPORT jlong JNICALL Java_org_stuntgres_pq_ConnBase_connect0(
    JNIEnv *env, jclass cls, jbyteArray input, jlong timeout)
{
    if (!scope.active) return fixture_connect0(env, cls, input, timeout);
    if (!enter(CONNECT)) return 0;
    jlong handle = 0;
    int thrown = 0;
    if (require(scope.invocation == 1 && scope.fault != ZERO_STATUS_THROW)) {
        handle = fixture_connect0(env, cls, input, timeout);
        thrown = pending(env);
        if (handle != 0) {
            scope.handed_off = require(!thrown && scope.installed
                && !scope.objects[CONNINFO].address
                && bound((const sjni_conn *) (intptr_t) handle));
            if (!scope.handed_off) handle = 0;
        }
    }
    leave(handle != 0 ? WRAPPER : NONE, (handle != 0) + thrown);
    return handle;
}

static bool access(jlong handle)
{
    if (handle != 0)
        return require(scope.handed_off && matches(WRAPPER, (uintptr_t) handle)
            && scope.objects[PGCONN].address);
    return require(frame.stage == STATUS && scope.invocation == 1
        && (scope.fault == NO_FAULT || scope.fault == ZERO_STATUS_THROW));
}

JNIEXPORT jint JNICALL Java_org_stuntgres_pq_ConnBase_status0(
    JNIEnv *env, jclass cls, jlong handle)
{
    if (!scope.active) return fixture_status0(env, cls, handle);
    if (!enter(STATUS)) return -1;
    jint status = -1;
    int thrown = 0;
    if (access(handle)) {
        status = fixture_status0(env, cls, handle);
        thrown = pending(env);
    }
    leave(NONE, status + thrown);
    return status;
}

JNIEXPORT jbyteArray JNICALL Java_org_stuntgres_pq_ConnBase_errorMessage0(
    JNIEnv *env, jclass cls, jlong handle)
{
    if (!scope.active) return fixture_errorMessage0(env, cls, handle);
    if (!enter(MESSAGE)) return NULL;
    jbyteArray result = NULL;
    int thrown = 0;
    if (access(handle)) {
        result = fixture_errorMessage0(env, cls, handle);
        thrown = pending(env);
    }
    leave(NONE, (result != NULL) + thrown);
    return result;
}

JNIEXPORT void JNICALL Java_org_stuntgres_pq_ConnBase_finish0(JNIEnv *env, jclass cls, jlong handle)
{
    if (!scope.active) {
        fixture_finish0(env, cls, handle);
        return;
    }
    if (!enter(FINISH)) return;
    /* Never let the owner dereference a stale, foreign or previously finished wrapper. */
    if (require(scope.handed_off && bound((const sjni_conn *) (intptr_t) handle)))
        fixture_finish0(env, cls, handle);
    leave(NONE, pending(env));
}

static void reject(JNIEnv *env, const char *message)
{
    if ((*env)->ExceptionCheck(env)) return;
    jclass error = (*env)->FindClass(env, "java/lang/AssertionError");
    if (error != NULL) {
        (*env)->ThrowNew(env, error, message);
        (*env)->DeleteLocalRef(env, error);
    }
}

static bool allocate_generation(void)
{
    int64_t last = atomic_load_explicit(&last_generation, memory_order_relaxed);
    while (last < INT64_MAX) {
        int64_t next = last + 1;
        if (atomic_compare_exchange_weak_explicit(&last_generation, &last, next,
                memory_order_relaxed, memory_order_relaxed)) {
            generation = next;
            return true;
        }
    }
    return false;
}

JNIEXPORT void JNICALL Java_org_stuntgres_pq_LoaderProbe_00024ConnNative_begin0(
    JNIEnv *env, jclass cls, jint fault)
{
    (void) cls;
    if (scope.active || !sjni_is_loaded() || fault < NO_FAULT || fault > ZERO_STATUS_THROW
            || !allocate_generation()) {
        reject(env, "invalid connection ownership begin");
        return;
    }
    scope.active = true;
    scope.fault = (enum fault) fault;
}

JNIEXPORT jlongArray JNICALL Java_org_stuntgres_pq_LoaderProbe_00024ConnNative_end0(
    JNIEnv *env, jclass cls)
{
    (void) cls;
    if (!scope.active || frame.active) {
        reject(env, "invalid connection ownership end");
        return NULL;
    }
    for (int i = CONNINFO; i <= PGCONN; i++)
        if (scope.objects[i].address) scope.invalid = true;
    jlong snapshot[HEADER + MAX_ROWS * COLUMNS];
    snapshot[0] = generation;
    snapshot[1] = scope.fault;
    snapshot[2] = scope.hits;
    snapshot[3] = scope.invalid;
    jsize length = HEADER + scope.rows * COLUMNS;
    memcpy(snapshot + HEADER, rows, (size_t) scope.rows * sizeof rows[0]);
    memset(&scope, 0, sizeof scope);
    if ((*env)->ExceptionCheck(env)) return NULL;
    jlongArray array = (*env)->NewLongArray(env, length);
    if (array != NULL) (*env)->SetLongArrayRegion(env, array, 0, length, snapshot);
    return array;
}
#endif
