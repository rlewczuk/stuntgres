/* sjni_load.c - JNI target admission and immutable per-shim publication. */
#include <dlfcn.h>
#include <errno.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include "sjni.h"
#include "sjni_load_broker.h"
#include "org_stuntgres_pq_PqLibrary.h"

static atomic_int loaded;
static void *library;
static char *loaded_path, *loaded_prefix;
static int feature_bits;

int
sjni_is_loaded(void)
{
    return atomic_load_explicit(&loaded, memory_order_acquire);
}

int
sjni_require_loaded(JNIEnv *env)
{
    if ((*env)->ExceptionCheck(env))
        return 0;
    if (sjni_is_loaded())
        return 1;
    sjni_throw(env, SJNI_KIND_NOT_LOADED, "the native library is not loaded");
    return 0;
}

static void *
lookup(void *handle, const char *prefix, const char *name)
{
    char symbol[128];
    snprintf(symbol, sizeof symbol, "%s%s", prefix, name);
    return dlsym(handle, symbol);
}

void *
sjni_symbol(const char *name)
{
    return sjni_is_loaded() ? lookup(library, loaded_prefix, name) : NULL;
}

static int
resolve(void *handle, const char *prefix, struct sjni_api *api, int *features,
        char *missing, size_t missing_size)
{
    int count = 0;
    size_t used = 0;
    missing[0] = '\0';
    *features = 0;
#define X(name, ret, args) \
    *(void **) &api->name = lookup(handle, prefix, #name); \
    if (api->name == NULL) { \
        if (used < missing_size) \
            used += (size_t) snprintf(missing + used, missing_size - used, \
                                     "%s%s%s", count ? ", " : "", prefix, #name); \
        count++; \
    }
    SJNI_REQUIRED_FUNCTIONS(X)
#undef X
#define X(name, ret, args) \
    *(void **) &api->name = lookup(handle, prefix, #name); \
    if (api->name != NULL) \
        *features |= 1 << SJNI_FEATURE_##name;
    SJNI_OPTIONAL_FUNCTIONS(X)
#undef X
    return count;
}

static int
set_broker_target(struct broker *b, void *target)
{
    if (pthread_mutex_lock(&b->mutex) != 0)
        return SJNI_BROKER_STOP;
    b->target = target;
    return sjni_broker_release(b);
}

static int
admit_broker_target(struct broker *b, const struct stat *st, void *handle,
                    void **previous, char **path_copy, char **prefix_copy)
{
    if (pthread_mutex_lock(&b->mutex) != 0)
        return SJNI_BROKER_STOP;
    *previous = b->target;
    if (!b->resident) {
        b->resident = 1;
        b->dev = (uint64_t) st->st_dev;
        b->ino = (uint64_t) st->st_ino;
        b->path = *path_copy;
        b->prefix = *prefix_copy;
        *path_copy = NULL;
        *prefix_copy = NULL;
    }
    b->target = handle;
    return sjni_broker_release(b);
}

static int
record_broker_witness(struct broker *b, uintptr_t bias, uintptr_t witness)
{
    if (pthread_mutex_lock(&b->mutex) != 0)
        return SJNI_BROKER_STOP;
    b->bias = bias;
    b->witness = witness;
    return sjni_broker_release(b);
}

static int
rollback_broker_target(struct broker *b, void *previous, int disappeared,
                       char **discard_path, char **discard_prefix)
{
    if (pthread_mutex_lock(&b->mutex) != 0)
        return SJNI_BROKER_STOP;
    b->target = previous;
    if (disappeared) {
        *discard_path = b->path;
        *discard_prefix = b->prefix;
        b->path = NULL;
        b->prefix = NULL;
        b->resident = 0;
        b->dev = b->ino = 0;
        b->bias = b->witness = 0;
    }
    return sjni_broker_release(b);
}

static int
open_target_masked(struct broker *b, const struct stat *st, char **deps, int ndeps,
                   const char *path, char **path_copy, char **prefix_copy,
                   void **handle_out, void **previous_out, char *err, size_t errsize)
{
    sigset_t all, old;
    void *handle = NULL;
    int broker_rc = SJNI_BROKER_OK, rc;
    *handle_out = NULL;
    if (sigfillset(&all) != 0) {
        snprintf(err, errsize, "cannot load %s: cannot prepare signal mask: %s",
                 path, strerror(errno));
        return SJNI_BROKER_OK;
    }
    rc = pthread_sigmask(SIG_SETMASK, &all, &old);
    if (rc != 0) {
        snprintf(err, errsize, "cannot load %s: cannot block signals: %s", path, strerror(rc));
        return SJNI_BROKER_OK;
    }
    for (int i = 0; i < ndeps; i++) {
        if (dlopen(deps[i], RTLD_NOW | RTLD_LOCAL) == NULL) {
            snprintf(err, errsize / 2, "cannot load %s: %s", deps[i], sjni_broker_loader_error());
            break;
        }
    }
    if (err[0] == '\0') {
        handle = dlopen(path, RTLD_NOW | RTLD_LOCAL);
        if (handle == NULL)
            snprintf(err, errsize / 2, "cannot load %s: %s", path, sjni_broker_loader_error());
        else
            broker_rc = admit_broker_target(b, st, handle, previous_out, path_copy, prefix_copy);
    }
    rc = pthread_sigmask(SIG_SETMASK, &old, NULL); /* One acquired-mask restore. */
    if (broker_rc == SJNI_BROKER_STOP)
        return SJNI_BROKER_STOP;
    if (rc != 0) {
        size_t used = strlen(err);
        if (used != 0)
            snprintf(err + used, errsize - used, "; cannot restore signal mask: %s", strerror(rc));
        else
            snprintf(err, errsize, "cannot load %s: cannot restore signal mask: %s",
                     path, strerror(rc));
    }
    *handle_out = handle;
    return SJNI_BROKER_OK;
}

/* The logical flight owns mutable payload; all external work is physically unlocked. */
static int
load_flight(JNIEnv *env, struct broker *b, char **deps, int ndeps,
            const char *path, const char *prefix, char *err, size_t errsize)
{
    struct stat st;
    struct sjni_api api;
    char missing[1024];
    char *path_copy = NULL, *prefix_copy = NULL;
    char *shim_path = NULL, *shim_prefix = NULL;
    char *discard_path = NULL, *discard_prefix = NULL;
    void *handle = NULL, *previous = NULL;
    uintptr_t bias = 0, witness = 0;
    int ok = 0, result = 0, features = 0, nmissing, have_witness = 0;
    int sync_failure = 0, publish = 0;
    if ((*env)->ExceptionCheck(env))
        goto complete;
    if (sjni_is_loaded()) {
        if (strcmp(path, loaded_path) == 0 && strcmp(prefix, loaded_prefix) == 0)
            ok = 1;
        else
            snprintf(err, errsize, "cannot load %s: the native library %s is already loaded",
                     path, loaded_path);
        goto complete;
    }
    if (path[0] != '/') {
        snprintf(err, errsize, "cannot load %s: the path is not absolute", path);
        goto complete;
    }
    if (stat(path, &st) != 0) {
        snprintf(err, errsize, "cannot load %s: no such file", path);
        goto complete;
    }
    if (b->resident && (b->dev != (uint64_t) st.st_dev ||
                       b->ino != (uint64_t) st.st_ino || strcmp(b->prefix, prefix) != 0)) {
        snprintf(err, errsize,
                 "cannot load %s: another copy is already loaded in this process from %s",
                 path, b->path);
        goto complete;
    }
    if (!sjni_broker_legacy_guard(path, &st, err, errsize))
        goto complete;
    path_copy = strdup(path);
    if (path_copy == NULL)
        goto out_of_memory;
    prefix_copy = strdup(prefix);
    if (prefix_copy == NULL)
        goto out_of_memory;
    /* Per-shim publication owns separate strings from mutable broker metadata. */
    shim_path = strdup(path);
    if (shim_path == NULL)
        goto out_of_memory;
    shim_prefix = strdup(prefix);
    if (shim_prefix == NULL)
        goto out_of_memory;
    if (open_target_masked(b, &st, deps, ndeps, path, &path_copy, &prefix_copy,
                           &handle, &previous, err, errsize) == SJNI_BROKER_STOP) {
        result = SJNI_BROKER_STOP;
        goto cleanup;
    }
    if (handle == NULL)
        goto complete;
    have_witness = sjni_broker_target_witness(handle, &bias, &witness);
    if (have_witness) {
        if (record_broker_witness(b, bias, witness) == SJNI_BROKER_STOP) {
            result = SJNI_BROKER_STOP;
            goto cleanup;
        }
    } else if (err[0] == '\0') {
        snprintf(err, errsize,
                 "cannot load %s: cannot inspect loaded native objects: "
                 "cannot identify target mapping",
                 path);
    }
    if (err[0] != '\0')
        goto retain;
    nmissing = resolve(handle, prefix, &api, &features, missing, sizeof missing);
    if (nmissing > 0) {
        int disappeared;
        snprintf(err, errsize, "cannot use %s: %d required symbols are missing: %s",
                 path, nmissing, missing);
        /* Close our obligation once, regardless of numerical handle equality. */
        dlclose(handle);
        handle = NULL;
        disappeared = previous == NULL && have_witness && sjni_broker_mapping_gone(bias, witness);
        if (rollback_broker_target(b, previous, disappeared,
                                   &discard_path, &discard_prefix) == SJNI_BROKER_STOP) {
            result = SJNI_BROKER_STOP;
            goto cleanup;
        }
        goto complete;
    }
    if ((*env)->ExceptionCheck(env))
        goto retain;
    /* A prior broker obligation protects the table; release only our extra one. */
    if (previous != NULL) {
        dlclose(handle);
        handle = previous;
    }
    if (set_broker_target(b, handle) == SJNI_BROKER_STOP) {
        result = SJNI_BROKER_STOP;
        goto cleanup;
    }
    publish = 1;
    ok = 1;
    goto complete;
 retain:
    if (previous != NULL) {
        dlclose(handle);
        if (set_broker_target(b, previous) == SJNI_BROKER_STOP) {
            result = SJNI_BROKER_STOP;
            goto cleanup;
        }
    }
    /* Otherwise broker owns handle even though neither success flag was published. */
    goto complete;
 out_of_memory:
    snprintf(err, errsize, "cannot load %s: out of memory", path);
 complete:
    if (sjni_broker_complete(b, &sync_failure) == SJNI_BROKER_STOP) {
        result = SJNI_BROKER_STOP;
        goto cleanup;
    }
    if (sync_failure != 0) {
        ok = 0;
        if (err[0] == '\0')
            snprintf(err, errsize,
                     "cannot load %s: cannot inspect loaded native objects: %s",
                     path, strerror(sync_failure));
    }
    if (ok && publish) {
        /* PqLibrary's per-class flight excludes another writer to this shim. */
        sjni_pq = api;
        feature_bits = features;
        library = handle; /* Borrowed from the broker's retained successful pin. */
        loaded_path = shim_path;
        loaded_prefix = shim_prefix;
        shim_path = NULL;
        shim_prefix = NULL;
        atomic_store_explicit(&loaded, 1, memory_order_release);
    }
    result = ok;
 cleanup:
    free(path_copy);
    free(prefix_copy);
    free(shim_path);
    free(shim_prefix);
    free(discard_path);
    free(discard_prefix);
    return result;
}

JNIEXPORT jboolean JNICALL
Java_org_stuntgres_pq_PqLibrary_load0(JNIEnv *env, jclass cls, jobjectArray jdeps,
                                    jbyteArray jpath, jbyteArray jprefix)
{
    char err[2048] = "";
    char *path = NULL, *prefix = NULL;
    char **deps = NULL;
    int ndeps = 0, ok = 0;
    struct broker *b;
    (void) cls;
    if ((*env)->ExceptionCheck(env))
        return JNI_FALSE;
    ndeps = (*env)->GetArrayLength(env, jdeps);
    if (ndeps < 0 || (*env)->ExceptionCheck(env))
        return JNI_FALSE;
    deps = calloc((size_t) ndeps + 1, sizeof *deps);
    if (deps == NULL) {
        sjni_throw(env, SJNI_KIND_OUT_OF_MEMORY, "out of memory in the native shim");
        return JNI_FALSE;
    }
    for (int i = 0; i < ndeps; i++) {
        jbyteArray item = (jbyteArray) (*env)->GetObjectArrayElement(env, jdeps, i);
        if (item == NULL)
            goto done;
        if ((*env)->ExceptionCheck(env)) {
            (*env)->DeleteLocalRef(env, item);
            goto done;
        }
        deps[i] = sjni_dup_bytes(env, item, NULL);
        (*env)->DeleteLocalRef(env, item);
        if (deps[i] == NULL || (*env)->ExceptionCheck(env))
            goto done;
    }
    path = sjni_dup_bytes(env, jpath, NULL);
    if (path == NULL || (*env)->ExceptionCheck(env))
        goto done;
    prefix = sjni_dup_bytes(env, jprefix, NULL);
    if (prefix == NULL || (*env)->ExceptionCheck(env))
        goto done;
    b = sjni_broker_discover(path, err, sizeof err);
    if (b != NULL) {
        int reservation = sjni_broker_reserve(b, path, err, sizeof err);
        if (reservation == SJNI_BROKER_STOP) {
            ok = 0;
            goto done;
        }
        if (reservation == SJNI_BROKER_OK)
            ok = load_flight(env, b, deps, ndeps, path, prefix, err, sizeof err);
        if (ok == SJNI_BROKER_STOP) {
            ok = 0;
            goto done;
        }
    }
    if (!ok && err[0] != '\0')
        sjni_throw(env, SJNI_KIND_LOAD_FAILED, "%s", err);
 done:
    for (int i = 0; i < ndeps; i++)
        free(deps[i]);
    free(deps);
    free(path);
    free(prefix);
    return ok ? JNI_TRUE : JNI_FALSE;
}

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_PqLibrary_features0(JNIEnv *env, jclass cls)
{
    (void) cls;
    if (!sjni_require_loaded(env))
        return -1;
    return feature_bits;
}

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_PqLibrary_libVersion0(JNIEnv *env, jclass cls)
{
    (void) cls;
    if (!sjni_require_loaded(env))
        return -1;
    return sjni_pq.libVersion();
}

JNIEXPORT jint JNICALL
JNI_OnLoad(JavaVM *vm, void *reserved)
{
    (void) vm;
    (void) reserved;
    return JNI_VERSION_1_8;
}
