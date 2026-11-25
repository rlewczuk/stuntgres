package org.stuntgres.pq;

import static java.nio.charset.StandardCharsets.UTF_8;
import static java.nio.file.LinkOption.NOFOLLOW_LINKS;
import static org.stuntgres.pq.CopyFaultFixture.Action.*;

import java.io.IOException;
import java.nio.ByteBuffer;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.PosixFilePermissions;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.TimeUnit;
import java.util.regex.Pattern;

/** Private child proof of COPY ownership at the actual boundary (JDBC-NATIVE.md 11.3);
 * the private shim links the actual COPY owner and live helpers with copy-fault-fixture.c. */
final class CopyFaultFixture {
    private static final String TARGET = "org/stuntgres/pq/ConnCopy";
    private static final String MODE = "stuntgres.test.mode", BASE = "stuntgres.test.basedir",
        BUILD = "stuntgres.test.builddir";
    private static final String WORKSPACE = "stuntgres-copy-fixture-", LEASE = "lease";
    private static final List<String> NATIVES = List.of("putCopyData0", "putCopyEnd0",
        "getCopyData0");
    private static final List<String> SUPPORT = List.of("sjni_load.c", "sjni_load_broker.c",
        "sjni_conn.c", "sjni_notice.c", "sjni_session.c", "sjni_exec.c", "sjni_result.c");
    private static final int HEADER = 5, WIDTH = 3, MAX_EVENTS = 9, MAX_BYTES = 32,
        MAX_LEASE_BYTES = 8192;
    private static final Pattern SECRET =
        Pattern.compile("(?:user|password)='((?:[^'\\\\]|\\\\.)*)'");
    private static final ThreadLocal<Interval> ACTIVE = new ThreadLocal<>();

    /** Wire code is ordinal + 1. */
    enum Operation { DATA, ZERO_DATA, END_NULL, END_TEXT, GET }

    /** Wire code is ordinal; each arms at most one unchanged agent operation (":after" pends). */
    enum Fault {
        NONE(null), DENY(null), DENY_SILENT("FindClass"), INPUT_PENDING("GetByteArrayRegion:after"),
        ARRAY_SILENT("NewByteArray"), STORE_PENDING("SetByteArrayRegion:after"),
        REPORT_SILENT("FindClass");

        private final String operation;

        Fault(String operation) { this.operation = operation; }
    }

    enum Expected {
        QUEUED, INPUT_REFUSED, INPUT_DENIED, INPUT_PENDING, NO_ENTRY, ROW, ROW_FAILED, EOF,
        OUTPUT_REFUSED
    }

    /** Wire code is ordinal + 1; shared with copy-fault-fixture.c. */
    enum Action {
        ENTER, INPUT_ALLOC, INPUT_DENIED, INPUT_REGION, INPUT_REGION_PENDING, SEND, OWNER_FREE,
        HELPER_FREE, GET_ROW, GET_EOF, GET_ERROR, CONVERT, ROW_ARRAY, ROW_ARRAY_NULL, ROW_STORE,
        ROW_STORE_PENDING, ROW_LOCAL_DELETE, ROW_FREE, REPORT_CLASS, REPORT_THROW, PENDING,
        RETURN_CODE, RETURN_ROW, RETURN_EOF, RETURN_CLASS
    }

    /** Detached symbolic identities (wire code is ordinal); never addresses or bytes. */
    enum Token { NONE, INPUT, ROW }

    record Event(Action action, Token token, int value) { }

    record Receipt(Operation operation, Fault fault, long generation, int invocations,
                   List<Event> events) {
        Receipt { events = List.copyOf(events); }
    }

    /** The open interval; it keeps the borrowed connection strongly reachable until end. */
    private record Interval(Operation operation, Fault fault, ConnCopy connection) { }

    private static final Action[] ACTIONS = Action.values();
    private static final Token[] TOKENS = Token.values();

    private CopyFaultFixture() { }

    /** Admits one COPY call (none for ZERO_DATA) on the live, held {@code conn}, then arms;
     * the caller calls {@link #end()} in finally. */
    static void begin(Operation operation, Fault fault, ConnCopy conn, int offset,
            byte[] expectedBytes, Throwable original) throws PqException {
        check(operation != null && fault != null && conn != null && ACTIVE.get() == null
            // An ordinary Thread is a platform thread on both admitted JDKs.
            && Thread.currentThread().getClass() == Thread.class,
            "invalid or nested COPY interval");
        int n = expectedBytes == null ? 0 : expectedBytes.length;
        boolean bounded = n >= 1 && n <= MAX_BYTES;
        boolean shape = switch (operation) {
            case DATA -> offset >= 0 && bounded;
            case ZERO_DATA -> offset >= 0 && expectedBytes == null;
            case END_NULL -> offset == 0 && expectedBytes == null;
            case END_TEXT -> offset == 0 && bounded;
            case GET -> offset == 0 && (expectedBytes == null || bounded);
        };
        boolean faultable = switch (fault) {
            case NONE -> true;
            case DENY, DENY_SILENT, INPUT_PENDING ->
                operation == Operation.DATA || operation == Operation.END_TEXT;
            case ARRAY_SILENT, STORE_PENDING -> operation == Operation.GET && expectedBytes != null;
            case REPORT_SILENT -> operation == Operation.GET && expectedBytes == null;
        };
        check(shape && faultable, "invalid COPY interval controls");
        boolean armed = fault.operation != null;
        check((armed && fault.operation.endsWith(":after")) == (original != null),
            "wrong COPY pending control");
        long handle = conn.handle();
        String method = operation == Operation.DATA ? NATIVES.get(0)
            : operation == Operation.GET ? NATIVES.get(2) : NATIVES.get(1);
        ACTIVE.set(new Interval(operation, fault, conn));
        boolean begun = false;
        try {
            begin0(operation.ordinal() + 1, fault.ordinal(), handle, offset,
                expectedBytes == null ? null : expectedBytes.clone());
            begun = true;
            if (armed) {
                LoaderProbe.armFault(TARGET, method, fault.operation, 1, original, "");
            }
        } catch (RuntimeException | Error failure) {
            ACTIVE.remove();
            if (begun) abandon(failure);
            throw failure;
        }
    }

    /** Disarms before extracting the detached receipt, so receipt creation is never faulted. */
    static Receipt end() {
        Interval interval = ACTIVE.get();
        check(interval != null, "no COPY interval on this thread");
        ACTIVE.remove();
        if (interval.fault().operation != null) {
            try {
                LoaderProbe.disarmFault();
            } catch (RuntimeException | Error failure) {
                abandon(failure);
                throw failure;
            }
        }
        return decode(interval, end0());
    }

    /** Releases the native admission without a receipt; cleanup errors are suppressed. */
    private static void abandon(Throwable failure) {
        try {
            end0();
        } catch (RuntimeException | Error cleanup) {
            if (cleanup != failure) failure.addSuppressed(cleanup);
        }
    }

    private static Receipt decode(Interval interval, long[] wire) {
        check(wire != null && wire.length >= HEADER && wire.length <= HEADER + WIDTH * MAX_EVENTS
            && (wire.length - HEADER) % WIDTH == 0, "bad COPY receipt framing");
        check(wire[0] > 0 && wire[1] == interval.operation().ordinal() + 1
            && wire[2] == interval.fault().ordinal() && (wire[3] == 0 || wire[3] == 1)
            && wire[4] == 0, "bad COPY receipt header");
        var events = new ArrayList<Event>((wire.length - HEADER) / WIDTH);
        for (int i = HEADER; i < wire.length; i += WIDTH) {
            long action = wire[i], token = wire[i + 1], value = wire[i + 2];
            check(action >= 1 && action <= ACTIONS.length && token >= 0 && token < TOKENS.length
                && value >= -2 && value <= MAX_BYTES + 1, "unknown COPY receipt fact");
            events.add(new Event(ACTIONS[(int) action - 1], TOKENS[(int) token], (int) value));
        }
        return new Receipt(interval.operation(), interval.fault(), wire[0], (int) wire[3], events);
    }

    /** Checks the exact ordered facts and next generation; {@code bytes} is the raw input,
     * abort text or row size, zero for null completion, EOF or refusal. */
    static void validate(Receipt receipt, Operation operation, Fault fault, Expected expected,
            long previousGeneration, int bytes) {
        check(receipt != null && operation != null && fault != null && expected != null
            && receipt.operation() == operation && receipt.fault() == fault,
            "wrong COPY receipt operation or fault");
        check(admitted(operation, fault, expected, bytes), "unsupported COPY receipt expectation");
        check(previousGeneration >= 0 && previousGeneration < Long.MAX_VALUE
            && receipt.generation() == previousGeneration + 1, "wrong COPY receipt generation");
        check(receipt.invocations() == (operation == Operation.ZERO_DATA ? 0 : 1),
            "wrong COPY entry multiplicity");
        List<Event> exact = expected(operation, fault, expected, bytes);
        if (receipt.events().size() > MAX_EVENTS || !exact.equals(receipt.events())) {
            throw new AssertionError("wrong COPY ownership sequence: " + receipt.events()
                + " expected " + exact);
        }
    }

    private static boolean admitted(Operation operation, Fault fault, Expected expected, int n) {
        boolean sized = n >= 1 && n <= MAX_BYTES, none = fault == Fault.NONE;
        boolean input = (operation == Operation.DATA || operation == Operation.END_TEXT) && sized;
        boolean get = operation == Operation.GET;
        return switch (expected) {
            case QUEUED, INPUT_REFUSED ->
                none && (input || (operation == Operation.END_NULL && n == 0));
            case INPUT_DENIED -> input && (fault == Fault.DENY || fault == Fault.DENY_SILENT);
            case INPUT_PENDING -> input && fault == Fault.INPUT_PENDING;
            case NO_ENTRY -> operation == Operation.ZERO_DATA && none && n == 0;
            case ROW -> get && none && sized;
            case ROW_FAILED -> get && sized
                && (fault == Fault.ARRAY_SILENT || fault == Fault.STORE_PENDING);
            case EOF -> get && none && n == 0;
            case OUTPUT_REFUSED -> get && n == 0 && (none || fault == Fault.REPORT_SILENT);
        };
    }

    /** Independent expansion of the plan's traces; never derived from a receipt. */
    private static List<Event> expected(Operation operation, Fault fault, Expected expected,
            int n) {
        var events = new ArrayList<Event>(MAX_EVENTS);
        if (operation == Operation.ZERO_DATA) return events;
        add(events, ENTER, Token.NONE, 0);
        int k = operation == Operation.END_TEXT ? n + 1 : n;
        switch (expected) {
            case QUEUED, INPUT_REFUSED -> {
                int rc = expected == Expected.QUEUED ? 1 : -1;
                boolean owned = operation != Operation.END_NULL; // null completion owns nothing
                if (owned) add(events, INPUT_ALLOC, Token.INPUT, k);
                if (owned) add(events, INPUT_REGION, Token.INPUT, n);
                add(events, SEND, owned ? Token.INPUT : Token.NONE, rc);
                if (owned) add(events, OWNER_FREE, Token.INPUT, k);
                close(events, false, RETURN_CODE, Token.NONE, rc);
            }
            case INPUT_DENIED -> {
                add(events, INPUT_DENIED, Token.NONE, k);
                report(events, fault == Fault.DENY, RETURN_CODE, -2);
            }
            case INPUT_PENDING -> {
                add(events, INPUT_ALLOC, Token.INPUT, k);
                add(events, INPUT_REGION_PENDING, Token.INPUT, n);
                Action release = operation == Operation.DATA ? OWNER_FREE : HELPER_FREE;
                add(events, release, Token.INPUT, k);
                close(events, true, RETURN_CODE, Token.NONE, -2);
            }
            case ROW, ROW_FAILED -> {
                add(events, GET_ROW, Token.ROW, n);
                add(events, CONVERT, Token.ROW, n);
                add(events, fault == Fault.ARRAY_SILENT ? ROW_ARRAY_NULL : ROW_ARRAY, Token.ROW, n);
                if (fault == Fault.NONE) add(events, ROW_STORE, Token.ROW, n);
                if (fault == Fault.STORE_PENDING) add(events, ROW_STORE_PENDING, Token.ROW, n);
                if (fault == Fault.STORE_PENDING) add(events, ROW_LOCAL_DELETE, Token.ROW, n);
                add(events, ROW_FREE, Token.ROW, n);
                if (expected == Expected.ROW) close(events, false, RETURN_ROW, Token.ROW, n);
                else close(events, fault == Fault.STORE_PENDING, RETURN_CLASS, Token.NONE, 0);
            }
            case EOF -> {
                add(events, GET_EOF, Token.NONE, -1);
                close(events, false, RETURN_EOF, Token.NONE, 0);
            }
            case OUTPUT_REFUSED -> {
                add(events, GET_ERROR, Token.NONE, -2);
                report(events, fault == Fault.NONE, RETURN_CLASS, 0);
            }
            case NO_ENTRY -> throw new AssertionError("NO_ENTRY has no COPY entry");
        }
        return events;
    }

    /** Normal reporting finds the class and throws; silent lookup leaves nothing pending. */
    private static void report(List<Event> events, boolean normal, Action terminal, int value) {
        add(events, REPORT_CLASS, Token.NONE, normal ? 1 : 0);
        if (normal) add(events, REPORT_THROW, Token.NONE, 0);
        close(events, normal, terminal, Token.NONE, value);
    }

    private static void close(List<Event> events, boolean pending, Action terminal, Token token,
            int value) {
        add(events, PENDING, Token.NONE, pending ? 1 : 0);
        add(events, terminal, token, value);
    }

    private static void add(List<Event> events, Action action, Token token, int value) {
        events.add(new Event(action, token, value));
    }

    private static void check(boolean condition, String message) {
        if (!condition) throw new AssertionError(message);
    }

    private static native void begin0(int operation, int fault, long handle, int offset,
        byte[] expectedBytes);
    private static native long[] end0();

    /** Builds the private shim, then runs {@code probeMain} with a one-shot private lease. */
    static LoaderProbe.FailureOutcome run(Class<?> probeMain, String conninfo) throws IOException {
        String mode = System.getProperty(MODE);
        if (!("oracle".equals(mode) || "server".equals(mode)) || conninfo == null
                || conninfo.isEmpty() || probeMain == null
                || probeMain.getPackage() != CopyFaultFixture.class.getPackage()) {
            throw new IOException("COPY proof requires a package-owned Oracle or Server lease");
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
            Files.writeString(lease, conninfo, UTF_8);
            var properties = Map.of(NativeLoader.TEST_SHIM_PROPERTY, shim.toString(),
                NativeLoader.TEST_LIBRARY_PROPERTY, providerChain(provider.getParent()),
                NativeLoader.TEST_PREFIX_PROPERTY, "PQ", MODE, mode,
                BASE, base.toString(), BUILD, build.toString());
            LoaderProbe.FailureOutcome outcome;
            try {
                outcome = LoaderProbe.runWithFaultAgent(probeMain, properties, lease.toString());
            } catch (RuntimeException | Error error) {
                // An unchecked launcher failure does not establish direct child retirement.
                retain = true;
                error.addSuppressed(new IOException("retained COPY child workspace: " + dir));
                throw error;
            }
            if (outcome.exitCode() == 0 && !Files.notExists(lease, NOFOLLOW_LINKS)) {
                throw new IOException("COPY child did not consume its lease");
            }
            return new LoaderProbe.FailureOutcome(outcome.exitCode(),
                redact(outcome.output(), conninfo));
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
            throw new IOException("not a private COPY lease");
        }
        try (var input = Files.newInputStream(lease, NOFOLLOW_LINKS)) {
            Files.delete(lease);
            byte[] data = input.readNBytes(MAX_LEASE_BYTES + 1);
            if (data.length == 0 || data.length > MAX_LEASE_BYTES) {
                throw new IOException("invalid COPY lease length");
            }
            return UTF_8.newDecoder().decode(ByteBuffer.wrap(data)).toString();
        }
    }

    private static Path harnessPath(String property) throws IOException {
        String value = System.getProperty(property);
        if (value != null && Path.of(value).isAbsolute()) return Path.of(value).toRealPath();
        throw new IOException("missing absolute COPY harness path: " + property);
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
                || !providerChain(dir).equals(
                    System.getProperty(NativeLoader.TEST_LIBRARY_PROPERTY))
                || !Files.readString(base.resolve("tools/oracle-image.txt")).strip()
                    .equals(Files.readString(dir.resolve("image.txt")))) {
            throw new IOException("COPY proof requires the harness-pinned libpq 18.6 chain");
        }
        List<Path> libraries = providerFiles(dir);
        for (Path file : libraries) {
            if (!Files.isRegularFile(file, NOFOLLOW_LINKS) || !file.equals(file.toRealPath())) {
                throw new IOException("COPY proof requires canonical libpq 18.6 files");
            }
        }
        return libraries.get(libraries.size() - 1);
    }

    /** No connection string, user or password survives in the returned transcript. */
    private static String redact(String output, String conninfo) {
        output = output.replace(conninfo, "<redacted>");
        var matcher = SECRET.matcher(conninfo);
        while (matcher.find()) {
            String quoted = matcher.group(1);
            for (String secret : List.of(quoted, quoted.replaceAll("\\\\(.)", "$1"))) {
                if (!secret.isEmpty()) output = output.replace(secret, "<redacted>");
            }
        }
        return output;
    }

    /** Fails closed unless the actual COPY owner, live utility and its JNI header exist. */
    private static void buildShim(Path base, Path build, Path shim) throws IOException {
        Path dir = shim.getParent(), home = Path.of(System.getProperty("java.home"));
        Path source = base.resolve("src/main/c"), headers = build.resolve("jni");
        Path owner = source.resolve("sjni_copy.c"), util = source.resolve("sjni_util.c");
        Path header = headers.resolve("org_stuntgres_pq_ConnCopy.h");
        Path fixtureJava = base.resolve("src/test/java/org/stuntgres/pq/CopyFaultFixture.java");
        boolean present = Files.isRegularFile(owner) && Files.isRegularFile(util)
            && Files.isRegularFile(fixtureJava) && Files.isRegularFile(header);
        for (String name : SUPPORT) present &= Files.isRegularFile(source.resolve(name));
        String declared = present ? Files.readString(header, UTF_8) : "";
        for (String name : NATIVES) {
            present &= declared.contains("JNICALL Java_org_stuntgres_pq_ConnCopy_" + name + "\n");
        }
        if (!present) {
            throw new IOException("COPY proof requires the actual COPY owner sources and header");
        }
        Path companion = dir.resolve("copy-fault-fixture.c");
        try (var input = CopyFaultFixture.class.getResourceAsStream(
                companion.getFileName().toString())) {
            if (input == null) throw new IOException("missing COPY companion resource");
            Files.copy(input, companion);
        }
        String classpath = System.getProperty("surefire.test.class.path",
            System.getProperty("java.class.path"));
        compile("JNI headers", List.of(home.resolve("bin/javac").toString(), "--release", "17",
            "-Xlint:all", "-Werror", "-proc:none", "-cp", classpath, "-h", dir.toString(),
            "-d", dir.toString(), fixtureJava.toString()), dir);
        String cc = System.getenv("CC");
        List<String> flags = List.of(cc == null || cc.isEmpty() ? "cc" : cc, "-std=c11",
            "-D_GNU_SOURCE", "-O2", "-g", "-Wall", "-Wextra", "-Werror", "-fPIC",
            "-fvisibility=hidden", "-I" + home.resolve("include"),
            "-I" + home.resolve("include/linux"), "-I" + dir, "-I" + headers, "-I" + source);
        Path ownerObject = dir.resolve("copy.o"), utilObject = dir.resolve("util.o");
        compileObject(flags, "OWNER", companion, owner, ownerObject);
        compileObject(flags, "UTIL", companion, util, utilObject);
        // The renamed bodies retain JNIEXPORT from the actual COPY source; keep them local.
        Path exports = dir.resolve("fixture.map");
        Files.writeString(exports, "{ local: copy_fixture_data_body; copy_fixture_end_body; "
            + "copy_fixture_get_body; };\n", UTF_8);
        var link = new ArrayList<>(flags);
        link.addAll(List.of("-shared", "-Wl,--no-undefined",
            "-Wl,-soname," + NativeLoader.SHIM_NAME, "-Wl,--version-script," + exports,
            ownerObject.toString(), utilObject.toString(), companion.toString()));
        for (String name : SUPPORT) link.add(source.resolve(name).toString());
        link.addAll(List.of("-o", shim.toString(), "-ldl", "-lpthread"));
        compile("private link", link, dir);
    }

    private static void compileObject(List<String> flags, String mode, Path companion,
            Path source, Path object) throws IOException {
        var command = new ArrayList<>(flags);
        command.addAll(List.of("-DCOPY_FIXTURE_" + mode, "-include", companion.toString(),
            "-c", source.toString(), "-o", object.toString()));
        compile(source.getFileName().toString(), command, companion.getParent());
    }

    private static void compile(String stage, List<String> command, Path dir) throws IOException {
        Process process = new ProcessBuilder(command).redirectErrorStream(true)
            .redirectOutput(dir.resolve("compiler.out").toFile()).start();
        String diagnosis;
        try {
            if (process.waitFor(120, TimeUnit.SECONDS) && process.exitValue() == 0) return;
            diagnosis = process.isAlive() ? "timed out after 120 s"
                : "exited " + process.exitValue() + " (see compiler.out)";
            // Signal only the direct compiler and its sampled descendants, observe for 5 s.
            List<ProcessHandle> sample = process.descendants().toList();
            sample.forEach(ProcessHandle::destroyForcibly);
            process.destroyForcibly();
            boolean reaped = process.waitFor(5, TimeUnit.SECONDS);
            long living = sample.stream().filter(ProcessHandle::isAlive).count();
            diagnosis += "; direct exit " + (reaped ? "confirmed" : "unconfirmed") + ", "
                + living + "/" + sample.size() + " sampled descendants alive"
                + " (a sample cannot establish full compiler retirement)";
        } catch (InterruptedException error) {
            Thread.currentThread().interrupt();
            process.descendants().forEach(ProcessHandle::destroyForcibly);
            process.destroyForcibly();
            diagnosis = "interrupted; compiler retirement unconfirmed";
        }
        throw new CompilerFailure(stage, diagnosis, dir);
    }

    private static final class CompilerFailure extends IOException {
        private static final long serialVersionUID = 1L;

        CompilerFailure(String stage, String diagnosis, Path dir) {
            super("COPY fixture " + stage + ": " + diagnosis
                + "\nretained COPY compiler workspace: " + dir);
        }
    }
}
