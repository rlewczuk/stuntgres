package org.stuntgres.pq;

import java.io.IOException;
import java.io.InputStream;
import java.lang.management.ManagementFactory;
import java.lang.reflect.Field;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.AbstractList;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicReference;

/** Child-only ordinary loader observations and native-contract assertions. */
public final class LoaderProbe {
    private static final String RESIDUAL = "the native shim failed without an exception";
    private static final String TARGET = "org/stuntgres/pq/PqLibrary";

    private LoaderProbe() {
    }

    record FailureOutcome(int exitCode, String output) { }

    static native void armFault(String targetClass, String targetMethod,
        String operation, int occurrence, Throwable original, String reportingOperation);

    static native void disarmFault();

    public static void main(String[] arguments) throws Exception {
        for (String argument : arguments) {
            int equals = argument.indexOf('=');
            if (equals >= 0) {
                System.setProperty(argument.substring(0, equals), argument.substring(equals + 1));
            } else if (argument.equals("maps")) {
                int shims = 0;
                int targets = 0;
                for (String line : Files.readAllLines(Path.of("/proc/self/maps"))) {
                    if (line.contains(" r-xp ")) {
                        if (line.contains("libstuntgres_jni")) shims++;
                        if (line.endsWith("/libspq.so")) targets++;
                    }
                }
                System.out.println("mapped shims=" + shims + " targets=" + targets);
            } else if (argument.equals("load")) {
                try {
                    NativeLoader.ensureLoaded();
                    StringBuilder bits = new StringBuilder();
                    for (int i = 0; i < 10; i++) {
                        bits.append(PqLibrary.hasFeature(i) ? '1' : '0');
                    }
                    System.out.println("loaded prefix=" + PqLibrary.prefix() + " features="
                        + bits + " file=" + Path.of(PqLibrary.path()).getFileName());
                } catch (PqException e) {
                    System.out.println("failed kind=" + e.kind() + " message=" + e.getMessage());
                }
            } else if (argument.startsWith("protocol:")) {
                String scenario = argument.substring("protocol:".length());
                protocol(scenario);
                System.out.println("protocol " + scenario + " ok");
            } else {
                throw new IllegalArgumentException("unknown loader step: " + argument);
            }
        }
    }

    static FailureOutcome runWithFaultAgent(Class<?> mainClass,
            Map<String, String> properties, String... arguments) throws IOException {
        Path directory = Files.createTempDirectory("stuntgres-fault-agent-");
        Throwable failure = null;
        try {
            Path source = directory.resolve("fault-agent.c");
            Path agent = directory.resolve("fault-agent.so");
            copyResource("loader-fault-agent.c", source);
            Path home = Path.of(System.getProperty("java.home"));
            String cc = System.getenv("CC");
            if (cc == null || cc.isEmpty()) cc = "cc";
            List<String> compiler = List.of(cc, "-std=c11", "-D_GNU_SOURCE", "-O2", "-g",
                "-Wall", "-Wextra", "-Werror", "-fPIC", "-shared",
                "-I" + home.resolve("include"), "-I" + home.resolve("include/linux"),
                source.toString(), "-o", agent.toString(), "-ldl", "-lpthread");
            FailureOutcome compiled = execute(compiler, directory.resolve("compiler.out"), 120);
            if (compiled.exitCode() != 0) {
                throw new IOException("fault-agent compiler exited " + compiled.exitCode()
                    + ":\n" + compiled.output());
            }
            List<String> command = new ArrayList<>();
            command.add(home.resolve("bin/java").toString());
            command.add("--enable-native-access=ALL-UNNAMED");
            command.add("-Xcheck:jni");
            command.add("-agentpath:" + agent);
            command.add("-cp");
            command.add(System.getProperty("surefire.test.class.path",
                System.getProperty("java.class.path")));
            for (Map.Entry<String, String> property : properties.entrySet()) {
                command.add("-D" + property.getKey() + "=" + property.getValue());
            }
            command.add(mainClass.getName());
            command.addAll(List.of(arguments));
            return execute(command, directory.resolve("child.out"), 60);
        } catch (IOException | RuntimeException | Error error) {
            failure = error;
            throw error;
        } finally {
            try {
                deleteTree(directory);
            } catch (IOException cleanup) {
                if (failure != null) failure.addSuppressed(cleanup);
                else throw cleanup;
            }
        }
    }

    /** Builds only loader-test targets; the ordinary child never builds or loads an agent. */
    static Path prepareFixtures() throws IOException {
        Path directory = Files.createTempDirectory("stuntgres-loader-fixtures-");
        try {
            Path base = Path.of(System.getProperty("stuntgres.test.basedir")).toAbsolutePath();
            Path build = Path.of(System.getProperty("stuntgres.test.builddir")).toAbsolutePath();
            Path source = base.resolve("src/test/c/fakepq.c");
            Path version = directory.resolve("loader-version-fixture.c");
            copyResource("loader-version-fixture.c", version);
            Path home = Path.of(System.getProperty("java.home"));
            String cc = System.getenv("CC");
            if (cc == null || cc.isEmpty()) cc = "cc";
            for (String variant : List.of("full", "noopt", "broken", "other")) {
                Path output = Files.createDirectory(directory.resolve(variant));
                Path genericObject = output.resolve("fakepq.o");
                Path versionObject = output.resolve("loader-version-fixture.o");
                List<String> flags = List.of(cc, "-std=c11", "-Wall", "-Wextra", "-Werror",
                    "-fPIC", "-fvisibility=hidden", "-I" + base.resolve("src/main/c"),
                    "-I" + home.resolve("include"), "-I" + home.resolve("include/linux"));
                List<String> generic = new ArrayList<>(flags);
                generic.add("-DFAKE_PREFIX=SPQ");
                generic.add("-DSPQlibVersion=SPQresolutionOnlyLibVersion");
                if (!variant.equals("noopt")) generic.add("-DFAKE_OPTIONAL");
                if (variant.equals("broken")) generic.add("-DFAKE_BROKEN");
                if (variant.equals("other")) generic.add("-DFAKE_OTHER");
                generic.addAll(List.of("-c", source.toString(), "-o", genericObject.toString()));
                compileFixture(generic, output.resolve("generic.compiler.out"));
                List<String> typed = new ArrayList<>(flags);
                typed.addAll(List.of("-c", version.toString(), "-o", versionObject.toString()));
                compileFixture(typed, output.resolve("version.compiler.out"));
                compileFixture(List.of(cc, "-shared", "-Wl,--no-undefined",
                    genericObject.toString(), versionObject.toString(), "-o",
                    output.resolve("libspq.so").toString()), output.resolve("linker.out"));
            }
            Files.copy(build.resolve("native/libstuntgres_jni.so"),
                directory.resolve("full/libstuntgres_jni.so"));
            return directory;
        } catch (IOException | RuntimeException | Error failure) {
            try {
                deleteTree(directory);
            } catch (IOException cleanup) {
                failure.addSuppressed(cleanup);
            }
            throw failure;
        }
    }

    private static void compileFixture(List<String> command, Path output) throws IOException {
        FailureOutcome compiled = execute(command, output, 120);
        if (compiled.exitCode() != 0) {
            throw new IOException("loader fixture compiler/linker exited " + compiled.exitCode()
                + ":\n" + compiled.output());
        }
    }

    /** Copies a checked-in C resource verbatim; no Java text-block escape processing. */
    private static void copyResource(String name, Path target) throws IOException {
        try (InputStream source = LoaderProbe.class.getResourceAsStream(name)) {
            if (source == null) throw new IOException("missing loader test resource: " + name);
            Files.copy(source, target);
        }
    }

    static void deleteTree(Path directory) throws IOException {
        IOException cleanup = null;
        try (var files = Files.walk(directory)) {
            for (Path file : files.sorted(java.util.Comparator.reverseOrder()).toList()) {
                try {
                    Files.deleteIfExists(file);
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
    }

    private static FailureOutcome execute(List<String> command, Path output, int seconds)
            throws IOException {
        Process process = new ProcessBuilder(command).redirectErrorStream(true)
            .redirectOutput(output.toFile()).start();
        boolean interrupted = false;
        try {
            try {
                if (!process.waitFor(seconds, TimeUnit.SECONDS)) {
                    throw new IOException("owned process did not end in " + seconds + " s");
                }
            } catch (InterruptedException e) {
                interrupted = true;
                throw new IOException("interrupted while waiting for owned process", e);
            }
            return new FailureOutcome(process.exitValue(), Files.readString(output));
        } finally {
            if (process.isAlive()) process.destroyForcibly();
            for (;;) {
                try {
                    process.waitFor();
                    break;
                } catch (InterruptedException e) {
                    interrupted = true;
                }
            }
            if (interrupted) Thread.currentThread().interrupt();
        }
    }

    @FunctionalInterface
    private interface Action {
        void run() throws Throwable;
    }

    private static Throwable capture(Action action) {
        try {
            action.run();
            return null;
        } catch (Throwable error) {
            return error;
        }
    }

    private static void check(boolean value, String message) {
        if (!value) throw new AssertionError(message);
    }

    private static Object field(Class<?> owner, String name) throws Exception {
        Field field = owner.getDeclaredField(name);
        field.setAccessible(true);
        return field.get(null);
    }

    private static String library() {
        return System.getProperty(NativeLoader.TEST_LIBRARY_PROPERTY);
    }

    private static boolean unpublished() {
        if (PqLibrary.isLoaded() || PqLibrary.path() != null || PqLibrary.prefix() != null
                || PqLibrary.libVersion() != 0) return false;
        for (int i = 0; i < 10; i++) if (PqLibrary.hasFeature(i)) return false;
        return true;
    }

    private static void absent() {
        check(!PqLibrary.isLoaded(), "failed first attempt published loaded");
        check(PqLibrary.path() == null && PqLibrary.prefix() == null, "partial path/prefix");
        check(PqLibrary.libVersion() == 0, "partial version");
        for (int i = 0; i < 10; i++) check(!PqLibrary.hasFeature(i), "partial feature " + i);
    }

    private static void published() {
        check(PqLibrary.isLoaded(), "recovery did not publish loaded");
        check(library().equals(PqLibrary.path()), "wrong published path");
        check("SPQ".equals(PqLibrary.prefix()), "wrong published prefix");
        int expectedVersion = Integer.parseInt(System.getProperty("contract.version", "0"));
        int expectedFeatures = Integer.parseInt(System.getProperty("contract.features", "1023"));
        check(PqLibrary.libVersion() == expectedVersion, "wrong checked version");
        for (int i = 0; i < 10; i++) {
            check(PqLibrary.hasFeature(i) == ((expectedFeatures & (1 << i)) != 0),
                "wrong checked feature " + i);
        }
    }

    private static void establishShim() throws Exception {
        String target = library();
        System.setProperty(NativeLoader.TEST_LIBRARY_PROPERTY, "/nonexistent/libspq.so");
        Throwable failure = capture(NativeLoader::ensureLoaded);
        System.setProperty(NativeLoader.TEST_LIBRARY_PROPERTY, target);
        check(failure instanceof PqException, "missing target did not fail");
        check(((PqException) failure).kind() == PqException.LOAD_FAILED, "wrong load kind");
        absent();
        check(Boolean.TRUE.equals(field(NativeLoader.class, "shimLoaded")), "shim forgotten");
        check(field(NativeLoader.class, "flightOwner") == null, "loader flight leaked");
        check(field(PqLibrary.class, "flightOwner") == null, "target flight leaked");
    }

    private static void recover() throws Exception {
        PqLibrary.load(List.of(), library(), "SPQ");
        published();
        check(field(PqLibrary.class, "flightOwner") == null, "recovery flight leaked");
    }

    private static void observers() throws Exception {
        Object value = new Object();
        check(PqLibrary.checkedRequired(value) == value, "required copied identity");
        check(PqLibrary.checkedNullable(null, PqLibrary.class) == null, "SQL null rejected");
        check(PqLibrary.checkedNullable(value, PqLibrary.class) == value, "nullable copied");
        check(PqLibrary.checkedNonnegative(0) == 0, "zero features/version rejected");
        check(PqLibrary.checkedCode(-1) == -1, "ordinary -1 code rejected");
        check(PqLibrary.checkedCode(0) == 0, "zero code rejected");
        check(PqLibrary.checkedHandle(7) == 7, "valid handle changed");
        List<Action> failures = List.of(() -> PqLibrary.checkedRequired(null),
            () -> PqLibrary.checkedNullable(PqLibrary.class, PqLibrary.class),
            () -> PqLibrary.checkedNonnegative(-1), () -> PqLibrary.checkedCode(-2),
            () -> PqLibrary.checkedHandle(0));
        for (Action action : failures) {
            Throwable error = capture(action);
            check(error instanceof PqException, "observer returned success");
            check(((PqException) error).kind() == PqException.CALL_FAILED, "observer kind");
            check(RESIDUAL.equals(error.getMessage()), "observer residual diagnostic");
        }
    }

    private static void fault(String method, String operation, boolean pending,
            boolean callFailedOriginal, boolean reportFailure) throws Exception {
        establishShim();
        Throwable original = pending ? callFailedOriginal
            ? new PqException(PqException.CALL_FAILED, "original-call-failed")
            : new IllegalStateException("original-runtime") : null;
        String path = reportFailure ? "/nonexistent/libspq.so" : library();
        List<String> dependencies = operation.startsWith("GetObjectArrayElement")
            ? List.of(System.getProperty(NativeLoader.TEST_SHIM_PROPERTY)) : List.of();
        armFault(TARGET, method, operation, 1, original, "");
        Throwable error;
        try {
            error = capture(() -> PqLibrary.load(dependencies, path, "SPQ"));
        } finally {
            disarmFault();
        }
        boolean remainedAbsent = unpublished();
        Object remainingOwner = field(PqLibrary.class, "flightOwner");
        recover();
        check(remainedAbsent, "fault partially published Java state");
        check(remainingOwner == null, "fault leaked flight");
        check(error != null, "fault returned success");
        if (pending) {
            check(error == original, "original throwable identity lost");
        } else {
            check(error instanceof PqException, "silent failure was not residual");
            check(((PqException) error).kind() == PqException.CALL_FAILED, "residual kind");
            check(RESIDUAL.equals(error.getMessage()), "residual message");
        }
        for (int i = 0; i < 256; i++) PqLibrary.load(List.of(), library(), "SPQ");
        published();
    }

    private static void eligibility() throws Exception {
        establishShim();
        Throwable original = new IllegalStateException("selected-original");
        armFault("org/stuntgres/pq/NotPqLibrary", "load0", "EntryPending", 1, original, "");
        try {
            PqLibrary.load(List.of(), library(), "SPQ");
        } finally {
            disarmFault();
        }
        published();
        armFault(TARGET, "notLoad0", "EntryPending", 1, original, "");
        try {
            PqLibrary.load(List.of(), library(), "SPQ");
        } finally {
            disarmFault();
        }
        for (int i = 0; i < 3; i++) {
            armFault(TARGET, "load0", "EntryPending", 1, original, "");
            Throwable error;
            try {
                error = capture(() -> PqLibrary.load(List.of(), library(), "SPQ"));
            } finally {
                disarmFault();
            }
            check(error == original, "rearmed selected method did not preserve identity");
            recover();
        }
        for (String accessor : List.of("features0", "libVersion0")) {
            armFault(TARGET, accessor, "EntryPending", 1, original, "");
            Throwable observed;
            try {
                PqLibrary.load(List.of(), library(), "SPQ");
                PqLibrary.load(List.of(), library(), "SPQ");
                var method = PqLibrary.class.getDeclaredMethod(accessor);
                method.setAccessible(true);
                observed = capture(() -> {
                    try {
                        method.invoke(null);
                    } catch (java.lang.reflect.InvocationTargetException e) {
                        throw e.getCause();
                    }
                });
            } finally {
                disarmFault();
            }
            check(observed == original, "published load duplicated checked " + accessor);
            recover();
        }
        String path = PqLibrary.path();
        int version = PqLibrary.libVersion();
        Throwable rejected = capture(() -> PqLibrary.load(List.of(), "/different/libspq.so", "SPQ"));
        check(rejected instanceof PqException, "different target accepted");
        check(path.equals(PqLibrary.path()) && version == PqLibrary.libVersion(),
            "later rejection changed publication");
        published();
    }

    private static void encodingAndReentry() throws Exception {
        establishShim();
        Object lock = field(PqLibrary.class, "LOCK");
        check(lock == "org.stuntgres.pq.PqLibrary/process-target-load", "noncanonical lock");
        RuntimeException original = new IllegalStateException("encoding-original");
        List<String> bad = new AbstractList<>() {
            @Override public int size() {
                check(!Thread.holdsLock(lock), "list access under Java monitor");
                throw original;
            }
            @Override public String get(int index) {
                throw new AssertionError("unexpected element access");
            }
        };
        check(capture(() -> PqLibrary.load(bad, library(), "SPQ")) == original,
            "encoding throwable identity changed");
        absent();
        check(field(PqLibrary.class, "flightOwner") == null, "encoding leaked flight");
        List<String> recursive = new AbstractList<>() {
            @Override public int size() {
                check(!Thread.holdsLock(lock), "reentry list access under monitor");
                Throwable refused = capture(() -> PqLibrary.load(List.of(), library(), "SPQ"));
                check(refused instanceof PqException, "same-thread reentry not refused");
                try {
                    check(field(PqLibrary.class, "flightOwner") == Thread.currentThread(),
                        "inner refusal cleared outer flight");
                } catch (Exception e) {
                    throw new AssertionError(e);
                }
                return 0;
            }
            @Override public String get(int index) {
                throw new AssertionError("unexpected element access");
            }
        };
        PqLibrary.load(recursive, library(), "SPQ");
        published();
    }

    private static void await(CountDownLatch latch) {
        try {
            check(latch.await(10, TimeUnit.SECONDS), "protocol latch timed out");
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new AssertionError(e);
        }
    }

    /** Observe the real monitor and owning method, not merely a thread state. */
    private static void awaitMonitor(Thread thread, Object lock, Thread.State state,
            Class<?> caller) {
        var threads = ManagementFactory.getThreadMXBean();
        long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(10);
        do {
            synchronized (lock) {
                var info = threads.getThreadInfo(thread.getId(), 32);
                var monitor = info == null ? null : info.getLockInfo();
                boolean inCaller = false;
                boolean inWait = false;
                String method = caller == NativeLoader.class ? "ensureLoaded" : "load";
                if (info != null) {
                    for (StackTraceElement frame : info.getStackTrace()) {
                        inCaller |= frame.getClassName().equals(caller.getName())
                            && frame.getMethodName().equals(method);
                        inWait |= frame.getClassName().equals("java.lang.Object")
                            && (frame.getMethodName().equals("wait")
                                || frame.getMethodName().equals("wait0"));
                    }
                }
                if (info != null && info.getThreadState() == state && monitor != null
                        && monitor.getIdentityHashCode() == System.identityHashCode(lock)
                        && monitor.getClassName().equals(lock.getClass().getName()) && inCaller
                        && (state != Thread.State.WAITING || inWait && !thread.isInterrupted())) return;
            }
            Thread.yield();
        } while (System.nanoTime() < deadline);
        throw new AssertionError("did not observe " + thread.getName() + " in " + caller.getName());
    }

    private static void flights(boolean waiterFails, boolean loaderWaiter) throws Exception {
        establishShim();
        Object targetLock = field(PqLibrary.class, "LOCK");
        Object loaderLock = field(NativeLoader.class, "LOCK");
        CountDownLatch encoding = new CountDownLatch(1);
        CountDownLatch release = new CountDownLatch(1);
        AtomicReference<Throwable> ownerError = new AtomicReference<>();
        AtomicReference<Throwable> waiterError = new AtomicReference<>();
        List<String> slow = new AbstractList<>() {
            @Override public int size() {
                check(!Thread.holdsLock(targetLock), "encoding under monitor");
                encoding.countDown();
                await(release);
                return 0;
            }
            @Override public String get(int index) {
                throw new AssertionError("unexpected slow element access");
            }
        };
        Thread owner = new Thread(() -> ownerError.set(capture(() -> {
            if (loaderWaiter) NativeLoader.ensureLoaded();
            else PqLibrary.load(slow, library(), "SPQ");
        })), "load-owner");
        Thread waiter = new Thread("load-waiter") {
            @Override public void interrupt() {
                if (Thread.currentThread() == this) {
                    check(!Thread.holdsLock(targetLock) && !Thread.holdsLock(loaderLock),
                        "interruption restored under monitor");
                }
                super.interrupt();
            }
            @Override public void run() {
                interrupt();
                Throwable error = capture(() -> {
                    if (loaderWaiter) NativeLoader.ensureLoaded();
                    else PqLibrary.load(List.of(), waiterFails ? "/different/libspq.so" : library(), "SPQ");
                });
                if (!isInterrupted()) error = new AssertionError("waiter interrupt status lost");
                waiterError.set(error);
            }
        };
        try {
            if (loaderWaiter) {
                // Hold only the target gate: the loader owner must release its own monitor.
                synchronized (targetLock) {
                    owner.start();
                    awaitMonitor(owner, targetLock, Thread.State.BLOCKED, PqLibrary.class);
                    synchronized (loaderLock) {
                        check(field(NativeLoader.class, "flightOwner") == owner, "loader owner not reserved");
                    }
                    waiter.start();
                    awaitMonitor(waiter, loaderLock, Thread.State.WAITING, NativeLoader.class);
                }
            } else {
                owner.start();
                await(encoding);
                synchronized (targetLock) {
                    check(field(PqLibrary.class, "flightOwner") == owner, "owner not reserved");
                }
                synchronized (loaderLock) {
                    check(field(NativeLoader.class, "flightOwner") == null, "unexpected loader owner");
                }
                waiter.start();
                awaitMonitor(waiter, targetLock, Thread.State.WAITING, PqLibrary.class);
            }
        } finally {
            release.countDown();
            owner.join(10000);
            waiter.join(10000);
        }
        check(!owner.isAlive() && !waiter.isAlive(), "flight did not complete");
        check(ownerError.get() == null, "owner failed: " + ownerError.get());
        if (waiterFails) check(waiterError.get() instanceof PqException, "waiter did not reject");
        else check(waiterError.get() == null, "waiter failed: " + waiterError.get());
        check(field(PqLibrary.class, "flightOwner") == null, "target flight remains");
        check(field(NativeLoader.class, "flightOwner") == null, "loader flight remains");
        published();
    }

    private static void shimRecovery() throws Exception {
        establishShim();
        System.setProperty(NativeLoader.TEST_SHIM_PROPERTY, "/nonexistent/shim.so");
        NativeLoader.ensureLoaded();
        published();
        check(Boolean.TRUE.equals(field(NativeLoader.class, "shimLoaded")), "shim success lost");
    }

    private static void protocol(String scenario) throws Exception {
        switch (scenario) {
            case "observers" -> observers();
            case "eligibility" -> eligibility();
            case "encoding-reentry" -> encodingAndReentry();
            case "flights-success" -> flights(false, false);
            case "flights-error" -> flights(true, false);
            case "loader-flight" -> flights(false, true);
            case "shim-recovery" -> shimRecovery();
            default -> {
                String[] fields = scenario.split("/", -1);
                check(fields.length == 5 && fields[0].equals("fault"), "unknown protocol");
                fault(fields[1], fields[2], fields[3].startsWith("pending"),
                    fields[3].equals("pending-call"), fields[4].equals("report"));
            }
        }
    }

}
