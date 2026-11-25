/* Child-only proof link. Force-include this file only when compiling the exact §7.3 owner. */
#include "sjni.h"
#include "org_stuntgres_pq_PqCancel.h"

struct cancel_fixture_api {
    sjni_pgcancel *(*getCancel)(sjni_pgconn *);
    int (*cancel)(sjni_pgcancel *, char *, int);
    void (*freeCancel)(sjni_pgcancel *);
};
extern const struct cancel_fixture_api cancel_fixture_provider
    __attribute__((visibility("hidden")));

/* These aliases retain JNIEXPORT in the frozen source; the private link localizes them. */
JNIEXPORT jlong JNICALL cancel_fixture_get_body(JNIEnv *, jclass, jlong);
JNIEXPORT jobject JNICALL cancel_fixture_cancel_body(JNIEnv *, jclass, jlong);
JNIEXPORT void JNICALL cancel_fixture_free_body(JNIEnv *, jclass, jlong);

#ifdef CANCEL_FIXTURE_OWNER
#define sjni_pq cancel_fixture_provider
#define Java_org_stuntgres_pq_PqCancel_getCancel0 cancel_fixture_get_body
#define Java_org_stuntgres_pq_PqCancel_cancel0 cancel_fixture_cancel_body
#define Java_org_stuntgres_pq_PqCancel_freeCancel0 cancel_fixture_free_body
#else
#include <pthread.h>
#include <stdbool.h>
#include <stdlib.h>
#include <string.h>

#include "org_stuntgres_pq_CancelFaultFixture.h"

/* Ordinals and receipt framing shared with CancelFaultFixture. */
enum scenario {
    IDLE, POST_CONNECTION_CLOSE, CLOSED, DISPATCH_ERROR, DISPATCH_NULL,
    DISPATCH_REGION, CANCEL_ENTRY, GET_REFUSE, GET_REFUSE_NULL, GET_REFUSE_REGION,
    GET_ENTRY, SCENARIOS
};
enum action { GET_REAL, GET_REFUSED, GET_RETURN, CANCEL_REAL, CANCEL_REFUSED,
    CANCEL_RETURN, FREE_DONE };
enum entry { OUTSIDE, GET, CANCEL, FREE };
enum dispatch { NONE, REAL, REFUSED };
enum cancel_return { NULL_SUCCESS, ERROR_BYTES, CLEAN_CLASS, PENDING_CLASS };
enum { HEADER = 3, WIDTH = 3, EVENTS = 7, CALLS = 4, ERROR_CAPACITY = 256 };

/* Protect admission and all ledger transitions, not JNI or real cancel operations.
 * TLS prevents a later OS thread from claiming a recycled pthread_t. */
static pthread_mutex_t mutex = PTHREAD_MUTEX_INITIALIZER;
static _Thread_local bool registered_thread;
static struct {
    pthread_t thread;
    JNIEnv *env;
    jlong generation, connection;
    sjni_pgconn *pg;
    bool invalid, sealed;
} owner;
static struct {
    jlong wire[HEADER + WIDTH * EVENTS], connection;
    sjni_pgcancel *live;
    enum entry entry;
    enum dispatch dispatch;
    int events, cancel_status;
    bool active;
} interval;

static void lock(void) { if (pthread_mutex_lock(&mutex) != 0) abort(); }
static void unlock(void) { if (pthread_mutex_unlock(&mutex) != 0) abort(); }

static bool on_owner_thread(void)
{
    return registered_thread && pthread_equal(owner.thread, pthread_self());
}

static bool require(bool ok)
{
    if (!ok) owner.invalid = true;
    return ok;
}

static void record(enum action action, jlong token, jlong detail)
{
    if (!require(interval.events < EVENTS)) return;
    jlong *row = interval.wire + HEADER + WIDTH * interval.events++;
    row[0] = action;
    row[1] = token;
    row[2] = detail;
}

static int scenario(void) { return (int) interval.wire[1]; }
static int expected_calls(void)
{
    return scenario() >= GET_REFUSE ? 1 : scenario() >= DISPATCH_ERROR ? 4 : 3;
}

static enum dispatch get_mode(void)
{
    return scenario() == GET_ENTRY ? NONE : scenario() >= GET_REFUSE ? REFUSED : REAL;
}

static enum dispatch cancel_mode(void)
{
    if (interval.wire[2] != 2 || scenario() < DISPATCH_ERROR) return REAL;
    return scenario() == CANCEL_ENTRY ? NONE : REFUSED;
}

static bool boundary(enum entry entry)
{
    return on_owner_thread() && interval.active && !owner.invalid
        && interval.entry == entry && interval.dispatch == NONE;
}

static sjni_pgcancel *observed_get(sjni_pgconn *conn)
{
    lock();
    enum dispatch mode = get_mode();
    if (!require(boundary(GET) && mode != NONE && conn != NULL && interval.live == NULL
            && (owner.connection == 0 ? mode == REAL : conn == owner.pg))) {
        unlock();
        return NULL;
    }
    interval.dispatch = mode;
    if (mode == REFUSED) {
        record(GET_REFUSED, 0, 0);
        unlock();
        return NULL;
    }
    unlock();

    sjni_pgcancel *cancel = sjni_pq.getCancel(conn);
    lock();
    interval.live = cancel;
    if (owner.connection == 0 && cancel != NULL) {
        owner.connection = interval.connection;
        owner.pg = conn;
    }
    record(GET_REAL, cancel != NULL, 0);
    unlock();
    return cancel;
}

static int observed_cancel(sjni_pgcancel *cancel, char *error, int capacity)
{
    static const char message[] = "fixture cancel dispatch refused\n\n";
    _Static_assert(sizeof message <= ERROR_CAPACITY, "cancel refusal exceeds owner's buffer");
    lock();
    enum dispatch mode = cancel_mode();
    if (!require(boundary(CANCEL) && mode != NONE && cancel != NULL && cancel == interval.live
            && error != NULL && capacity == ERROR_CAPACITY)) {
        unlock();
        return 0;
    }
    interval.dispatch = mode;
    if (mode == REFUSED) {
        memcpy(error, message, sizeof message);
        record(CANCEL_REFUSED, 1, 0);
        unlock();
        return 0;
    }
    unlock();

    int status = sjni_pq.cancel(cancel, error, capacity);
    lock();
    interval.cancel_status = status;
    if (require(status == 0 || status == 1)) record(CANCEL_REAL, 1, status);
    unlock();
    return status;
}

static void observed_free(sjni_pgcancel *cancel)
{
    lock();
    if (!require(boundary(FREE) && cancel != NULL && cancel == interval.live)) {
        unlock();
        return;
    }
    interval.dispatch = REAL;
    unlock();

    sjni_pq.freeCancel(cancel);
    lock();
    interval.live = NULL;
    record(FREE_DONE, 1, 0);
    unlock();
}

const struct cancel_fixture_api cancel_fixture_provider = {
    .getCancel = observed_get, .cancel = observed_cancel, .freeCancel = observed_free
};

static void assertion(JNIEnv *env, const char *message)
{
    if ((*env)->ExceptionCheck(env)) return;
    jclass cls = (*env)->FindClass(env, "java/lang/AssertionError");
    if (cls != NULL) {
        (void) (*env)->ThrowNew(env, cls, message);
        (*env)->DeleteLocalRef(env, cls);
    }
}

static bool enter(JNIEnv *env, enum entry entry, jlong handle)
{
    lock();
    bool ok = false;
    if (on_owner_thread() && env == owner.env && interval.active && interval.wire[2] < CALLS) {
        jlong call = ++interval.wire[2];
        enum entry expected = call == 1 ? GET : call == expected_calls() ? FREE : CANCEL;
        ok = !owner.invalid && interval.entry == OUTSIDE && call <= expected_calls()
            && entry == expected && handle != 0
            && (entry == GET ? handle == interval.connection
                : interval.live != NULL && handle == (jlong) (intptr_t) interval.live);
        if (ok) {
            interval.entry = entry;
            interval.dispatch = NONE;
        }
    }
    (void) require(ok);
    unlock();
    if (!ok) assertion(env, "unexpected CANCEL owning entry");
    return ok;
}

JNIEXPORT jlong JNICALL
Java_org_stuntgres_pq_PqCancel_getCancel0(JNIEnv *env, jclass cls, jlong handle)
{
    if (!enter(env, GET, handle)) return 0;
    /* No JNI call before the actual owner's first guard: the agent selects it. */
    jlong out = cancel_fixture_get_body(env, cls, handle);
    bool pending = (*env)->ExceptionCheck(env);
    lock();
    jlong token = interval.live != NULL && out == (jlong) (intptr_t) interval.live;
    bool valid = interval.dispatch == get_mode()
        && (interval.live == NULL ? out == 0 : token && !pending);
    if (interval.dispatch == NONE) valid = valid && pending;
    if (interval.dispatch == REFUSED) valid = valid && pending == (scenario() != GET_REFUSE_NULL);
    if (require(valid)) record(GET_RETURN, token, pending);
    interval.entry = OUTSIDE;
    unlock();
    return out;
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_PqCancel_cancel0(JNIEnv *env, jclass cls, jlong handle)
{
    if (!enter(env, CANCEL, handle)) return (jobject) cls;
    jobject out = cancel_fixture_cancel_body(env, cls, handle);
    bool pending = (*env)->ExceptionCheck(env);
    int kind = out == NULL ? (pending ? -1 : NULL_SUCCESS)
        : out == (jobject) cls ? (pending ? PENDING_CLASS : CLEAN_CLASS)
        : pending ? -1 : ERROR_BYTES;
    lock();
    enum dispatch mode = cancel_mode();
    int expected = mode == NONE ? PENDING_CLASS
        : mode == REAL ? (interval.cancel_status == 1 ? NULL_SUCCESS : ERROR_BYTES)
        : scenario() == DISPATCH_ERROR ? ERROR_BYTES
        : scenario() == DISPATCH_NULL ? CLEAN_CLASS : PENDING_CLASS;
    if (require(interval.dispatch == mode && kind == expected)) record(CANCEL_RETURN, 1, kind);
    interval.entry = OUTSIDE;
    unlock();
    return out;
}

JNIEXPORT void JNICALL
Java_org_stuntgres_pq_PqCancel_freeCancel0(JNIEnv *env, jclass cls, jlong handle)
{
    if (!enter(env, FREE, handle)) return;
    cancel_fixture_free_body(env, cls, handle);
    lock();
    (void) require(interval.dispatch == REAL && interval.live == NULL);
    interval.entry = OUTSIDE;
    unlock();
}

JNIEXPORT void JNICALL
Java_org_stuntgres_pq_CancelFaultFixture_begin0(JNIEnv *env, jclass cls, jint scenario,
                                               jlong connection)
{
    (void) cls;
    lock();
    const char *error = NULL;
    if (owner.invalid || owner.sealed || interval.active)
        error = "CANCEL receipt registration is not available";
    else if (owner.env != NULL && (!on_owner_thread() || owner.env != env))
        error = "CANCEL receipt changed platform threads";
    else if (scenario < IDLE || scenario >= SCENARIOS || connection == 0
            || owner.generation == INT64_MAX)
        error = "invalid CANCEL receipt controls";
    else if (owner.connection == 0 ? scenario >= GET_REFUSE : owner.connection != connection)
        error = "CANCEL receipt requires the same genuinely bound connection";
    else if (owner.env == NULL && (!sjni_is_loaded() || sjni_pq.libVersion() != 180006))
        error = "CANCEL receipt requires the loaded libpq 18.6 provider";
    if (require(error == NULL)) {
        if (owner.env == NULL) {
            owner.thread = pthread_self();
            owner.env = env;
            registered_thread = true;
        }
        interval.active = true;
        interval.connection = connection;
        interval.wire[0] = ++owner.generation;
        interval.wire[1] = scenario;
        interval.wire[2] = 0;
        interval.events = 0;
    }
    unlock();
    if (error != NULL) assertion(env, error);
}

JNIEXPORT jlongArray JNICALL
Java_org_stuntgres_pq_CancelFaultFixture_end0(JNIEnv *env, jclass cls, jboolean abandon)
{
    (void) cls;
    jlong wire[HEADER + WIDTH * EVENTS];
    jsize count = 0;
    bool pending = !abandon && (*env)->ExceptionCheck(env);
    lock();
    if (require(on_owner_thread() && owner.env == env && interval.active
            && interval.entry == OUTSIDE)) {
        if (require(!abandon && !pending && !owner.invalid && interval.live == NULL
                && interval.wire[2] == expected_calls())) {
            count = HEADER + WIDTH * interval.events;
            memcpy(wire, interval.wire, (size_t) count * sizeof *wire);
        }
        /* Never clean up here. A live pointer or abandoned proof poisons this child. */
        interval.active = false;
        if (scenario() == POST_CONNECTION_CLOSE) owner.sealed = true;
    }
    unlock();
    if (abandon) return NULL;
    if (count == 0) {
        assertion(env, "invalid CANCEL ownership receipt");
        return NULL;
    }
    jlongArray result = (*env)->NewLongArray(env, count);
    if (result == NULL) return NULL;
    (*env)->SetLongArrayRegion(env, result, 0, count, wire);
    return (*env)->ExceptionCheck(env) ? NULL : result;
}
#endif
