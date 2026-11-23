package org.stuntgres.pq;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.IOException;
import java.io.InputStream;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.List;
import java.util.Map;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.AfterAllCallback;
import org.junit.jupiter.api.extension.BeforeAllCallback;
import org.junit.jupiter.api.extension.ExtensionContext;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.extension.TestExecutionExceptionHandler;
import org.stuntgres.testing.ChildJvm;
import org.stuntgres.testing.UnitTest;

@UnitTest
class PqClusterTest {
    @RegisterExtension
    static final Fixtures FIXTURES = new Fixtures();

    private static Map<String, String> properties(String variant) {
        return Map.of(NativeLoader.TEST_SHIM_PROPERTY,
            FIXTURES.directory.resolve("full/libstuntgres_jni.so").toString(),
            NativeLoader.TEST_LIBRARY_PROPERTY,
            FIXTURES.directory.resolve(variant + "/libspq.so").toString(),
            NativeLoader.TEST_PREFIX_PROPERTY, "SPQ");
    }

    @Test
    void versionAndDropAgainstTheStandIn() throws Exception {
        ChildJvm.Outcome child = ChildJvm.run(ClusterProbe.class, properties("full"),
            List.of(), "c1", "busy");
        assertEquals(0, child.exitCode(), child.output());
        assertEquals("version=0.0.0-fake\ndropped c1\n"
            + "drop failed kind=8 message=dropping the cluster failed: "
            + "cluster \"busy\" (port 5432) has open connections\n", child.output());
    }

    @Test
    void aLibraryWithoutTheExtensions() throws Exception {
        ChildJvm.Outcome child = ChildJvm.run(ClusterProbe.class, properties("noopt"),
            List.of(), "c1");
        assertEquals(0, child.exitCode(), child.output());
        assertEquals("version failed kind=10 message=the loaded library does not provide "
            + "SPQXversion\ndrop failed kind=10 message=the loaded library does not provide "
            + "SPQXclusterDrop\n", child.output());
    }

    private static void fault(String scenario) throws IOException {
        LoaderProbe.FailureOutcome child = LoaderProbe.runWithFaultAgent(Probe.class,
            properties("full"), scenario);
        assertEquals(0, child.exitCode(), child.output());
        assertEquals("cluster " + scenario + " ok\n", child.output());
    }

    @Test
    void owningJniFailuresPreserveIdentityAndRecover() throws IOException {
        fault("loaded");
        for (String method : List.of("version0", "clusterDrop0")) {
            for (String operation : List.of("FindClass", "GetMethodID", "NewByteArray",
                    "NewObject", "Throw")) {
                fault("guard/" + method + "/" + operation + "/silent");
            }
            for (String operation : List.of("SetByteArrayRegion", "SetByteArrayRegion:after",
                    "NewObject:after")) {
                for (String original : List.of("runtime", "call")) {
                    fault("guard/" + method + "/" + operation + "/" + original);
                }
            }
        }
    }

    private static final class Fixtures implements BeforeAllCallback, AfterAllCallback,
            TestExecutionExceptionHandler {
        private Path directory;
        private Throwable primary;

        /** Prepares one owned pair of separately compiled typed targets. */
        @Override
        public void beforeAll(ExtensionContext context) throws Exception {
            directory = Files.createTempDirectory("stuntgres-cluster-fixtures-").toAbsolutePath();
            try {
                Path base = Path.of(System.getProperty("stuntgres.test.basedir")).toAbsolutePath();
                Path build = Path.of(System.getProperty("stuntgres.test.builddir"))
                    .toAbsolutePath();
                Path version = directory.resolve("loader-version-fixture.c");
                try (InputStream source = LoaderProbe.class.getResourceAsStream(
                        "loader-version-fixture.c")) {
                    if (source == null) throw new IOException("missing typed version resource");
                    Files.copy(source, version);
                }
                Path home = Path.of(System.getProperty("java.home"));
                String cc = System.getenv("CC");
                if (cc == null || cc.isEmpty()) cc = "cc";
                List<String> flags = List.of(cc, "-std=c11", "-Wall", "-Wextra", "-Werror",
                    "-fPIC", "-fvisibility=hidden", "-I" + base.resolve("src/main/c"),
                    "-I" + home.resolve("include"), "-I" + home.resolve("include/linux"));
                for (String variant : List.of("full", "noopt")) {
                    Path output = Files.createDirectory(directory.resolve(variant));
                    for (String unit : List.of("fakepq", "loader-version-fixture",
                            "fake_cluster")) {
                        List<String> command = new ArrayList<>(flags);
                        if (!unit.equals("loader-version-fixture")) {
                            command.add("-DFAKE_PREFIX=SPQ");
                            if (variant.equals("full")) command.add("-DFAKE_OPTIONAL");
                        }
                        if (unit.equals("fakepq")) {
                            command.add("-DSPQlibVersion=SPQresolutionOnlyLibVersion");
                        }
                        Path source = unit.equals("loader-version-fixture") ? version
                            : base.resolve("src/test/c/" + unit + ".c");
                        command.addAll(List.of("-c", source.toString(), "-o",
                            output.resolve(unit + ".o").toString()));
                        compile(command, output.resolve(unit + ".compiler.out"));
                    }
                    compile(List.of(cc, "-shared", "-Wl,--no-undefined",
                        output.resolve("fakepq.o").toString(),
                        output.resolve("loader-version-fixture.o").toString(),
                        output.resolve("fake_cluster.o").toString(), "-o",
                        output.resolve("libspq.so").toString()), output.resolve("linker.out"));
                }
                Files.copy(build.resolve("native/libstuntgres_jni.so"),
                    directory.resolve("full/libstuntgres_jni.so"));
            } catch (Exception | Error failure) {
                primary = failure;
                remove(failure);
                directory = null;
                throw failure;
            }
        }

        /** Retains the original test failure for teardown suppression. */
        @Override
        public void handleTestExecutionException(ExtensionContext context, Throwable failure)
                throws Throwable {
            if (primary == null) primary = failure;
            throw failure;
        }

        /** Removes only this fixture after all synchronous child launchers have reaped. */
        @Override
        public void afterAll(ExtensionContext context) throws IOException {
            remove(primary);
        }

        private void remove(Throwable failure) throws IOException {
            if (directory == null) return;
            boolean interrupted = Thread.interrupted();
            try {
                IOException cleanup = null;
                try (var paths = Files.walk(directory)) {
                    for (Path path : paths.sorted(Comparator.reverseOrder()).toList()) {
                        try {
                            Files.deleteIfExists(path);
                        } catch (IOException error) {
                            if (cleanup == null) cleanup = error;
                            else cleanup.addSuppressed(error);
                        }
                    }
                } catch (IOException error) {
                    if (cleanup == null) cleanup = error;
                    else cleanup.addSuppressed(error);
                }
                if (cleanup != null) throw cleanup;
            } catch (IOException | RuntimeException | Error cleanup) {
                if (failure == null) throw cleanup;
                failure.addSuppressed(cleanup);
            } finally {
                if (interrupted) Thread.currentThread().interrupt();
            }
        }
    }

    private static void compile(List<String> command, Path output) throws IOException {
        Process process = new ProcessBuilder(command).redirectErrorStream(true)
            .redirectOutput(output.toFile()).start();
        boolean interrupted = false;
        Throwable primary = null;
        try {
            try {
                if (!process.waitFor(120, TimeUnit.SECONDS)) {
                    throw new IOException(
                        "cluster fixture compiler/linker exceeded 120 s: " + command);
                }
            } catch (InterruptedException error) {
                interrupted = true;
                throw new IOException("interrupted compiling cluster fixture", error);
            }
            if (process.exitValue() != 0) {
                throw new IOException("cluster fixture compiler/linker failed: " + command
                    + "\n" + Files.readString(output));
            }
        } catch (IOException | RuntimeException | Error failure) {
            primary = failure;
            throw failure;
        } finally {
            try {
                if (process.isAlive()) process.destroyForcibly();
                for (;;) {
                    try {
                        process.waitFor();
                        break;
                    } catch (InterruptedException error) {
                        interrupted = true;
                    }
                }
            } catch (RuntimeException | Error cleanup) {
                if (primary == null) throw cleanup;
                primary.addSuppressed(cleanup);
            } finally {
                if (interrupted) Thread.currentThread().interrupt();
            }
        }
    }

    /** Actual cluster-native fault intervals; no replacement JNI implementation. */
    public static final class Probe {
        private Probe() {
        }

        /** Runs the selected scenario and prints exactly one success line. */
        public static void main(String[] arguments) throws Throwable {
            String scenario = arguments[0];
            if (scenario.equals("loaded")) {
                NativeLoader.ensureLoaded();
                for (String method : List.of("version0", "clusterDrop0")) {
                    exercise(method, "NewByteArray", 1, null, false);
                    for (Throwable original : originals()) {
                        exercise(method, "EntryPending", 1, original, false);
                        for (String operation : List.of("SetByteArrayRegion",
                                "SetByteArrayRegion:after")) {
                            exercise(method, operation, 1, original, false);
                        }
                    }
                }
                for (Throwable original : originals()) {
                    for (String operation : List.of("GetByteArrayRegion",
                            "GetByteArrayRegion:after")) {
                        for (int occurrence : List.of(1, 2)) {
                            exercise("clusterDrop0", operation, occurrence, original, false);
                        }
                    }
                }
            } else {
                String[] fields = scenario.split("/");
                String target = System.getProperty(NativeLoader.TEST_LIBRARY_PROPERTY);
                System.setProperty(NativeLoader.TEST_LIBRARY_PROPERTY, target + ".missing");
                try {
                    Throwable failure = capture(NativeLoader::ensureLoaded);
                    assertTrue(failure instanceof PqException, "missing target must fail");
                    assertEquals(PqException.LOAD_FAILED, ((PqException) failure).kind());
                } finally {
                    System.setProperty(NativeLoader.TEST_LIBRARY_PROPERTY, target);
                }
                Throwable original = fields[3].equals("silent") ? null
                    : originals().get(fields[3].equals("runtime") ? 0 : 1);
                exercise(fields[1], fields[2], 1, original, true);
            }
            System.out.println("cluster " + scenario + " ok");
        }

        private static List<Throwable> originals() {
            return List.of(new IllegalStateException("original-runtime"),
                new PqException(PqException.CALL_FAILED, "original-call-failed"));
        }

        @FunctionalInterface
        private interface Action {
            void run() throws Throwable;
        }

        private static Throwable capture(Action action) {
            try {
                action.run();
                return null;
            } catch (Throwable failure) {
                return failure;
            }
        }

        private static void exercise(String method, String operation, int occurrence,
                Throwable original, boolean guard) throws Throwable {
            boolean version = method.equals("version0");
            Method nativeMethod = version ? PqCluster.class.getDeclaredMethod(method)
                : PqCluster.class.getDeclaredMethod(method, byte[].class, byte[].class);
            nativeMethod.setAccessible(true);
            Object[] parameters = version ? new Object[0]
                : new Object[] {PqText.cstring("busy", "the host"),
                    PqText.cstring("5432", "the port")};
            LoaderProbe.armFault("org/stuntgres/pq/PqCluster", method, operation,
                occurrence, original, "");
            Throwable failure = null;
            try {
                failure = capture(() -> {
                    if (!guard) {
                        if (version) PqCluster.version();
                        else PqCluster.drop("busy", "5432");
                    } else {
                        Object result;
                        try {
                            result = nativeMethod.invoke(null, parameters);
                        } catch (InvocationTargetException error) {
                            throw error.getCause();
                        }
                        if (version) PqLibrary.checkedRequired((byte[]) result);
                        else PqLibrary.checkedNullable(result, PqCluster.class);
                    }
                });
            } finally {
                try {
                    LoaderProbe.disarmFault();
                } catch (Throwable cleanup) {
                    if (failure == null) throw cleanup;
                    failure.addSuppressed(cleanup);
                    throw failure;
                }
            }
            if (original != null) {
                assertSame(original, failure);
            } else {
                assertTrue(failure instanceof PqException, "shim failure must not succeed");
                assertEquals(PqException.CALL_FAILED, ((PqException) failure).kind());
                assertEquals("the native shim failed without an exception", failure.getMessage());
            }
            assertEquals("0.0.0-fake", PqCluster.version());
            PqCluster.drop("c1", "5432");
        }
    }
}
