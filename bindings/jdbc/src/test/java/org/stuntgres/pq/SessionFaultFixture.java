package org.stuntgres.pq;

import static java.nio.charset.StandardCharsets.UTF_8;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.PosixFilePermissions;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.TimeUnit;

/** Child-only ownership proof for the actual SESSION boundary. */
final class SessionFaultFixture {
    private static final String TARGET = "org/stuntgres/pq/ConnSession";
    private static final String PARAMETER = "parameterStatus0";
    private static final ThreadLocal<Scenario> ACTIVE = new ThreadLocal<>();

    enum Scenario {
        KNOWN(), ABSENT(), INPUT_PENDING("GetByteArrayRegion:after", "NewByteArray"),
        OUTPUT_NULL("NewByteArray", "FindClass"),
        OUTPUT_PENDING("SetByteArrayRegion:after", "FindClass"),
        ZERO_REPORT(), ZERO_THROW("Throw", ""), ZERO_SCALAR_THROW("Throw", "");

        private final String operation;
        private final String tripwire;

        Scenario() {
            this(null, null);
        }

        Scenario(String operation, String tripwire) {
            this.operation = operation;
            this.tripwire = tripwire;
        }

        int invocations() {
            return this == ZERO_SCALAR_THROW ? 0 : 1;
        }
    }

    // The ordinal codes are shared with the companion's fixed wire format.
    enum Action { ENTER, ACQUIRE, PRESENT, ABSENT, HELPER_FREE, OWNER_FREE, CONVERT, RETURN }
    enum Token { NONE, NAME }
    enum Reference { CREATE, STORE, DELETE }
    record Event(Action action, Token token) { }
    record Receipt(Scenario scenario, long generation, int invocations, List<Event> events,
                   List<Reference> references) {
        Receipt {
            check(scenario != null, "null SESSION receipt scenario");
            try {
                events = List.copyOf(events);
                references = List.copyOf(references);
            } catch (NullPointerException invalid) {
                throw new AssertionError("null SESSION receipt facts", invalid);
            }
        }
    }

    private static final Action[] ACTIONS = Action.values();
    private static final Token[] TOKENS = Token.values();
    private static final List<Reference> REFERENCES =
        List.of(Reference.CREATE, Reference.STORE, Reference.DELETE);
    private static final Event ENTER = new Event(Action.ENTER, Token.NONE);
    private static final Event ACQUIRE = new Event(Action.ACQUIRE, Token.NAME);
    private static final Event OWNER_FREE = new Event(Action.OWNER_FREE, Token.NAME);
    private static final Event RETURN = new Event(Action.RETURN, Token.NONE);
    private static final List<Event> KNOWN = List.of(ENTER, ACQUIRE,
        new Event(Action.PRESENT, Token.NONE), OWNER_FREE, new Event(Action.CONVERT, Token.NONE),
        RETURN);
    private static final List<Event> ABSENT = List.of(ENTER, ACQUIRE,
        new Event(Action.ABSENT, Token.NONE), OWNER_FREE, RETURN);
    private static final List<Event> INPUT_PENDING = List.of(ENTER, ACQUIRE,
        new Event(Action.HELPER_FREE, Token.NAME), RETURN);
    private static final List<Event> ZERO_PARAMETER = List.of(ENTER, RETURN);

    private SessionFaultFixture() {
    }

    static void begin(Scenario scenario, Throwable original) {
        check(scenario != null && ACTIVE.get() == null, "invalid or nested SESSION interval");
        check((scenario == Scenario.INPUT_PENDING || scenario == Scenario.OUTPUT_PENDING)
            == (original != null), "wrong SESSION pending control");
        ACTIVE.set(scenario);
        boolean begun = false;
        try {
            begin0(scenario.invocations());
            begun = true;
            if (scenario.operation != null) {
                String method = scenario == Scenario.ZERO_SCALAR_THROW ? "transactionStatus0"
                    : PARAMETER;
                LoaderProbe.armFault(TARGET, method, scenario.operation, 1, original,
                    scenario.tripwire);
            }
        } catch (RuntimeException | Error failure) {
            ACTIVE.remove();
            if (begun) closeFailedInterval(failure);
            throw failure;
        }
    }

    static Receipt end() {
        Scenario scenario = ACTIVE.get();
        check(scenario != null, "no SESSION interval on this thread");
        try {
            int refs;
            try {
                refs = scenario.operation == null ? 0 : disarmSessionFault0();
            } catch (RuntimeException | Error failure) {
                closeFailedInterval(failure);
                throw failure;
            }
            return decode(scenario, end0(), refs);
        } finally {
            ACTIVE.remove();
        }
    }

    private static void closeFailedInterval(Throwable failure) {
        try {
            end0();
        } catch (RuntimeException | Error cleanup) {
            if (cleanup != failure) failure.addSuppressed(cleanup);
        }
    }

    private static Receipt decode(Scenario scenario, long[] wire, int refs) {
        check(wire != null && wire.length >= 2 && wire.length <= 14 && wire.length % 2 == 0,
            "bad SESSION receipt framing");
        check(wire[0] > 0 && (wire[1] == 0 || wire[1] == 1), "bad SESSION receipt header");
        check(refs == 0 || refs == 7, "bad SESSION JNI reference facts");
        var events = new ArrayList<Event>((wire.length - 2) / 2);
        for (int i = 2; i < wire.length; i += 2) {
            long action = wire[i], token = wire[i + 1];
            check(action >= 0 && action < ACTIONS.length && token >= 0 && token < TOKENS.length,
                "unknown SESSION receipt fact");
            events.add(new Event(ACTIONS[(int) action], TOKENS[(int) token]));
        }
        return new Receipt(scenario, wire[0], (int) wire[1], events,
            refs == 0 ? List.of() : REFERENCES);
    }

    static void validate(Receipt receipt, Scenario scenario, long previousGeneration) {
        check(receipt != null && scenario != null, "missing SESSION receipt or scenario");
        check(receipt.scenario() == scenario, "wrong SESSION scenario");
        check(previousGeneration >= 0 && previousGeneration < Long.MAX_VALUE
            && receipt.generation() == previousGeneration + 1, "wrong SESSION generation");
        check(receipt.invocations() == scenario.invocations(), "wrong SESSION invocation count");
        List<Event> expected = switch (scenario) {
            case KNOWN, OUTPUT_NULL, OUTPUT_PENDING -> KNOWN;
            case ABSENT -> ABSENT;
            case INPUT_PENDING -> INPUT_PENDING;
            case ZERO_REPORT, ZERO_THROW -> ZERO_PARAMETER;
            case ZERO_SCALAR_THROW -> List.of();
        };
        check(expected.equals(receipt.events()), "wrong SESSION name ownership sequence");
        List<Reference> references = scenario == Scenario.OUTPUT_PENDING ? REFERENCES : List.of();
        check(references.equals(receipt.references()), "wrong SESSION JNI reference sequence");
    }

    private static void check(boolean condition, String message) {
        if (!condition) throw new AssertionError(message);
    }

    private static native void begin0(int invocations);
    private static native long[] end0();
    private static native int disarmSessionFault0();

    static LoaderProbe.FailureOutcome run(Class<?> probeMain, String conninfo) throws IOException {
        Path base = Path.of(System.getProperty("stuntgres.test.basedir")).toAbsolutePath();
        Path build = Path.of(System.getProperty("stuntgres.test.builddir")).toAbsolutePath();
        String provider = System.getProperty(NativeLoader.TEST_LIBRARY_PROPERTY);
        String prefix = System.getProperty(NativeLoader.TEST_PREFIX_PROPERTY);
        requirePinnedProvider(base, build, provider, prefix);
        Path dir = Files.createTempDirectory("stuntgres-session-fixture-",
            PosixFilePermissions.asFileAttribute(PosixFilePermissions.fromString("rwx------")))
            .toAbsolutePath();
        Throwable failure = null;
        try {
            Path shim = dir.resolve("libstuntgres_jni.so");
            buildShim(base, build, shim);
            Path lease = Files.createFile(dir.resolve("lease"),
                PosixFilePermissions.asFileAttribute(PosixFilePermissions.fromString("rw-------")));
            Files.writeString(lease, conninfo);
            return LoaderProbe.runWithFaultAgent(probeMain, Map.of(
                NativeLoader.TEST_SHIM_PROPERTY, shim.toString(),
                NativeLoader.TEST_LIBRARY_PROPERTY, provider,
                NativeLoader.TEST_PREFIX_PROPERTY, prefix), lease.toString());
        } catch (IOException | RuntimeException | Error error) {
            failure = error;
            throw error;
        } finally {
            if (!(failure instanceof CompilerFailure)) {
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
            throw new IOException("SESSION proof requires the admitted libpq 18.6 provider");
        }
    }

    private static void buildShim(Path base, Path build, Path shim) throws IOException {
        Path dir = shim.getParent();
        Path home = Path.of(System.getProperty("java.home"));
        Path source = base.resolve("src/main/c");
        Path headers = build.resolve("jni");
        Path owner = source.resolve("sjni_session.c");
        if (!Files.isRegularFile(owner)
                || !Files.isRegularFile(headers.resolve("org_stuntgres_pq_ConnSession.h"))) {
            throw new IOException("missing actual SESSION source or generated JNI header");
        }
        Path companion = dir.resolve("session-fault-fixture.c");
        try (var resource = SessionFaultFixture.class.getResourceAsStream(companion.getFileName()
                .toString())) {
            if (resource == null) throw new IOException("missing SESSION companion resource");
            Files.copy(resource, companion);
        }
        Path output = dir.resolve("compiler.out");
        String classpath = System.getProperty("surefire.test.class.path",
            System.getProperty("java.class.path"));
        Path java = base.resolve("src/test/java/org/stuntgres/pq/SessionFaultFixture.java");
        compile(List.of(home.resolve("bin/javac").toString(), "--release", "17", "-Xlint:all",
            "-Werror", "-proc:none", "-cp", classpath, "-h", dir.toString(), "-d", dir.toString(),
            java.toString()), output);

        String cc = System.getenv("CC");
        List<String> flags = List.of(cc == null || cc.isEmpty() ? "cc" : cc, "-std=c11",
            "-D_GNU_SOURCE", "-O2", "-g", "-Wall", "-Wextra", "-Werror", "-fPIC",
            "-fvisibility=hidden", "-I" + home.resolve("include"),
            "-I" + home.resolve("include/linux"), "-I" + headers, "-I" + source, "-I" + dir);
        Path utilObject = dir.resolve("util.o"), ownerObject = dir.resolve("owner.o");
        compileObject(flags, "SESSION_FIXTURE_UTIL", companion, source.resolve("sjni_util.c"),
            utilObject, output);
        compileObject(flags, "SESSION_FIXTURE_OWNER", companion, owner, ownerObject, output);
        Path exports = dir.resolve("fixture.map");
        // The renamed actual body retains its source's JNIEXPORT attribute.
        Files.writeString(exports, "{ local: session_fixture_parameter_body; };\n");
        var link = new ArrayList<>(flags);
        link.addAll(List.of("-shared", "-Wl,--no-undefined", "-Wl,-soname,libstuntgres_jni.so",
            "-Wl,--version-script," + exports, utilObject.toString(), ownerObject.toString(),
            companion.toString(), source.resolve("sjni_load.c").toString(),
            source.resolve("sjni_load_broker.c").toString(),
            source.resolve("sjni_conn.c").toString(), source.resolve("sjni_notice.c").toString(),
            "-o", shim.toString(), "-ldl", "-lpthread"));
        compile(link, output);
    }

    private static void compileObject(List<String> flags, String define, Path companion,
            Path source, Path object, Path output) throws IOException {
        var command = new ArrayList<>(flags);
        command.addAll(List.of("-D" + define, "-include", companion.toString(), "-c",
            source.toString(), "-o", object.toString()));
        compile(command, output);
    }

    private static void compile(List<String> command, Path output) throws IOException {
        Process process = new ProcessBuilder(command).redirectErrorStream(true)
            .redirectOutput(output.toFile()).start();
        boolean reaped = false;
        InterruptedException interruption = null;
        String diagnosis;
        try {
            reaped = process.waitFor(120, TimeUnit.SECONDS);
            if (reaped) {
                int status = process.exitValue();
                if (status == 0) return;
                diagnosis = "SESSION fixture compiler exited " + status + " (see compiler.out)";
            } else {
                diagnosis = "SESSION fixture compiler timed out";
            }
        } catch (InterruptedException error) {
            interruption = error;
            diagnosis = "interrupted while building SESSION fixture";
        }
        // Do not read compiler.out on abort: unsampled children may still be writing to it.
        var failure = new CompilerFailure(diagnosis, output.getParent(), interruption);
        new CompilerCleanup(failure).retire(process, reaped);
        throw failure;
    }

    private static final class CompilerFailure extends IOException {
        private static final long serialVersionUID = 1L;

        CompilerFailure(String diagnosis, Path workspace, InterruptedException cause) {
            super(diagnosis + "\nretained SESSION compiler workspace: " + workspace, cause);
        }
    }

    private static final class CompilerCleanup {
        private final CompilerFailure failure;
        private final long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(5);
        private boolean interrupted;
        private int exits;

        CompilerCleanup(CompilerFailure failure) {
            this.failure = failure;
        }

        void retire(Process process, boolean reaped) {
            var sample = new ArrayList<ProcessHandle>();
            boolean complete = false;
            try {
                try (var descendants = process.toHandle().descendants()) {
                    descendants.forEach(sample::add);
                    complete = true;
                } catch (RuntimeException error) {
                    complete = false;
                    note("could not snapshot SESSION compiler descendants", error);
                }
                for (ProcessHandle handle : sample) {
                    try {
                        if (!handle.destroyForcibly() && handle.isAlive()) {
                            note("SESSION compiler descendant termination was refused", null);
                        }
                    } catch (RuntimeException error) {
                        note("could not signal SESSION compiler descendant", error);
                    }
                }
                if (!reaped) {
                    // A short grace lets the driver reap killed children before it is killed.
                    long now = System.nanoTime();
                    long grace = Math.min(deadline - now, TimeUnit.MILLISECONDS.toNanos(500));
                    observe(process, sample, false, now + grace);
                    try {
                        process.destroyForcibly();
                    } catch (RuntimeException error) {
                        note("could not signal direct SESSION compiler", error);
                    }
                    reaped = observe(process, sample, true, deadline);
                } else {
                    observe(process, sample, false, deadline);
                }
                note("SESSION compiler direct reap: " + (reaped ? "confirmed" : "unconfirmed")
                    + "\nSESSION compiler sampled exits: " + exits + "/" + sample.size()
                    + " confirmed" + (complete ? "" : " (incomplete snapshot)")
                    + "\nThe descendant snapshot cannot establish full compiler retirement.", null);
            } finally {
                if (interrupted || failure.getCause() instanceof InterruptedException) {
                    Thread.currentThread().interrupt();
                }
            }
        }

        private boolean observe(Process process, ArrayList<ProcessHandle> sample,
                boolean awaitDirect, long until) {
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
                        note("could not observe SESSION compiler descendant exit", error);
                    }
                    sample.set(i, null);
                }
                if (!pending && (!awaitDirect || reaped)) return reaped;
                long remaining = until - System.nanoTime();
                try {
                    long pause = Math.min(Math.max(remaining, 0),
                        TimeUnit.MILLISECONDS.toNanos(10));
                    if (awaitDirect && !reaped) {
                        reaped = process.waitFor(pause, TimeUnit.NANOSECONDS);
                    } else if (pause > 0) {
                        TimeUnit.NANOSECONDS.sleep(pause);
                    }
                } catch (InterruptedException error) {
                    if (!interrupted) note("interrupted during SESSION compiler cleanup", error);
                    interrupted = true;
                } catch (RuntimeException error) {
                    note("could not confirm direct SESSION compiler reap", error);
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
