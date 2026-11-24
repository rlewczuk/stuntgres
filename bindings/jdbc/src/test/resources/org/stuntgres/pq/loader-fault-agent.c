/* Embedded child-only fault agent. Never linked into a production shim. */
#include <jni.h>
#include <jvmti.h>
#include <dlfcn.h>
#include <pthread.h>
#include <stdarg.h>
#include <stdatomic.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>

static jvmtiEnv *ti;
/* Immutable process-lifetime function pointers keep in-flight hooks safe even
 * after table restoration. JVMTI-allocated copies are freed during install. */
static jniNativeInterface base_functions;
static const jniNativeInterface *original = &base_functions;
static atomic_int ready;
static pthread_t owner;
static int armed;
static jthrowable throwable;
struct fault { char op[64]; int nth, mode, seen, hits; };
static struct fault slots[2];
static jlong null_only, pending_injected, unsafe_pending, checks;
static jniNativeInterface forwarding;
static int table_installed;
static char target_class[256], target_method[128];
static int selected;
static void *selected_map;
enum { CREATED = 1, STORED = 2, DELETED = 4 };
static int session, tracking, ref_facts, ref_bad;
static uintptr_t local_ref;
static jsize local_length;
#define READY_OWNER (atomic_load_explicit(&ready, memory_order_acquire) \
    && pthread_equal(owner, pthread_self()))

static void assertion(JNIEnv *env, const char *message)
{
    if (original->ExceptionCheck(env)) return;
    jclass cls = original->FindClass(env, "java/lang/AssertionError");
    if (cls != NULL) {
        (void) original->ThrowNew(env, cls, message);
        original->DeleteLocalRef(env, cls);
    }
}

static int candidate(JNIEnv *env, void *pc)
{
    Dl_info info;
    if (!READY_OWNER || !armed) return 0;
    if (session && original->ExceptionCheck(env)) return selected;
    if (!dladdr(pc, &info) || info.dli_fname == NULL) return 0;
    /* Never invoke JVMTI metadata inspection with a pending exception. A pending
     * hook can only continue the selected native invocation that injected it. */
    if (original->ExceptionCheck(env)) return selected && info.dli_fbase == selected_map;
    selected = 0;
    selected_map = NULL;
    jvmtiFrameInfo frame;
    jint count = 0;
    if ((*ti)->GetStackTrace(ti, NULL, 0, 1, &frame, &count) != JVMTI_ERROR_NONE
        || count != 1) {
        assertion(env, "cannot inspect current native method");
        return -1;
    }
    jclass declaring = NULL;
    char *signature = NULL, *method = NULL;
    jvmtiError a = (*ti)->GetMethodDeclaringClass(ti, frame.method, &declaring);
    jvmtiError b = a == JVMTI_ERROR_NONE
        ? (*ti)->GetClassSignature(ti, declaring, &signature, NULL) : a;
    jvmtiError c = b == JVMTI_ERROR_NONE
        ? (*ti)->GetMethodName(ti, frame.method, &method, NULL, NULL) : b;
    if (c == JVMTI_ERROR_NONE) {
        size_t n = strlen(target_class);
        selected = signature != NULL && strlen(signature) == n + 2
            && signature[0] == 'L' && signature[n + 1] == ';'
            && memcmp(signature + 1, target_class, n) == 0
            && method != NULL && strcmp(method, target_method) == 0;
    }
    if (signature != NULL) (void) (*ti)->Deallocate(ti, (unsigned char *) signature);
    if (method != NULL) (void) (*ti)->Deallocate(ti, (unsigned char *) method);
    if (declaring != NULL) original->DeleteLocalRef(env, declaring);
    if (c != JVMTI_ERROR_NONE) {
        assertion(env, "cannot inspect declaring native method");
        return -1;
    }
    if (selected) {
        /* Validate the actual shim object, including NativeLoader's private copy,
         * rather than accepting a filename substring or an inherited JNI symbol. */
        void *pin = dlopen(info.dli_fname, RTLD_NOW | RTLD_NOLOAD);
        Dl_info defining;
        void *entry = pin == NULL ? NULL
            : dlsym(pin, "Java_org_stuntgres_pq_PqLibrary_load0");
        selected = entry != NULL && dladdr(entry, &defining)
            && defining.dli_fbase == info.dli_fbase;
        if (pin != NULL) (void) dlclose(pin);
        if (selected) selected_map = info.dli_fbase;
    }
    return selected;
}
static int fire_selected(JNIEnv *env, const char *op, int eligible)
{
    if (eligible < 0) return 2;
    if (!eligible) return 0;
    if (original->ExceptionCheck(env)) {
        unsafe_pending++;
        return 2; /* Fail the proof, but do not execute an unsafe real JNI call. */
    }
    for (int i = 0; i < 2; i++) {
        struct fault *f = &slots[i];
        if (strcmp(op, f->op) != 0 || ++f->seen != f->nth) continue;
        f->hits++;
        if (f->mode == 1) {
            if (!original->ExceptionCheck(env)) null_only++;
            return 1;
        }
        if (f->mode == 2 || f->mode == 3) {
            /* Mode 3 is injected AFTER a genuine successful operation. */
            if (f->mode == 2) {
                (void) original->Throw(env, throwable);
                if (original->ExceptionCheck(env)) pending_injected++;
            }
            return f->mode;
        }
    }
    return 0;
}
static int fire(JNIEnv *env, const char *op, void *pc)
{
    return fire_selected(env, op, candidate(env, pc));
}
static void after(JNIEnv *env, int mode)
{
    if (mode == 3 && !original->ExceptionCheck(env)) {
        (void) original->Throw(env, throwable);
        if (original->ExceptionCheck(env)) pending_injected++;
    }
}
#define PC __builtin_return_address(0)
#define REF_HOOK(name, type, params, args) \
static type JNICALL hook_##name params { \
    int mode = fire(env, #name, PC); \
    if (mode == 1 || mode == 2) return NULL; \
    type result = original->name args; after(env, mode); return result; \
}
REF_HOOK(FindClass, jclass, (JNIEnv *env, const char *name), (env, name))
REF_HOOK(GetMethodID, jmethodID, (JNIEnv *env, jclass cls, const char *name, const char *sig),
         (env, cls, name, sig))
static jbyteArray JNICALL hook_NewByteArray(JNIEnv *env, jsize n)
{
    int eligible = candidate(env, PC), mode = fire_selected(env, "NewByteArray", eligible);
    if (mode == 1 || mode == 2) return NULL;
    jbyteArray result = original->NewByteArray(env, n);
    if (eligible > 0 && tracking) {
        if (ref_facts || result == NULL || n <= 0 || original->ExceptionCheck(env)) ref_bad = 1;
        else {
            local_ref = (uintptr_t) result; local_length = n; ref_facts = CREATED;
        }
    }
    after(env, mode);
    return result;
}
REF_HOOK(NewIntArray, jintArray, (JNIEnv *env, jsize n), (env, n))
REF_HOOK(NewObjectArray, jobjectArray, (JNIEnv *env, jsize n, jclass cls, jobject init),
         (env, n, cls, init))
REF_HOOK(GetObjectArrayElement, jobject, (JNIEnv *env, jobjectArray a, jsize i), (env, a, i))

/* Ellipsis must be converted to a va_list and forwarded to the saved V variant. */
static jobject JNICALL hook_NewObject(JNIEnv *env, jclass cls, jmethodID ctor, ...)
{
    int mode = fire(env, "NewObject", PC);
    if (mode == 1 || mode == 2) return NULL;
    va_list ap;
    va_start(ap, ctor);
    jobject result = original->NewObjectV(env, cls, ctor, ap);
    va_end(ap);
    after(env, mode);
    return result;
}
static jobject JNICALL hook_NewObjectV(JNIEnv *env, jclass cls, jmethodID ctor, va_list ap)
{
    int mode = fire(env, "NewObject", PC);
    if (mode == 1 || mode == 2) return NULL;
    jobject result = original->NewObjectV(env, cls, ctor, ap);
    after(env, mode);
    return result;
}
static jobject JNICALL hook_NewObjectA(JNIEnv *env, jclass cls, jmethodID ctor, const jvalue *ap)
{
    int mode = fire(env, "NewObject", PC);
    if (mode == 1 || mode == 2) return NULL;
    jobject result = original->NewObjectA(env, cls, ctor, ap);
    after(env, mode);
    return result;
}
#define REGION_HOOK(name, arraytype, ctype) \
static void JNICALL hook_##name(JNIEnv *env, arraytype a, jsize start, jsize n, ctype *buf) { \
    int mode = fire(env, #name, PC); \
    if (mode == 1 || mode == 2) return; \
    original->name(env, a, start, n, buf); after(env, mode); \
}
REGION_HOOK(GetByteArrayRegion, jbyteArray, jbyte)
REGION_HOOK(GetIntArrayRegion, jintArray, jint)
static void JNICALL hook_SetByteArrayRegion(JNIEnv *env, jbyteArray a, jsize start, jsize n,
                                            const jbyte *buf)
{
    int eligible = candidate(env, PC), mode = fire_selected(env, "SetByteArrayRegion", eligible);
    if (mode == 1 || mode == 2) return;
    int observe = eligible > 0 && tracking;
    if (observe && (mode != 3 || ref_facts != CREATED || (uintptr_t) a != local_ref
        || start != 0 || n != local_length || buf == NULL)) {
        ref_bad = 1;
        return;
    }
    original->SetByteArrayRegion(env, a, start, n, buf);
    if (observe && !(ref_bad |= original->ExceptionCheck(env))) ref_facts |= STORED;
    after(env, mode);
}
static void JNICALL hook_DeleteLocalRef(JNIEnv *env, jobject ref)
{
    int observe = READY_OWNER && (ref_facts & STORED) && original->ExceptionCheck(env);
    if (observe && ((uintptr_t) ref != local_ref || (ref_facts & DELETED))) {
        ref_bad = 1;
        return;
    }
    original->DeleteLocalRef(env, ref);
    if (observe) ref_facts |= DELETED;
}
REGION_HOOK(SetIntArrayRegion, jintArray, const jint)
static void JNICALL hook_SetObjectArrayElement(JNIEnv *env, jobjectArray a, jsize i, jobject obj)
{
    int mode = fire(env, "SetObjectArrayElement", PC);
    if (mode == 1 || mode == 2) return;
    original->SetObjectArrayElement(env, a, i, obj);
    after(env, mode);
}
static jsize JNICALL hook_GetArrayLength(JNIEnv *env, jarray a)
{
    int mode = fire(env, "GetArrayLength", PC);
    if (mode == 1 || mode == 2) return 0;
    jsize result = original->GetArrayLength(env, a);
    after(env, mode);
    return result;
}
static jint JNICALL hook_EnsureLocalCapacity(JNIEnv *env, jint n)
{
    int mode = fire(env, "EnsureLocalCapacity", PC);
    if (mode == 1 || mode == 2) return JNI_ERR;
    jint result = original->EnsureLocalCapacity(env, n);
    after(env, mode);
    return result;
}
static jint JNICALL hook_Throw(JNIEnv *env, jthrowable obj)
{
    int mode = fire(env, "Throw", PC);
    if (mode == 1 || mode == 2) return JNI_ERR;
    jint result = original->Throw(env, obj);
    after(env, mode);
    return result;
}
/* Inject before the candidate's first pending-entry check, not by replacing a
 * function outcome. ExceptionCheck itself is allowed while pending. */
static jboolean JNICALL hook_ExceptionCheck(JNIEnv *env)
{
    if (candidate(env, PC)) checks++;
    if (candidate(env, PC) && !original->ExceptionCheck(env)) {
        for (int i = 0; i < 2; i++) {
            struct fault *f = &slots[i];
            if (strcmp(f->op, "EntryPending") == 0 && ++f->seen == f->nth) {
                f->hits++;
                (void) original->Throw(env, throwable);
                if (original->ExceptionCheck(env)) pending_injected++;
                break;
            }
        }
    }
    return original->ExceptionCheck(env);
}
static void JNICALL on_vm_init(jvmtiEnv *jvmti, JNIEnv *env, jthread thread)
{
    (void) jvmti; (void) thread;
    jniNativeInterface *snapshot = NULL, *installed = NULL;
    if ((*ti)->GetJNIFunctionTable(ti, &snapshot) != JVMTI_ERROR_NONE ||
        (*ti)->GetJNIFunctionTable(ti, &installed) != JVMTI_ERROR_NONE) {
        if (snapshot != NULL) (void) (*ti)->Deallocate(ti, (unsigned char *) snapshot);
        if (installed != NULL) (void) (*ti)->Deallocate(ti, (unsigned char *) installed);
        jclass e = (*env)->FindClass(env, "java/lang/AssertionError");
        if (e != NULL) (*env)->ThrowNew(env, e, "GetJNIFunctionTable failed");
        return;
    }
    base_functions = *snapshot;
    if ((*ti)->Deallocate(ti, (unsigned char *) snapshot) != JVMTI_ERROR_NONE) {
        (void) (*ti)->Deallocate(ti, (unsigned char *) installed);
        jclass e = (*env)->FindClass(env, "java/lang/AssertionError");
        if (e != NULL) (*env)->ThrowNew(env, e, "Deallocate JNI snapshot failed");
        return;
    }
#define SET(name) installed->name = hook_##name
    SET(FindClass); SET(GetMethodID); SET(NewByteArray); SET(NewIntArray);
    SET(NewObjectArray); SET(GetObjectArrayElement); SET(NewObject); SET(NewObjectV);
    SET(NewObjectA); SET(GetByteArrayRegion); SET(GetIntArrayRegion);
    SET(SetByteArrayRegion); SET(SetIntArrayRegion); SET(SetObjectArrayElement);
    SET(GetArrayLength); SET(EnsureLocalCapacity); SET(Throw);
    SET(ExceptionCheck); SET(DeleteLocalRef);
#undef SET
    forwarding = *installed;
    jvmtiError set = (*ti)->SetJNIFunctionTable(ti, &forwarding);
    if ((*ti)->Deallocate(ti, (unsigned char *) installed) != JVMTI_ERROR_NONE) {
        assertion(env, "Deallocate redirected JNI table failed");
        return;
    }
    if (set != JVMTI_ERROR_NONE) {
        assertion(env, "SetJNIFunctionTable failed");
        return;
    }
    table_installed = 1;
}

static int copy_control(JNIEnv *env, jstring value, char *out, size_t capacity)
{
    if (value == NULL) {
        assertion(env, "null fault control");
        return 0;
    }
    const char *text = original->GetStringUTFChars(env, value, NULL);
    if (text == NULL) return 0;
    size_t n = strlen(text);
    if (n < capacity) memcpy(out, text, n + 1);
    original->ReleaseStringUTFChars(env, value, text);
    if (n >= capacity) assertion(env, "fault control is too long");
    return n < capacity;
}

static void JNICALL arm_fault(JNIEnv *env, jclass cls, jstring target,
    jstring method, jstring operation, jint occurrence, jthrowable obj, jstring reporter)
{
    (void) cls;
    if (atomic_load_explicit(&ready, memory_order_acquire)
        && !pthread_equal(owner, pthread_self())) {
        assertion(env, "fault control changed threads");
        return;
    }
    if (armed || occurrence < 1) {
        assertion(env, "invalid or already armed fault interval");
        return;
    }
    memset(slots, 0, sizeof slots);
    if (!copy_control(env, target, target_class, sizeof target_class)
        || !copy_control(env, method, target_method, sizeof target_method)
        || !copy_control(env, operation, slots[0].op, sizeof slots[0].op)
        || !copy_control(env, reporter, slots[1].op, sizeof slots[1].op)) return;
    size_t n = strlen(slots[0].op);
    int after_mode = n >= 6 && strcmp(slots[0].op + n - 6, ":after") == 0;
    if (after_mode) slots[0].op[n - 6] = '\0';
    const char *op = slots[0].op;
    int entry = strcmp(op, "EntryPending") == 0;
    int reference = strcmp(op, "FindClass") == 0 || strcmp(op, "GetMethodID") == 0
        || strcmp(op, "NewByteArray") == 0 || strcmp(op, "NewIntArray") == 0
        || strcmp(op, "NewObjectArray") == 0 || strcmp(op, "GetObjectArrayElement") == 0
        || strcmp(op, "NewObject") == 0;
    int error = strcmp(op, "EnsureLocalCapacity") == 0 || strcmp(op, "Throw") == 0;
    int region = strcmp(op, "GetByteArrayRegion") == 0
        || strcmp(op, "GetIntArrayRegion") == 0 || strcmp(op, "SetByteArrayRegion") == 0
        || strcmp(op, "SetIntArrayRegion") == 0 || strcmp(op, "SetObjectArrayElement") == 0;
    if ((!reference && !error && !region && !entry && strcmp(op, "GetArrayLength") != 0)
        || ((after_mode || entry || region || strcmp(op, "GetArrayLength") == 0)
            && obj == NULL)) {
        assertion(env, "operation requires pending injection or is unknown");
        return;
    }
    const char *report = slots[1].op;
    if (*report != '\0' && strcmp(report, "FindClass") != 0
        && strcmp(report, "GetMethodID") != 0 && strcmp(report, "NewByteArray") != 0
        && strcmp(report, "NewObject") != 0 && strcmp(report, "Throw") != 0) {
        assertion(env, "invalid NULL/error reporting operation");
        return;
    }
    throwable = obj == NULL ? NULL : original->NewGlobalRef(env, obj);
    if (obj != NULL && throwable == NULL) return;
    if (!table_installed) {
        if ((*ti)->SetJNIFunctionTable(ti, &forwarding) != JVMTI_ERROR_NONE) {
            if (throwable != NULL) original->DeleteGlobalRef(env, throwable);
            throwable = NULL;
            assertion(env, "cannot reinstall forwarding table");
            return;
        }
        table_installed = 1;
    }
    slots[0].nth = occurrence;
    slots[0].mode = after_mode ? 3 : obj == NULL ? 1 : 2;
    slots[1].nth = 1;
    slots[1].mode = 1;
    session = strcmp(target_class, "org/stuntgres/pq/ConnSession") != 0 ? 0
        : strcmp(target_method, "parameterStatus0") == 0 ? 1
        : strcmp(target_method, "transactionStatus0") == 0 ? 2 : 0;
    tracking = session == 1 && after_mode && strcmp(op, "SetByteArrayRegion") == 0;
    null_only = pending_injected = unsafe_pending = checks = 0;
    selected = 0;
    armed = 1;
    if (!atomic_load_explicit(&ready, memory_order_acquire)) {
        owner = pthread_self();
        atomic_store_explicit(&ready, 1, memory_order_release);
    }
}

static void disarm(JNIEnv *env, int required)
{
    if (atomic_load_explicit(&ready, memory_order_acquire)
        && !pthread_equal(owner, pthread_self())) {
        assertion(env, "fault control changed threads");
        return;
    }
    int exact = armed && slots[0].hits == 1 && slots[1].hits == 0;
    armed = 0;
    int ok = !table_installed || (*ti)->SetJNIFunctionTable(ti, original) == JVMTI_ERROR_NONE;
    if (ok) table_installed = 0;
    if (throwable != NULL) original->DeleteGlobalRef(env, throwable);
    throwable = NULL;
    selected = 0;
    session = tracking = ref_facts = ref_bad = 0; local_ref = 0; local_length = 0;
    if (!ok) assertion(env, "cannot restore JNI forwarding table");
    else if (unsafe_pending != 0) assertion(env, "unsafe JNI call after pending failure");
    else if (slots[0].hits > 1 || slots[1].hits > 1)
        assertion(env, "fault interval was not one-shot");
    else if (required && !exact)
        assertion(env, "connection fault did not hit exactly once");
}

static void JNICALL disarm_fault(JNIEnv *env, jclass cls)
{
    (void) cls;
    disarm(env, 0);
}

static void JNICALL disarm_required_conn_fault(JNIEnv *env, jclass cls)
{
    (void) cls;
    disarm(env, 1);
}

static jint JNICALL disarm_session_fault(JNIEnv *env, jclass cls)
{
    (void) cls;
    if (!READY_OWNER) {
        assertion(env, "SESSION fault control changed threads");
        return 0;
    }
    const char *op = slots[0].op, *trap = slots[1].op;
    int mode = slots[0].mode, facts = ref_facts;
    int permitted = mode == 3 && session == 1
        ? tracking ? strcmp(trap, "FindClass") == 0
            : strcmp(op, "GetByteArrayRegion") == 0 && strcmp(trap, "NewByteArray") == 0
        : mode == 1 && session && ((strcmp(op, "Throw") == 0 && *trap == '\0')
            || (session == 1 && strcmp(op, "NewByteArray") == 0 && strcmp(trap, "FindClass") == 0));
    int valid = armed && permitted && slots[0].nth == 1 && slots[0].hits == 1
        && slots[1].hits == 0 && !ref_bad && unsafe_pending == 0 && null_only == (mode == 1)
        && pending_injected == (mode == 3) && facts == (tracking ? CREATED | STORED | DELETED : 0);
    disarm(env, 0);
    if (!valid) assertion(env, "invalid SESSION fault or JNI reference receipt");
    return facts;
}

static void JNICALL on_class_prepare(jvmtiEnv *jvmti, JNIEnv *env,
    jthread thread, jclass cls)
{
    (void) jvmti;
    (void) thread;
    char *signature = NULL;
    if ((*ti)->GetClassSignature(ti, cls, &signature, NULL) != JVMTI_ERROR_NONE) return;
    int probe = strcmp(signature, "Lorg/stuntgres/pq/LoaderProbe;") == 0;
    int fixture = strcmp(signature, "Lorg/stuntgres/pq/SessionFaultFixture;") == 0;
    (void) (*ti)->Deallocate(ti, (unsigned char *) signature);
    if (fixture) {
        JNINativeMethod method = {"disarmSessionFault0", "()I", (void *) disarm_session_fault};
        if (original->RegisterNatives(env, cls, &method, 1) != JNI_OK)
            assertion(env, "cannot register SESSION fault control");
    }
    if (!probe) return;
    JNINativeMethod methods[] = {
        {"armFault", "(Ljava/lang/String;Ljava/lang/String;Ljava/lang/String;ILjava/lang/Throwable;Ljava/lang/String;)V", (void *) arm_fault},
        {"disarmFault", "()V", (void *) disarm_fault},
        {"disarmRequiredConnFault", "()V", (void *) disarm_required_conn_fault}
    };
    if (original->RegisterNatives(env, cls, methods, sizeof methods / sizeof methods[0]) != JNI_OK)
        assertion(env, "cannot register LoaderProbe fault controls");
}

JNIEXPORT jint JNICALL Agent_OnLoad(JavaVM *vm, char *options, void *reserved)
{
    (void) options;
    (void) reserved;
    if ((*vm)->GetEnv(vm, (void **) &ti, JVMTI_VERSION_1_2) != JNI_OK) return JNI_ERR;
    jvmtiEventCallbacks callbacks = {0};
    callbacks.VMInit = on_vm_init;
    callbacks.ClassPrepare = on_class_prepare;
    if ((*ti)->SetEventCallbacks(ti, &callbacks, sizeof callbacks) != JVMTI_ERROR_NONE
        || (*ti)->SetEventNotificationMode(ti, JVMTI_ENABLE, JVMTI_EVENT_VM_INIT, NULL)
            != JVMTI_ERROR_NONE
        || (*ti)->SetEventNotificationMode(ti, JVMTI_ENABLE, JVMTI_EVENT_CLASS_PREPARE, NULL)
            != JVMTI_ERROR_NONE) return JNI_ERR;
    return JNI_OK;
}
