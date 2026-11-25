package org.stuntgres.pq;

import static java.nio.charset.StandardCharsets.UTF_8;
import static java.nio.file.LinkOption.NOFOLLOW_LINKS;
import static org.stuntgres.pq.ExtFaultFixture.Action.*;

import java.io.IOException;
import java.lang.ref.Reference;
import java.lang.ref.WeakReference;
import java.nio.ByteBuffer;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileAttribute;
import java.nio.file.attribute.PosixFileAttributes;
import java.nio.file.attribute.PosixFilePermission;
import java.nio.file.attribute.PosixFilePermissions;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.TimeUnit;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.TestDatabase;

/** Private same-link receipt and fault-child launcher for the connection extensions. */
final class ExtFaultFixture {
    private static final String TARGET = "org/stuntgres/pq/PqExt";
    private static final String MODE_PROPERTY = "stuntgres.test.mode";
    private static final int HEADER = 3, WIDTH = 4, MAX_EVENTS = 12, MAX_INPUT = 16384;
    private static final int NONE = 0, BUFFER = 1, ARRAY = 2;
    private static final int MAX_LEASE = 4096;
    private static final byte[] EMPTY = new byte[0];
    // Dynamic TLS can leave the platform's glibc loader as an explicit dependency.
    private static final Set<String> SHIM_DEPENDENCIES = Set.of("libc.so.6", "libdl.so.2",
        "libpthread.so.0", "ld-linux-x86-64.so.2", "ld-linux-aarch64.so.1");
    private static final List<String> SUPPORT = List.of("sjni_load.c", "sjni_load_broker.c",
        "sjni_conn.c", "sjni_notice.c", "sjni_session.c", "sjni_exec.c", "sjni_result.c",
        "sjni_cluster.c");
    private static final List<String> JNI_HEADERS = List.of("PqExt", "PqLibrary", "ConnBase",
        "ConnSession", "ConnNotices", "ConnExec", "ResultCopy", "PqCluster");
    private static final String LEASE_NAME = "lease";

    private static volatile Thread leaseOwner;
    // Only the lease-consuming thread accesses these. Only an interval holds a strong borrow.
    private static WeakReference<ConnBase> borrowed;
    private static Interval active;

    private enum Operation {
        RESET("reset0"), DUMP("dump0"), RESTORE("restore0");

        private final String method;

        Operation(String method) { this.method = method; }
    }

    // Scenario, operation and action ordinals are shared with ext-fault-fixture.c.
    enum Scenario {
        RESET_OK(Operation.RESET), RESET_REFUSED(Operation.RESET),
        RESET_ENTRY(Operation.RESET, "EntryPending", true),
        DUMP_EMPTY(Operation.DUMP), DUMP_OK(Operation.DUMP), DUMP_REFUSED(Operation.DUMP),
        DUMP_NEW_NULL(Operation.DUMP, "NewByteArray", false),
        DUMP_STORE_PENDING(Operation.DUMP, "SetByteArrayRegion:after", true),
        RESTORE_EMPTY(Operation.RESTORE), RESTORE_OK(Operation.RESTORE),
        RESTORE_REFUSED(Operation.RESTORE),
        RESTORE_REGION_PENDING(Operation.RESTORE, "GetByteArrayRegion:after", true),
        RESTORE_OOM(Operation.RESTORE), RESTORE_REPORT_NULL(Operation.RESTORE, "FindClass", false);

        private final Operation operation;
        private final String fault;
        private final boolean pending;

        Scenario(Operation operation) { this(operation, null, false); }

        Scenario(Operation operation, String fault, boolean pending) {
            this.operation = operation;
            this.fault = fault;
            this.pending = pending;
        }

        private boolean failAllocation() {
            return this == RESTORE_OOM || this == RESTORE_REPORT_NULL;
        }

        private boolean copiesInput() {
            return operation == Operation.RESTORE && !failAllocation();
        }
    }

    enum Action {
        ENTER, RESET_PROVIDER, DUMP_PROVIDER, DUMP_ACQUIRE, CONVERT, ARRAY_NEW, ARRAY_STORE,
        ARRAY_RELEASE, ARRAY_HANDOFF, DUMP_FREE, INPUT_ACQUIRE, ALLOC_FAIL, INPUT_REGION,
        INPUT_READY, HELPER_FREE, RESTORE_PROVIDER, OWNER_FREE, REPORT, RETURN
    }

    record Event(Action action, int token, long detail, boolean pending) { }

    record Receipt(Scenario scenario, long generation, int invocations, List<Event> events,
                   byte[] observedInput) {
        Receipt {
            events = Collections.unmodifiableList(new ArrayList<>(events));
            observedInput = observedInput.clone();
        }

        /** Returns a copy without exposing the detached receipt's captured bytes. */
        @Override
        public byte[] observedInput() { return observedInput.clone(); }
    }

    record Lease(String conninfo, String host, String port) {
        /** Does not render the lease contents, including credentials. */
        @Override
        public String toString() { return "EXT lease [redacted]"; }
    }

    private record Interval(Scenario scenario, ConnBase connection, byte[] expected,
                            byte[] observed) { }

    private static final Action[] ACTIONS = Action.values();

    private ExtFaultFixture() { }

    /** Borrows a live connection for one invocation and, if selected, arms the existing agent. */
    static void begin(Scenario scenario, ConnBase connection, byte[] expectedInput,
            Throwable original) throws PqException {
        requireLeaseOwner();
        check(active == null && scenario != null && connection != null,
            "invalid or nested EXT interval");
        check(borrowed == null || borrowed.get() == connection, "EXT borrowed connection changed");
        check(PqLibrary.isLoaded() && "SPQ".equals(PqLibrary.prefix())
            && PqLibrary.path().equals(System.getProperty(NativeLoader.TEST_LIBRARY_PROPERTY)),
            "EXT child did not load the admitted provider");
        check(scenario.pending == (original != null), "wrong EXT pending control");
        int length = inputLength(scenario, expectedInput);
        long handle = connection.handle();
        byte[] expected = expectedInput == null ? EMPTY : expectedInput.clone();
        byte[] observed = scenario.copiesInput() && length > 0 ? new byte[length] : EMPTY;
        var interval = new Interval(scenario, connection, expected, observed);
        var borrow = borrowed == null ? new WeakReference<>(connection) : borrowed;
        begin0(scenario.ordinal(), scenario.operation.ordinal(), handle, length,
            scenario.failAllocation());
        try {
            if (scenario.fault != null) {
                LoaderProbe.armFault(TARGET, scenario.operation.method, scenario.fault,
                    1, original, "");
            }
            borrowed = borrow;
            active = interval;
        } catch (RuntimeException | Error failure) {
            abandon(failure, true);
            throw failure;
        } finally {
            Reference.reachabilityFence(connection);
        }
    }

    /** Disarms and retires the current interval before exposing any detached observations. */
    static Receipt end() {
        requireLeaseOwner();
        Interval interval = active;
        check(interval != null, "no EXT interval on this thread");
        try {
            if (interval.scenario.fault != null) {
                try {
                    LoaderProbe.disarmFault();
                } catch (RuntimeException | Error failure) {
                    abandon(failure, false);
                    throw failure;
                }
            }
            long[] wire = end0(false, interval.observed);
            check(!interval.connection.isClosed(), "EXT borrowed connection was closed");
            byte[] expected = interval.scenario.copiesInput() ? interval.expected : EMPTY;
            check(Arrays.equals(interval.observed, expected), "wrong EXT copied input");
            return decode(interval.scenario, wire, interval.observed);
        } finally {
            active = null;
            Reference.reachabilityFence(interval.connection);
        }
    }

    private static void abandon(Throwable failure, boolean disarm) {
        if (disarm) {
            try {
                LoaderProbe.disarmFault();
            } catch (RuntimeException | Error cleanup) {
                if (failure != cleanup) failure.addSuppressed(cleanup);
            }
        }
        try {
            end0(true, EMPTY);
        } catch (RuntimeException | Error cleanup) {
            if (failure != cleanup) failure.addSuppressed(cleanup);
        }
    }

    private static void requireLeaseOwner() {
        check(Thread.currentThread() == leaseOwner, "EXT interval requires the lease owner thread");
    }

    private static Receipt decode(Scenario scenario, long[] wire, byte[] observed) {
        check(wire != null && wire.length > HEADER && wire.length <= HEADER + WIDTH * MAX_EVENTS
            && (wire.length - HEADER) % WIDTH == 0, "bad EXT receipt framing");
        check(wire[0] > 0 && wire[1] == scenario.ordinal() && wire[2] == 1,
            "bad EXT receipt header");
        var events = new ArrayList<Event>((wire.length - HEADER) / WIDTH);
        for (int i = HEADER; i < wire.length; i += WIDTH) {
            long action = wire[i], token = wire[i + 1], pending = wire[i + 3];
            check(action >= 0 && action < ACTIONS.length && token >= NONE && token <= ARRAY
                && (pending == 0 || pending == 1), "bad EXT receipt row");
            events.add(new Event(ACTIONS[(int) action], (int) token, wire[i + 2], pending == 1));
        }
        return new Receipt(scenario, wire[0], (int) wire[2], events, observed);
    }

    /** Matches all observations against the selected independent trace, not native expectations. */
    static void validate(Receipt receipt, Scenario scenario, long previousGeneration,
            int expectedDumpLength, byte[] expectedInput) {
        check(receipt != null && scenario != null && receipt.scenario == scenario
            && receipt.invocations == 1 && previousGeneration >= 0
            && previousGeneration < Long.MAX_VALUE && receipt.generation == previousGeneration + 1,
            "bad EXT receipt scenario, invocation count or successor generation");
        int n = inputLength(scenario, expectedInput);
        boolean nonemptyDump = scenario == Scenario.DUMP_OK || scenario == Scenario.DUMP_NEW_NULL
            || scenario == Scenario.DUMP_STORE_PENDING;
        check(nonemptyDump ? expectedDumpLength > 0 : expectedDumpLength == 0,
            "wrong independent EXT dump length");
        var expected = new ArrayList<Event>(MAX_EVENTS);
        expected.add(event(ENTER, NONE, scenario.operation.ordinal()));
        switch (scenario) {
            case RESET_OK -> expected.addAll(List.of(event(RESET_PROVIDER, NONE, 1),
                event(RETURN, NONE, 1)));
            case RESET_REFUSED -> expected.addAll(List.of(event(RESET_PROVIDER, NONE, 0),
                event(RETURN, NONE, 0)));
            case RESET_ENTRY -> expected.add(pending(RETURN, NONE, -1));
            case DUMP_REFUSED -> expected.addAll(List.of(event(DUMP_PROVIDER, NONE, 0),
                event(RETURN, NONE, 0)));
            case DUMP_EMPTY, DUMP_OK, DUMP_NEW_NULL, DUMP_STORE_PENDING ->
                dumpTrace(expected, scenario, expectedDumpLength);
            case RESTORE_EMPTY, RESTORE_OK, RESTORE_REFUSED, RESTORE_REGION_PENDING ->
                restoreTrace(expected, scenario, n);
            case RESTORE_OOM -> expected.addAll(List.of(event(ALLOC_FAIL, NONE, n + 1),
                event(REPORT, NONE, 1), pending(RETURN, NONE, -1)));
            case RESTORE_REPORT_NULL -> expected.addAll(List.of(event(ALLOC_FAIL, NONE, n + 1),
                event(REPORT, NONE, 0), event(RETURN, NONE, -1)));
        }
        check(receipt.events.size() == expected.size(), "wrong EXT event count for " + scenario);
        for (int i = 0; i < expected.size(); i++) {
            if (!expected.get(i).equals(receipt.events.get(i))) {
                throw new AssertionError("wrong EXT event " + i + " for " + scenario
                    + "; expected " + expected.get(i));
            }
        }
        check(Arrays.equals(receipt.observedInput, scenario.copiesInput() ? expectedInput : EMPTY),
            "wrong EXT captured input for " + scenario);
    }

    private static int inputLength(Scenario scenario, byte[] input) {
        if (scenario.operation != Operation.RESTORE) {
            check(input == null, "non-restore EXT scenario has input");
            return 0;
        }
        check(input != null && input.length <= MAX_INPUT
            && (input.length == 0) == (scenario == Scenario.RESTORE_EMPTY),
            "invalid EXT restore input length");
        return input.length;
    }

    private static void dumpTrace(List<Event> trace, Scenario scenario, int length) {
        trace.add(event(DUMP_PROVIDER, NONE, 1));
        trace.add(event(DUMP_ACQUIRE, BUFFER, length));
        trace.add(event(CONVERT, BUFFER, length));
        if (scenario == Scenario.DUMP_NEW_NULL) {
            trace.addAll(List.of(event(ARRAY_NEW, NONE, 0), event(DUMP_FREE, BUFFER, 0),
                event(RETURN, NONE, 2))); // Original declaring-class token, not provider null.
            return;
        }
        trace.add(event(ARRAY_NEW, ARRAY, 1));
        if (scenario == Scenario.DUMP_STORE_PENDING) {
            trace.addAll(List.of(pending(ARRAY_STORE, ARRAY, length),
                pending(ARRAY_RELEASE, ARRAY, 0), pending(DUMP_FREE, BUFFER, 0),
                pending(RETURN, NONE, 2)));
            return;
        }
        if (length > 0) trace.add(event(ARRAY_STORE, ARRAY, length));
        trace.addAll(List.of(event(ARRAY_HANDOFF, ARRAY, 0), event(DUMP_FREE, BUFFER, 0),
            event(RETURN, NONE, 1)));
    }

    private static void restoreTrace(List<Event> trace, Scenario scenario, int length) {
        trace.add(event(INPUT_ACQUIRE, BUFFER, length + 1));
        if (scenario == Scenario.RESTORE_REGION_PENDING) {
            trace.addAll(List.of(pending(INPUT_REGION, BUFFER, length),
                pending(HELPER_FREE, BUFFER, 0), pending(RETURN, NONE, -1)));
            return;
        }
        if (length > 0) trace.add(event(INPUT_REGION, BUFFER, length));
        int provider = scenario == Scenario.RESTORE_REFUSED ? 0 : 1;
        trace.addAll(List.of(event(INPUT_READY, BUFFER, length),
            event(RESTORE_PROVIDER, BUFFER, provider), event(OWNER_FREE, BUFFER, 0),
            event(RETURN, NONE, provider)));
    }

    private static Event event(Action action, int token, long detail) {
        return new Event(action, token, detail, false);
    }

    private static Event pending(Action action, int token, long detail) {
        return new Event(action, token, detail, true);
    }

    private static void check(boolean condition, String message) {
        if (!condition) throw new AssertionError(message);
    }

    private static native void begin0(int scenario, int operation, long handle, int inputLength,
        boolean failAllocation);

    private static native long[] end0(boolean abandon, byte[] observedInput);

    /** Builds only the private shim, then leases the harness facts to one ordinary fault child. */
    static LoaderProbe.FailureOutcome run(Class<?> probeMain, TestDatabase db) throws IOException {
        String mode = System.getProperty(MODE_PROPERTY);
        String prefix = System.getProperty(NativeLoader.TEST_PREFIX_PROPERTY);
        String provider = System.getProperty(NativeLoader.TEST_LIBRARY_PROPERTY);
        if (!"native".equals(mode) || db == null || db.mode() != Mode.NATIVE
                || !"SPQ".equals(prefix)) {
            throw new IOException("EXT proof requires the Native Harness");
        }
        Path base = absoluteProperty("stuntgres.test.basedir");
        Path build = absoluteProperty("stuntgres.test.builddir");
        Path root = absoluteProperty("stuntgres.test.reporoot");
        Path expected = root.resolve("build/libspq/lib/libspq.so");
        if (provider == null || provider.indexOf(':') >= 0 || !expected.toString().equals(provider)
                || !Files.isRegularFile(expected, NOFOLLOW_LINKS)
                || !expected.equals(expected.toRealPath())) {
            throw new IOException("EXT proof requires the admitted canonical worktree libspq");
        }
        preflight(base, build);
        byte[] leaseBytes = leaseBytes(new Lease(db.conninfo(), db.host(),
            Integer.toString(db.port())));
        Path dir = Files.createTempDirectory("stuntgres-ext-fixture-", permission("rwx------"))
            .toAbsolutePath();
        Throwable failure = null;
        boolean retain = false;
        try {
            Path shim = dir.resolve(NativeLoader.SHIM_NAME);
            buildShim(base, build, shim);
            Path lease = Files.createFile(dir.resolve(LEASE_NAME), permission("rw-------"));
            Files.write(lease, leaseBytes);
            var properties = Map.of(NativeLoader.TEST_SHIM_PROPERTY, shim.toString(),
                NativeLoader.TEST_LIBRARY_PROPERTY, provider,
                NativeLoader.TEST_PREFIX_PROPERTY, prefix, MODE_PROPERTY, mode);
            LoaderProbe.FailureOutcome outcome;
            try {
                outcome = LoaderProbe.runWithFaultAgent(probeMain, properties, lease.toString());
            } catch (IOException | RuntimeException | Error error) {
                // The unchanged launcher does not report retirement on every exceptional path.
                retain = true;
                error.addSuppressed(new IOException("retained EXT child workspace: " + dir));
                throw error;
            }
            if (outcome.exitCode() == 0 && !Files.notExists(lease, NOFOLLOW_LINKS)) {
                throw new IOException("successful EXT child did not retire its one-shot lease");
            }
            return outcome;
        } catch (IOException | RuntimeException | Error error) {
            failure = error;
            throw error;
        } finally {
            if (!retain && !(failure instanceof CompilerFailure)) {
                try {
                    LoaderProbe.deleteTree(dir);
                } catch (IOException | RuntimeException | Error cleanup) {
                    if (failure == null) throw cleanup;
                    if (failure != cleanup) failure.addSuppressed(cleanup);
                }
            }
        }
    }

    private static Path absoluteProperty(String property) throws IOException {
        String value = System.getProperty(property);
        if (value != null) {
            Path path = Path.of(value);
            if (path.isAbsolute() && path.normalize().equals(path)) return path;
        }
        throw new IOException("missing absolute Make/Surefire property " + property);
    }

    private static FileAttribute<Set<PosixFilePermission>> permission(String mask) {
        return PosixFilePermissions.asFileAttribute(PosixFilePermissions.fromString(mask));
    }

    /** Opens and unlinks the one-shot file before reading its bytes or loading the shim. */
    static synchronized Lease readLease(Path path) throws IOException {
        Thread current = Thread.currentThread();
        // An ordinary Thread is a platform thread on both admitted JDKs (no newer Java API).
        if (leaseOwner != null || current.getClass() != Thread.class || PqLibrary.isLoaded()
                || !"native".equals(System.getProperty(MODE_PROPERTY))
                || !"SPQ".equals(System.getProperty(NativeLoader.TEST_PREFIX_PROPERTY))) {
            throw new IOException("EXT lease requires an unloaded Native fault child");
        }
        Path dir = path.getParent();
        Path shim = absoluteProperty(NativeLoader.TEST_SHIM_PROPERTY);
        if (dir == null || !path.equals(dir.resolve(LEASE_NAME))
                || !shim.equals(dir.resolve(NativeLoader.SHIM_NAME))) {
            throw new IOException("EXT lease is not in the private shim workspace");
        }
        var workspace = Files.readAttributes(dir, PosixFileAttributes.class, NOFOLLOW_LINKS);
        var file = Files.readAttributes(path, PosixFileAttributes.class, NOFOLLOW_LINKS);
        if (!workspace.isDirectory()
                || !workspace.permissions().equals(permission("rwx------").value())
                || !file.isRegularFile()
                || !file.permissions().equals(permission("rw-------").value())
                || !file.owner().equals(workspace.owner()) || file.size() > MAX_LEASE) {
            throw new IOException("invalid EXT private lease file or workspace");
        }
        byte[] bytes;
        try (var input = Files.newInputStream(path, NOFOLLOW_LINKS)) {
            Files.delete(path);
            bytes = input.readNBytes(MAX_LEASE + 1);
        }
        if (bytes.length > MAX_LEASE || !Files.notExists(path, NOFOLLOW_LINKS)) {
            throw new IOException("EXT lease exceeded its bound or was not unlinked");
        }
        String[] lines = UTF_8.newDecoder().decode(ByteBuffer.wrap(bytes)).toString()
            .split("\n", -1);
        if (lines.length != 4 || !lines[3].isEmpty()) throw new IOException("invalid EXT lease");
        var lease = new Lease(lines[0], lines[1], lines[2]);
        requireLeaseFields(lease);
        leaseOwner = current;
        return lease;
    }

    private static byte[] leaseBytes(Lease lease) throws IOException {
        requireLeaseFields(lease);
        byte[] bytes = (lease.conninfo + "\n" + lease.host + "\n" + lease.port + "\n")
            .getBytes(UTF_8);
        if (bytes.length > MAX_LEASE) throw new IOException("EXT lease exceeded its bound");
        return bytes;
    }

    private static void requireLeaseFields(Lease lease) throws IOException {
        if (!leaseLine(lease.conninfo, MAX_LEASE) || !leaseLine(lease.host, 255)
                || !lease.port.matches("[1-9][0-9]{0,4}") || Integer.parseInt(lease.port) > 65535) {
            throw new IOException("invalid EXT lease fields");
        }
    }

    private static boolean leaseLine(String value, int max) {
        return !value.isEmpty() && value.length() <= max && value.indexOf('\n') < 0
            && value.indexOf('\r') < 0 && value.indexOf('\0') < 0;
    }

    private static void preflight(Path base, Path build) throws IOException {
        Path source = base.resolve("src/main/c");
        Path headers = build.resolve("jni");
        var required = new ArrayList<>(List.of(source.resolve("sjni_ext.c"),
            source.resolve("sjni_util.c"), source.resolve("sjni.h"),
            source.resolve("sjni_load_broker.h"), javaSource(base), companionSource(base),
            base.resolve("tools/check_jni.sh")));
        for (String name : SUPPORT) required.add(source.resolve(name));
        for (String owner : JNI_HEADERS) required.add(headers.resolve(headerName(owner)));
        for (Path file : required) {
            if (!Files.isRegularFile(file, NOFOLLOW_LINKS)) {
                throw new IOException("missing actual EXT fixture build input: " + file);
            }
        }
    }

    private static Path javaSource(Path base) {
        return base.resolve("src/test/java/org/stuntgres/pq/ExtFaultFixture.java");
    }

    private static Path companionSource(Path base) {
        return base.resolve("src/test/resources/org/stuntgres/pq/ext-fault-fixture.c");
    }

    private static String headerName(String owner) { return "org_stuntgres_pq_" + owner + ".h"; }

    private static void buildShim(Path base, Path build, Path shim) throws IOException {
        Path dir = shim.getParent();
        Path home = Path.of(System.getProperty("java.home"));
        Path source = base.resolve("src/main/c");
        Path headers = build.resolve("jni");
        Path companion = Files.copy(companionSource(base), dir.resolve("ext-fault-fixture.c"));
        String classpath = System.getProperty("surefire.test.class.path");
        if (classpath == null || classpath.isBlank()) {
            throw new IOException("missing EXT classpath");
        }
        stage("jni-headers", List.of(home.resolve("bin/javac").toString(), "--release", "17",
            "-Xlint:all", "-Werror", "-proc:none", "-cp", classpath, "-h", dir.toString(),
            "-d", dir.toString(), javaSource(base).toString()), dir);
        String cc = System.getenv("CC");
        List<String> flags = List.of(cc == null || cc.isEmpty() ? "cc" : cc, "-std=c11",
            "-D_GNU_SOURCE", "-O2", "-g", "-Wall", "-Wextra", "-Werror", "-fPIC",
            "-fvisibility=hidden", "-I" + home.resolve("include"),
            "-I" + home.resolve("include/linux"), "-I" + headers, "-I" + source, "-I" + dir);
        Path ext = compileObject(flags, "EXT", companion, source.resolve("sjni_ext.c"));
        Path util = compileObject(flags, "UTIL", companion, source.resolve("sjni_util.c"));
        Path exports = dir.resolve("fixture.map");
        Files.writeString(exports, "{ local: ext_fixture_reset_body; ext_fixture_dump_body; "
            + "ext_fixture_restore_body; };\n", UTF_8);
        var link = new ArrayList<>(flags);
        link.addAll(List.of("-shared", "-Wl,--no-undefined",
            "-Wl,-soname," + NativeLoader.SHIM_NAME, "-Wl,--version-script," + exports,
            ext.toString(), util.toString(), companion.toString()));
        for (String name : SUPPORT) link.add(source.resolve(name).toString());
        link.addAll(List.of("-o", shim.toString(), "-ldl", "-lpthread"));
        stage("private-link", link, dir);
        // Check only JNI headers corresponding to the explicit same-link source allowlist.
        for (String owner : JNI_HEADERS) {
            String name = headerName(owner);
            Files.copy(headers.resolve(name), dir.resolve(name));
        }
        stage("private-exports", List.of(base.resolve("tools/check_jni.sh").toString(),
            dir.toString(), shim.toString()), dir);
        Path dynamic = stage("private-dependencies", List.of("readelf", "--dynamic", "--wide",
            shim.toString()), dir);
        for (String line : Files.readAllLines(dynamic, UTF_8)) {
            if (line.contains("(NEEDED)")) {
                int from = line.indexOf('['), to = line.lastIndexOf(']');
                if (from < 0 || to <= from
                        || !SHIM_DEPENDENCIES.contains(line.substring(from + 1, to))) {
                    throw new IOException("unexpected EXT shim link dependency: " + line);
                }
            }
        }
    }

    private static Path compileObject(List<String> flags, String mode, Path companion, Path source)
            throws IOException {
        Path dir = companion.getParent();
        String name = source.getFileName().toString();
        Path object = dir.resolve(name + ".o");
        var command = new ArrayList<>(flags);
        command.addAll(List.of("-DEXT_FIXTURE_" + mode, "-include", companion.toString(),
            "-c", source.toString(), "-o", object.toString()));
        stage(name, command, dir);
        return object;
    }

    private static Path stage(String name, List<String> command, Path dir) throws IOException {
        Path output = dir.resolve(name + ".out");
        Files.write(dir.resolve(name + ".argv"), command, UTF_8);
        var builder = new ProcessBuilder(command).redirectErrorStream(true)
            .redirectOutput(output.toFile());
        builder.environment().put("LC_ALL", "C");
        builder.environment().put("TMPDIR", dir.toString());
        Process process = builder.start();
        boolean reaped = false;
        Throwable cause = null;
        String diagnosis;
        try {
            reaped = process.waitFor(120, TimeUnit.SECONDS);
            if (reaped && process.exitValue() == 0) return output;
            diagnosis = reaped ? "exited " + process.exitValue() : "timed out after 120 s";
        } catch (InterruptedException error) {
            diagnosis = "interrupted";
            cause = error;
        } catch (RuntimeException | Error error) {
            diagnosis = "could not observe normal process exit";
            cause = error;
        }
        var failure = new CompilerFailure(name, diagnosis, output, cause);
        try {
            retire(process, reaped, failure);
        } catch (RuntimeException | Error cleanup) {
            if (cleanup != cause) failure.addSuppressed(cleanup);
        } finally {
            if (cause instanceof InterruptedException) Thread.currentThread().interrupt();
        }
        throw failure;
    }

    private static void retire(Process process, boolean reaped, CompilerFailure failure) {
        long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(5);
        ProcessHandle direct = process.toHandle();
        var children = new ArrayList<ProcessHandle>();
        boolean snapshot = false;
        try (var descendants = direct.descendants()) {
            descendants.forEach(children::add);
            snapshot = true;
        } catch (RuntimeException error) {
            failure.addSuppressed(new IOException("could not observe compiler descendants", error));
        }
        for (ProcessHandle child : children) signal(child, failure);
        if (!reaped) signal(direct, failure);
        boolean interrupted = false;
        try {
            int settled;
            for (;;) {
                reaped = reaped || !alive(direct);
                settled = 0;
                for (ProcessHandle child : children) settled += alive(child) ? 0 : 1;
                long left = deadline - System.nanoTime();
                if ((reaped && settled == children.size()) || left <= 0) break;
                try {
                    TimeUnit.NANOSECONDS.sleep(Math.min(left, TimeUnit.MILLISECONDS.toNanos(10)));
                } catch (InterruptedException error) {
                    if (!interrupted) failure.addSuppressed(error);
                    interrupted = true;
                }
            }
            failure.addSuppressed(new IOException("EXT compiler direct exit: " + reaped
                + "; sampled exits: " + settled + "/" + children.size()
                + (snapshot ? "" : " (incomplete snapshot)")
                + "; a snapshot cannot establish full compiler descendant retirement"));
        } finally {
            if (interrupted) Thread.currentThread().interrupt();
        }
    }

    private static void signal(ProcessHandle handle, CompilerFailure failure) {
        try {
            if (handle.isAlive() && !handle.destroyForcibly() && handle.isAlive()) {
                failure.addSuppressed(new IOException("EXT compiler refused termination"));
            }
        } catch (RuntimeException error) {
            failure.addSuppressed(new IOException("could not signal owned EXT compiler", error));
        }
    }

    private static boolean alive(ProcessHandle handle) {
        try { return handle.isAlive(); } catch (RuntimeException unobservable) { return true; }
    }

    private static final class CompilerFailure extends IOException {
        private static final long serialVersionUID = 1L;

        CompilerFailure(String stage, String diagnosis, Path output, Throwable cause) {
            super("EXT private stage " + stage + " " + diagnosis
                + "; retained workspace: " + output.getParent() + "; diagnostic: " + output, cause);
        }
    }
}
