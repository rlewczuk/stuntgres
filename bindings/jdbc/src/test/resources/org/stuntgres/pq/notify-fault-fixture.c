/* Private NOTIFY proof link; only the frozen owner is compiled with these mappings. */
#include <errno.h>
#include <limits.h>
#include <poll.h>
#include <time.h>

#include "sjni.h"
#include "org_stuntgres_pq_ConnNotify.h"

JNIEXPORT jobjectArray JNICALL notify_body(JNIEnv *, jclass, jlong, jlong);
struct notify_dispatch {
    int (*consumeInput)(sjni_pgconn *);
    sjni_pgnotify *(*notifies)(sjni_pgconn *);
    void (*freemem)(void *);
    int (*socket)(const sjni_pgconn *);
};
extern const struct notify_dispatch notify_taps;
int notify_clock(clockid_t, struct timespec *);
int notify_poll(struct pollfd *, nfds_t, int);

#ifdef NOTIFY_FIXTURE_OWNER
#define sjni_pq notify_taps
#define clock_gettime notify_clock
#define poll notify_poll
#define Java_org_stuntgres_pq_ConnNotify_notifies0 notify_body
#elif defined(NOTIFY_FIXTURE_UTIL)
#define clock_gettime notify_clock
#define poll notify_poll
#else
#include <pthread.h>
#include <stdbool.h>
#include <stdio.h>

#include "org_stuntgres_pq_NotifyFaultFixture.h"

enum flow { ENTRY, NOW, QUIET, WAKE, EOF_FLOW, SCRIPT };
enum outcome { ARRAY, RAW_NULL, PENDING };
enum phase { FIRST, FETCH, RELEASE, START, BUDGET, LOOKUP, WAIT, INTAKE, READ_ERROR, FAILED };
enum step { CLOCK_OK = 1, CLOCK_FAIL, POLL, DELIVER };
enum event { I = 1, M, A, F, S, CR, CC, PR, PC, GR, GC, AUX };
enum { WIDTH = 4, STEPS = 24, EVENTS = 64, NODES = 2, AUX_MS = 2000 };
enum { READY_BITS = POLLIN | POLLERR | POLLHUP, BILLION = 1000000000 };

/* Only gate state crosses threads. The owner keeps trace, clock and pointers private. */
static pthread_mutex_t mutex = PTHREAD_MUTEX_INITIALIZER;
static pthread_cond_t changed = PTHREAD_COND_INITIALIZER;
static struct {
    jlong generation;
    int flow;
    bool active, bad, published, seen, acked;
    pthread_t controller;
} gate;
static _Thread_local struct interval {
    jlong generation, handle, millis;
    sjni_pgconn *pg;
    jboolean (JNICALL *exception_check)(JNIEnv *);
    const char *why;
    struct timespec start, now;
    uintptr_t live[NODES];
    int flow, exit, want, count, released, rows, next, length, fd, interval, intakes;
    bool observing, entered, sealed, timed_out, advanced, delivery;
    enum phase phase;
} q;
static _Thread_local jlong wire[WIDTH * (1 + EVENTS)], script[WIDTH * STEPS];

static bool check(bool ok, const char *why)
{
    if (!ok && q.why == NULL) q.why = why;
    return ok;
}

static void record(enum event tag, jlong x, jlong y, jlong z)
{
    if (!check(q.rows < EVENTS, "trace overflow")) return;
    jlong *row = wire + WIDTH * (1 + q.rows++);
    row[0] = tag; row[1] = x; row[2] = y; row[3] = z;
}

static int io_failure(void)
{
    errno = EIO;
    return -1;
}

static bool eligible(int mask) { return mask != 0 && (mask & ~READY_BITS) == 0; }

static int tap_consume(sjni_pgconn *pg)
{
    bool trace = q.observing && check(pg == q.pg && q.flow != ENTRY &&
        (q.phase == FIRST || q.phase == INTAKE), "consume phase or listener");
    int rc = sjni_pq.consumeInput(pg);
    if (trace) {
        record(I, rc, 0, 0);
        q.intakes++;
        q.advanced = false;
        q.phase = rc ? FETCH : READ_ERROR;
        check(rc == 1 || (rc == 0 && (q.flow == EOF_FLOW || q.flow == SCRIPT)),
            "consume result");
    }
    return rc;
}

static sjni_pgnotify *tap_notifies(sjni_pgconn *pg)
{
    bool trace = q.observing && check(pg == q.pg && q.phase == FETCH, "dequeue phase or listener");
    sjni_pgnotify *node = sjni_pq.notifies(pg);
    if (!trace) return node;
    if (node == NULL) {
        record(M, 0, 0, 0);
        if (q.count != 0 || q.millis == 0) q.phase = RELEASE;
        else if (q.millis < 0) q.phase = LOOKUP;
        else q.phase = q.intakes == 1 ? START : BUDGET;
    } else {
        uintptr_t address = (uintptr_t) node;
        if (check(q.count < NODES, "acquisition overflow") &&
            check(q.count == 0 || q.live[0] != address, "duplicate acquisition")) {
            q.live[q.count++] = address;
            record(A, q.count, 0, 0);
        }
    }
    return node;
}

static void tap_free(void *ptr)
{
    if (!q.observing) {
        sjni_pq.freemem(ptr);
        return;
    }
    if (!check(q.phase == RELEASE && ptr != NULL, "release phase or null pointer")) return;
    uintptr_t address = (uintptr_t) ptr;
    for (int i = 0; i < q.count; i++) {
        if (q.live[i] != address) continue;
        check(i == q.released, "release order");
        sjni_pq.freemem(ptr);
        q.live[i] = 0;
        q.released++;
        record(F, i + 1, 0, 0);
        return;
    }
    check(false, "unowned or duplicate release");
}

static int tap_socket(const sjni_pgconn *pg)
{
    bool trace = q.observing && check(pg == q.pg && q.phase == LOOKUP && q.flow >= QUIET,
        "socket phase or listener");
    int fd = sjni_pq.socket(pg);
    if (trace) {
        record(S, fd, 0, 0);
        q.fd = fd;
        q.phase = fd < 0 ? FAILED : WAIT;
    }
    return fd;
}

const struct notify_dispatch notify_taps = {tap_consume, tap_notifies, tap_free, tap_socket};

static bool normalized(jlong sec, jlong ns)
{
    return sec >= 0 && (jlong) (time_t) sec == sec && ns >= 0 && ns < BILLION;
}

static bool before(struct timespec a, struct timespec b)
{
    return a.tv_sec < b.tv_sec || (a.tv_sec == b.tv_sec && a.tv_nsec < b.tv_nsec);
}

/* Split the elapsed time before scaling so even a Long.MAX_VALUE budget is safe. */
static int interval(void)
{
    jlong sec = (jlong) q.now.tv_sec - (jlong) q.start.tv_sec;
    long ns = q.now.tv_nsec - q.start.tv_nsec;
    if (ns < 0) { sec--; ns += BILLION; }
    if (sec > q.millis / 1000) return 0;
    jlong left = q.millis - sec * 1000 - ns / 1000000;
    return left <= 0 ? 0 : left > INT_MAX ? INT_MAX : (int) left;
}

static const jlong *next_step(void)
{
    return check(q.next < q.length, "script exhausted") ? script + WIDTH * q.next++ : NULL;
}

int notify_clock(clockid_t id, struct timespec *out)
{
    if (!q.observing) return clock_gettime(id, out);
    if (!check(id == CLOCK_MONOTONIC && out != NULL, "clock arguments")) return io_failure();
    if (!check((q.phase == START || q.phase == BUDGET) && q.flow >= QUIET, "clock phase")) {
        if (!q.advanced || q.phase != INTAKE) return io_failure();
        *out = q.now;
        record(CC, 0, out->tv_sec, out->tv_nsec);
        return 0;
    }
    bool controlled = q.flow == SCRIPT;
    int rc = 0;
    if (controlled) {
        const jlong *step = next_step();
        if (step == NULL) return io_failure();
        if (step[0] == CLOCK_OK) *out = (struct timespec) {step[1], step[2]};
        else if (step[0] == CLOCK_FAIL) rc = io_failure();
        else { check(false, "script expected clock"); return io_failure(); }
    } else rc = clock_gettime(id, out);
    int saved = rc < 0 ? errno : 0;
    record(controlled ? CC : CR, rc, rc ? 0 : out->tv_sec, rc ? 0 : out->tv_nsec);
    if (rc != 0) { q.phase = FAILED; errno = saved; return rc; }
    if (q.phase == START) {
        q.start = q.now = *out;
        q.phase = BUDGET;
    } else {
        if (!check(!before(*out, q.now), "clock moved backwards")) return io_failure();
        q.now = *out;
        q.interval = interval();
        q.phase = !q.interval ? RELEASE : q.fd < 0 ? LOOKUP : WAIT;
    }
    return rc;
}

static bool deadline(struct timespec *limit)
{
    if (clock_gettime(CLOCK_MONOTONIC, limit) != 0) return false;
    limit->tv_sec += 5;
    return true;
}

static bool publish(int ms, bool controlled, jlong at)
{
    struct timespec limit;
    if (controlled && !check(deadline(&limit), "delivery deadline")) return false;
    pthread_mutex_lock(&mutex);
    bool published = gate.active && gate.generation == q.generation && !gate.bad && !gate.published;
    int wait_error = 0;
    if (published) {
        gate.published = true;
        pthread_cond_broadcast(&changed);
        while (controlled && !gate.acked && !gate.bad && wait_error == 0)
            wait_error = pthread_cond_clockwait(&changed, &mutex, CLOCK_MONOTONIC, &limit);
    }
    bool ok = published && !gate.bad && wait_error == 0 && (!controlled || gate.acked);
    pthread_mutex_unlock(&mutex);
    if (published) record(controlled ? GC : GR, ms, at, 0);
    return check(ok, "gate publication or acknowledgement");
}

static bool deliver(int fd, int ms, jlong at)
{
    if (!publish(ms, true, at)) return false;
    struct pollfd aux = {fd, POLLIN, 0};
    int rc = poll(&aux, 1, AUX_MS);
    int detail = rc < 0 ? errno : aux.revents;
    record(AUX, AUX_MS, rc, detail);
    if (!check(rc == 1 && eligible(detail) && (detail & POLLIN), "delivery readability"))
        return false;
    if (at != 0) {
        long ns = q.start.tv_nsec + at % BILLION;
        jlong sec = at / BILLION + ns / BILLION;
        if (!check(q.start.tv_sec <= INT64_MAX - sec &&
            normalized(q.start.tv_sec + sec, ns % BILLION), "delivery timestamp")) return false;
        struct timespec advanced = {q.start.tv_sec + sec, ns % BILLION};
        if (!check(!before(advanced, q.now), "delivery timestamp moved backwards")) return false;
        q.now = advanced;
        q.advanced = true;
    }
    return true;
}

static const int polls[] = {0, EINTR, EIO, POLLIN, POLLERR, POLLHUP, READY_BITS,
    POLLNVAL, POLLNVAL | POLLIN | POLLOUT, 0, POLLOUT, POLLIN | POLLOUT};
static const short masks[] = {POLLIN, POLLERR, POLLHUP, READY_BITS};

int notify_poll(struct pollfd *p, nfds_t n, int ms)
{
    if (!q.observing) return poll(p, n, ms);
    if (!check(q.phase == WAIT && q.flow >= QUIET && p != NULL && n == 1 &&
        q.fd >= 0 && p->fd == q.fd && p->events == POLLIN && p->revents == 0 &&
        ms == q.interval, "poll phase or arguments")) return io_failure();
    int rc, detail;
    if (q.flow == SCRIPT) {
        const jlong *step = next_step();
        if (step == NULL) return io_failure();
        if (!check((step[0] == POLL || step[0] == DELIVER) && step[1] == ms,
            "script expected poll interval")) return io_failure();
        int selector = (int) step[2];
        if (step[0] == DELIVER) {
            if (!deliver(p->fd, ms, step[3])) return io_failure();
            rc = 1; detail = masks[selector];
        } else {
            rc = selector == 0 ? 0 : selector <= 2 ? -1 : 1;
            detail = polls[selector];
        }
        if (rc > 0) p->revents = (short) detail;
    } else {
        if ((q.flow == WAKE || q.flow == EOF_FLOW) && !q.delivery) {
            if (!check(q.flow != WAKE || ms == INT_MAX, "first wake interval") ||
                !publish(ms, false, 0)) return io_failure();
            q.delivery = true;
        }
        rc = poll(p, n, ms);
        detail = rc < 0 ? errno : p->revents;
    }
    record(q.flow == SCRIPT ? PC : PR, ms, rc, detail);
    if (rc == 0 || (rc == -1 && detail == EINTR)) {
        if (rc == 0) q.timed_out = true;
        q.phase = q.millis > 0 ? BUDGET : WAIT;
    } else if (rc == 1 && eligible(detail)) {
        check(q.flow != QUIET, "quiet readiness");
        q.phase = INTAKE;
        q.fd = -1;
    } else q.phase = FAILED;
    if (rc < 0) errno = detail;
    return rc;
}

static void seal(JNIEnv *env, jobjectArray out)
{
    bool pending = q.exception_check(env);
    int exit = out != NULL ? ARRAY : pending ? PENDING : RAW_NULL;
    check(q.count == q.want, "count");
    check(q.next == q.length, "unused script");
    check(q.released == q.count, "missing release");
    check(!(out != NULL && pending) && exit == q.exit, "raw exit");
    bool terminal = q.phase == RELEASE || ((q.phase == FAILED || q.phase == READ_ERROR) &&
        exit != ARRAY);
    switch (q.flow) {
        case ENTRY: terminal = q.phase == FIRST && exit == PENDING; break;
        case NOW: terminal = q.phase == RELEASE && q.intakes == 1; break;
        case QUIET: terminal = q.phase == RELEASE && q.intakes == 1 && q.timed_out; break;
        case WAKE: terminal = q.phase == RELEASE && q.delivery && q.intakes > 1 &&
            q.count != 0; break;
        case EOF_FLOW: terminal = q.phase == READ_ERROR && q.delivery && q.intakes > 1 &&
            q.count == 0 && exit != ARRAY; break;
        default: break;
    }
    check(terminal, "terminal phase");
    pthread_mutex_lock(&mutex);
    check(gate.active && !gate.bad && gate.generation == q.generation &&
        gate.published == q.delivery && (!q.delivery ||
            (gate.seen && (q.flow != SCRIPT || gate.acked))), "gate or generation");
    pthread_mutex_unlock(&mutex);
    wire[0] = q.generation; wire[1] = q.flow; wire[2] = exit; wire[3] = q.count;
    q.sealed = q.why == NULL;
}

JNIEXPORT jobjectArray JNICALL
Java_org_stuntgres_pq_ConnNotify_notifies0(JNIEnv *env, jclass cls, jlong handle, jlong millis)
{
    pthread_mutex_lock(&mutex);
    if (!gate.active) {
        pthread_mutex_unlock(&mutex);
        return notify_body(env, cls, handle, millis);
    }
    bool selected = gate.generation == q.generation && !q.entered &&
        q.handle == handle && q.millis == millis;
    if (!selected) {
        gate.bad = true;
        pthread_cond_broadcast(&changed);
    }
    pthread_mutex_unlock(&mutex);
    if (selected) q.entered = true;
    bool outer = q.observing;
    q.observing = selected;
    jobjectArray out = notify_body(env, cls, handle, millis);
    q.observing = outer;
    if (selected) seal(env, out);
    return out;
}

static void reject(JNIEnv *env, const char *why)
{
    char text[128];
    snprintf(text, sizeof(text), "notify fixture rejected: %s", why);
    jclass type = (*env)->FindClass(env, "java/lang/IllegalStateException");
    if (type != NULL) (*env)->ThrowNew(env, type, text);
}

static bool valid_script(int length, jlong millis, bool *delivery)
{
    struct timespec previous = {0, 0};
    for (int i = 0; i < length; i++) {
        const jlong *s = script + WIDTH * i;
        if (s[0] == CLOCK_OK) {
            if (!normalized(s[1], s[2]) || s[3] != 0) return false;
            struct timespec stamp = {s[1], s[2]};
            if (before(stamp, previous)) return false;
            previous = stamp;
        } else if (s[0] == CLOCK_FAIL) {
            if (s[1] || s[2] || s[3]) return false;
        } else {
            if ((s[1] < 1 && s[1] != -1) || s[1] > INT_MAX || s[2] < 0) return false;
            if (s[0] == POLL) {
                if (s[2] >= (jlong) (sizeof(polls) / sizeof(polls[0])) || s[3]) return false;
            } else if (s[0] == DELIVER) {
                if (*delivery || s[2] >= (jlong) (sizeof(masks) / sizeof(masks[0])) ||
                    s[3] < 0 || (s[3] != 0 && millis <= 0)) return false;
                *delivery = true;
            } else return false;
        }
    }
    return true;
}

JNIEXPORT jlong JNICALL Java_org_stuntgres_pq_NotifyFaultFixture_begin0(
    JNIEnv *env, jclass cls, jlong handle, jlong millis, jint flow, jint exit, jint notes,
    jlongArray steps)
{
    (void) cls;
    if (q.generation != 0 || steps == NULL || handle == 0 || !sjni_is_loaded() ||
        flow < ENTRY || flow > SCRIPT || exit < ARRAY || exit > PENDING ||
        notes < 0 || notes > NODES || (flow >= QUIET && flow <= EOF_FLOW && millis <= 0)) {
        reject(env, "begin arguments"); return 0;
    }
    jsize cells = (*env)->GetArrayLength(env, steps);
    if (cells > WIDTH * STEPS || cells % WIDTH || (flow != SCRIPT && cells != 0)) {
        reject(env, "script size or flow"); return 0;
    }
    jboolean (JNICALL *exception_check)(JNIEnv *) = (*env)->ExceptionCheck;
    if (cells != 0) {
        (*env)->GetLongArrayRegion(env, steps, 0, cells, script);
        if (exception_check(env)) return 0;
    }
    bool delivery = false;
    if (!valid_script(cells / WIDTH, millis, &delivery)) {
        reject(env, "script arguments"); return 0;
    }
    sjni_pgconn *pg = ((sjni_conn *) (intptr_t) handle)->pg;
    pthread_mutex_lock(&mutex);
    if (gate.active || gate.generation == INT64_MAX) {
        if (gate.active) {
            gate.bad = true;
            pthread_cond_broadcast(&changed);
        }
        pthread_mutex_unlock(&mutex);
        reject(env, "begin admission"); return 0;
    }
    jlong generation = gate.generation + 1;
    gate.generation = generation; gate.flow = flow; gate.active = true;
    gate.bad = gate.published = gate.seen = gate.acked = false;
    q = (struct interval) {.generation = generation, .handle = handle, .millis = millis,
        .pg = pg, .flow = flow, .exit = exit, .want = notes, .length = cells / WIDTH,
        .fd = -1, .interval = -1, .exception_check = exception_check, .delivery = delivery};
    pthread_cond_broadcast(&changed);
    pthread_mutex_unlock(&mutex);
    return generation;
}

JNIEXPORT jlongArray JNICALL
Java_org_stuntgres_pq_NotifyFaultFixture_end0(JNIEnv *env, jclass cls, jboolean abandon)
{
    (void) cls;
    pthread_mutex_lock(&mutex);
    bool own = gate.active && q.generation == gate.generation && !q.observing;
    const char *why = !own ? "end admission" : q.why != NULL ? q.why :
        gate.bad ? "gate or invocation" : !q.sealed ? "unsealed invocation" : NULL;
    if (own) gate.active = false;
    else if (gate.active) gate.bad = true;
    pthread_cond_broadcast(&changed);
    pthread_mutex_unlock(&mutex);
    jsize cells = WIDTH * (1 + q.rows);
    if (own) q = (struct interval) {0};
    if (own && abandon) return NULL;
    if (why != NULL) { reject(env, why); return NULL; }
    jlongArray out = (*env)->NewLongArray(env, cells);
    if (out != NULL) (*env)->SetLongArrayRegion(env, out, 0, cells, wire);
    return out;
}

JNIEXPORT void JNICALL
Java_org_stuntgres_pq_NotifyFaultFixture_gate0(JNIEnv *env, jclass cls, jlong gen, jboolean sent)
{
    (void) cls;
    struct timespec limit;
    if (gen <= 0 || q.generation != 0 || (!sent && !deadline(&limit))) {
        reject(env, "gate arguments"); return;
    }
    pthread_mutex_lock(&mutex);
    int wait_error = 0;
    if (!sent) {
        while ((gen > gate.generation && gen - gate.generation == 1) ||
            (gen == gate.generation && gate.active && !gate.bad && !gate.published &&
             (gate.flow == WAKE || gate.flow == EOF_FLOW || gate.flow == SCRIPT))) {
            wait_error = pthread_cond_clockwait(&changed, &mutex, CLOCK_MONOTONIC, &limit);
            if (wait_error != 0) break;
        }
    }
    bool current = gate.active && gen == gate.generation;
    bool ok = current && !gate.bad && gate.published && wait_error == 0;
    if (sent) {
        ok = ok && gate.flow == SCRIPT && gate.seen && !gate.acked &&
            pthread_equal(gate.controller, pthread_self());
        if (ok) gate.acked = true;
    } else {
        ok = ok && !gate.seen;
        if (ok) { gate.seen = true; gate.controller = pthread_self(); }
    }
    if (current && !ok) gate.bad = true;
    pthread_cond_broadcast(&changed);
    pthread_mutex_unlock(&mutex);
    if (!ok) reject(env, "gate wait or acknowledgement");
}
#endif
