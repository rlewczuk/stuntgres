package org.stuntgres.pq;

import static java.nio.charset.StandardCharsets.UTF_8;
import static org.stuntgres.pq.ResultCopyFaultFixture.Action.*;
import static org.stuntgres.pq.ResultCopyFaultFixture.Resource.*;

import java.io.IOException;
import java.lang.invoke.MethodHandle;
import java.lang.invoke.MethodHandles;
import java.lang.invoke.MethodType;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.PosixFilePermissions;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.TimeUnit;

/** Private child proof of result and temporary ownership at the actual RESULT-COPY boundary. */
final class ResultCopyFaultFixture {
    private static final String TARGET = "org/stuntgres/pq/ResultCopy";
    private static final int HEADER = 3, WIDTH = 4, MAX_EVENTS = 32;
    private static final ThreadLocal<Scenario> ACTIVE = new ThreadLocal<>();

    /** Where the checked boundary stops, in the order the converter reaches each phase. */
    private enum Stop {
        ENTRY, INPUT, REFUSAL, CONVERTER, CAPACITY, FIELDS, DATA, CELLS, PARAMS, PACK, LOOKUP,
        OBJECT, FULL
    }

    /** Closed scenarios (ordinal = wire code); armed non-{@code _NULL} ones inject an original. */
    enum Scenario {
        ROWS(Stop.FULL), EMPTY(Stop.FULL), NULL_EMPTY(Stop.FULL), SQL_ERROR(Stop.FULL),
        UNMATCHED(Stop.FULL, "EntryPending", 5), BEFORE_EXEC(Stop.ENTRY, "EntryPending", 1),
        INPUT_REGION(Stop.INPUT, "GetByteArrayRegion:after", 1),
        AFTER_EXEC(Stop.CONVERTER, "EntryPending", 5),
        BAD(Stop.REFUSAL), REPORT_LOOKUP_NULL(Stop.REFUSAL, "FindClass", 1),
        REPORT_CTOR_LOOKUP_NULL(Stop.REFUSAL, "GetMethodID", 1),
        REPORT_ARRAY_NULL(Stop.REFUSAL, "NewByteArray", 1),
        REPORT_OBJECT_NULL(Stop.REFUSAL, "NewObject", 1),
        REPORT_THROW_NULL(Stop.REFUSAL, "Throw", 1), REPORT_THROW_PENDING(Stop.REFUSAL, "Throw", 1),
        CAPACITY_NULL(Stop.CAPACITY, "EnsureLocalCapacity", 1),
        CAPACITY_PENDING(Stop.CAPACITY, "EnsureLocalCapacity", 1),
        BYTE_ARRAY_NULL(Stop.FIELDS, "NewByteArray", 3),
        BYTE_ARRAY_PENDING(Stop.FIELDS, "NewByteArray", 3),
        INT_ARRAY_NULL(Stop.FIELDS, "NewIntArray", 1),
        INT_ARRAY_PENDING(Stop.FIELDS, "NewIntArray", 1),
        NAME_REGION(Stop.FIELDS, "SetByteArrayRegion:after", 3),
        META_REGION(Stop.FIELDS, "SetIntArrayRegion:after", 1),
        DATA_NULL(Stop.DATA, "NewByteArray", 4), ENDS_NULL(Stop.DATA, "NewIntArray", 2),
        STAGE_REGION(Stop.CELLS, "SetByteArrayRegion:after", 4),
        INDEX_REGION(Stop.CELLS, "SetIntArrayRegion:after", 2),
        PARAMS_NULL(Stop.PARAMS, "NewIntArray", 3),
        PACKED_REGION(Stop.PACK, "SetByteArrayRegion:after", 1),
        CLASS_NULL(Stop.LOOKUP, "FindClass", 1), CLASS_PENDING(Stop.LOOKUP, "FindClass", 1),
        CTOR_NULL(Stop.LOOKUP, "GetMethodID", 1), CTOR_PENDING(Stop.LOOKUP, "GetMethodID", 1),
        OBJECT_NULL(Stop.OBJECT, "NewObject", 1), OBJECT_PENDING(Stop.OBJECT, "NewObject", 1),
        OBJECT_AFTER(Stop.OBJECT, "NewObject:after", 1);

        private final Stop stop;
        private final String operation;
        private final int occurrence;

        Scenario(Stop stop) { this(stop, null, 0); }

        Scenario(Stop stop, String operation, int occurrence) {
            this.stop = stop;
            this.operation = operation;
            this.occurrence = occurrence;
        }

        private boolean original() {
            return operation != null && !name().endsWith("_NULL");
        }

        /** True when the native boundary returns with an exception pending. */
        private boolean raised() {
            return this == BAD || (original() && this != UNMATCHED);
        }
    }

    // Ordinal codes are shared with result-copy-fault-fixture.c.
    enum Action { ENTER, ACQUIRE, EXEC_NULL, EXEC_RESULT, GUARD, ASSEMBLE, REPORT, HELPER_FREE,
        OWNER_FREE, CLEAR, CONSTRUCT, RETURN, REGION }

    enum Resource { NONE, SQL, RESULT, NAMES, META, STAGE, INDEX, PACKED }

    record Event(Action action, Resource resource, int token, int detail) { }

    record Receipt(Scenario scenario, long generation, int invocations, List<Event> events) {
        Receipt {
            check(scenario != null && events != null, "null RESULT-COPY receipt facts");
            events = List.copyOf(events);
        }
    }

    private static final Action[] ACTIONS = Action.values();
    private static final Resource[] RESOURCES = Resource.values();

    private ResultCopyFaultFixture() { }

    /** Admits one checked {@code ResultCopy.exec} on {@code handle}, then arms its fault. */
    static void begin(Scenario scenario, long handle, Throwable original) {
        check(scenario != null && handle != 0 && ACTIVE.get() == null,
            "invalid or nested RESULT-COPY interval");
        check(scenario.original() == (original != null), "wrong RESULT-COPY pending control");
        ACTIVE.set(scenario);
        boolean begun = false;
        try {
            begin0(scenario.ordinal(), handle);
            begun = true;
            if (scenario.operation != null) {
                String method = scenario == Scenario.UNMATCHED ? "notExec0" : "exec0";
                LoaderProbe.armFault(TARGET, method, scenario.operation, scenario.occurrence,
                    original, "");
            }
        } catch (RuntimeException | Error failure) {
            ACTIVE.remove();
            if (begun) retire(failure, true);
            throw failure;
        }
    }

    /** Disarms, retires the native interval and returns its detached symbolic receipt. */
    static Receipt end() {
        Scenario scenario = ACTIVE.get();
        check(scenario != null, "no RESULT-COPY interval on this thread");
        ACTIVE.remove();
        if (scenario.operation != null) {
            try {
                LoaderProbe.disarmFault();
            } catch (RuntimeException | Error failure) {
                retire(failure, false);
                throw failure;
            }
        }
        return decode(scenario, end0(false));
    }

    private static void retire(Throwable failure, boolean abandon) {
        try {
            end0(abandon);
        } catch (RuntimeException | Error cleanup) {
            if (cleanup != failure) failure.addSuppressed(cleanup);
        }
    }

    private static Receipt decode(Scenario scenario, long[] wire) {
        check(wire != null && wire.length > HEADER && wire.length <= HEADER + WIDTH * MAX_EVENTS
            && (wire.length - HEADER) % WIDTH == 0, "bad RESULT-COPY receipt framing");
        check(wire[0] > 0 && wire[1] == scenario.ordinal() && wire[2] >= 0
            && wire[2] <= Integer.MAX_VALUE, "bad RESULT-COPY receipt header");
        var events = new ArrayList<Event>((wire.length - HEADER) / WIDTH);
        for (int i = HEADER; i < wire.length; i += WIDTH) {
            long action = wire[i], resource = wire[i + 1];
            long token = wire[i + 2], detail = wire[i + 3];
            check(action >= 0 && action < ACTIONS.length && resource >= 0
                && resource < RESOURCES.length && token >= 0 && token <= MAX_EVENTS
                && (resource == 0) == (token == 0) && detail >= 0 && detail <= 3,
                "unknown RESULT-COPY receipt fact");
            events.add(new Event(ACTIONS[(int) action], RESOURCES[(int) resource], (int) token,
                (int) detail));
        }
        return new Receipt(scenario, wire[0], (int) wire[2], events);
    }

    /** Checks scenario, the exact next generation, one invocation and the exact ledger. */
    static void validate(Receipt receipt, Scenario scenario, long previousGeneration) {
        check(receipt != null && scenario != null, "missing RESULT-COPY receipt or scenario");
        check(receipt.scenario() == scenario, "wrong RESULT-COPY scenario");
        check(previousGeneration >= 0 && previousGeneration < Long.MAX_VALUE
            && receipt.generation() == previousGeneration + 1, "wrong RESULT-COPY generation");
        check(receipt.invocations() == 1, "wrong RESULT-COPY invocation count");
        check(expected(scenario).equals(receipt.events()), "wrong RESULT-COPY ownership sequence");
    }

    /** Independently composes the ordered facts each scenario must produce. */
    private static List<Event> expected(Scenario scenario) {
        var ledger = new Ledger();
        Stop stop = scenario.stop;
        int raised = scenario.raised() ? 1 : 0;
        ledger.bare(ENTER, 0);
        if (stop == Stop.ENTRY) return ledger.done(2);
        ledger.take(ACQUIRE, SQL, 0);
        if (stop == Stop.INPUT) {
            ledger.put(REGION, SQL, 1);
            ledger.put(HELPER_FREE, SQL, 1);
            return ledger.done(2);
        }
        if (stop == Stop.REFUSAL) {
            ledger.bare(EXEC_NULL, 1);
            ledger.put(OWNER_FREE, SQL, 0);
            ledger.bare(GUARD, 0);
            ledger.bare(REPORT, 0);
            return ledger.done(2 * raised);
        }
        ledger.take(EXEC_RESULT, RESULT, 0);
        ledger.put(OWNER_FREE, SQL, 0);
        ledger.bare(GUARD, stop == Stop.CONVERTER ? 1 : 0);
        if (stop != Stop.CONVERTER) {
            ledger.bare(ASSEMBLE, 0);
            assemble(ledger, scenario, raised);
        }
        ledger.put(CLEAR, RESULT, raised);
        return ledger.done(stop == Stop.FULL ? 1 : 2 * raised);
    }

    private static void assemble(Ledger ledger, Scenario scenario, int raised) {
        Stop stop = scenario.stop;
        Resource region = switch (scenario) {
            case NAME_REGION -> NAMES; case META_REGION -> META; case STAGE_REGION -> STAGE;
            case INDEX_REGION -> INDEX; case PACKED_REGION -> PACKED; default -> NONE;
        };
        if (stop == Stop.CAPACITY) return;
        pair(ledger, NAMES, META, region, stop == Stop.FIELDS ? raised : 0);
        if (stop == Stop.FIELDS || stop == Stop.DATA) return;
        pair(ledger, STAGE, INDEX, region, stop == Stop.CELLS ? raised : 0);
        if (stop == Stop.CELLS || stop == Stop.PARAMS) return;
        boolean diagnostic = scenario == Scenario.SQL_ERROR || scenario == Scenario.PACKED_REGION;
        ledger.take(ACQUIRE, PACKED, diagnostic ? 1 : 0);
        if (region == PACKED) ledger.put(REGION, PACKED, 1);
        ledger.put(OWNER_FREE, PACKED, stop == Stop.PACK ? raised : 0);
        if (stop == Stop.PACK || stop == Stop.LOOKUP) return;
        ledger.bare(CONSTRUCT, stop == Stop.FULL || scenario == Scenario.OBJECT_AFTER ? 1 : 0);
    }

    private static void pair(Ledger ledger, Resource first, Resource second, Resource region,
            int detail) {
        ledger.take(ACQUIRE, first, 0);
        ledger.take(ACQUIRE, second, 0);
        if (region == first || region == second) ledger.put(REGION, region, 1);
        ledger.put(OWNER_FREE, first, detail);
        ledger.put(OWNER_FREE, second, detail);
    }

    private static final class Ledger {
        private final List<Event> events = new ArrayList<>();
        private final int[] tokens = new int[RESOURCES.length];
        private int next;

        void bare(Action action, int detail) { events.add(new Event(action, NONE, 0, detail)); }

        void put(Action action, Resource resource, int detail) {
            events.add(new Event(action, resource, tokens[resource.ordinal()], detail));
        }

        void take(Action action, Resource resource, int detail) {
            tokens[resource.ordinal()] = ++next;
            put(action, resource, detail);
        }

        List<Event> done(int returned) {
            bare(RETURN, returned);
            return List.copyOf(events);
        }
    }

    /** Opens the owned genuine BAD connection whose real exec refuses before sending. */
    static ConnBase openBad() throws Throwable {
        NativeLoader.ensureLoaded();
        MethodHandle connect = MethodHandles.privateLookupIn(ConnBase.class,
            MethodHandles.lookup()).findStatic(ConnBase.class, "connect0",
                MethodType.methodType(long.class, byte[].class, long.class));
        byte[] malformed = "this is not a conninfo".getBytes(UTF_8);
        // The receiver is allocated before the handle that its guarded constructor owns.
        return new BadConnection(rawBad(connect, malformed));
    }

    private static long rawBad(MethodHandle connect, byte[] malformed) throws Throwable {
        long handle = (long) connect.invokeExact(malformed, 0L);
        check(handle != 0L, "expected a nonzero BAD connection handle");
        return handle;
    }

    private static final class BadConnection extends ConnBase {
        private BadConnection(long handle) { super(handle); }
    }

    private static void check(boolean condition, String message) {
        if (!condition) throw new AssertionError(message);
    }

    private static native void begin0(int scenario, long handle);
    private static native long[] end0(boolean abandon);

    static LoaderProbe.FailureOutcome run(Class<?> probeMain, String conninfo) throws IOException {
        Path base = Path.of(System.getProperty("stuntgres.test.basedir")).toAbsolutePath();
        Path build = Path.of(System.getProperty("stuntgres.test.builddir")).toAbsolutePath();
        String provider = System.getProperty(NativeLoader.TEST_LIBRARY_PROPERTY);
        String prefix = System.getProperty(NativeLoader.TEST_PREFIX_PROPERTY);
        requirePinnedProvider(base, build, provider, prefix);
        Path dir = Files.createTempDirectory("stuntgres-result-copy-fixture-",
            PosixFilePermissions.asFileAttribute(PosixFilePermissions.fromString("rwx------")))
            .toAbsolutePath();
        Throwable failure = null;
        boolean retain = false;
        try {
            Path shim = dir.resolve("libstuntgres_jni.so");
            buildShim(base, build, shim);
            Path lease = Files.createFile(dir.resolve("lease"),
                PosixFilePermissions.asFileAttribute(PosixFilePermissions.fromString("rw-------")));
            Files.writeString(lease, conninfo, UTF_8);
            var properties = Map.of(NativeLoader.TEST_SHIM_PROPERTY, shim.toString(),
                NativeLoader.TEST_LIBRARY_PROPERTY, provider,
                NativeLoader.TEST_PREFIX_PROPERTY, prefix);
            try {
                return LoaderProbe.runWithFaultAgent(probeMain, properties, lease.toString());
            } catch (RuntimeException | Error error) {
                // An unchecked launcher failure does not establish direct child retirement.
                retain = true;
                error.addSuppressed(
                    new IOException("retained RESULT-COPY child workspace: " + dir));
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
            throw new IOException("RESULT-COPY proof requires the admitted libpq 18.6 provider");
        }
    }

    private static void buildShim(Path base, Path build, Path shim) throws IOException {
        Path dir = shim.getParent();
        Path home = Path.of(System.getProperty("java.home"));
        Path source = base.resolve("src/main/c");
        Path headers = build.resolve("jni");
        Path owner = source.resolve("sjni_result.c");
        if (!Files.isRegularFile(owner)
                || !Files.isRegularFile(headers.resolve("org_stuntgres_pq_ResultCopy.h"))) {
            throw new IOException("missing actual RESULT-COPY source or generated JNI header");
        }
        Path companion = dir.resolve("result-copy-fault-fixture.c");
        try (var resource = ResultCopyFaultFixture.class.getResourceAsStream(
                companion.getFileName().toString())) {
            if (resource == null) throw new IOException("missing RESULT-COPY companion resource");
            Files.copy(resource, companion);
        }
        String classpath = System.getProperty("surefire.test.class.path",
            System.getProperty("java.class.path"));
        Path java = base.resolve("src/test/java/org/stuntgres/pq/ResultCopyFaultFixture.java");
        compile("JNI headers", List.of(home.resolve("bin/javac").toString(), "--release", "17",
            "-Xlint:all", "-Werror", "-proc:none", "-cp", classpath, "-h", dir.toString(),
            "-d", dir.toString(), java.toString()), dir);
        String cc = System.getenv("CC");
        List<String> flags = List.of(cc == null || cc.isEmpty() ? "cc" : cc, "-std=c11",
            "-D_GNU_SOURCE", "-O2", "-g", "-Wall", "-Wextra", "-Werror", "-fPIC",
            "-fvisibility=hidden", "-I" + home.resolve("include"),
            "-I" + home.resolve("include/linux"), "-I" + headers, "-I" + source, "-I" + dir);
        Path utilObject = dir.resolve("util.o"), ownerObject = dir.resolve("owner.o");
        compileObject(flags, "UTIL", companion, source.resolve("sjni_util.c"), utilObject, dir);
        compileObject(flags, "OWNER", companion, owner, ownerObject, dir);
        Path exports = dir.resolve("fixture.map");
        // The renamed body retains its source's JNIEXPORT; keep it off the dynamic table.
        Files.writeString(exports, "{ local: result_fixture_exec_body; };\n", UTF_8);
        var link = new ArrayList<>(flags);
        link.addAll(List.of("-shared", "-Wl,--no-undefined", "-Wl,-soname,libstuntgres_jni.so",
            "-Wl,--version-script," + exports, utilObject.toString(), ownerObject.toString(),
            companion.toString(), source.resolve("sjni_load.c").toString(),
            source.resolve("sjni_load_broker.c").toString(),
            source.resolve("sjni_conn.c").toString(),
            source.resolve("sjni_notice.c").toString(), source.resolve("sjni_session.c").toString(),
            "-o", shim.toString(), "-ldl", "-lpthread"));
        compile("private link", link, dir);
    }

    private static void compileObject(List<String> flags, String mode, Path companion,
            Path source, Path object, Path dir) throws IOException {
        var command = new ArrayList<>(flags);
        command.addAll(List.of("-DRESULT_FIXTURE_" + mode, "-include", companion.toString(),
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
            super("RESULT-COPY fixture " + stage + ": " + diagnosis
                + "\nretained RESULT-COPY compiler workspace: " + dir, cause);
        }
    }
}
