package org.stuntgres.pq;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.AfterAll;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.stuntgres.testing.ChildJvm;
import org.stuntgres.testing.UnitTest;

@UnitTest
class NativeLoaderTest {
    private static Path N;
    private static final String ALL =
        "loaded prefix=SPQ features=1111111111111 file=libspq.so\n";
    private static final String FAILED = "failed kind=2 message=";
    private static final String LOAD = "cannot load the stuntgres native libraries: ";
    @TempDir Path temporary;

    @BeforeAll
    static void prepareFixtures() throws Exception {
        N = LoaderProbe.prepareFixtures();
    }

    @AfterAll
    static void removeFixtures() throws Exception {
        if (N != null) LoaderProbe.deleteTree(N);
    }

    private String run(Map<String, String> properties, List<String> classPath,
            String... steps) throws Exception {
        ChildJvm.Outcome outcome = ChildJvm.run(LoaderProbe.class, properties, classPath, steps);
        assertEquals(0, outcome.exitCode(), outcome.output());
        return outcome.output();
    }

    private Map<String, String> directory(String name) {
        return Map.of(NativeLoader.DIR_PROPERTY, N.resolve(name).toString());
    }

    private Map<String, String> seam(String target) {
        return Map.of(NativeLoader.TEST_SHIM_PROPERTY, N.resolve("full/libstuntgres_jni.so").toString(),
            NativeLoader.TEST_LIBRARY_PROPERTY, target);
    }

    @Test
    void nothingIsMappedBeforeTheFirstLoad() throws Exception {
        assertEquals("mapped shims=0 targets=0\n" + ALL + "mapped shims=1 targets=1\n",
            run(directory("full"), List.of(), "maps", "load", "maps"));
    }

    @Test
    void directoryProperty() throws Exception {
        assertEquals(ALL + ALL, run(directory("full"), List.of(), "load", "load"));
    }

    @Test
    void directoryPropertyMustBeAbsoluteAndComplete() throws Exception {
        assertEquals(FAILED + LOAD + "stuntgres.native.dir=relative/dir: the path is not absolute\n",
            run(Map.of(NativeLoader.DIR_PROPERTY, "relative/dir"), List.of(), "load"));
        assertEquals(FAILED + LOAD + "stuntgres.native.dir=" + N
            + "/noopt: libstuntgres_jni.so not found\n",
            run(directory("noopt"), List.of(), "load"));
    }

    @Test
    void optionalFunctionsBecomeFeatureFlags() throws Exception {
        assertEquals("loaded prefix=SPQ features=0000000000000 file=libspq.so\n",
            run(seam(N.resolve("noopt/libspq.so").toString()), List.of(), "load"));
    }

    @Test
    void missingRequiredFunctionsAreNamedAndALaterLoadSucceedsAndStays() throws Exception {
        String broken = N.resolve("broken/libspq.so").toString();
        assertEquals(FAILED + "cannot use " + broken + ": 2 required symbols are missing: "
            + "SPQgetCopyData, SPQnotifies\n" + ALL + ALL,
            run(seam(broken), List.of(), "load",
                NativeLoader.TEST_LIBRARY_PROPERTY + "=" + N.resolve("full/libspq.so"), "load",
                NativeLoader.TEST_LIBRARY_PROPERTY + "=" + N.resolve("other/libspq.so"), "load"));
    }

    @Test
    void testSeamNeedsALibrary() throws Exception {
        assertEquals(FAILED + LOAD + "stuntgres.test.native.library is not set\n",
            run(Map.of(NativeLoader.TEST_SHIM_PROPERTY,
                N.resolve("full/libstuntgres_jni.so").toString()), List.of(), "load"));
    }

    @Test
    void missingFile() throws Exception {
        assertEquals(FAILED + "cannot load /nonexistent/libspq.so: no such file\n",
            run(seam("/nonexistent/libspq.so"), List.of(), "load"));
    }

    @Test
    void noNativeFilesAnywhere() throws Exception {
        String cpu = System.getProperty("os.arch");
        String arch = cpu.equals("amd64") ? "x86_64" : cpu;
        assertEquals(FAILED + LOAD + "no native files for linux-" + arch + " on the class path "
            + "(META-INF/native/linux-" + arch + "/natives.sha256) and stuntgres.native.dir is not set\n",
            run(Map.of(), List.of(), "load"));
    }

    @Test
    void unsupportedPlatforms() throws Exception {
        String text = "failed kind=3 message=stuntgres supports Linux with glibc on x86_64 "
            + "and aarch64 only; this JVM runs on ";
        assertEquals(text + "Mac OS X aarch64\n",
            run(Map.of("os.name", "Mac OS X", "os.arch", "aarch64"), List.of(), "load"));
        assertEquals(text + "Linux riscv64\n",
            run(Map.of("os.name", "Linux", "os.arch", "riscv64"), List.of(), "load"));
    }

    @Test
    void muslIsRecognisedInAMemoryMap() throws Exception {
        Path maps = temporary.resolve("maps");
        Files.writeString(maps, "7f00-7f10 r-xp 00000000 fd:01 1 /lib/ld-musl-x86_64.so.1\n"
            + "7f20-7f30 r-xp 00000000 fd:01 2 /usr/lib/jvm/lib/server/libjvm.so\n");
        assertTrue(NativeLoader.usesMusl(maps));
        Files.writeString(maps, "7f00-7f10 r-xp 00000000 fd:01 1 /lib/libc.so.6\n"
            + "7f20-7f30 r-xp 00000000 fd:01 2 /home/musl/libjvm.so\n");
        assertFalse(NativeLoader.usesMusl(maps));
        assertFalse(NativeLoader.usesMusl(temporary.resolve("missing")));
    }

    private void ordinaryProtocol(String scenario) throws Exception {
        assertEquals("protocol " + scenario + " ok\n",
            run(seam(N.resolve("full/libspq.so").toString()), List.of(), "protocol:" + scenario));
    }

    private void faultProtocol(String scenario) throws Exception {
        LoaderProbe.FailureOutcome outcome = LoaderProbe.runWithFaultAgent(LoaderProbe.class,
            seam(N.resolve("full/libspq.so").toString()), "protocol:" + scenario);
        assertEquals(0, outcome.exitCode(), outcome.output());
        assertEquals("protocol " + scenario + " ok\n", outcome.output());
    }

    @Test
    void exactObserverDomainsAndValidZero() throws Exception {
        ordinaryProtocol("observers");
    }

    @Test
    void encodingFailureReleasesAndSameThreadRefusalKeepsOuterFlight() throws Exception {
        ordinaryProtocol("encoding-reentry");
    }

    @Test
    void successfulShimSurvivesTargetFailure() throws Exception {
        ordinaryProtocol("shim-recovery");
    }

    @Test
    void concurrentPublicationAndInterruptRestorationOnEveryOutcome() throws Exception {
        ordinaryProtocol("flights-success");
        ordinaryProtocol("flights-error");
        ordinaryProtocol("loader-flight");
    }

    @Test
    void classPrepareRegistrationMethodFilterRestorationAndRearm() throws Exception {
        faultProtocol("eligibility");
    }

    @Test
    void nullOnlyInputAndAccessorFailuresDoNotPublishAndRecover() throws Exception {
        faultProtocol("fault/load0/GetObjectArrayElement/silent/input");
        for (String method : List.of("load0", "features0", "libVersion0")) {
            faultProtocol("fault/" + method + "/EntryPending/pending/input");
            faultProtocol("fault/" + method + "/EntryPending/pending-call/input");
        }
    }

    @Test
    void pendingInputHelpersPreserveOriginalAndReleaseBeforeRecovery() throws Exception {
        for (String operation : List.of("GetArrayLength", "GetArrayLength:after",
                "GetByteArrayRegion", "GetByteArrayRegion:after",
                "GetObjectArrayElement", "GetObjectArrayElement:after")) {
            faultProtocol("fault/load0/" + operation + "/pending/input");
        }
    }

    @Test
    void reportingFailureIsResidualOrPreservesExactPendingOriginal() throws Exception {
        for (String operation : List.of("FindClass", "GetMethodID", "NewByteArray",
                "NewObject", "Throw")) {
            faultProtocol("fault/load0/" + operation + "/silent/report");
        }
        for (String operation : List.of("SetByteArrayRegion", "SetByteArrayRegion:after",
                "NewObject:after")) {
            faultProtocol("fault/load0/" + operation + "/pending/report");
        }
    }

    @Test
    void brokerStopRestoresSignalMaskAndFreesLocalCopies() throws Exception {
        Path target = Files.writeString(temporary.resolve("target.so"), "");
        Path driver = Files.writeString(temporary.resolve("broker-stop-driver.c"),
            BROKER_STOP_DRIVER);
        Path binary = temporary.resolve("broker-stop-driver");
        Path home = Path.of(System.getProperty("java.home"));
        Path sourceDir = Path.of(System.getProperty("stuntgres.test.basedir"), "src/main/c");
        Path headers = Path.of(System.getProperty("stuntgres.test.builddir"), "jni");
        String cc = System.getenv("CC");
        runProcess(List.of(
            cc == null || cc.isEmpty() ? "cc" : cc,
            "-std=c11", "-D_GNU_SOURCE", "-O2", "-g", "-Wall", "-Wextra", "-Werror",
            "-fPIC", "-fvisibility=hidden",
            "-I" + home.resolve("include"), "-I" + home.resolve("include/linux"),
            "-I" + sourceDir, "-I" + headers,
            "-Wl,--wrap=pthread_mutex_lock,--wrap=dlopen,--wrap=dlclose,--wrap=strdup,--wrap=free",
            sourceDir.resolve("sjni_load.c").toString(), driver.toString(),
            "-o", binary.toString(), "-ldl", "-lpthread"));
        for (String mode : List.of("LOCK_FAIL", "RELEASE_STOP")) {
            runProcess(List.of(binary.toString(), mode, target.toString()));
        }
    }

    private void runProcess(List<String> command) throws Exception {
        Process process = new ProcessBuilder(command).directory(temporary.toFile())
            .redirectErrorStream(true).start();
        String output;
        try (var in = process.getInputStream()) {
            output = new String(in.readAllBytes(), StandardCharsets.UTF_8);
        }
        assertTrue(process.waitFor(60, TimeUnit.SECONDS), "timed out: " + command);
        assertEquals(0, process.exitValue(), command + "\n" + output);
    }

    private static final String BROKER_STOP_DRIVER = """
        #undef NDEBUG
        #include <assert.h>
        #include <errno.h>
        #include <pthread.h>
        #include <signal.h>
        #include <stdarg.h>
        #include <stdint.h>
        #include <stdlib.h>
        #include <string.h>
        #include "sjni.h"
        #include "sjni_load_broker.h"
        #include "org_stuntgres_pq_PqLibrary.h"

        struct sjni_api sjni_pq;
        static struct broker test_broker;
        static const char *target_path;
        static int fail_lock, throw_calls, complete_calls;
        static void *tracked[16], *dup_ptrs[8];
        static int tracked_count, tracked_freed, dup_count, dup_freed;

        int __real_pthread_mutex_lock(pthread_mutex_t *m);
        int __wrap_pthread_mutex_lock(pthread_mutex_t *m) {
            if (fail_lock && m == &test_broker.mutex)
                return EINVAL;
            return __real_pthread_mutex_lock(m);
        }

        void *__real_dlopen(const char *file, int mode);
        void *__wrap_dlopen(const char *file, int mode) {
            (void) mode;
            assert(file != NULL && strcmp(file, target_path) == 0);
            return (void *) (uintptr_t) 0x1234;
        }

        int __real_dlclose(void *handle);
        int __wrap_dlclose(void *handle) {
            (void) handle;
            return 0;
        }

        char *__real_strdup(const char *s);
        char *__wrap_strdup(const char *s) {
            char *copy = __real_strdup(s);
            assert(copy != NULL && tracked_count < 16);
            tracked[tracked_count++] = copy;
            return copy;
        }

        void __real_free(void *ptr);
        void __wrap_free(void *ptr) {
            if (ptr != NULL) {
                for (int i = 0; i < tracked_count; i++) {
                    if (tracked[i] == ptr) {
                        tracked[i] = NULL;
                        tracked_freed++;
                    }
                }
                for (int i = 0; i < dup_count; i++) {
                    if (dup_ptrs[i] == ptr) {
                        dup_ptrs[i] = NULL;
                        dup_freed++;
                    }
                }
            }
            __real_free(ptr);
        }

        void sjni_throw(JNIEnv *env, int kind, const char *fmt, ...) {
            (void) env;
            (void) kind;
            (void) fmt;
            throw_calls++;
        }

        char *sjni_dup_bytes(JNIEnv *env, jbyteArray array, jsize *len) {
            const char *src = array == (jbyteArray) (uintptr_t) 1 ? target_path : "SPQ";
            size_t n = strlen(src);
            char *copy = malloc(n + 1);
            (void) env;
            assert(copy != NULL && dup_count < 8);
            memcpy(copy, src, n + 1);
            if (len != NULL)
                *len = (jsize) n;
            dup_ptrs[dup_count++] = copy;
            return copy;
        }

        struct broker *sjni_broker_discover(const char *path, char *err, size_t errsize) {
            (void) path;
            (void) err;
            (void) errsize;
            return &test_broker;
        }

        int sjni_broker_reserve(struct broker *b, const char *path, char *err, size_t errsize) {
            (void) b;
            (void) path;
            (void) err;
            (void) errsize;
            return SJNI_BROKER_OK;
        }

        int sjni_broker_release(struct broker *b) {
            assert(b == &test_broker);
            assert(pthread_mutex_unlock(&b->mutex) == 0);
            return SJNI_BROKER_STOP;
        }

        int sjni_broker_complete(struct broker *b, int *failure) {
            (void) b;
            (void) failure;
            complete_calls++;
            return SJNI_BROKER_OK;
        }

        int sjni_broker_legacy_guard(const char *path, const struct stat *st,
                                     char *err, size_t errsize) {
            (void) path;
            (void) st;
            (void) err;
            (void) errsize;
            return 1;
        }

        int sjni_broker_target_witness(void *handle, uintptr_t *bias, uintptr_t *witness) {
            (void) handle;
            (void) bias;
            (void) witness;
            abort();
        }

        int sjni_broker_mapping_gone(uintptr_t bias, uintptr_t witness) {
            (void) bias;
            (void) witness;
            abort();
        }

        const char *sjni_broker_loader_error(void) {
            return "mock";
        }

        static jboolean JNICALL fake_exception_check(JNIEnv *env) {
            (void) env;
            return JNI_FALSE;
        }

        static jsize JNICALL fake_get_array_length(JNIEnv *env, jarray array) {
            (void) env;
            (void) array;
            return 0;
        }

        int main(int argc, char **argv) {
            struct JNINativeInterface_ table = {0};
            const struct JNINativeInterface_ *env_ptr = &table;
            JNIEnv *env = &env_ptr;
            sigset_t unblock, after;
            jboolean ok;

            assert(argc == 3);
            fail_lock = strcmp(argv[1], "LOCK_FAIL") == 0;
            assert(fail_lock || strcmp(argv[1], "RELEASE_STOP") == 0);
            target_path = argv[2];
            assert(pthread_mutex_init(&test_broker.mutex, NULL) == 0);
            assert(sigemptyset(&unblock) == 0 && sigaddset(&unblock, SIGUSR1) == 0);
            assert(pthread_sigmask(SIG_UNBLOCK, &unblock, NULL) == 0);
            table.ExceptionCheck = fake_exception_check;
            table.GetArrayLength = fake_get_array_length;

            ok = Java_org_stuntgres_pq_PqLibrary_load0(env, NULL, NULL,
                (jbyteArray) (uintptr_t) 1, (jbyteArray) (uintptr_t) 2);
            assert(ok == JNI_FALSE && throw_calls == 0 && complete_calls == 0);
            assert(pthread_sigmask(SIG_SETMASK, NULL, &after) == 0);
            assert(sigismember(&after, SIGUSR1) == 0);
            assert(dup_count == 2 && dup_freed == 2 && tracked_count == 4);
            if (fail_lock) {
                assert(tracked_freed == 4 && test_broker.resident == 0);
            } else {
                assert(tracked_freed == 2 && test_broker.resident == 1);
                assert(test_broker.path != NULL && test_broker.prefix != NULL);
                __wrap_free(test_broker.path);
                __wrap_free(test_broker.prefix);
                assert(tracked_freed == 4);
            }
            return 0;
        }
        """;
}
