/* Private allocator receipts for the actual NOTICES owner translation unit. */
#include <stdlib.h>

#include "sjni.h"

void *notice_fixture_malloc(size_t size, sjni_conn *owner, const char *site);
void notice_fixture_free(void *pointer, sjni_conn *owner, const char *site);

#ifdef NOTICE_FIXTURE_OWNER

#define malloc(size) notice_fixture_malloc((size), conn, __func__)
#define free(pointer) notice_fixture_free((pointer), conn, __func__)

#else

#include <dlfcn.h>
#include <pthread.h>
#include <string.h>

#include "org_stuntgres_pq_ConnNotices.h"
#include "org_stuntgres_pq_NoticeFaultFixture.h"

enum { MAX_IDS = 128, MAX_EVENTS = 16 };
enum { ALLOC = 1, DRAIN_FREE, DISCARD_FREE };

struct node {
    void *pointer;
    sjni_conn *owner;
};

struct event {
    jlong action;
    jlong id;
    jlong owner;
};

/* This lock belongs only to the loaded proof image, not the production queue. */
static pthread_mutex_t ledger = PTHREAD_MUTEX_INITIALIZER;
static struct node issued[MAX_IDS];
static struct event events[MAX_EVENTS];
static int issued_count;
static int event_count;
static int invalid;

static void append(int action, int slot, sjni_conn *owner)
{
    if (event_count == MAX_EVENTS) {
        invalid = 1;
        return;
    }
    events[event_count++] = (struct event) {action, slot + 1, (jlong) (intptr_t) owner};
}

void *notice_fixture_malloc(size_t size, sjni_conn *owner, const char *site)
{
    void *pointer = malloc(size);

    pthread_mutex_lock(&ledger);
    if (owner == NULL || strcmp(site, "receive") != 0) {
        invalid = 1;
    } else if (pointer != NULL) {
        int slot = 0;
        while (slot < issued_count && issued[slot].pointer != pointer) {
            slot++;
        }
        if (slot != issued_count || issued_count == MAX_IDS) {
            invalid = 1;
        } else {
            issued[issued_count++] = (struct node) {pointer, owner};
            append(ALLOC, slot, owner);
        }
    }
    pthread_mutex_unlock(&ledger);
    return pointer;
}

void notice_fixture_free(void *pointer, sjni_conn *owner, const char *site)
{
    int action = 0;
    if (strcmp(site, "Java_org_stuntgres_pq_ConnNotices_drainNotices0") == 0) {
        action = DRAIN_FREE;
    } else if (strcmp(site, "sjni_notice_discard") == 0) {
        action = DISCARD_FREE;
    }
    pthread_mutex_lock(&ledger);
    int slot = 0;
    while (slot < issued_count && issued[slot].pointer != pointer) {
        slot++;
    }
    if (action == 0 || pointer == NULL || owner == NULL || slot == issued_count
            || issued[slot].owner != owner) {
        invalid = 1;
    } else {
        free(pointer);
        issued[slot] = (struct node) {0};
        append(action, slot, owner);
    }
    pthread_mutex_unlock(&ledger);
}

JNIEXPORT jlongArray JNICALL
Java_org_stuntgres_pq_NoticeFaultFixture_snapshot0(JNIEnv *env, jclass cls)
{
    (void) cls;
    jlong words[3 + 3 * MAX_EVENTS + 2 * MAX_IDS];
    jsize len = 3;
    int live_count = 0;

    pthread_mutex_lock(&ledger);
    words[0] = invalid;
    words[1] = event_count;
    for (int i = 0; i < event_count; i++) {
        words[len++] = events[i].action;
        words[len++] = events[i].id;
        words[len++] = events[i].owner;
    }
    for (int i = 0; i < issued_count; i++) {
        if (issued[i].pointer != NULL) {
            words[len++] = i + 1;
            words[len++] = (jlong) (intptr_t) issued[i].owner;
            live_count++;
        }
    }
    words[2] = live_count;
    event_count = 0;
    pthread_mutex_unlock(&ledger);

    jlongArray out = (*env)->NewLongArray(env, len);
    if (out != NULL) {
        (*env)->SetLongArrayRegion(env, out, 0, len, words);
        if ((*env)->ExceptionCheck(env)) {
            return NULL;
        }
    }
    return out;
}

JNIEXPORT jstring JNICALL
Java_org_stuntgres_pq_NoticeFaultFixture_image0(JNIEnv *env, jclass cls, jboolean owner)
{
    (void) cls;
    Dl_info info;
    const void *entry = owner
        ? (const void *) Java_org_stuntgres_pq_ConnNotices_drainNotices0
        : (const void *) Java_org_stuntgres_pq_NoticeFaultFixture_image0;
    if (dladdr(entry, &info) == 0 || info.dli_fname == NULL) {
        return NULL;
    }
    return (*env)->NewStringUTF(env, info.dli_fname);
}

#endif
