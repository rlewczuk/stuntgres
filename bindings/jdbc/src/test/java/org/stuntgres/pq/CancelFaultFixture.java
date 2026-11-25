package org.stuntgres.pq;

import static java.nio.charset.StandardCharsets.UTF_8;
import static java.nio.file.LinkOption.NOFOLLOW_LINKS;
import static org.stuntgres.pq.CancelFaultFixture.Action.*;

import java.io.IOException;
import java.nio.ByteBuffer;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.PosixFilePermissions;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.TimeUnit;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.TestDatabase;

/** Private, bounded proof of matched CANCEL ownership, using the actual shim and libpq. */
final class CancelFaultFixture {
    private static final String TARGET = "org/stuntgres/pq/PqCancel";
    private static final String MODE = "stuntgres.test.mode", BASE = "stuntgres.test.basedir",
        BUILD = "stuntgres.test.builddir";
    private static final String WORKSPACE = "stuntgres-cancel-fixture-", LEASE = "lease";
    private static final int HEADER = 3, WIDTH = 3, MAX_EVENTS = 7, MAX_CALLS = 4,
        MAX_LEASE_BYTES = 8192;
    private static final ThreadLocal<Scenario> ACTIVE = new ThreadLocal<>();

    // Scenario and action ordinals are the closed companion ABI. All agent faults are one-shot.
    enum Scenario {
        IDLE(3), POST_CONNECTION_CLOSE(3), CLOSED(3), DISPATCH_ERROR(4),
        DISPATCH_NULL(4, "cancel0", "NewByteArray", false),
        DISPATCH_REGION(4, "cancel0", "SetByteArrayRegion:after", true),
        CANCEL_ENTRY(4, "cancel0", "EntryPending", true), GET_REFUSE(1),
        GET_REFUSE_NULL(1, "getCancel0", "NewByteArray", false),
        GET_REFUSE_REGION(1, "getCancel0", "SetByteArrayRegion:after", true),
        GET_ENTRY(1, "getCancel0", "EntryPending", true);

        private final int invocations;
        private final String method, operation;
        private final boolean original;

        Scenario(int invocations) { this(invocations, null, null, false); }

        Scenario(int invocations, String method, String operation, boolean original) {
            this.invocations = invocations;
            this.method = method;
            this.operation = operation;
            this.original = original;
        }
    }

    enum Action { GET_REAL, GET_REFUSED, GET_RETURN, CANCEL_REAL, CANCEL_REFUSED, CANCEL_RETURN,
        FREE_DONE }

    record Event(Action action, int token, int detail) { }

    record Receipt(Scenario scenario, long generation, int invocations, List<Event> events) {
        Receipt {
            check(scenario != null && events != null, "null CANCEL receipt facts");
            events = List.copyOf(events);
        }
    }

    private static final Action[] ACTIONS = Action.values();
    private static final List<Event> ACQUIRE = List.of(new Event(GET_REAL, 1, 0),
        new Event(GET_RETURN, 1, 0));
    private static final List<Event> SUCCESS_AND_FREE = List.of(new Event(CANCEL_REAL, 1, 1),
        new Event(CANCEL_RETURN, 1, 0), new Event(FREE_DONE, 1, 0));

    private CancelFaultFixture() { }

    /** Binds one open harness connection and arms only the given scenario's fault, if any. */
    static void begin(Scenario scenario, long connection, Throwable original) {
        check(scenario != null && connection != 0 && ACTIVE.get() == null,
            "invalid or nested CANCEL interval");
        check(scenario.original == (original != null), "wrong CANCEL pending control");
        ACTIVE.set(scenario);
        boolean begun = false;
        try {
            begin0(scenario.ordinal(), connection);
            begun = true;
            if (scenario.operation != null) {
                LoaderProbe.armFault(TARGET, scenario.method, scenario.operation, 1, original, "");
            }
        } catch (RuntimeException | Error failure) {
            ACTIVE.remove();
            if (begun) abandon(failure);
            throw failure;
        }
    }

    /** Disarms before extracting the detached receipt, so receipt creation is never faulted. */
    static Receipt end() {
        Scenario scenario = ACTIVE.get();
        check(scenario != null, "no CANCEL interval on this thread");
        ACTIVE.remove();
        if (scenario.operation != null) {
            try {
                LoaderProbe.disarmFault();
            } catch (RuntimeException | Error failure) {
                abandon(failure);
                throw failure;
            }
        }
        return decode(scenario, end0(false));
    }

    private static void abandon(Throwable failure) {
        try {
            end0(true);
        } catch (RuntimeException | Error cleanup) {
            if (cleanup != failure) failure.addSuppressed(cleanup);
        }
    }

    private static Receipt decode(Scenario scenario, long[] wire) {
        check(wire != null && wire.length > HEADER && wire.length <= HEADER + WIDTH * MAX_EVENTS
            && (wire.length - HEADER) % WIDTH == 0, "bad CANCEL receipt framing");
        check(wire[0] > 0 && wire[1] == scenario.ordinal() && wire[2] >= 1
            && wire[2] <= MAX_CALLS, "bad CANCEL receipt header");
        var events = new ArrayList<Event>((wire.length - HEADER) / WIDTH);
        for (int i = HEADER; i < wire.length; i += WIDTH) {
            long code = wire[i], token = wire[i + 1], detail = wire[i + 2];
            check(code >= 0 && code < ACTIONS.length, "unknown CANCEL receipt action");
            Action action = ACTIONS[(int) code];
            check(switch (action) {
                case GET_REAL -> (token == 0 || token == 1) && detail == 0;
                case GET_REFUSED -> token == 0 && detail == 0;
                case GET_RETURN -> (token == 0 || token == 1) && (detail == 0 || detail == 1);
                case CANCEL_REAL -> token == 1 && (detail == 0 || detail == 1);
                case CANCEL_RETURN -> token == 1 && detail >= 0 && detail <= 3;
                case CANCEL_REFUSED, FREE_DONE -> token == 1 && detail == 0;
            }, "unknown CANCEL receipt fact");
            events.add(new Event(action, (int) token, (int) detail));
        }
        return new Receipt(scenario, wire[0], (int) wire[2], events);
    }

    /** Checks exact ownership, including excluded JNI calls, not just a balanced event count. */
    static void validate(Receipt receipt, Scenario scenario, long previousGeneration) {
        check(receipt != null && scenario != null && receipt.scenario() == scenario,
            "wrong CANCEL receipt scenario");
        check(previousGeneration >= 0 && previousGeneration < Long.MAX_VALUE
            && receipt.generation() == previousGeneration + 1, "wrong CANCEL generation");
        check(receipt.invocations() == scenario.invocations, "wrong CANCEL invocation count");
        if (receipt.events().size() > MAX_EVENTS || !expected(scenario).equals(receipt.events())) {
            throw new AssertionError("wrong CANCEL ownership sequence: " + receipt.events());
        }
    }

    private static List<Event> expected(Scenario scenario) {
        var events = new ArrayList<Event>(MAX_EVENTS);
        switch (scenario) {
            case GET_REFUSE, GET_REFUSE_NULL, GET_REFUSE_REGION -> {
                events.add(new Event(GET_REFUSED, 0, 0));
                events.add(new Event(GET_RETURN, 0, scenario == Scenario.GET_REFUSE_NULL ? 0 : 1));
                return events;
            }
            case GET_ENTRY -> { return List.of(new Event(GET_RETURN, 0, 1)); }
            case IDLE, POST_CONNECTION_CLOSE, CLOSED, DISPATCH_ERROR, DISPATCH_NULL,
                    DISPATCH_REGION, CANCEL_ENTRY -> events.addAll(ACQUIRE);
        }
        switch (scenario) {
            case DISPATCH_ERROR, DISPATCH_NULL, DISPATCH_REGION -> {
                events.add(new Event(CANCEL_REFUSED, 1, 0));
                int detail = switch (scenario) {
                    case DISPATCH_ERROR -> 1; // clean bytes from the real error buffer
                    case DISPATCH_NULL -> 2;  // clean class sentinel
                    case DISPATCH_REGION -> 3; // class sentinel with the original pending
                    default -> throw new AssertionError(scenario);
                };
                events.add(new Event(CANCEL_RETURN, 1, detail));
            }
            case CANCEL_ENTRY -> events.add(new Event(CANCEL_RETURN, 1, 3));
            default -> { }
        }
        events.addAll(SUCCESS_AND_FREE);
        return events;
    }

    private static void check(boolean condition, String message) {
        if (!condition) throw new AssertionError(message);
    }

    private static native void begin0(int scenario, long connection);
    private static native long[] end0(boolean abandon);

    static LoaderProbe.FailureOutcome run(Class<?> probeMain, TestDatabase db) throws IOException {
        Mode mode = harnessMode();
        if (db == null || db.mode() != mode || probeMain == null
                || probeMain.getPackage() != CancelFaultFixture.class.getPackage()) {
            throw new IOException("CANCEL proof requires its package-owned Oracle or Server lease");
        }
        Path base = harnessPath(BASE), build = harnessPath(BUILD);
        Path provider = pinnedProvider(base, build);
        Path temp = Path.of(System.getProperty("java.io.tmpdir")).toRealPath();
        Path dir = Files.createTempDirectory(temp, WORKSPACE, PosixFilePermissions.asFileAttribute(
            PosixFilePermissions.fromString("rwx------")));
        Throwable failure = null;
        boolean retain = false;
        try {
            Path shim = dir.resolve(NativeLoader.SHIM_NAME);
            buildShim(base, build, shim);
            Path lease = Files.createFile(dir.resolve(LEASE), PosixFilePermissions.asFileAttribute(
                PosixFilePermissions.fromString("rw-------")));
            String conninfo = db.conninfo();
            Files.writeString(lease, conninfo, UTF_8);
            var properties = Map.of(NativeLoader.TEST_SHIM_PROPERTY, shim.toString(),
                NativeLoader.TEST_LIBRARY_PROPERTY, providerChain(provider.getParent()),
                NativeLoader.TEST_PREFIX_PROPERTY, "PQ", MODE, System.getProperty(MODE),
                BASE, base.toString(), BUILD, build.toString());
            LoaderProbe.FailureOutcome outcome;
            try {
                outcome = LoaderProbe.runWithFaultAgent(probeMain, properties, lease.toString());
            } catch (RuntimeException | Error error) {
                // Checked execution failures pass through LoaderProbe's reaping finally;
                // unchecked launcher failures might themselves be failures of that cleanup.
                retain = true;
                error.addSuppressed(new IOException("retained CANCEL child workspace: " + dir));
                throw error;
            }
            if (outcome.exitCode() == 0 && !Files.notExists(lease, NOFOLLOW_LINKS)) {
                throw new IOException("CANCEL child did not consume its lease");
            }
            return new LoaderProbe.FailureOutcome(outcome.exitCode(),
                redact(outcome.output().replace(conninfo, "<redacted>"), db));
        } catch (IOException | RuntimeException | Error error) {
            failure = error;
            throw error;
        } finally {
            if (!retain && !(failure instanceof CompilerFailure)) {
                try {
                    LoaderProbe.deleteTree(dir);
                } catch (IOException | RuntimeException | Error cleanup) {
                    if (failure == null) throw cleanup;
                    if (cleanup != failure) failure.addSuppressed(cleanup);
                }
            }
        }
    }

    /** Opens and unlinks the exact private lease before reading any credentials. */
    static String readLease(Path lease) throws IOException {
        Path dir = lease.getParent();
        if (!lease.isAbsolute() || dir == null || !lease.equals(lease.normalize())
                || !LEASE.equals(lease.getFileName().toString()) || dir.getFileName() == null
                || !dir.getFileName().toString().startsWith(WORKSPACE)
                || !dir.equals(dir.toRealPath())
                || !Files.getPosixFilePermissions(dir, NOFOLLOW_LINKS)
                    .equals(PosixFilePermissions.fromString("rwx------"))
                || !Files.isRegularFile(lease, NOFOLLOW_LINKS)
                || !Files.getPosixFilePermissions(lease, NOFOLLOW_LINKS)
                    .equals(PosixFilePermissions.fromString("rw-------"))) {
            throw new IOException("not a private CANCEL lease");
        }
        try (var input = Files.newInputStream(lease, NOFOLLOW_LINKS)) {
            Files.delete(lease);
            byte[] data = input.readNBytes(MAX_LEASE_BYTES + 1);
            if (data.length == 0 || data.length > MAX_LEASE_BYTES) {
                throw new IOException("invalid CANCEL lease length");
            }
            return UTF_8.newDecoder().decode(ByteBuffer.wrap(data)).toString();
        }
    }

    /** Called in the child after the normal NativeLoader; never loads a substitute provider. */
    static void requireProvider() throws IOException {
        harnessMode();
        Path provider = pinnedProvider(harnessPath(BASE), harnessPath(BUILD));
        if (!provider.toString().equals(PqLibrary.path()) || !"PQ".equals(PqLibrary.prefix())
                || PqLibrary.libVersion() != 180006) {
            throw new IOException("CANCEL child did not load its pinned PQ 18.6 provider");
        }
    }

    private static Mode harnessMode() throws IOException {
        String mode = System.getProperty(MODE);
        if ("oracle".equals(mode)) return Mode.ORACLE;
        if ("server".equals(mode)) return Mode.SERVER;
        throw new IOException("CANCEL proof admits only Oracle or Server mode");
    }

    private static Path harnessPath(String property) throws IOException {
        String value = System.getProperty(property);
        if (value == null || !Path.of(value).isAbsolute()) {
            throw new IOException("missing absolute CANCEL harness path: " + property);
        }
        return Path.of(value).toRealPath();
    }

    private static List<Path> providerFiles(Path dir) {
        return List.of(dir.resolve("liblber-2.5.so.0"), dir.resolve("libldap-2.5.so.0"),
            dir.resolve("libpq.so.5.18"));
    }

    private static String providerChain(Path dir) {
        return String.join(":", providerFiles(dir).stream().map(Path::toString).toList());
    }

    private static Path pinnedProvider(Path base, Path build) throws IOException {
        Path dir = build.resolve("libpq18");
        if (!base.resolve("target").equals(build)
                || !"PQ".equals(System.getProperty(NativeLoader.TEST_PREFIX_PROPERTY))
                || !providerChain(dir).equals(System.getProperty(NativeLoader.TEST_LIBRARY_PROPERTY))
                || !Files.readString(base.resolve("tools/oracle-image.txt")).strip()
                    .equals(Files.readString(dir.resolve("image.txt")))) {
            throw new IOException("CANCEL proof requires the harness-pinned libpq 18.6 chain");
        }
        List<Path> libraries = providerFiles(dir);
        for (Path file : libraries) {
            if (!Files.isRegularFile(file, NOFOLLOW_LINKS) || !file.equals(file.toRealPath())) {
                throw new IOException("CANCEL proof requires canonical libpq 18.6 files");
            }
        }
        return libraries.get(libraries.size() - 1);
    }

    private static String redact(String output, TestDatabase db) {
        for (String secret : List.of(db.password(), db.user())) {
            if (!secret.isEmpty()) {
                output = output.replace(secret.replace("\\", "\\\\").replace("'", "\\'"),
                    "<redacted>").replace(secret, "<redacted>");
            }
        }
        return output;
    }

    private static void buildShim(Path base, Path build, Path shim) throws IOException {
        Path dir = shim.getParent(), home = Path.of(System.getProperty("java.home"));
        Path source = base.resolve("src/main/c"), owner = source.resolve("sjni_cancel.c");
        Path ownerJava = base.resolve("src/main/java/org/stuntgres/pq/PqCancel.java");
        Path fixtureJava = base.resolve("src/test/java/org/stuntgres/pq/CancelFaultFixture.java");
        if (!Files.isRegularFile(owner) || !Files.isRegularFile(ownerJava)
                || !Files.isRegularFile(fixtureJava)) {
            throw new IOException("missing actual CANCEL owner or fixture source");
        }
        Path companion = dir.resolve("cancel-fault-fixture.c");
        try (var input = CancelFaultFixture.class.getResourceAsStream(
                companion.getFileName().toString())) {
            if (input == null) throw new IOException("missing CANCEL companion resource");
            Files.copy(input, companion);
        }
        String classpath = System.getProperty("surefire.test.class.path",
            System.getProperty("java.class.path"));
        compile("JNI headers", List.of(home.resolve("bin/javac").toString(), "--release", "17",
            "-Xlint:all", "-Werror", "-proc:none", "-cp", classpath, "-h", dir.toString(),
            "-d", dir.toString(), ownerJava.toString(), fixtureJava.toString()), dir);
        String cc = System.getenv("CC");
        List<String> flags = List.of(cc == null || cc.isEmpty() ? "cc" : cc, "-std=c11",
            "-D_GNU_SOURCE", "-O2", "-g", "-Wall", "-Wextra", "-Werror", "-fPIC",
            "-fvisibility=hidden", "-I" + home.resolve("include"),
            "-I" + home.resolve("include/linux"), "-I" + dir, "-I" + build.resolve("jni"),
            "-I" + source);
        Path object = dir.resolve("cancel.o");
        var compileOwner = new ArrayList<>(flags);
        compileOwner.addAll(List.of("-DCANCEL_FIXTURE_OWNER", "-include", companion.toString(),
            "-c", owner.toString(), "-o", object.toString()));
        compile("CANCEL owner", compileOwner, dir);

        // These definitions still have JNIEXPORT from the actual CANCEL source.
        Path exports = dir.resolve("fixture.map");
        Files.writeString(exports, "{ local: cancel_fixture_get_body; cancel_fixture_cancel_body; "
            + "cancel_fixture_free_body; };\n", UTF_8);
        var link = new ArrayList<>(flags);
        link.addAll(List.of("-shared", "-Wl,--no-undefined", "-Wl,-soname," + NativeLoader.SHIM_NAME,
            "-Wl,--version-script," + exports, object.toString(), companion.toString()));
        for (String dependency : List.of("sjni_load.c", "sjni_load_broker.c", "sjni_conn.c",
                "sjni_notice.c", "sjni_util.c", "sjni_session.c", "sjni_exec.c", "sjni_result.c")) {
            link.add(source.resolve(dependency).toString());
        }
        link.addAll(List.of("-o", shim.toString(), "-ldl", "-lpthread"));
        compile("private link", link, dir);
    }

    private static void compile(String stage, List<String> command, Path dir) throws IOException {
        Process process;
        try {
            process = new ProcessBuilder(command).redirectErrorStream(true)
                .redirectOutput(dir.resolve("compiler.out").toFile()).start();
        } catch (RuntimeException | Error error) {
            throw new CompilerFailure(stage, "could not observe compiler startup", dir, error);
        }
        boolean reaped = false;
        Throwable cause = null;
        String diagnosis;
        try {
            reaped = process.waitFor(120, TimeUnit.SECONDS);
            if (reaped) {
                int status = process.exitValue();
                if (status == 0) return;
                diagnosis = "exited " + status + " (see compiler.out)";
            } else {
                diagnosis = "timed out after 120 s";
            }
        } catch (InterruptedException error) {
            diagnosis = "interrupted";
            cause = error;
        } catch (RuntimeException | Error error) {
            diagnosis = "could not observe normal compiler exit";
            cause = error;
        }
        // An abnormal launch may have unsampled descendants, even when its direct exit is known.
        var failure = new CompilerFailure(stage, diagnosis, dir, cause);
        boolean interrupted = cause instanceof InterruptedException;
        try {
            interrupted |= retireCompiler(process, reaped, failure);
        } catch (RuntimeException | Error cleanup) {
            failure.addSuppressed(cleanup);
        } finally {
            if (interrupted) Thread.currentThread().interrupt();
        }
        throw failure;
    }

    /** Signals only the direct compiler and sampled descendants and observes their exits for 5 s. */
    private static boolean retireCompiler(Process process, boolean reaped, CompilerFailure failure) {
        long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(5);
        ProcessHandle direct = process.toHandle();
        var sample = new ArrayList<ProcessHandle>();
        boolean complete = false, interrupted = false;
        try (var descendants = direct.descendants()) {
            descendants.forEach(sample::add);
            complete = true;
        } catch (RuntimeException error) {
            failure.addSuppressed(new IOException("could not snapshot compiler descendants", error));
        }
        for (ProcessHandle handle : sample) signal(handle, failure);
        if (!reaped) signal(direct, failure);
        long stillAlive;
        for (;;) {
            reaped = reaped || !alive(direct);
            stillAlive = sample.stream().filter(CancelFaultFixture::alive).count();
            long remaining = deadline - System.nanoTime();
            if ((reaped && stillAlive == 0) || remaining <= 0) break;
            try {
                TimeUnit.NANOSECONDS.sleep(Math.min(remaining, TimeUnit.MILLISECONDS.toNanos(10)));
            } catch (InterruptedException error) {
                if (!interrupted) failure.addSuppressed(error);
                interrupted = true;
            }
        }
        failure.addSuppressed(new IOException("compiler direct exit: "
            + (reaped ? "confirmed" : "unconfirmed") + "; sampled exits: "
            + (sample.size() - stillAlive) + "/" + sample.size() + " confirmed"
            + (complete ? "" : " (incomplete snapshot)")
            + "; sample cannot establish full compiler retirement"));
        return interrupted;
    }

    private static void signal(ProcessHandle handle, CompilerFailure failure) {
        try {
            if (!handle.destroyForcibly() && alive(handle)) {
                failure.addSuppressed(new IOException("compiler process termination was refused"));
            }
        } catch (RuntimeException error) {
            failure.addSuppressed(new IOException("could not signal compiler process", error));
        }
    }

    private static boolean alive(ProcessHandle handle) {
        try { return handle.isAlive(); } catch (RuntimeException unobservable) { return true; }
    }

    private static final class CompilerFailure extends IOException {
        private static final long serialVersionUID = 1L;

        CompilerFailure(String stage, String diagnosis, Path dir, Throwable cause) {
            super("CANCEL fixture " + stage + ": " + diagnosis
                + "\nretained CANCEL compiler workspace: " + dir, cause);
        }
    }
}
