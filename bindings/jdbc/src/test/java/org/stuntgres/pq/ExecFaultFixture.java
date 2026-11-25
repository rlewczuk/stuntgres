package org.stuntgres.pq;

import static java.nio.charset.StandardCharsets.UTF_8;
import static org.stuntgres.pq.ExecFaultFixture.Action.*;
import static org.stuntgres.pq.ExecFaultFixture.Resource.*;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.PosixFilePermissions;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.TimeUnit;

/** Private child proof of SQL, result and temporary ownership at the actual EXEC boundary. */
final class ExecFaultFixture {
    private static final String TARGET = "org/stuntgres/pq/ConnExec";
    private static final String SEND = "sendQuery0", GET = "getResult0";
    private static final String MODE_PROPERTY = "stuntgres.test.mode";
    private static final int HEADER = 3, WIDTH = 4, MAX_EVENTS = 64, MAX_CALLS = 5;
    private static final int NAMES_SIZE = 1, META_SIZE = 28, STAGE_SIZE = 65536,
        INDEX_SIZE = 4, PACKED_SIZE = 1;
    private static final ThreadLocal<Scenario> ACTIVE = new ThreadLocal<>();

    /**
     * Closed scenarios (ordinal = wire code), each with its exact checked calls (see
     * docs/design/JDBC-NATIVE.md, EXEC ownership proof), actual invocation count and the
     * one armed agent fault, if any; {@code original} scenarios inject a prebuilt throwable.
     */
    enum Scenario {
        SEND_ACCEPT(1), SEND_REFUSE(1), SEND_ENTRY(1, SEND, "EntryPending", 1, true),
        SEND_REGION(1, SEND, "GetByteArrayRegion:after", 1, true), SEND_OOM(1),
        SEND_REPORT_NULL(1, SEND, "FindClass", 1, false), TWO_ROWS(5), EMPTY(3),
        RESULT_PENDING(2, GET, "EntryPending", 2, true),
        RESULT_TWO_NULL(3, GET, "NewObject", 2, false),
        RESULT_REGION(2, GET, "SetIntArrayRegion:after", 2, true), END(1);

        private final int invocations, occurrence;
        private final String method, operation;
        private final boolean original;

        Scenario(int invocations) { this(invocations, null, null, 0, false); }

        Scenario(int invocations, String method, String operation, int occurrence,
                boolean original) {
            this.invocations = invocations;
            this.method = method;
            this.operation = operation;
            this.occurrence = occurrence;
            this.original = original;
        }
    }

    // Ordinal codes are shared with exec-fault-fixture.c.
    enum Action {
        SEND_ENTER, GET_ENTER, ACQUIRE, COPIED_PENDING, ALLOC_FAIL, REPORT, SEND_PROVIDER,
        GET_NULL, GET_RESULT, GUARD, ASSEMBLE, REGION_PENDING, CONSTRUCT, HELPER_FREE,
        OWNER_FREE, CLEAR, PENDING, SEND_RETURN, GET_RETURN
    }

    enum Resource { NONE, SQL, RESULT, NAMES, META, STAGE, INDEX, PACKED }

    record Event(Action action, Resource resource, int token, int detail) { }

    record Receipt(Scenario scenario, long generation, int invocations, List<Event> events) {
        Receipt {
            check(scenario != null && events != null, "null EXEC receipt facts");
            events = List.copyOf(events);
        }
    }

    private static final Action[] ACTIONS = Action.values();
    private static final Resource[] RESOURCES = Resource.values();

    private ExecFaultFixture() { }

    /** Admits the scenario's checked ConnExec calls on {@code handle}, then arms its fault. */
    static void begin(Scenario scenario, long handle, Throwable original) {
        check(scenario != null && handle != 0 && ACTIVE.get() == null,
            "invalid or nested EXEC interval");
        check(scenario.original == (original != null), "wrong EXEC pending control");
        ACTIVE.set(scenario);
        boolean begun = false;
        try {
            begin0(scenario.ordinal(), handle);
            begun = true;
            if (scenario.operation != null) {
                LoaderProbe.armFault(TARGET, scenario.method, scenario.operation,
                    scenario.occurrence, original, "");
            }
        } catch (RuntimeException | Error failure) {
            ACTIVE.remove();
            if (begun) retire(failure);
            throw failure;
        }
    }

    /** Disarms, retires the native interval and returns its detached symbolic receipt. */
    static Receipt end() {
        Scenario scenario = ACTIVE.get();
        check(scenario != null, "no EXEC interval on this thread");
        ACTIVE.remove();
        if (scenario.operation != null) {
            try {
                LoaderProbe.disarmFault();
            } catch (RuntimeException | Error failure) {
                retire(failure);
                throw failure;
            }
        }
        return decode(scenario, end0(false));
    }

    /** Abandons the native interval: it yields no receipt; cleanup errors are suppressed. */
    private static void retire(Throwable failure) {
        try {
            end0(true);
        } catch (RuntimeException | Error cleanup) {
            if (cleanup != failure) failure.addSuppressed(cleanup);
        }
    }

    private static Receipt decode(Scenario scenario, long[] wire) {
        check(wire != null && wire.length > HEADER && wire.length <= HEADER + WIDTH * MAX_EVENTS
            && (wire.length - HEADER) % WIDTH == 0, "bad EXEC receipt framing");
        check(wire[0] > 0 && wire[1] == scenario.ordinal() && wire[2] >= 1
            && wire[2] <= MAX_CALLS, "bad EXEC receipt header");
        var events = new ArrayList<Event>((wire.length - HEADER) / WIDTH);
        for (int i = HEADER; i < wire.length; i += WIDTH) {
            long action = wire[i], resource = wire[i + 1];
            long token = wire[i + 2], detail = wire[i + 3];
            check(action >= 0 && action < ACTIONS.length && resource >= 0
                && resource < RESOURCES.length && token >= 0 && token <= MAX_EVENTS
                && (resource != NONE.ordinal() || token == 0)
                && (token != 0 || resource == NONE.ordinal() || action == ALLOC_FAIL.ordinal())
                && detail >= -1 && detail <= STAGE_SIZE, "unknown EXEC receipt fact");
            events.add(new Event(ACTIONS[(int) action], RESOURCES[(int) resource], (int) token,
                (int) detail));
        }
        return new Receipt(scenario, wire[0], (int) wire[2], events);
    }

    /** Checks scenario, exact next generation, actual invocation count and exact ledger. */
    static void validate(Receipt receipt, Scenario scenario, long previousGeneration) {
        check(receipt != null && scenario != null, "missing EXEC receipt or scenario");
        check(receipt.scenario() == scenario, "wrong EXEC scenario");
        check(previousGeneration >= 0 && previousGeneration < Long.MAX_VALUE
            && receipt.generation() == previousGeneration + 1, "wrong EXEC generation");
        check(receipt.invocations() == scenario.invocations, "wrong EXEC invocation count");
        check(receipt.events().size() <= MAX_EVENTS && expected(scenario).equals(receipt.events()),
            "wrong EXEC ownership sequence");
    }

    /** Independently composes the ordered facts each scenario must produce. */
    private static List<Event> expected(Scenario scenario) {
        var ledger = new Ledger();
        switch (scenario) {
            case SEND_ACCEPT -> ledger.send(9, 1);
            case SEND_REFUSE -> ledger.send(9, 0);
            case SEND_ENTRY -> ledger.bare(SEND_ENTER, 0).pending(SEND_RETURN, -1);
            case SEND_REGION -> ledger.bare(SEND_ENTER, 0).take(ACQUIRE, SQL, 9)
                .put(COPIED_PENDING, SQL, 0).put(HELPER_FREE, SQL, 1).pending(SEND_RETURN, -1);
            case SEND_OOM -> ledger.denied().bare(REPORT, 1).pending(SEND_RETURN, -1);
            case SEND_REPORT_NULL -> ledger.denied().bare(REPORT, 0).bare(SEND_RETURN, -1);
            case TWO_ROWS -> ledger.send(31, 1).result(true).result(true).end().end();
            case EMPTY -> ledger.send(1, 1).result(true).end();
            case RESULT_PENDING -> ledger.send(15, 1).bare(GET_ENTER, 0)
                .take(GET_RESULT, RESULT, 0).put(GUARD, RESULT, 1).put(CLEAR, RESULT, 1)
                .pending(GET_RETURN, 2);
            case RESULT_TWO_NULL -> ledger.send(31, 1).result(true).result(false);
            case RESULT_REGION -> ledger.send(15, 1).admit().fields()
                .take(ACQUIRE, STAGE, STAGE_SIZE).take(ACQUIRE, INDEX, INDEX_SIZE)
                .put(REGION_PENDING, INDEX, 0).put(OWNER_FREE, STAGE, 1)
                .put(OWNER_FREE, INDEX, 1).put(CLEAR, RESULT, 1).pending(GET_RETURN, 2);
            case END -> ledger.end();
        }
        return List.copyOf(ledger.events);
    }

    /** Symbolic tokens: each acquisition takes the next interval-wide number from 1. */
    private static final class Ledger {
        private final List<Event> events = new ArrayList<>();
        private final int[] tokens = new int[RESOURCES.length];
        private int next;

        Ledger bare(Action action, int detail) {
            events.add(new Event(action, NONE, 0, detail));
            return this;
        }

        Ledger put(Action action, Resource resource, int detail) {
            events.add(new Event(action, resource, tokens[resource.ordinal()], detail));
            return this;
        }

        Ledger take(Action action, Resource resource, int detail) {
            tokens[resource.ordinal()] = ++next;
            return put(action, resource, detail);
        }

        Ledger pending(Action returned, int detail) {
            return bare(PENDING, 0).bare(returned, detail);
        }

        /** The selected nine-byte SQL allocation failed: token 0, nothing acquired. */
        Ledger denied() {
            bare(SEND_ENTER, 0);
            events.add(new Event(ALLOC_FAIL, SQL, 0, 9));
            return this;
        }

        /** One accepted or refused send of {@code size} SQL bytes (NUL included). */
        Ledger send(int size, int provider) {
            return bare(SEND_ENTER, 0).take(ACQUIRE, SQL, size).put(SEND_PROVIDER, SQL, provider)
                .put(OWNER_FREE, SQL, 0).bare(SEND_RETURN, provider);
        }

        /** The actual provider end: no converter, resource or clear. */
        Ledger end() {
            return bare(GET_ENTER, 0).bare(GET_NULL, 0).bare(GET_RETURN, 0);
        }

        Ledger admit() {
            return bare(GET_ENTER, 0).take(GET_RESULT, RESULT, 0).put(GUARD, RESULT, 0)
                .put(ASSEMBLE, RESULT, 0);
        }

        Ledger fields() {
            return take(ACQUIRE, NAMES, NAMES_SIZE).take(ACQUIRE, META, META_SIZE)
                .put(OWNER_FREE, NAMES, 0).put(OWNER_FREE, META, 0);
        }

        /** One clean assembly whose constructor returned an object or NULL. */
        Ledger result(boolean constructed) {
            return admit().fields().take(ACQUIRE, STAGE, STAGE_SIZE)
                .take(ACQUIRE, INDEX, INDEX_SIZE).put(OWNER_FREE, STAGE, 0)
                .put(OWNER_FREE, INDEX, 0).take(ACQUIRE, PACKED, PACKED_SIZE)
                .put(OWNER_FREE, PACKED, 0).put(CONSTRUCT, RESULT, constructed ? 1 : 0)
                .put(CLEAR, RESULT, 0).bare(GET_RETURN, constructed ? 1 : 2);
        }
    }

    private static void check(boolean condition, String message) {
        if (!condition) throw new AssertionError(message);
    }

    private static native void begin0(int scenario, long handle);
    private static native long[] end0(boolean abandon);

    static LoaderProbe.FailureOutcome run(Class<?> probeMain, String conninfo) throws IOException {
        String mode = System.getProperty(MODE_PROPERTY);
        String baseDir = System.getProperty("stuntgres.test.basedir");
        String buildDir = System.getProperty("stuntgres.test.builddir");
        if (!("oracle".equals(mode) || "server".equals(mode)) || baseDir == null
                || buildDir == null || conninfo == null) {
            throw new IOException("EXEC proof admits only an Oracle or Server binding test run");
        }
        Path base = Path.of(baseDir).toAbsolutePath();
        Path build = Path.of(buildDir).toAbsolutePath();
        String provider = System.getProperty(NativeLoader.TEST_LIBRARY_PROPERTY);
        String prefix = System.getProperty(NativeLoader.TEST_PREFIX_PROPERTY);
        requirePinnedProvider(base, build, provider, prefix);
        Path dir = Files.createTempDirectory("stuntgres-exec-fixture-",
            PosixFilePermissions.asFileAttribute(PosixFilePermissions.fromString("rwx------")))
            .toAbsolutePath();
        Throwable failure = null;
        boolean retain = false;
        try {
            Path shim = dir.resolve(NativeLoader.SHIM_NAME);
            buildShim(base, build, shim);
            Path lease = Files.createFile(dir.resolve("lease"),
                PosixFilePermissions.asFileAttribute(PosixFilePermissions.fromString("rw-------")));
            Files.writeString(lease, conninfo, UTF_8);
            var properties = Map.of(NativeLoader.TEST_SHIM_PROPERTY, shim.toString(),
                NativeLoader.TEST_LIBRARY_PROPERTY, provider,
                NativeLoader.TEST_PREFIX_PROPERTY, prefix, MODE_PROPERTY, mode);
            try {
                return LoaderProbe.runWithFaultAgent(probeMain, properties, lease.toString());
            } catch (RuntimeException | Error error) {
                // An unchecked launcher failure does not establish direct child retirement.
                retain = true;
                error.addSuppressed(new IOException("retained EXEC child workspace: " + dir));
                throw error;
            }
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

    /** Reads and unlinks the one-shot private lease before the child loads any shim. */
    static String readLease(Path lease) throws IOException {
        try (var input = Files.newInputStream(lease)) {
            Files.delete(lease);
            return new String(input.readAllBytes(), UTF_8);
        }
    }

    private static void requirePinnedProvider(Path base, Path build, String provider, String prefix)
            throws IOException {
        Path dir = build.resolve("libpq18");
        List<Path> libraries = List.of(dir.resolve("liblber-2.5.so.0"),
            dir.resolve("libldap-2.5.so.0"), dir.resolve("libpq.so.5.18"));
        String chain = String.join(":", libraries.stream().map(Path::toString).toList());
        if (!"PQ".equals(prefix) || !chain.equals(provider)
                || !libraries.stream().allMatch(Files::isRegularFile)
                || !Files.readString(base.resolve("tools/oracle-image.txt")).strip()
                    .equals(Files.readString(dir.resolve("image.txt")))) {
            throw new IOException("EXEC proof requires the admitted libpq 18.6 provider");
        }
    }

    private static void buildShim(Path base, Path build, Path shim) throws IOException {
        Path dir = shim.getParent();
        Path home = Path.of(System.getProperty("java.home"));
        Path source = base.resolve("src/main/c");
        Path headers = build.resolve("jni");
        Path owner = source.resolve("sjni_exec.c");
        Path converter = source.resolve("sjni_result.c");
        Path util = source.resolve("sjni_util.c");
        if (!Files.isRegularFile(owner) || !Files.isRegularFile(converter)
                || !Files.isRegularFile(util)
                || !Files.isRegularFile(headers.resolve("org_stuntgres_pq_ConnExec.h"))
                || !Files.isRegularFile(headers.resolve("org_stuntgres_pq_ResultCopy.h"))) {
            throw new IOException("missing actual EXEC source or generated JNI header");
        }
        Path companion = dir.resolve("exec-fault-fixture.c");
        try (var resource = ExecFaultFixture.class.getResourceAsStream(
                companion.getFileName().toString())) {
            if (resource == null) throw new IOException("missing EXEC companion resource");
            Files.copy(resource, companion);
        }
        String classpath = System.getProperty("surefire.test.class.path",
            System.getProperty("java.class.path"));
        Path java = base.resolve("src/test/java/org/stuntgres/pq/ExecFaultFixture.java");
        compile("JNI headers", List.of(home.resolve("bin/javac").toString(), "--release", "17",
            "-Xlint:all", "-Werror", "-proc:none", "-cp", classpath, "-h", dir.toString(),
            "-d", dir.toString(), java.toString()), dir);
        String cc = System.getenv("CC");
        List<String> flags = List.of(cc == null || cc.isEmpty() ? "cc" : cc, "-std=c11",
            "-D_GNU_SOURCE", "-O2", "-g", "-Wall", "-Wextra", "-Werror", "-fPIC",
            "-fvisibility=hidden", "-I" + home.resolve("include"),
            "-I" + home.resolve("include/linux"), "-I" + headers, "-I" + source, "-I" + dir);
        Path execObject = dir.resolve("exec.o"), resultObject = dir.resolve("result.o");
        Path utilObject = dir.resolve("util.o");
        compileObject(flags, "EXEC", companion, owner, execObject, dir);
        compileObject(flags, "RESULT", companion, converter, resultObject, dir);
        compileObject(flags, "UTIL", companion, util, utilObject, dir);
        Path exports = dir.resolve("fixture.map");
        // The renamed bodies retain their source's JNIEXPORT; keep them off the dynamic table.
        Files.writeString(exports,
            "{ local: exec_fixture_send_body; exec_fixture_get_body; };\n", UTF_8);
        var link = new ArrayList<>(flags);
        link.addAll(List.of("-shared", "-Wl,--no-undefined",
            "-Wl,-soname," + NativeLoader.SHIM_NAME, "-Wl,--version-script," + exports,
            execObject.toString(), resultObject.toString(), utilObject.toString(),
            companion.toString(), source.resolve("sjni_load.c").toString(),
            source.resolve("sjni_load_broker.c").toString(),
            source.resolve("sjni_conn.c").toString(), source.resolve("sjni_notice.c").toString(),
            source.resolve("sjni_session.c").toString(),
            "-o", shim.toString(), "-ldl", "-lpthread"));
        compile("private link", link, dir);
    }

    private static void compileObject(List<String> flags, String mode, Path companion,
            Path source, Path object, Path dir) throws IOException {
        var command = new ArrayList<>(flags);
        command.addAll(List.of("-DEXEC_FIXTURE_" + mode, "-include", companion.toString(),
            "-c", source.toString(), "-o", object.toString()));
        compile(source.getFileName().toString(), command, dir);
    }

    private static void compile(String stage, List<String> command, Path dir) throws IOException {
        Process process = new ProcessBuilder(command).redirectErrorStream(true)
            .redirectOutput(dir.resolve("compiler.out").toFile()).start();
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
        // On abnormal exit, unsampled descendants may still hold compiler.out or other files.
        var failure = new CompilerFailure(stage, diagnosis, dir, cause);
        try {
            retire(process, reaped, failure);
        } catch (RuntimeException | Error cleanup) {
            failure.addSuppressed(cleanup);
        }
        throw failure;
    }

    /** Signals only the direct compiler and its sampled descendants; observes exits for 5 s. */
    private static void retire(Process process, boolean reaped, CompilerFailure failure) {
        long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(5);
        var sample = new ArrayList<ProcessHandle>();
        boolean complete = false, interrupted = false;
        try (var descendants = process.toHandle().descendants()) {
            descendants.forEach(sample::add);
            complete = true;
        } catch (RuntimeException error) {
            note(failure, "could not snapshot compiler descendants", error);
        }
        for (ProcessHandle handle : sample) signal(handle, failure);
        if (!reaped) signal(process.toHandle(), failure);
        int exits;
        for (;;) {
            reaped = reaped || !alive(process.toHandle());
            exits = 0;
            for (ProcessHandle handle : sample) exits += alive(handle) ? 0 : 1;
            long remaining = deadline - System.nanoTime();
            if ((reaped && exits == sample.size()) || remaining <= 0) break;
            try {
                TimeUnit.NANOSECONDS.sleep(Math.min(remaining, TimeUnit.MILLISECONDS.toNanos(10)));
            } catch (InterruptedException error) {
                if (!interrupted) note(failure, "interrupted during compiler cleanup", error);
                interrupted = true;
            }
        }
        note(failure, "compiler direct exit: " + (reaped ? "confirmed" : "unconfirmed")
            + "\ncompiler sampled exits: " + exits + "/" + sample.size() + " confirmed"
            + (complete ? "" : " (incomplete snapshot)")
            + "\nThe descendant snapshot cannot establish full compiler retirement.", null);
        boolean restore = interrupted || failure.getCause() instanceof InterruptedException;
        if (restore) Thread.currentThread().interrupt();
    }

    private static void signal(ProcessHandle handle, CompilerFailure failure) {
        try {
            if (!handle.destroyForcibly() && handle.isAlive()) {
                note(failure, "compiler process termination was refused", null);
            }
        } catch (RuntimeException error) {
            note(failure, "could not signal compiler process", error);
        }
    }

    /** An unobservable process counts as still alive: its retirement is unconfirmed. */
    private static boolean alive(ProcessHandle handle) {
        try { return handle.isAlive(); } catch (RuntimeException unobservable) { return true; }
    }

    private static void note(CompilerFailure failure, String message, Throwable cause) {
        failure.addSuppressed(new IOException(message, cause));
    }

    private static final class CompilerFailure extends IOException {
        private static final long serialVersionUID = 1L;

        CompilerFailure(String stage, String diagnosis, Path dir, Throwable cause) {
            super("EXEC fixture " + stage + ": " + diagnosis
                + "\nretained EXEC compiler workspace: " + dir, cause);
        }
    }
}
