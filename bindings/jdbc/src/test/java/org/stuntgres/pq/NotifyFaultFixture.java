package org.stuntgres.pq;

import static java.nio.charset.StandardCharsets.UTF_8;
import static java.nio.file.LinkOption.NOFOLLOW_LINKS;
import static java.util.concurrent.TimeUnit.NANOSECONDS;
import static java.util.concurrent.TimeUnit.SECONDS;

import java.io.IOException;
import java.lang.ref.Reference;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.PosixFilePermissions;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.TimeoutException;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.TestDatabase;

/** Private child proof at the checked NOTIFY boundary on one real listener. */
final class NotifyFaultFixture {
    private static final String MODE = "stuntgres.test.mode";
    private static final String LEASE = "lease", PROVIDER = "libpq.so.5.18";
    private static final int WIDTH = 4, MAX_STEPS = 24, MAX_EVENTS = 64;
    private static final int CLOCK = 1, CLOCK_FAIL = 2, POLL = 3, DELIVER = 4;
    // Linux poll bits and EINTR, as recorded by the private companion.
    private static final int IN = 1, READY = IN | 8 | 16, EINTR = 4;
    private static final long[] EMPTY_SCRIPT = new long[0];
    private static final Action[] TAGS = Action.values();
    private static volatile Thread owner;
    private static long lastGeneration;

    // The native wire uses these enumerations in declaration order; Action starts at one.
    enum Flow { ENTRY, NOW, QUIET, WAKE, EOF, SCRIPT }
    enum Exit { ARRAY, NULL, PENDING }
    enum Poll { TIMEOUT, INTR, IO, IN, ERR, HUP, READY, NVAL, NVAL_MIX, EMPTY, OUT, IN_OUT }
    enum Mask { IN, ERR, HUP, READY }
    enum Action { I, M, A, F, S, CR, CC, PR, PC, GR, GC, AUX }

    enum Fault {
        NONE(null, 0, false), ENTRY("EntryPending", 1, true),
        ARRAY("NewObjectArray", 1, false), BYTES("NewByteArray", 1, false),
        CTOR2("NewObject", 2, false), CTOR("NewObject", 1, true),
        STORE("SetObjectArrayElement", 1, true), CTOR2_AFTER("NewObject:after", 2, true),
        STORE2_AFTER("SetObjectArrayElement:after", 2, true), REPORT("Throw", 1, false),
        REPORT_PENDING("Throw", 1, true);
        private final String operation;
        private final int occurrence;
        private final boolean pending;
        Fault(String operation, int occurrence, boolean pending) {
            this.operation = operation;
            this.occurrence = occurrence;
            this.pending = pending;
        }
    }

    record Want(Flow flow, Exit exit, int notes) { }
    record Call(List<PqNotification> notes, Throwable thrown, Receipt receipt) { }
    record Event(Action action, long x, long y, long z) { }
    record Receipt(long generation, Flow flow, Exit exit, int count, List<Event> events) {
        Receipt { events = List.copyOf(events); }
    }

    static final class Step {
        private final int tag;
        private final long x, y, z;
        private Step(int tag, long x, long y, long z) {
            this.tag = tag;
            this.x = x;
            this.y = y;
            this.z = z;
        }
        static Step clock(long seconds, long nanos) {
            require(sample(seconds, nanos), "invalid clock sample");
            return new Step(CLOCK, seconds, nanos, 0);
        }
        static Step clockFail() { return new Step(CLOCK_FAIL, 0, 0, 0); }
        static Step poll(int ms, Poll result) {
            require(interval(ms) && result != null, "invalid poll step");
            return new Step(POLL, ms, result.ordinal(), 0);
        }
        static Step deliver(int ms, Mask ready, long atNanos) {
            require(interval(ms) && ready != null && atNanos >= 0, "invalid delivery step");
            return new Step(DELIVER, ms, ready.ordinal(), atNanos);
        }
    }

    private NotifyFaultFixture() { }
    static Call invoke(PqConnection listener, long millis, Want want) throws PqException {
        return invoke(listener, millis, want, Fault.NONE, null);
    }

    static Call invoke(PqConnection listener, long millis, Want want, Fault fault,
            Throwable original, Step... steps) throws PqException {
        proof(owner == Thread.currentThread(), "wrong NOTIFY proof owner");
        require(want != null && want.flow != null && want.exit != null
            && want.notes >= 0 && want.notes <= 2, "invalid expected receipt");
        require(fault != null && fault.pending == (original != null)
            && (fault == Fault.ENTRY) == (want.flow == Flow.ENTRY), "invalid JNI fault pairing");
        require(millis > 0 || want.flow != Flow.QUIET && !realGate(want.flow), "invalid wait");
        long[] script = encode(want.flow, millis, steps);
        List<PqNotification> notes = null;
        Throwable thrown = null;
        boolean abandon = false, returned = false;
        try {
            long generation = begin0(listener.handle(), millis, want.flow.ordinal(),
                want.exit.ordinal(), want.notes, script);
            abandon = true;
            proof(generation == ++lastGeneration && generation > 0, "wrong NOTIFY generation");
            Throwable setup = null;
            try {
                if (fault != Fault.NONE) {
                    LoaderProbe.armFault("org/stuntgres/pq/ConnNotify", "notifies0",
                        fault.operation, fault.occurrence, original, "");
                }
                try {
                    notes = listener.notifies(millis);
                    returned = true;
                } catch (Throwable outcome) {
                    thrown = outcome;
                }
            } catch (RuntimeException | Error failure) {
                setup = failure;
                throw failure;
            } finally {
                if (fault != Fault.NONE) {
                    try {
                        LoaderProbe.disarmFault();
                    } catch (RuntimeException | Error cleanup) {
                        if (setup == null) throw cleanup;
                        suppress(setup, cleanup);
                    }
                }
            }
            abandon = false; // end0 resets even when the native seal rejects the interval.
            Receipt receipt = decode(want, generation, end0(false));
            return new Call(notes, thrown, receipt);
        } catch (RuntimeException | Error failure) {
            if (abandon) {
                try {
                    end0(true);
                } catch (RuntimeException | Error cleanup) {
                    suppress(failure, cleanup);
                }
            }
            if (thrown != null) suppress(failure, thrown);
            else if (returned) suppress(failure, new CompletedCall(notes));
            throw failure;
        } finally {
            Reference.reachabilityFence(listener);
        }
    }

    /** Preserve a normal Java outcome without inspecting or printing it on proof failure. */
    private static final class CompletedCall extends Exception {
        private static final long serialVersionUID = 1L;
        private final transient List<PqNotification> notes;
        CompletedCall(List<PqNotification> notes) {
            super("checked NOTIFY returned normally", null, false, false);
            this.notes = notes;
        }
    }

    static void awaitPoll(long generation) { gate(generation, false); }
    static void sent(long generation) { gate(generation, true); }
    private static void gate(long generation, boolean sent) {
        proof(owner != null && owner != Thread.currentThread() && generation > 0,
            "invalid NOTIFY gate caller");
        gate0(generation, sent);
    }
    private static native long begin0(long handle, long millis, int flow, int exit, int notes,
        long[] script);
    private static native long[] end0(boolean abandon);
    private static native void gate0(long generation, boolean sent);

    private static long[] encode(Flow flow, long millis, Step[] steps) {
        require(steps != null && steps.length <= MAX_STEPS
            && (flow == Flow.SCRIPT || steps.length == 0), "invalid NOTIFY script length");
        long[] out = steps.length == 0 ? EMPTY_SCRIPT : new long[WIDTH * steps.length];
        long sec = 0, ns = 0;
        boolean delivered = false;
        int i = 0;
        for (Step step : steps) {
            require(step != null, "missing NOTIFY script step");
            if (step.tag == CLOCK) {
                require(step.x > sec || step.x == sec && step.y >= ns, "clock steps went back");
                sec = step.x;
                ns = step.y;
            } else if (step.tag == DELIVER) {
                require(!delivered && (step.z == 0 || millis > 0), "invalid delivery schedule");
                delivered = true;
            }
            out[i++] = step.tag;
            out[i++] = step.x;
            out[i++] = step.y;
            out[i++] = step.z;
        }
        return out;
    }

    private static Receipt decode(Want want, long generation, long[] wire) {
        proof(wire != null && wire.length >= WIDTH && wire.length <= WIDTH * (MAX_EVENTS + 1)
            && wire.length % WIDTH == 0, "bad NOTIFY receipt framing");
        proof(wire[0] == generation && wire[1] == want.flow.ordinal()
            && wire[2] == want.exit.ordinal() && wire[3] == want.notes, "bad NOTIFY receipt head");
        boolean scripted = want.flow == Flow.SCRIPT, gated = false, terminal = false;
        int acquired = 0, freed = 0;
        long gateMs = 0;
        Event previous = null;
        var events = new ArrayList<Event>(wire.length / WIDTH - 1);
        for (int i = WIDTH; i < wire.length; i += WIDTH) {
            long tag = wire[i], x = wire[i + 1], y = wire[i + 2], z = wire[i + 3];
            proof(tag >= 1 && tag <= TAGS.length, "unknown NOTIFY event");
            Action action = TAGS[(int) tag - 1], prior = previous == null ? null : previous.action;
            proof(want.flow != Flow.ENTRY && (!terminal || action == Action.F),
                "event after NOTIFY termination");
            boolean valid = switch (action) {
                case I -> (prior == null || eligible(previous)) && (x == 0 || x == 1)
                    && y == 0 && z == 0;
                case A, M -> (prior == Action.I && previous.x == 1 || prior == Action.A)
                    && x == (action == Action.M ? 0 : ++acquired) && acquired <= 2
                    && y == 0 && z == 0;
                case F -> (prior == Action.M || prior == Action.F) && x == ++freed
                    && freed <= acquired && y == 0 && z == 0;
                case S -> waitStep(previous) && x >= Integer.MIN_VALUE && x <= Integer.MAX_VALUE
                    && y == 0 && z == 0;
                case CR, CC -> (action == Action.CC) == scripted && waitStep(previous)
                    && (x == 0 && sample(y, z) || x == -1 && y == 0 && z == 0);
                case PR, PC -> (action == Action.PC) == scripted && pollStep(previous)
                    && interval(x) && pollResult(y, z)
                    && (prior != Action.GR && prior != Action.AUX || x == gateMs);
                case GR -> !gated && realGate(want.flow) && prior == Action.S
                    && x > 0 && interval(x) && y == 0 && z == 0;
                case GC -> !gated && scripted && pollStep(previous) && interval(x)
                    && y >= 0 && z == 0;
                case AUX -> scripted && prior == Action.GC && x > 0 && x <= 2000 && y == 1
                    && pollResult(y, z) && (z & IN) != 0;
            };
            if (!valid) throw new IllegalStateException("bad NOTIFY event: " + action);
            if (action == Action.GR || action == Action.GC) {
                gated = true;
                gateMs = x;
            }
            previous = new Event(action, x, y, z);
            events.add(previous);
            terminal |= switch (action) {
                case I -> x == 0;
                case M -> acquired > 0;
                case S, CR, CC -> x < 0;
                case PR, PC -> !eligible(previous) && !retry(previous);
                default -> false;
            };
        }
        proof(acquired == want.notes && acquired == freed && (!realGate(want.flow) || gated)
            && (want.flow == Flow.ENTRY ? previous == null : previous != null && (terminal
                || previous.action == Action.M || clock(previous))), "incomplete NOTIFY receipt");
        return new Receipt(wire[0], want.flow, want.exit, acquired, events);
    }

    private static boolean realGate(Flow f) { return f == Flow.WAKE || f == Flow.EOF; }
    private static boolean interval(long x) { return x == -1 || x > 0 && x <= Integer.MAX_VALUE; }
    private static boolean sample(long s, long n) { return s >= 0 && n >= 0 && n < 1_000_000_000; }
    private static boolean clock(Event e) { return e.action == Action.CR || e.action == Action.CC; }
    private static boolean poll(Event e) { return e.action == Action.PR || e.action == Action.PC; }
    private static boolean eligible(Event e) {
        return poll(e) && e.y == 1 && e.z != 0 && (e.z & ~READY) == 0;
    }
    private static boolean retry(Event e) {
        return poll(e) && (e.y == 0 || e.y == -1 && e.z == EINTR);
    }
    private static boolean waitStep(Event e) {
        return e != null && (e.action == Action.M || clock(e) || retry(e));
    }
    private static boolean pollStep(Event e) {
        return e != null && (e.action == Action.S || e.action == Action.GR || e.action == Action.AUX
            || clock(e) || retry(e));
    }
    private static boolean pollResult(long rc, long detail) {
        return rc == 0 && detail == 0 || rc == 1 && detail >= 0 && detail <= 0xffff
            || rc == -1 && detail > 0 && detail <= Integer.MAX_VALUE;
    }

    static LoaderProbe.FailureOutcome run(Class<?> main, TestDatabase db) throws IOException {
        String mode = System.getProperty(MODE);
        if (db == null || !("oracle".equals(mode) && db.mode() == Mode.ORACLE
                || "server".equals(mode) && db.mode() == Mode.SERVER)) {
            throw new IOException("NOTIFY proof requires an Oracle or Server test lease");
        }
        Path base = bindingPath("stuntgres.test.basedir");
        Path build = bindingPath("stuntgres.test.builddir");
        String chain = System.getProperty(NativeLoader.TEST_LIBRARY_PROPERTY);
        String prefix = System.getProperty(NativeLoader.TEST_PREFIX_PROPERTY);
        Path lib = build.resolve("libpq18");
        pinned(lib, chain, prefix);
        if (!build.equals(base.resolve("target"))
                || !Files.readString(base.resolve("tools/oracle-image.txt")).strip()
                    .equals(Files.readString(lib.resolve("image.txt")))) {
            throw new IOException("NOTIFY proof requires the binding's pinned libpq image");
        }
        Path dir = Files.createTempDirectory("stuntgres-notify-fixture-",
            PosixFilePermissions.asFileAttribute(PosixFilePermissions.fromString("rwx------")))
            .toAbsolutePath();
        try {
            Path shim = dir.resolve(NativeLoader.SHIM_NAME);
            buildShim(base, build, shim);
            Path lease = Files.createFile(dir.resolve(LEASE),
                PosixFilePermissions.asFileAttribute(PosixFilePermissions.fromString("rw-------")));
            Files.writeString(lease, db.conninfo(), UTF_8);
            var properties = Map.of(NativeLoader.TEST_SHIM_PROPERTY, shim.toString(),
                NativeLoader.TEST_LIBRARY_PROPERTY, chain, NativeLoader.TEST_PREFIX_PROPERTY,
                prefix, MODE, mode);
            var child = LoaderProbe.runWithFaultAgent(main, properties, lease.toString());
            Files.writeString(dir.resolve("child.status"), "exit=%d%n".formatted(child.exitCode()));
            if (child.exitCode() != 0) { // Retain the workspace; retire only an unread lease.
                String note = Files.deleteIfExists(lease) ? "lease removed" : "lease consumed";
                return new LoaderProbe.FailureOutcome(child.exitCode(), child.output()
                    + "\nretained NOTIFY workspace: " + dir + " (" + note + ")\n");
            }
            if (!Files.notExists(lease, NOFOLLOW_LINKS)) {
                throw new IOException("NOTIFY child did not consume the lease");
            }
            LoaderProbe.deleteTree(dir);
            return child;
        } catch (IOException | RuntimeException | Error failure) {
            suppress(failure, new IOException("retained NOTIFY workspace: " + dir));
            throw failure;
        }
    }

    static synchronized String openLease(String[] args) throws IOException, PqException {
        String mode = System.getProperty(MODE);
        if (owner != null || PqLibrary.isLoaded() || args.length != 1
                || !("oracle".equals(mode) || "server".equals(mode))) {
            throw new IOException("NOTIFY child requires one private lease");
        }
        Path lease = Path.of(args[0]), dir = lease.getParent();
        String shim = System.getProperty(NativeLoader.TEST_SHIM_PROPERTY);
        if (!lease.isAbsolute() || !lease.equals(lease.normalize()) || !lease.endsWith(LEASE)
                || !Files.isDirectory(dir, NOFOLLOW_LINKS)
                || !Files.isRegularFile(lease, NOFOLLOW_LINKS)
                || !privateMode(dir, "rwx------") || !privateMode(lease, "rw-------")
                || !Files.getOwner(lease, NOFOLLOW_LINKS)
                    .equals(Files.getOwner(dir, NOFOLLOW_LINKS))
                || !dir.resolve(NativeLoader.SHIM_NAME).toString().equals(shim)
                || !Files.isRegularFile(Path.of(shim), NOFOLLOW_LINKS)) {
            throw new IOException("NOTIFY child rejected the private lease or shim");
        }
        String conninfo;
        try (var input = Files.newInputStream(lease, NOFOLLOW_LINKS)) {
            Files.delete(lease);
            conninfo = new String(input.readAllBytes(), UTF_8);
        }
        String chain = System.getProperty(NativeLoader.TEST_LIBRARY_PROPERTY, "");
        Path provider = Path.of(chain.substring(chain.lastIndexOf(':') + 1));
        pinned(provider.getParent(), chain, System.getProperty(NativeLoader.TEST_PREFIX_PROPERTY));
        NativeLoader.ensureLoaded();
        if (!"PQ".equals(PqLibrary.prefix()) || PqLibrary.libVersion() != 180006
                || !provider.toString().equals(PqLibrary.path())) {
            throw new IOException("NOTIFY child loaded the wrong provider");
        }
        LoaderProbe.disarmFault(); // Restore the original checked JNI table before begin0.
        owner = Thread.currentThread();
        return conninfo;
    }
    private static boolean privateMode(Path path, String mode) throws IOException {
        return PosixFilePermissions.toString(Files.getPosixFilePermissions(path, NOFOLLOW_LINKS))
            .equals(mode);
    }
    private static Path bindingPath(String key) throws IOException {
        String value = System.getProperty(key);
        if (value == null || value.isEmpty()) throw new IOException("missing " + key);
        return Path.of(value).toAbsolutePath().normalize();
    }

    private static void pinned(Path lib, String chain, String prefix) throws IOException {
        if (lib == null || !lib.isAbsolute() || !lib.equals(lib.normalize())
                || !lib.endsWith(Path.of("target", "libpq18")) || !"PQ".equals(prefix)) {
            throw new IOException("NOTIFY proof requires the pinned provider chain");
        }
        var paths = List.of(lib.resolve("liblber-2.5.so.0"), lib.resolve("libldap-2.5.so.0"),
            lib.resolve(PROVIDER));
        if (!String.join(":", paths.stream().map(Path::toString).toList()).equals(chain)
                || !paths.stream().allMatch(p -> Files.isRegularFile(p, NOFOLLOW_LINKS))) {
            throw new IOException("NOTIFY proof requires the pinned provider files");
        }
    }

    private static void buildShim(Path base, Path build, Path shim) throws IOException {
        Path dir = shim.getParent(), home = Path.of(System.getProperty("java.home"));
        Path source = base.resolve("src/main/c"), headers = build.resolve("jni");
        Path companion = dir.resolve("notify-fault-fixture.c"), object = dir.resolve("notify.o");
        try (var in = NotifyFaultFixture.class.getResourceAsStream("notify-fault-fixture.c")) {
            if (in == null) throw new IOException("missing NOTIFY companion resource");
            Files.copy(in, companion);
        }
        String cp = System.getProperty("surefire.test.class.path",
            System.getProperty("java.class.path"));
        Path java = base.resolve("src/test/java/org/stuntgres/pq/NotifyFaultFixture.java");
        compile("javac", List.of(home.resolve("bin/javac").toString(), "--release", "17",
            "-Xlint:all", "-Werror", "-proc:none", "-cp", cp, "-h", dir.toString(),
            "-d", dir.toString(), java.toString()), dir);
        String cc = System.getenv("CC");
        var flags = List.of(cc == null || cc.isEmpty() ? "cc" : cc, "-std=c11", "-D_GNU_SOURCE",
            "-O2", "-g", "-Wall", "-Wextra", "-Werror", "-fPIC", "-fvisibility=hidden",
            "-I" + home.resolve("include"), "-I" + home.resolve("include/linux"),
            "-I" + headers, "-I" + source, "-I" + dir);
        var ownerCommand = new ArrayList<>(flags);
        ownerCommand.addAll(List.of("-DNOTIFY_FIXTURE_OWNER", "-include", companion.toString(),
            "-c", source.resolve("sjni_notify.c").toString(), "-o", object.toString()));
        compile("notify", ownerCommand, dir);
        Path utilObject = dir.resolve("util.o");
        var utilCommand = new ArrayList<>(flags);
        utilCommand.addAll(List.of("-DNOTIFY_FIXTURE_UTIL", "-include", companion.toString(),
            "-c", source.resolve("sjni_util.c").toString(), "-o", utilObject.toString()));
        compile("util", utilCommand, dir);
        Path exports = dir.resolve("fixture.map");
        Files.writeString(exports, "{ local: notify_body; };\n", UTF_8);
        var link = new ArrayList<>(flags);
        link.addAll(List.of("-shared", "-Wl,--no-undefined", "-Wl,--version-script," + exports,
            "-Wl,-soname," + NativeLoader.SHIM_NAME, object.toString(), utilObject.toString(),
            companion.toString()));
        for (String name : List.of("load", "load_broker", "conn", "session", "notice", "result")) {
            link.add(source.resolve("sjni_" + name + ".c").toString());
        }
        link.addAll(List.of("-o", shim.toString(), "-ldl", "-lpthread"));
        compile("link", link, dir);
    }
    private static void compile(String stage, List<String> command, Path dir) throws IOException {
        Path status = dir.resolve(stage + ".status");
        Files.write(dir.resolve(stage + ".argv"), command, UTF_8);
        Process process = null;
        Throwable cause = null;
        String result;
        try {
            process = new ProcessBuilder(command).directory(dir.toFile()).redirectErrorStream(true)
                .redirectOutput(dir.resolve(stage + ".out").toFile()).start();
            result = process.waitFor(120, SECONDS) ? "exit=" + process.exitValue() : "timeout=120s";
        } catch (InterruptedException | IOException | RuntimeException | Error failure) {
            cause = failure;
            result = failure instanceof InterruptedException ? "interrupted" : "exit unobserved";
        }
        var failure = "exit=0".equals(result) ? null
            : new IOException("NOTIFY compiler " + stage + ": " + result, cause);
        try {
            Files.writeString(status, result + "\n", UTF_8);
        } catch (IOException | RuntimeException | Error cleanup) {
            if (failure == null) throw cleanup;
            suppress(failure, cleanup);
        }
        if (failure == null) return;
        try {
            if (process != null) retire(process, failure);
        } catch (RuntimeException | Error cleanup) {
            suppress(failure, cleanup);
        } finally {
            if (cause instanceof InterruptedException) Thread.currentThread().interrupt();
        }
        throw failure;
    }

    private static void retire(Process process, IOException failure) {
        long end = System.nanoTime() + SECONDS.toNanos(5);
        ProcessHandle direct = process.toHandle();
        var owned = new ArrayList<ProcessHandle>();
        try (var descendants = direct.descendants()) {
            descendants.forEach(owned::add);
        } catch (RuntimeException error) {
            suppress(failure, new IOException("incomplete compiler descendant snapshot", error));
        }
        owned.add(direct);
        for (ProcessHandle handle : owned) {
            try {
                if (handle.isAlive() && !handle.destroyForcibly() && handle.isAlive()) {
                    suppress(failure, new IOException("compiler process signal refused"));
                }
            } catch (RuntimeException error) {
                suppress(failure, new IOException("compiler process signal unconfirmed", error));
            }
        }
        for (ProcessHandle handle : owned) {
            try {
                if (handle.isAlive()) {
                    handle.onExit().get(Math.max(0, end - System.nanoTime()), NANOSECONDS);
                }
            } catch (InterruptedException error) {
                Thread.currentThread().interrupt();
                suppress(failure, error);
                break;
            } catch (ExecutionException | TimeoutException | RuntimeException error) {
                suppress(failure, error);
            }
        }
        long alive = owned.stream().filter(ProcessHandle::isAlive).count();
        suppress(failure, new IOException("compiler direct exit observed=" + !process.isAlive()
            + ", sampled processes still alive=" + alive + "; full retirement unproved"));
    }
    private static void require(boolean valid, String message) {
        if (!valid) throw new IllegalArgumentException(message);
    }
    private static void proof(boolean valid, String message) {
        if (!valid) throw new IllegalStateException(message);
    }
    private static void suppress(Throwable a, Throwable b) { if (a != b) a.addSuppressed(b); }
}
