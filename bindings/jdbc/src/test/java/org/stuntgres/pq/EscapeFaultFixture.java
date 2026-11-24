package org.stuntgres.pq;

import static java.nio.charset.StandardCharsets.UTF_8;
import static org.stuntgres.pq.EscapeFaultFixture.Action.*;
import static org.stuntgres.pq.EscapeFaultFixture.Token.INPUT;
import static org.stuntgres.pq.EscapeFaultFixture.Token.QUOTE;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.PosixFilePermissions;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.TimeUnit;

/** Private child proof of ownership at the actual ESCAPE JNI boundary. */
final class EscapeFaultFixture {
    private static final String TARGET = "org/stuntgres/pq/ConnEscape";
    private static final int HEADER = 5, WIDTH = 2, MAX_EVENTS = 7;
    private static final ThreadLocal<Interval> ACTIVE = new ThreadLocal<>();

    // Wire codes are shared with escape-fault-fixture.c, not inferred from enum ordinals.
    enum Operation {
        LITERAL(1, "escapeLiteral0"), IDENTIFIER(2, "escapeIdentifier0"),
        ENCODING(3, "setClientEncoding0");

        private final int code;
        private final String method;

        Operation(int code, String method) {
            this.code = code;
            this.method = method;
        }
    }

    enum Fault {
        NONE(0, null), INPUT_PENDING(1, "GetByteArrayRegion:after"),
        OUTPUT_NULL(2, "NewByteArray"), OUTPUT_PENDING(3, "SetByteArrayRegion:after"),
        ENCODING_ALLOC_DENIED(4, null), ENCODING_ALLOC_DENIED_THROW(5, "Throw"),
        ENTRY_PENDING(6, "EntryPending"), REPORT_THROW(7, "Throw");

        private final int code;
        private final String selector;

        Fault(int code, String selector) {
            this.code = code;
            this.selector = selector;
        }
    }

    enum Action {
        ENTER_LIVE(1), ENTER_ZERO(2), INPUT_ACQUIRE(3), INPUT_DENIED(4),
        PROVIDER_QUOTE_ACQUIRED(5), PROVIDER_QUOTE_NULL(6), PROVIDER_ENCODING_0(7),
        PROVIDER_ENCODING_NEG1(8), HELPER_FREE(9), OWNER_FREE(10), CONVERSION_ARRAY(11),
        CONVERSION_NULL(12), PROVIDER_FREE(13), RETURN_ARRAY(14), RETURN_NULL(15), RETURN_0(16),
        RETURN_NEG1(17), RETURN_NEG2(18);

        private final int code;
        Action(int code) { this.code = code; }
    }

    enum Token {
        NONE(0), INPUT(1), QUOTE(2);

        private final int code;
        Token(int code) { this.code = code; }
    }

    enum Expected {
        QUOTE_OK, QUOTE_CONVERSION_FAILED, QUOTE_PROVIDER_NULL, INPUT_FAILED,
        ENCODING_OK, ENCODING_REJECTED, ENCODING_DENIED, ENTRY_REJECTED, ZERO_REJECTED
    }

    record Event(Action action, Token token) { }
    record Receipt(Operation operation, Fault fault, long generation, int invocations,
                   List<Event> events) {
        Receipt { events = List.copyOf(events); }
    }

    private record Interval(Operation operation, Fault fault) { }

    private static final Action[] ACTIONS = Action.values();
    private static final Token[] TOKENS = Token.values();
    private static final Event LIVE = bare(ENTER_LIVE), ZERO = bare(ENTER_ZERO);
    private static final Event NULL_RESULT = bare(RETURN_NULL), NEG2_RESULT = bare(RETURN_NEG2);
    private static final Event ACQUIRE = new Event(INPUT_ACQUIRE, INPUT);
    private static final Event QUOTED = new Event(PROVIDER_QUOTE_ACQUIRED, QUOTE);
    private static final Event FREE_INPUT = new Event(OWNER_FREE, INPUT);
    private static final Event FREE_QUOTE = new Event(PROVIDER_FREE, QUOTE);
    private static final Event FREE_HELPER = new Event(HELPER_FREE, INPUT);
    private static final List<Event> QUOTE_SUCCESS = List.of(LIVE, ACQUIRE, QUOTED, FREE_INPUT,
        new Event(CONVERSION_ARRAY, QUOTE), FREE_QUOTE, bare(RETURN_ARRAY));
    private static final List<Event> QUOTE_NO_CONVERSION = List.of(LIVE, ACQUIRE, QUOTED,
        FREE_INPUT, new Event(CONVERSION_NULL, QUOTE), FREE_QUOTE, NULL_RESULT);
    private static final List<Event> QUOTE_NULL = List.of(LIVE, ACQUIRE,
        new Event(PROVIDER_QUOTE_NULL, INPUT), FREE_INPUT, NULL_RESULT);
    private static final List<Event> QUOTE_INPUT_FAILED =
        List.of(LIVE, ACQUIRE, FREE_HELPER, NULL_RESULT);
    private static final List<Event> ENCODING_INPUT_FAILED =
        List.of(LIVE, ACQUIRE, FREE_HELPER, NEG2_RESULT);
    private static final List<Event> ENCODING_SUCCESS = List.of(LIVE, ACQUIRE,
        new Event(PROVIDER_ENCODING_0, INPUT), FREE_INPUT, bare(RETURN_0));
    private static final List<Event> ENCODING_NEG1 = List.of(LIVE, ACQUIRE,
        new Event(PROVIDER_ENCODING_NEG1, INPUT), FREE_INPUT, bare(RETURN_NEG1));
    private static final List<Event> ENCODING_NEG2 = List.of(LIVE, bare(INPUT_DENIED), NEG2_RESULT);
    private static final List<Event> QUOTE_ENTRY = List.of(LIVE, NULL_RESULT);
    private static final List<Event> ENCODING_ENTRY = List.of(LIVE, NEG2_RESULT);
    private static final List<Event> QUOTE_ZERO = List.of(ZERO, NULL_RESULT);
    private static final List<Event> ENCODING_ZERO = List.of(ZERO, NEG2_RESULT);

    private EscapeFaultFixture() {
    }

    static void begin(Operation operation, Fault fault, Throwable original) {
        check(operation != null && fault != null && ACTIVE.get() == null,
            "invalid or nested ESCAPE interval");
        boolean quote = operation != Operation.ENCODING;
        check(!outputFault(fault) || quote, "ESCAPE output control requires a quote");
        check(!allocationDenied(fault) || !quote, "ESCAPE allocation control requires a setter");
        check((fault == Fault.INPUT_PENDING || fault == Fault.OUTPUT_PENDING
            || fault == Fault.ENTRY_PENDING) == (original != null), "wrong ESCAPE pending control");
        ACTIVE.set(new Interval(operation, fault));
        boolean begun = false;
        try {
            begin0(operation.code, fault.code);
            begun = true;
            if (fault.selector != null) {
                LoaderProbe.armFault(TARGET, operation.method, fault.selector, 1, original, "");
            }
        } catch (RuntimeException | Error failure) {
            ACTIVE.remove();
            if (begun) retireFailedInterval(failure);
            throw failure;
        }
    }

    static Receipt end() {
        Interval interval = ACTIVE.get();
        check(interval != null, "no ESCAPE interval on this thread");
        try {
            if (interval.fault().selector != null) {
                try {
                    LoaderProbe.disarmFault();
                } catch (RuntimeException | Error failure) {
                    retireFailedInterval(failure);
                    throw failure;
                }
            }
            return decode(interval, end0());
        } finally {
            ACTIVE.remove();
        }
    }

    private static void retireFailedInterval(Throwable failure) {
        try {
            end0();
        } catch (RuntimeException | Error cleanup) {
            if (cleanup != failure) failure.addSuppressed(cleanup);
        }
    }

    private static Receipt decode(Interval interval, long[] wire) {
        check(wire != null && wire.length >= HEADER + WIDTH
            && wire.length <= HEADER + WIDTH * MAX_EVENTS && (wire.length - HEADER) % WIDTH == 0,
            "bad ESCAPE receipt framing");
        check(wire[0] > 0 && wire[1] == interval.operation().code
            && wire[2] == interval.fault().code && wire[3] == 1 && wire[4] == 0,
            "bad ESCAPE receipt header");
        var events = new ArrayList<Event>((wire.length - HEADER) / WIDTH);
        for (int i = HEADER; i < wire.length; i += WIDTH) {
            long actionCode = wire[i], tokenCode = wire[i + 1];
            check(actionCode >= 1 && actionCode <= ACTIONS.length
                && tokenCode >= 0 && tokenCode < TOKENS.length, "unknown ESCAPE receipt fact");
            Action action = ACTIONS[(int) actionCode - 1];
            Token token = TOKENS[(int) tokenCode];
            check(action.code == actionCode && token.code == tokenCode, "bad ESCAPE wire code");
            events.add(new Event(action, token));
        }
        return new Receipt(interval.operation(), interval.fault(), wire[0], (int) wire[3], events);
    }

    static void validate(Receipt receipt, Operation operation, Fault fault, Expected expected,
                         long previousGeneration) {
        check(receipt != null && operation != null && fault != null && expected != null,
            "missing ESCAPE receipt or expectation");
        check(receipt.operation() == operation && receipt.fault() == fault,
            "wrong ESCAPE operation or fault");
        check(previousGeneration >= 0 && previousGeneration < Long.MAX_VALUE
            && receipt.generation() == previousGeneration + 1, "wrong ESCAPE generation");
        check(receipt.invocations() == 1, "wrong ESCAPE invocation count");
        check(expectedEvents(operation, fault, expected).equals(receipt.events()),
            "wrong ESCAPE ownership sequence");
    }

    private static List<Event> expectedEvents(Operation operation, Fault fault, Expected expected) {
        boolean quote = operation != Operation.ENCODING;
        boolean unarmed = fault == Fault.NONE;
        boolean reportable = unarmed || fault == Fault.REPORT_THROW;
        return switch (expected) {
            case QUOTE_OK -> requireExpected(quote && unarmed, QUOTE_SUCCESS);
            case QUOTE_CONVERSION_FAILED -> requireExpected(quote && outputFault(fault),
                QUOTE_NO_CONVERSION);
            case QUOTE_PROVIDER_NULL -> requireExpected(quote && reportable, QUOTE_NULL);
            case INPUT_FAILED -> requireExpected(fault == Fault.INPUT_PENDING,
                quote ? QUOTE_INPUT_FAILED : ENCODING_INPUT_FAILED);
            case ENCODING_OK -> requireExpected(!quote && unarmed, ENCODING_SUCCESS);
            case ENCODING_REJECTED -> requireExpected(!quote && unarmed, ENCODING_NEG1);
            case ENCODING_DENIED -> requireExpected(!quote && allocationDenied(fault),
                ENCODING_NEG2);
            case ENTRY_REJECTED -> requireExpected(fault == Fault.ENTRY_PENDING,
                quote ? QUOTE_ENTRY : ENCODING_ENTRY);
            case ZERO_REJECTED -> requireExpected(reportable, quote ? QUOTE_ZERO : ENCODING_ZERO);
        };
    }

    private static List<Event> requireExpected(boolean legal, List<Event> events) {
        check(legal, "incompatible ESCAPE operation, fault or expectation");
        return events;
    }

    private static Event bare(Action action) {
        return new Event(action, Token.NONE);
    }

    private static boolean outputFault(Fault fault) {
        return fault == Fault.OUTPUT_NULL || fault == Fault.OUTPUT_PENDING;
    }

    private static boolean allocationDenied(Fault fault) {
        return fault == Fault.ENCODING_ALLOC_DENIED || fault == Fault.ENCODING_ALLOC_DENIED_THROW;
    }

    private static void check(boolean condition, String message) {
        if (!condition) throw new AssertionError(message);
    }

    private static native void begin0(int operation, int fault);
    private static native long[] end0();

    static LoaderProbe.FailureOutcome run(Class<?> probeMain, String conninfo) throws IOException {
        Path base = Path.of(System.getProperty("stuntgres.test.basedir")).toAbsolutePath();
        Path build = Path.of(System.getProperty("stuntgres.test.builddir")).toAbsolutePath();
        String provider = System.getProperty(NativeLoader.TEST_LIBRARY_PROPERTY);
        String prefix = System.getProperty(NativeLoader.TEST_PREFIX_PROPERTY);
        requirePinnedProvider(base, build, provider, prefix);
        Path dir = Files.createTempDirectory("stuntgres-escape-fixture-",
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
                error.addSuppressed(new IOException("retained ESCAPE child workspace: " + dir));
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
            throw new IOException("ESCAPE proof requires the admitted libpq 18.6 provider");
        }
    }

    private static void buildShim(Path base, Path build, Path shim) throws IOException {
        Path dir = shim.getParent();
        Path home = Path.of(System.getProperty("java.home"));
        Path source = base.resolve("src/main/c");
        Path headers = build.resolve("jni");
        Path owner = source.resolve("sjni_escape.c");
        if (!Files.isRegularFile(owner)
                || !Files.isRegularFile(headers.resolve("org_stuntgres_pq_ConnEscape.h"))) {
            throw new IOException("missing actual ESCAPE source or generated JNI header");
        }
        Path companion = dir.resolve("escape-fault-fixture.c");
        try (var resource = EscapeFaultFixture.class.getResourceAsStream(
                companion.getFileName().toString())) {
            if (resource == null) throw new IOException("missing ESCAPE companion resource");
            Files.copy(resource, companion);
        }
        String classpath = System.getProperty("surefire.test.class.path",
            System.getProperty("java.class.path"));
        Path java = base.resolve("src/test/java/org/stuntgres/pq/EscapeFaultFixture.java");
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
        // The renamed bodies retain JNIEXPORT; keep them off the dynamic symbol table.
        Files.writeString(exports, "{ local: escape_fixture_literal_body; "
            + "escape_fixture_identifier_body; escape_fixture_encoding_body; };\n", UTF_8);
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
        command.addAll(List.of("-DESCAPE_FIXTURE_" + mode, "-include", companion.toString(), "-c",
            source.toString(), "-o", object.toString()));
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
            new CompilerCleanup(failure).retire(process, reaped);
        } catch (RuntimeException | Error cleanup) {
            failure.addSuppressed(cleanup);
        }
        throw failure;
    }

    private static final class CompilerFailure extends IOException {
        private static final long serialVersionUID = 1L;

        CompilerFailure(String stage, String diagnosis, Path dir, Throwable cause) {
            super("ESCAPE fixture " + stage + ": " + diagnosis
                + "\nretained ESCAPE compiler workspace: " + dir, cause);
        }
    }

    private static final class CompilerCleanup {
        private final CompilerFailure failure;
        private final long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(5);
        private final ArrayList<ProcessHandle> sample = new ArrayList<>();
        private boolean interrupted;
        private int exits;

        CompilerCleanup(CompilerFailure failure) {
            this.failure = failure;
        }

        void retire(Process process, boolean reaped) {
            boolean complete = false;
            try {
                try (var descendants = process.toHandle().descendants()) {
                    descendants.forEach(sample::add);
                    complete = true;
                } catch (RuntimeException error) {
                    complete = false;
                    note("could not snapshot ESCAPE compiler descendants", error);
                }
                for (ProcessHandle handle : sample) {
                    try {
                        if (!handle.destroyForcibly() && handle.isAlive()) {
                            note("ESCAPE compiler descendant termination was refused", null);
                        }
                    } catch (RuntimeException error) {
                        note("could not signal ESCAPE compiler descendant", error);
                    }
                }
                if (!reaped) {
                    // Give the driver a short opportunity to reap children before killing it.
                    long now = System.nanoTime();
                    long grace = Math.min(deadline - now, TimeUnit.MILLISECONDS.toNanos(500));
                    observe(process, false, now + grace);
                    try {
                        process.destroyForcibly();
                    } catch (RuntimeException error) {
                        note("could not signal direct ESCAPE compiler", error);
                    }
                    reaped = observe(process, true, deadline);
                } else {
                    observe(process, false, deadline);
                }
                note("ESCAPE compiler direct reap: " + (reaped ? "confirmed" : "unconfirmed")
                    + "\nESCAPE compiler sampled exits: " + exits + "/" + sample.size()
                    + " confirmed" + (complete ? "" : " (incomplete snapshot)")
                    + "\nThe descendant snapshot cannot establish full compiler retirement.", null);
            } finally {
                if (interrupted || failure.getCause() instanceof InterruptedException) {
                    Thread.currentThread().interrupt();
                }
            }
        }

        private boolean observe(Process process, boolean awaitDirect, long until) {
            boolean reaped = false;
            for (;;) {
                boolean pending = false;
                for (int i = 0; i < sample.size(); i++) {
                    ProcessHandle handle = sample.get(i);
                    if (handle == null) continue;
                    try {
                        if (handle.isAlive()) {
                            pending = true;
                            continue;
                        }
                        exits++;
                    } catch (RuntimeException error) {
                        note("could not observe ESCAPE compiler descendant exit", error);
                    }
                    sample.set(i, null);
                }
                if (!pending && (!awaitDirect || reaped)) return reaped;
                long remaining = until - System.nanoTime();
                long pause = Math.min(Math.max(remaining, 0), TimeUnit.MILLISECONDS.toNanos(10));
                try {
                    if (awaitDirect && !reaped) {
                        reaped = process.waitFor(pause, TimeUnit.NANOSECONDS);
                    } else if (pause > 0) {
                        TimeUnit.NANOSECONDS.sleep(pause);
                    }
                } catch (InterruptedException error) {
                    if (!interrupted) note("interrupted during ESCAPE compiler cleanup", error);
                    interrupted = true;
                } catch (RuntimeException error) {
                    note("could not confirm direct ESCAPE compiler reap", error);
                    awaitDirect = false;
                }
                if (remaining <= 0) return reaped;
            }
        }

        private void note(String message, Throwable cause) {
            failure.addSuppressed(new IOException(message, cause));
        }
    }
}
