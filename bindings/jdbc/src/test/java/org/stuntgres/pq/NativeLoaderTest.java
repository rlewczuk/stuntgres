package org.stuntgres.pq;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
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
}
