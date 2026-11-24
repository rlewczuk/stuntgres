/* Private ESCAPE proof link; only the two selected objects are force-included. */
#include <limits.h>
#include <stdbool.h>
#include <stdatomic.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

#include "sjni.h"

#if !defined(ESCAPE_FIXTURE_UTIL)
#include "org_stuntgres_pq_ConnEscape.h"

typedef char *(*quote_provider)(sjni_pgconn *, const char *, size_t);
struct escape_fixture_dispatch {
    quote_provider escapeLiteral;
    quote_provider escapeIdentifier;
    int (*setClientEncoding)(sjni_pgconn *, const char *);
    void (*freemem)(void *);
};
extern const struct escape_fixture_dispatch escape_fixture_pq;

JNIEXPORT jbyteArray JNICALL escape_fixture_literal_body(JNIEnv *, jclass, jlong, jbyteArray);
JNIEXPORT jbyteArray JNICALL escape_fixture_identifier_body(JNIEnv *, jclass, jlong, jbyteArray);
JNIEXPORT jint JNICALL escape_fixture_encoding_body(JNIEnv *, jclass, jlong, jbyteArray);
#endif

#if defined(ESCAPE_FIXTURE_UTIL)
void *escape_fixture_malloc(size_t size);
void escape_fixture_helper_free(void *copy);
#define malloc escape_fixture_malloc
#define free escape_fixture_helper_free
#elif defined(ESCAPE_FIXTURE_OWNER)
void escape_fixture_owner_free(void *copy);
char *escape_fixture_dup(JNIEnv *env, jbyteArray array, jsize *len);
jbyteArray escape_fixture_convert(JNIEnv *env, const char *data, size_t len);
#define free escape_fixture_owner_free
#define sjni_dup_bytes escape_fixture_dup
#define sjni_new_bytes escape_fixture_convert
#define sjni_pq escape_fixture_pq
#define Java_org_stuntgres_pq_ConnEscape_escapeLiteral0 escape_fixture_literal_body
#define Java_org_stuntgres_pq_ConnEscape_escapeIdentifier0 escape_fixture_identifier_body
#define Java_org_stuntgres_pq_ConnEscape_setClientEncoding0 escape_fixture_encoding_body
#else
#include "org_stuntgres_pq_EscapeFaultFixture.h"

/* Wire codes shared with the typed Java decoder. */
enum operation { LITERAL = 1, IDENTIFIER = 2, ENCODING = 3 };
enum fault {
    NO_FAULT = 0, INPUT_PENDING = 1, OUTPUT_NULL = 2, OUTPUT_PENDING = 3,
    ENCODING_ALLOC_DENIED = 4, ENCODING_ALLOC_DENIED_THROW = 5, ENTRY_PENDING = 6,
    REPORT_THROW = 7
};
enum action {
    ENTER_LIVE = 1, ENTER_ZERO = 2, INPUT_ACQUIRE = 3, INPUT_DENIED = 4,
    PROVIDER_QUOTE_ACQUIRED = 5, PROVIDER_QUOTE_NULL = 6, PROVIDER_ENCODING_0 = 7,
    PROVIDER_ENCODING_NEG1 = 8, HELPER_FREE = 9, OWNER_FREE = 10, CONVERSION_ARRAY = 11,
    CONVERSION_NULL = 12, PROVIDER_FREE = 13, RETURN_ARRAY = 14, RETURN_NULL = 15,
    RETURN_0 = 16, RETURN_NEG1 = 17, RETURN_NEG2 = 18
};
enum token { NO_TOKEN = 0, INPUT = 1, QUOTE = 2 };
enum { HEADER = 5, WIDTH = 2, ROWS = 7 };
enum phase {
    AT_ENTRY, COPY_ACQUIRED, COPY_DENIED, COPY_FAILED, COPY_RELEASED,
    PROVIDER_RETURNED, OWNER_RELEASED, CONVERTED, QUOTE_RELEASED, AT_RETURN
};

/* A successful admission serializes generation; only its thread can read the ledger. */
static atomic_bool admitted;
static jlong generation;
static _Thread_local struct escape_ledger {
    jlong generation;
    enum operation expected, actual;
    enum fault fault;
    enum phase phase;
    bool invalid, in_entry, live, dup_seen, copying;
    jbyteArray incoming, converted;
    uintptr_t input, quote;
    size_t extent;
    int encoding_status;
    int invocations, rows;
    jlong events[WIDTH * ROWS];
} ledger;

static bool require(bool condition)
{
    if (!condition) ledger.invalid = true;
    return condition;
}

static void record(enum action action, enum token token)
{
    if (!require(ledger.rows < ROWS)) return;
    int cell = WIDTH * ledger.rows++;
    ledger.events[cell] = action;
    ledger.events[cell + 1] = token;
}

static bool allocation_denied(enum fault fault)
{
    return fault == ENCODING_ALLOC_DENIED || fault == ENCODING_ALLOC_DENIED_THROW;
}

void *escape_fixture_malloc(size_t size)
{
    if (!(ledger.in_entry && ledger.copying)) return malloc(size);
    if (!require(ledger.phase == AT_ENTRY && size > 0 && size - 1 <= INT32_MAX)) {
        return malloc(size);
    }
    if (ledger.live && ledger.actual == ENCODING && ledger.expected == ENCODING
        && allocation_denied(ledger.fault)) {
        ledger.phase = COPY_DENIED;
        record(INPUT_DENIED, NO_TOKEN);
        return NULL;
    }
    void *copy = malloc(size);
    if (copy == NULL) {
        ledger.phase = COPY_FAILED;
        ledger.invalid = true; /* Natural OOM is not the armed denial. */
        return NULL;
    }
    ledger.input = (uintptr_t) copy;
    ledger.extent = size;
    ledger.phase = COPY_ACQUIRED;
    record(INPUT_ACQUIRE, INPUT);
    return copy;
}

static bool is_input(const void *copy)
{
    return copy != NULL && (uintptr_t) copy == ledger.input;
}

static bool is_quote(const void *copy)
{
    return copy != NULL && (uintptr_t) copy == ledger.quote;
}

void escape_fixture_helper_free(void *copy)
{
    if (!(ledger.in_entry && ledger.copying)) {
        free(copy);
        return;
    }
    if (!require(ledger.phase == COPY_ACQUIRED && is_input(copy))) return;
    free(copy);
    ledger.input = 0;
    ledger.phase = COPY_RELEASED;
    record(HELPER_FREE, INPUT);
}

void escape_fixture_owner_free(void *copy)
{
    if (!ledger.in_entry) {
        free(copy);
        return;
    }
    if (!require(!ledger.copying && ledger.phase == PROVIDER_RETURNED && is_input(copy))) return;
    free(copy);
    ledger.input = 0;
    ledger.phase = OWNER_RELEASED;
    record(OWNER_FREE, INPUT);
}

char *escape_fixture_dup(JNIEnv *env, jbyteArray array, jsize *len)
{
    if (!ledger.in_entry) return sjni_dup_bytes(env, array, len);
    if (!ledger.live || ledger.dup_seen || ledger.phase != AT_ENTRY || array == NULL
        || array != ledger.incoming || (len == NULL) != (ledger.actual == ENCODING)) {
        _Exit(EXIT_FAILURE);
    }
    ledger.dup_seen = ledger.copying = true;
    char *copy = sjni_dup_bytes(env, array, len);
    ledger.copying = false;
    if (copy == NULL) {
        (void) require(ledger.input == 0 && (ledger.phase == COPY_DENIED
            || ledger.phase == COPY_RELEASED || ledger.phase == COPY_FAILED));
    } else if (ledger.phase != COPY_ACQUIRED || !is_input(copy)
        || (len != NULL && (*len < 0 || (size_t) *len != ledger.extent - 1))) {
        /* No further owner dereferences on an unsafe proof path; no core or JNI. */
        _Exit(EXIT_FAILURE);
    }
    return copy;
}

static bool can_dispatch(enum operation operation, sjni_pgconn *conn, const char *copy)
{
    return ledger.phase == COPY_ACQUIRED && !ledger.copying && ledger.actual == operation
        && conn != NULL && is_input(copy);
}

static char *provider_quote(enum operation operation, quote_provider provider,
                            sjni_pgconn *conn, const char *copy, size_t len)
{
    if (!ledger.in_entry) return provider(conn, copy, len);
    if (!can_dispatch(operation, conn, copy) || len != ledger.extent - 1) _Exit(EXIT_FAILURE);
    char *quote = provider(conn, copy, len);
    if (is_input(quote)) _Exit(EXIT_FAILURE);
    ledger.quote = (uintptr_t) quote;
    ledger.phase = PROVIDER_RETURNED;
    if (quote != NULL) record(PROVIDER_QUOTE_ACQUIRED, QUOTE);
    else record(PROVIDER_QUOTE_NULL, INPUT);
    return quote;
}

static char *literal(sjni_pgconn *conn, const char *copy, size_t len)
{
    return provider_quote(LITERAL, sjni_pq.escapeLiteral, conn, copy, len);
}

static char *identifier(sjni_pgconn *conn, const char *copy, size_t len)
{
    return provider_quote(IDENTIFIER, sjni_pq.escapeIdentifier, conn, copy, len);
}

static int encoding(sjni_pgconn *conn, const char *copy)
{
    if (!ledger.in_entry) return sjni_pq.setClientEncoding(conn, copy);
    if (!can_dispatch(ENCODING, conn, copy)) _Exit(EXIT_FAILURE);
    int status = sjni_pq.setClientEncoding(conn, copy);
    ledger.encoding_status = status;
    ledger.phase = PROVIDER_RETURNED;
    if (status == 0) record(PROVIDER_ENCODING_0, INPUT);
    else if (status == -1) record(PROVIDER_ENCODING_NEG1, INPUT);
    else ledger.invalid = true;
    return status;
}

jbyteArray escape_fixture_convert(JNIEnv *env, const char *data, size_t len)
{
    if (!ledger.in_entry) return sjni_new_bytes(env, data, len);
    if (ledger.phase != OWNER_RELEASED || ledger.input != 0 || !is_quote(data)) _Exit(EXIT_FAILURE);
    jbyteArray array = sjni_new_bytes(env, data, len);
    ledger.converted = array;
    ledger.phase = CONVERTED;
    record(array == NULL ? CONVERSION_NULL : CONVERSION_ARRAY, QUOTE);
    return array;
}

static void provider_free(void *quote)
{
    if (!ledger.in_entry) {
        sjni_pq.freemem(quote);
        return;
    }
    if (!require(ledger.phase == CONVERTED && is_quote(quote))) return;
    sjni_pq.freemem(quote);
    ledger.quote = 0;
    ledger.phase = QUOTE_RELEASED;
    record(PROVIDER_FREE, QUOTE);
}

const struct escape_fixture_dispatch escape_fixture_pq = {
    .escapeLiteral = literal, .escapeIdentifier = identifier,
    .setClientEncoding = encoding, .freemem = provider_free
};

static bool enter(enum operation actual, jlong handle, jbyteArray array)
{
    if (ledger.generation == 0) {
        /* A foreign ESCAPE entry cannot belong to the active thread's receipt. */
        if (atomic_load_explicit(&admitted, memory_order_acquire)) _Exit(EXIT_FAILURE);
        return false;
    }
    if (ledger.invocations < INT_MAX) ledger.invocations++;
    if (ledger.in_entry) _Exit(EXIT_FAILURE);
    if (!require(ledger.invocations == 1)) return false;
    ledger.actual = actual;
    (void) require(actual == ledger.expected);
    ledger.in_entry = true;
    ledger.incoming = array;
    ledger.live = handle != 0;
    record(ledger.live ? ENTER_LIVE : ENTER_ZERO, NO_TOKEN);
    return true;
}

static bool before_provider(void)
{
    return (ledger.phase == AT_ENTRY && !ledger.dup_seen) || ledger.phase == COPY_RELEASED
        || ledger.phase == COPY_DENIED || ledger.phase == COPY_FAILED;
}

static void complete(enum action action)
{
    (void) require(ledger.input == 0 && ledger.quote == 0 && !ledger.copying);
    if (action != 0) record(action, NO_TOKEN);
    ledger.phase = AT_RETURN;
    ledger.in_entry = false;
    ledger.incoming = ledger.converted = NULL;
}

typedef jbyteArray (JNICALL *quote_body)(JNIEnv *, jclass, jlong, jbyteArray);

static jbyteArray observe_quote(JNIEnv *env, jclass cls, jlong handle, jbyteArray text,
                                enum operation operation, quote_body body)
{
    if (!enter(operation, handle, text)) return body(env, cls, handle, text);
    jbyteArray result = body(env, cls, handle, text);
    if (result == NULL) {
        (void) require(before_provider() || (ledger.phase == OWNER_RELEASED && ledger.quote == 0)
            || (ledger.phase == QUOTE_RELEASED && ledger.converted == NULL));
    } else {
        (void) require(ledger.phase == QUOTE_RELEASED && result == ledger.converted);
    }
    complete(result == NULL ? RETURN_NULL : RETURN_ARRAY);
    return result;
}

JNIEXPORT jbyteArray JNICALL
Java_org_stuntgres_pq_ConnEscape_escapeLiteral0(JNIEnv *env, jclass cls, jlong handle,
                                              jbyteArray text)
{
    return observe_quote(env, cls, handle, text, LITERAL, escape_fixture_literal_body);
}

JNIEXPORT jbyteArray JNICALL
Java_org_stuntgres_pq_ConnEscape_escapeIdentifier0(JNIEnv *env, jclass cls, jlong handle,
                                                 jbyteArray text)
{
    return observe_quote(env, cls, handle, text, IDENTIFIER, escape_fixture_identifier_body);
}

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_ConnEscape_setClientEncoding0(JNIEnv *env, jclass cls, jlong handle,
                                                  jbyteArray name)
{
    if (!enter(ENCODING, handle, name)) return escape_fixture_encoding_body(env, cls, handle, name);
    jint status = escape_fixture_encoding_body(env, cls, handle, name);
    enum action action = 0;
    if (status == -2) {
        (void) require(before_provider());
        action = RETURN_NEG2;
    } else if (status == 0 || status == -1) {
        (void) require(ledger.phase == OWNER_RELEASED && status == ledger.encoding_status);
        action = status == 0 ? RETURN_0 : RETURN_NEG1;
    } else {
        ledger.invalid = true;
    }
    complete(action);
    return status;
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
Java_org_stuntgres_pq_EscapeFaultFixture_begin0(JNIEnv *env, jclass cls, jint operation, jint fault)
{
    (void) cls;
    if (ledger.generation != 0) {
        ledger.invalid = true;
        assertion(env, "nested ESCAPE receipt interval");
        return;
    }
    if (operation < LITERAL || operation > ENCODING || fault < NO_FAULT || fault > REPORT_THROW
        || (operation == ENCODING && (fault == OUTPUT_NULL || fault == OUTPUT_PENDING))
        || (operation != ENCODING && allocation_denied(fault))) {
        assertion(env, "invalid ESCAPE receipt controls");
        return;
    }
    /* The child also checks the ordinary loader's PQ prefix before taking its lease. */
    if (!sjni_is_loaded() || sjni_pq.libVersion() != 180006) {
        assertion(env, "ESCAPE receipt requires the loaded libpq 18.6 provider");
        return;
    }
    if (atomic_exchange_explicit(&admitted, true, memory_order_acquire)) {
        assertion(env, "overlapping ESCAPE receipt interval");
        return;
    }
    if (generation == INT64_MAX) {
        atomic_store_explicit(&admitted, false, memory_order_release);
        assertion(env, "ESCAPE receipt generation exhausted");
        return;
    }
    ledger = (struct escape_ledger) {
        .generation = ++generation, .expected = operation, .fault = fault
    };
}

JNIEXPORT jlongArray JNICALL
Java_org_stuntgres_pq_EscapeFaultFixture_end0(JNIEnv *env, jclass cls)
{
    (void) cls;
    if (ledger.generation == 0 || !require(!ledger.in_entry)) {
        assertion(env, "no completed ESCAPE receipt interval on this thread");
        return NULL;
    }
    bool valid = !ledger.invalid && ledger.invocations == 1 && ledger.phase == AT_RETURN;
    jlong wire[HEADER + WIDTH * ROWS];
    wire[0] = ledger.generation;
    wire[1] = ledger.actual;
    wire[2] = ledger.fault;
    wire[3] = ledger.invocations;
    wire[4] = !valid;
    jsize cells = WIDTH * ledger.rows;
    memcpy(wire + HEADER, ledger.events, (size_t) cells * sizeof *wire);
    ledger = (struct escape_ledger) {0};
    atomic_store_explicit(&admitted, false, memory_order_release);

    jsize count = HEADER + cells;
    jlongArray result = (*env)->NewLongArray(env, count);
    if (result != NULL) (*env)->SetLongArrayRegion(env, result, 0, count, wire);
    return result;
}
#endif
