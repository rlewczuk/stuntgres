/* Private SESSION proof link: observes only an admitted parameterStatus0 invocation. */
#include <stdbool.h>
#include <stdatomic.h>
#include <stdint.h>
#include <stdlib.h>

#include "sjni.h"

#if !defined(SESSION_FIXTURE_UTIL)
#include "org_stuntgres_pq_ConnSession.h"
#endif

#if defined(SESSION_FIXTURE_UTIL)
void *session_fixture_malloc(size_t size);
void session_fixture_helper_free(void *name);
#define malloc session_fixture_malloc
#define free session_fixture_helper_free
#elif defined(SESSION_FIXTURE_OWNER)
void session_fixture_owner_free(void *name);
char *session_fixture_dup(JNIEnv *env, jbyteArray array, jsize *len);
jbyteArray session_fixture_convert(JNIEnv *env, const char *data, size_t len);
struct sjni_api *session_fixture_api(void);
jobject JNICALL session_fixture_parameter_body(JNIEnv *, jclass, jlong, jbyteArray);
#define free session_fixture_owner_free
#define sjni_dup_bytes session_fixture_dup
#define sjni_new_bytes session_fixture_convert
#define sjni_pq (*session_fixture_api())
#define Java_org_stuntgres_pq_ConnSession_parameterStatus0 session_fixture_parameter_body
#else
#include "org_stuntgres_pq_SessionFaultFixture.h"

jobject JNICALL session_fixture_parameter_body(JNIEnv *, jclass, jlong, jbyteArray);

/* Keep these wire codes in step with the typed Java decoder. */
enum action { ENTER, ACQUIRE, PRESENT, ABSENT, HELPER_FREE, OWNER_FREE, CONVERT, RETURN };
enum { NONE, NAME, HEADER = 2, WIDTH = 2, ROWS = 6 };
static atomic_bool admitted;
static jlong generation;
static _Thread_local struct sjni_api session_api;
static _Thread_local struct {
    jlong wire[HEADER + WIDTH * ROWS];
    jlong generation;
    int expected, invocations, rows;
    bool in_entry, copying, invalid;
    enum action last;
    uintptr_t live_name;
    const char *borrowed;
} ledger;

static bool require(bool condition)
{
    if (!condition) ledger.invalid = true;
    return condition;
}

static void record(enum action action, jlong token)
{
    if (!require(ledger.rows < ROWS)) return;
    int row = HEADER + WIDTH * ledger.rows++;
    ledger.wire[row] = action;
    ledger.wire[row + 1] = token;
    ledger.last = action;
}

void *session_fixture_malloc(size_t size)
{
    bool tracking = ledger.in_entry && ledger.copying;
    if (tracking && !require(ledger.last == ENTER && ledger.live_name == 0)) return NULL;
    void *copy = malloc(size);
    if (tracking && copy != NULL) {
        ledger.live_name = (uintptr_t) copy;
        record(ACQUIRE, NAME);
    }
    return copy;
}

static void release_name(void *name, enum action stage)
{
    if (!ledger.in_entry) {
        free(name);
        return;
    }
    bool valid_stage = stage == HELPER_FREE ? ledger.copying && ledger.last == ACQUIRE
        : !ledger.copying && (ledger.last == PRESENT || ledger.last == ABSENT);
    if (!require(valid_stage && name != NULL && (uintptr_t) name == ledger.live_name)) return;
    free(name);
    ledger.live_name = 0;
    record(stage, NAME);
}

void session_fixture_helper_free(void *name)
{
    release_name(name, HELPER_FREE);
}

void session_fixture_owner_free(void *name)
{
    release_name(name, OWNER_FREE);
}

char *session_fixture_dup(JNIEnv *env, jbyteArray array, jsize *len)
{
    if (!ledger.in_entry) return sjni_dup_bytes(env, array, len);
    if (!require(!ledger.copying && ledger.last == ENTER)) return NULL;
    ledger.copying = true;
    char *copy = sjni_dup_bytes(env, array, len);
    ledger.copying = false;
    if (copy != NULL) {
        (void) require(ledger.last == ACQUIRE && (uintptr_t) copy == ledger.live_name);
    } else {
        (void) require(ledger.live_name == 0);
    }
    return copy;
}

static const char *parameter_status(const sjni_pgconn *conn, const char *name)
{
    if (!require(ledger.last == ACQUIRE && !ledger.copying && name != NULL
        && (uintptr_t) name == ledger.live_name)) return NULL;
    const char *value = sjni_pq.parameterStatus(conn, name);
    ledger.borrowed = value;
    record(value == NULL ? ABSENT : PRESENT, NONE);
    return value;
}

struct sjni_api *session_fixture_api(void)
{
    return ledger.in_entry ? &session_api : &sjni_pq;
}

jbyteArray session_fixture_convert(JNIEnv *env, const char *data, size_t len)
{
    if (ledger.in_entry) {
        if (!require(ledger.last == OWNER_FREE && ledger.live_name == 0
            && data != NULL && data == ledger.borrowed)) return NULL;
        record(CONVERT, NONE);
    }
    return sjni_new_bytes(env, data, len);
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ConnSession_parameterStatus0(JNIEnv *env, jclass cls, jlong handle,
                                                 jbyteArray name)
{
    if (ledger.generation == 0) return session_fixture_parameter_body(env, cls, handle, name);
    if (!require(ledger.expected == 1 && ledger.invocations == 0 && !ledger.in_entry)) {
        bool tracking = ledger.in_entry;
        ledger.in_entry = false;
        jobject result = session_fixture_parameter_body(env, cls, handle, name);
        ledger.in_entry = tracking;
        return result;
    }
    ledger.invocations++;
    session_api = sjni_pq;
    session_api.parameterStatus = parameter_status;
    ledger.in_entry = true;
    record(ENTER, NONE);
    jobject result = session_fixture_parameter_body(env, cls, handle, name);
    (void) require(ledger.last == ENTER || ledger.last == HELPER_FREE || ledger.last == CONVERT
        || (ledger.last == OWNER_FREE && ledger.borrowed == NULL));
    record(RETURN, NONE);
    ledger.in_entry = false;
    ledger.borrowed = NULL;
    return result;
}

static void assertion(JNIEnv *env, const char *message)
{
    jclass cls = (*env)->FindClass(env, "java/lang/AssertionError");
    if (cls != NULL) {
        (void) (*env)->ThrowNew(env, cls, message);
        (*env)->DeleteLocalRef(env, cls);
    }
}

JNIEXPORT void JNICALL
Java_org_stuntgres_pq_SessionFaultFixture_begin0(JNIEnv *env, jclass cls, jint expected)
{
    (void) cls;
    if (ledger.generation != 0) {
        ledger.invalid = true;
        assertion(env, "nested SESSION receipt interval");
        return;
    }
    if ((expected != 0 && expected != 1)
        || atomic_exchange_explicit(&admitted, true, memory_order_acquire)) {
        assertion(env, "invalid or overlapping SESSION receipt interval");
        return;
    }
    if (generation == INT64_MAX) {
        atomic_store_explicit(&admitted, false, memory_order_release);
        assertion(env, "SESSION generation exhausted");
        return;
    }
    ledger.generation = ++generation;
    ledger.expected = expected;
    ledger.invocations = ledger.rows = 0;
    ledger.invalid = false;
    ledger.live_name = 0;
}

JNIEXPORT jlongArray JNICALL
Java_org_stuntgres_pq_SessionFaultFixture_end0(JNIEnv *env, jclass cls)
{
    (void) cls;
    if (ledger.generation == 0 || !require(!ledger.in_entry)) {
        assertion(env, "no completed SESSION receipt interval on this thread");
        return NULL;
    }
    bool valid = !ledger.invalid && !ledger.copying && ledger.live_name == 0
        && ledger.invocations == ledger.expected
        && (ledger.expected == 0 ? ledger.rows == 0 : ledger.last == RETURN);
    ledger.wire[0] = ledger.generation;
    ledger.wire[1] = ledger.invocations;
    ledger.generation = 0;
    atomic_store_explicit(&admitted, false, memory_order_release);
    if (!valid) {
        assertion(env, "invalid SESSION name ownership receipt");
        return NULL;
    }
    jsize count = HEADER + WIDTH * ledger.rows;
    jlongArray result = (*env)->NewLongArray(env, count);
    if (result != NULL) (*env)->SetLongArrayRegion(env, result, 0, count, ledger.wire);
    return result;
}
#endif
