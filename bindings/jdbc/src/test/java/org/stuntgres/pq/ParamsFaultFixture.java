package org.stuntgres.pq;

import static java.nio.charset.StandardCharsets.UTF_8;
import static java.nio.file.LinkOption.NOFOLLOW_LINKS;
import static java.util.concurrent.TimeUnit.SECONDS;
import static org.stuntgres.pq.ParamsFaultFixture.Action.*;
import static org.stuntgres.pq.ParamsFaultFixture.Resource.*;
import static org.stuntgres.pq.ParamsFaultFixture.Scenario.*;

import java.io.IOException;
import java.lang.ref.Reference;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.PosixFilePermissions;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.TimeoutException;
import java.util.function.Consumer;

/** Private child proof of input, result and pending ownership at the actual PARAMS entry. */
final class ParamsFaultFixture {
    private static final String MODE = "stuntgres.test.mode", LEASE = "lease";
    private static final String TARGET = "org/stuntgres/pq/ConnParams", METHOD = "execParams0";
    private static final String MIXED_SQL =
        "SELECT $1::int4+1 AS t,$2::int4+1 AS b,$3::text AS n,$4::text AS e";
    private static final String RESIDUAL = "the native shim failed without an exception";
    private static final int HEADER = 3, WIDTH = 4, MAX_EVENTS = 32, MAX_DETAIL = 4096;
    private static final int CONTROLS = 4, RECOVERIES = 9, ALTERATIONS = 11;
    private static final Action[] ACTIONS = Action.values();
    private static final Resource[] RESOURCES = Resource.values();
    private static final List<Scenario> ORDER = order();

    /** Closed scenarios (ordinal = wire code), each with its one armed agent fault, if any. */
    enum Scenario {
        MIXED, EMPTY, SQL_ERROR, BAD, FIRST_ELEMENT("GetObjectArrayElement", 2),
        SECOND_ELEMENT("GetObjectArrayElement", 6), BYTE_REGION("GetByteArrayRegion:after", 3),
        OID_REGION("GetIntArrayRegion:after", 1), FORMAT_REGION("GetIntArrayRegion:after", 2),
        OOM, REPORT_NULL("FindClass", 1), GUARD_PENDING("EntryPending", 18),
        CONSTRUCT_NULL("NewObject", 1);

        private final String operation;
        private final int occurrence;

        Scenario() { this(null, 0); }
        Scenario(String operation, int occurrence) {
            this.operation = operation;
            this.occurrence = occurrence;
        }
        String sql() { return this == EMPTY ? "" : this == SQL_ERROR ? "SELECT 1/0" : MIXED_SQL; }
        boolean vectors() { return this != EMPTY && this != SQL_ERROR; }
    }

    // Ordinal codes are shared with params-fault-fixture.c.
    enum Action {
        ENTER, ACQUIRE, COPY, FAULT, ALLOC_FAIL, REPORT, DISPATCH, PROVIDER_NULL,
        PROVIDER_RESULT, HELPER_FREE, OWNER_FREE, CONVERT, GUARD, ASSEMBLE, CONSTRUCT, CLEAR,
        PENDING, RETURN
    }
    enum Resource { NONE, SQL, VALUES, LENGTHS, ARENA, OIDS, FORMATS, RESULT }

    record Event(Action action, Resource resource, int token, int detail) { }
    record Receipt(Scenario scenario, long generation, int invocations, List<Event> events) {
        Receipt {
            check(scenario != null && events != null, "null PARAMS receipt facts");
            events = List.copyOf(events);
        }
    }
    private record Call(PqResult result, Throwable thrown, Receipt receipt) { }

    /** The checked owner call under proof: the owning test passes PqConnection::execParams. */
    @FunctionalInterface
    interface CheckedExec {
        PqResult exec(PqConnection owner, String sql, int[] types, byte[][] values, int[] formats)
            throws PqException;
    }

    private ParamsFaultFixture() { }

    /** Child body: consumes the lease, then runs the whole matrix on this platform thread. */
    static void probe(String[] args, CheckedExec exec) throws IOException, PqException {
        String conninfo = openLease(args), phase = "matrix";
        try {
            check(exec != null, "missing checked PARAMS call");
            var receipts = new ArrayList<Receipt>(ORDER.size());
            int recoveries = 0;
            for (Scenario scenario : ORDER) {
                phase = scenario + " #" + (receipts.size() + 1);
                // Accepted generations are consecutive from 1, so the count is the previous one.
                receipts.add(step(exec, conninfo, scenario, receipts.size()));
                if (scenario == MIXED && receipts.size() > CONTROLS) recoveries++;
            }
            phase = "alterations";
            int rejected = alterations(receipts.get(0), receipts.get(ORDER.indexOf(FIRST_ELEMENT)));
            System.out.print(transcript(PqLibrary.prefix(), PqLibrary.libVersion(), receipts,
                recoveries, rejected));
            System.out.flush();
        } catch (Throwable failure) {
            // Only the phase and safe facts: no conninfo, provider text or native addresses.
            throw new AssertionError("PARAMS probe failed at " + phase + ": " + safe(failure));
        }
    }

    /** Requires exit 0 and the complete merged transcript independently expected here. */
    static void verify(LoaderProbe.FailureOutcome outcome) {
        check(outcome != null, "missing PARAMS child outcome");
        var want = new ArrayList<Receipt>(ORDER.size());
        for (Scenario s : ORDER) want.add(new Receipt(s, want.size() + 1, 1, expected(s)));
        String transcript = transcript("PQ", 180006, want, RECOVERIES, ALTERATIONS);
        check(outcome.exitCode() == 0 && transcript.equals(outcome.output()),
            "PARAMS child exited " + outcome.exitCode() + " with an unexpected transcript:\n"
                + outcome.output());
    }

    /** Four controls, then each fault followed by a fresh unarmed MIXED recovery. */
    private static List<Scenario> order() {
        var order = new ArrayList<>(List.of(MIXED, EMPTY, SQL_ERROR, BAD));
        for (Scenario fault : Scenario.values()) {
            if (fault.ordinal() >= CONTROLS) order.addAll(List.of(fault, MIXED));
        }
        return List.copyOf(order);
    }

    /** One fresh owner (BAD: an observed lost victim) for one measured checked call. */
    private static Receipt step(CheckedExec exec, String conninfo, Scenario scenario,
            long previous) throws PqException {
        Throwable original = switch (scenario) {
            case BYTE_REGION -> new PqException(PqException.CALL_FAILED,
                "original PARAMS region fault");
            case FIRST_ELEMENT, SECOND_ELEMENT, OID_REGION, FORMAT_REGION, GUARD_PENDING ->
                new IllegalStateException("original PARAMS " + scenario);
            default -> null;
        };
        Call call;
        try (var owner = PqConnection.connect(conninfo)) {
            if (scenario != BAD) {
                call = measure(exec, owner, scenario, original);
            } else {
                try (var victim = PqConnection.connect(conninfo)) {
                    // The integrated lost-connection sequence; the victim stays owned.
                    PqResult killed = owner.exec("SELECT pg_terminate_backend("
                        + victim.backendPid() + ")");
                    check(killed.status() == ExecStatus.TUPLES_OK && killed.rowCount() == 1
                        && "t".equals(killed.string(0, 0)), "PARAMS victim was not terminated");
                    try {
                        check(victim.exec("SELECT 1").status() == ExecStatus.FATAL_ERROR,
                            "PARAMS victim survived termination");
                    } catch (PqException lost) {
                        check(lost.kind() == PqException.CALL_FAILED, "wrong PARAMS loss kind");
                    }
                    check(victim.status() == ConnStatus.BAD, "PARAMS victim is not BAD");
                    call = measure(exec, victim, scenario, original);
                }
            }
        }
        try {
            validate(call.receipt(), scenario, previous);
            outcome(scenario, call, original);
        } catch (AssertionError failure) {
            if (call.thrown() != null) suppress(failure, call.thrown());
            throw failure;
        }
        return call.receipt();
    }

    /** Admits one native interval for exactly one checked call; disarms before sealing. */
    private static Call measure(CheckedExec exec, PqConnection owner, Scenario scenario,
            Throwable original) throws PqException {
        boolean vectors = scenario.vectors(), open = false, armed = false;
        int[] types = vectors ? new int[] {23, 23, 0, 25} : null;
        int[] formats = vectors ? new int[] {0, 1, 0, 0} : null;
        byte[][] values = vectors
            ? new byte[][] {"41".getBytes(UTF_8), {0, 0, 1, 0}, null, new byte[0]} : new byte[0][];
        PqResult result = null;
        Throwable thrown = null;
        try {
            begin0(scenario.ordinal(), owner.handle());
            open = true;
            if (scenario.operation != null) {
                armed = true; // A failed arm still disarms below.
                LoaderProbe.armFault(TARGET, METHOD, scenario.operation, scenario.occurrence,
                    original, "");
            }
            try {
                result = exec.exec(owner, scenario.sql(), types, values, formats);
            } catch (Throwable outcome) {
                thrown = outcome;
            }
            if (armed) { // Every call outcome is caught above, so this disarm always follows.
                armed = false;
                LoaderProbe.disarmFault();
            }
            open = false; // end0 resets the interval even when the native seal rejects it.
            return new Call(result, thrown, decode(scenario, end0(false)));
        } catch (RuntimeException | Error failure) {
            try {
                if (armed) LoaderProbe.disarmFault();
            } catch (RuntimeException | Error cleanup) {
                suppress(failure, cleanup);
            }
            try {
                if (open) end0(true); // Abandon: no receipt after a failed arm or disarm.
            } catch (RuntimeException | Error cleanup) {
                suppress(failure, cleanup);
            }
            if (thrown != null) suppress(failure, thrown);
            throw failure;
        } finally {
            Reference.reachabilityFence(owner);
        }
    }

    /** The independent Java outcome of each scenario, on Oracle and Server alike. */
    private static void outcome(Scenario scenario, Call call, Throwable original) {
        PqResult r = call.result();
        boolean clean = call.thrown() == null && r != null;
        switch (scenario) {
            case MIXED -> {
                check(clean && r.status() == ExecStatus.TUPLES_OK && r.rowCount() == 1
                    && "SELECT 1".equals(r.commandStatus()) && r.columnCount() == 4,
                    "wrong PARAMS mixed result shape");
                int[] types = {23, 23, 25, 25};
                for (int c = 0; c < types.length; c++) {
                    check("tbne".substring(c, c + 1).equals(r.fieldName(c))
                        && r.typeOid(c) == types[c] && r.format(c) == 0, "wrong PARAMS field");
                }
                check("42".equals(r.string(0, 0)) && "257".equals(r.string(0, 1))
                    && r.isNull(0, 2) && r.string(0, 2) == null && !r.isNull(0, 3)
                    && "".equals(r.string(0, 3)), "wrong PARAMS mixed values");
            }
            case EMPTY -> check(clean && r.status() == ExecStatus.EMPTY_QUERY
                && r.rowCount() == 0 && r.columnCount() == 0 && "".equals(r.commandStatus())
                && "".equals(r.commandTuples()), "wrong PARAMS empty-query result");
            case SQL_ERROR -> check(clean && r.status() == ExecStatus.FATAL_ERROR
                && "22012".equals(r.sqlState())
                && "division by zero".equals(r.errorField(DiagField.MESSAGE_PRIMARY)),
                "wrong PARAMS SQL error result");
            case BAD -> failed(call, PqException.CALL_FAILED,
                "the command failed: no connection to the server");
            case OOM -> failed(call, PqException.OUT_OF_MEMORY,
                "out of memory in the native shim (16 bytes)");
            case REPORT_NULL, CONSTRUCT_NULL -> failed(call, PqException.CALL_FAILED, RESIDUAL);
            default -> check(r == null && original != null && call.thrown() == original,
                "PARAMS lost the original pending throwable");
        }
    }
    private static void failed(Call call, int kind, String message) {
        check(call.result() == null && call.thrown() instanceof PqException failure
            && failure.kind() == kind && message.equals(failure.getMessage()),
            "wrong PARAMS failure, expected: " + message);
    }

    /** Strict detached decode: framing, header and every ordinal and bound of each event. */
    private static Receipt decode(Scenario scenario, long[] wire) {
        check(wire != null && wire.length >= HEADER && wire.length <= HEADER + WIDTH * MAX_EVENTS
            && (wire.length - HEADER) % WIDTH == 0 && wire[0] > 0 && wire[1] == scenario.ordinal()
            && wire[2] >= 0 && wire[2] <= Integer.MAX_VALUE, "bad PARAMS receipt frame");
        var events = new ArrayList<Event>((wire.length - HEADER) / WIDTH);
        for (int i = HEADER; i < wire.length; i += WIDTH) {
            long action = wire[i], resource = wire[i + 1], token = wire[i + 2];
            long detail = wire[i + 3];
            check(action >= 0 && action < ACTIONS.length && resource >= 0
                && resource < RESOURCES.length && token >= 0 && token <= MAX_EVENTS
                && (resource != NONE.ordinal() || token == 0) && detail >= 0
                && detail <= MAX_DETAIL, "unknown PARAMS receipt fact");
            events.add(new Event(ACTIONS[(int) action], RESOURCES[(int) resource], (int) token,
                (int) detail));
        }
        return new Receipt(scenario, wire[0], (int) wire[2], events);
    }

    /** Checks scenario, exact next generation, one actual invocation and the exact ledger. */
    private static void validate(Receipt receipt, Scenario scenario, long previous) {
        check(receipt != null && receipt.scenario() == scenario, "wrong PARAMS scenario");
        check(receipt.generation() == previous + 1, "wrong PARAMS generation");
        check(receipt.invocations() == 1, "wrong PARAMS invocation count");
        check(expected(scenario).equals(receipt.events()), "wrong PARAMS ownership sequence");
    }

    /** Independently composes, from literals, the ordered facts each scenario must produce. */
    private static List<Event> expected(Scenario scenario) {
        var l = new Ledger();
        int sql = scenario.sql().getBytes(UTF_8).length;
        l.bare(ENTER, 0).take(ACQUIRE, SQL, sql + 1);
        if (sql > 0) l.put(COPY, SQL, sql);
        if (!scenario.vectors()) return l.put(DISPATCH, SQL, 0).result(1);
        l.take(ACQUIRE, VALUES, 4).take(ACQUIRE, LENGTHS, 16);
        if (scenario == FIRST_ELEMENT) return l.put(FAULT, VALUES, 1).retire().pending();
        l.take(ACQUIRE, ARENA, 9).put(COPY, ARENA, 2);
        if (scenario == SECOND_ELEMENT) return l.put(FAULT, VALUES, 2).retire().pending();
        l.put(COPY, ARENA, 4);
        if (scenario == BYTE_REGION) return l.put(FAULT, ARENA, 3).retire().pending();
        l.take(ACQUIRE, OIDS, 16).put(COPY, OIDS, 4);
        if (scenario == OID_REGION) return l.put(FAULT, OIDS, 4).retire().pending();
        if (scenario == OOM || scenario == REPORT_NULL) {
            // The format allocation fails unacquired (token 0) after the prior inputs.
            l.put(ALLOC_FAIL, FORMATS, 16).bare(REPORT, scenario == OOM ? 1 : 0).retire();
            return scenario == OOM ? l.pending() : l.bare(RETURN, 0).list();
        }
        l.take(ACQUIRE, FORMATS, 16).put(COPY, FORMATS, 4);
        if (scenario == FORMAT_REGION) return l.put(FAULT, FORMATS, 5).retire().pending();
        l.put(DISPATCH, SQL, 4);
        return switch (scenario) {
            case BAD -> l.bare(PROVIDER_NULL, 0).retire().bare(CONVERT, 0).bare(GUARD, 0)
                .bare(REPORT, 1).pending();
            case GUARD_PENDING -> l.take(PROVIDER_RESULT, RESULT, 0).retire()
                .put(CONVERT, RESULT, 0).put(GUARD, RESULT, 1).put(CLEAR, RESULT, 0).pending();
            case CONSTRUCT_NULL -> l.result(0);
            default -> l.result(1);
        };
    }

    /** Symbolic tokens: each real acquisition takes the next interval-wide number from 1. */
    private static final class Ledger {
        private static final List<Resource> RETIRE =
            List.of(OIDS, VALUES, LENGTHS, FORMATS, ARENA, SQL);
        private final List<Event> events = new ArrayList<>();
        private final int[] tokens = new int[RESOURCES.length];
        private int next;

        Ledger bare(Action action, int detail) { return put(action, NONE, detail); }
        Ledger put(Action action, Resource resource, int detail) {
            events.add(new Event(action, resource, tokens[resource.ordinal()], detail));
            return this;
        }
        Ledger take(Action action, Resource resource, int detail) {
            tokens[resource.ordinal()] = ++next;
            return put(action, resource, detail);
        }
        /** Completed owner frees of the actual acquisitions only, in owner order. */
        Ledger retire() {
            for (Resource r : RETIRE) if (tokens[r.ordinal()] != 0) put(OWNER_FREE, r, 0);
            return this;
        }
        List<Event> pending() { return bare(PENDING, 0).bare(RETURN, 0).list(); }
        /** Actual result, retirement, clean conversion, constructor q and matching clear. */
        List<Event> result(int q) {
            return take(PROVIDER_RESULT, RESULT, 0).retire().put(CONVERT, RESULT, 0)
                .put(GUARD, RESULT, 0).put(ASSEMBLE, RESULT, 0).put(CONSTRUCT, RESULT, q)
                .put(CLEAR, RESULT, 0).bare(RETURN, q).list();
        }
        List<Event> list() { return List.copyOf(events); }
    }

    /** Eleven single alterations of actual receipts (no extra measured calls) must fail. */
    private static int alterations(Receipt mixed, Receipt fault) {
        List<Event> e = mixed.events();
        int dispatch = find(e, DISPATCH, SQL), free = find(e, OWNER_FREE, OIDS);
        int sqlFree = find(e, OWNER_FREE, SQL), values = find(e, ACQUIRE, VALUES);
        int clear = find(e, CLEAR, RESULT), assemble = find(e, ASSEMBLE, RESULT);
        int returned = find(e, RETURN, NONE), retire = find(fault.events(), OWNER_FREE, VALUES);
        Event wrongToken = new Event(OWNER_FREE, SQL, e.get(values).token(), 0);
        long before = mixed.generation() - 1;
        int rejected = 0;
        for (Receipt altered : List.of(edit(mixed, l -> l.remove(free)),
                edit(mixed, l -> l.add(clear, l.get(clear))),
                edit(mixed, l -> l.set(sqlFree, wrongToken)),
                edit(mixed, l -> l.add(dispatch, l.remove(free))),
                edit(mixed, l -> l.add(assemble, l.remove(clear))),
                new Receipt(MIXED, mixed.generation(), 2, e),
                edit(mixed, l -> l.set(returned, new Event(RETURN, NONE, 0, 0))),
                edit(mixed, l -> l.remove(clear)),
                new Receipt(EMPTY, mixed.generation(), mixed.invocations(), e))) {
            rejected += rejects(altered, MIXED, before);
        }
        rejected += rejects(edit(fault, l -> l.add(retire, e.get(dispatch))), fault.scenario(),
            fault.generation() - 1);
        rejected += rejects(mixed, MIXED, mixed.generation()); // replay of an accepted generation
        validate(mixed, MIXED, before); // the actual receipts stay immutable and valid
        validate(fault, fault.scenario(), fault.generation() - 1);
        check(rejected == ALTERATIONS, "wrong PARAMS alteration count");
        return rejected;
    }
    private static Receipt edit(Receipt receipt, Consumer<List<Event>> change) {
        var events = new ArrayList<>(receipt.events());
        change.accept(events);
        return new Receipt(receipt.scenario(), receipt.generation(), receipt.invocations(),
            events);
    }
    private static int rejects(Receipt altered, Scenario scenario, long previous) {
        try {
            validate(altered, scenario, previous);
        } catch (AssertionError rejected) {
            return 1;
        }
        throw new AssertionError("an altered PARAMS receipt was accepted");
    }
    private static int find(List<Event> events, Action action, Resource resource) {
        for (int i = 0; i < events.size(); i++) {
            if (events.get(i).action() == action && events.get(i).resource() == resource) return i;
        }
        throw new AssertionError("PARAMS receipt lacks " + action + " " + resource);
    }

    /** The canonical bounded transcript: provider and mode facts, receipts and counts. */
    private static String transcript(String prefix, int version, List<Receipt> receipts,
            int recoveries, int rejected) {
        var out = new StringBuilder("params provider=" + prefix + " version=" + version
            + " mode=" + System.getProperty(MODE) + "\n");
        for (Receipt r : receipts) {
            out.append("receipt " + r.generation() + " " + r.scenario() + " calls="
                + r.invocations() + "\n");
            for (Event e : r.events()) {
                out.append("  " + e.action() + " " + e.resource() + " " + e.token() + " "
                    + e.detail() + "\n");
            }
        }
        return out.append("params receipts=" + receipts.size() + " recoveries=" + recoveries
            + " rejected=" + rejected + "\n").toString();
    }


    /** Class names, PqException kinds and the fixture's own literal assertion messages. */
    private static String safe(Throwable t) {
        var out = new StringBuilder(t.getClass().getName());
        if (t instanceof PqException p) out.append(" kind ").append(p.kind());
        if (t instanceof AssertionError) out.append(": ").append(t.getMessage());
        for (Throwable other : t.getSuppressed()) out.append("; ").append(other.getClass());
        return out.toString();
    }
    private static void check(boolean condition, String message) {
        if (!condition) throw new AssertionError(message);
    }
    private static void suppress(Throwable a, Throwable b) { if (a != b) a.addSuppressed(b); }
    private static native void begin0(int scenario, long handle);
    private static native long[] end0(boolean abandon);

    static LoaderProbe.FailureOutcome run(Class<?> probeMain, String conninfo) throws IOException {
        String mode = System.getProperty(MODE);
        String baseDir = System.getProperty("stuntgres.test.basedir");
        String buildDir = System.getProperty("stuntgres.test.builddir");
        if (probeMain == null || conninfo == null || baseDir == null || buildDir == null
                || !("oracle".equals(mode) || "server".equals(mode))) {
            throw new IOException("PARAMS proof admits only an Oracle or Server binding test run");
        }
        Path base = Path.of(baseDir).toAbsolutePath().normalize();
        Path build = Path.of(buildDir).toAbsolutePath().normalize(), lib = build.resolve("libpq18");
        // The exact absolute dependency-first libpq 18.6 chain of regular files, prefix PQ.
        var pinned = List.of(lib.resolve("liblber-2.5.so.0"), lib.resolve("libldap-2.5.so.0"),
            lib.resolve("libpq.so.5.18"));
        String chain = System.getProperty(NativeLoader.TEST_LIBRARY_PROPERTY);
        String prefix = System.getProperty(NativeLoader.TEST_PREFIX_PROPERTY);
        if (!build.equals(base.resolve("target")) || !"PQ".equals(prefix)
                || !String.join(":", pinned.stream().map(Path::toString).toList()).equals(chain)
                || !pinned.stream().allMatch(path -> Files.isRegularFile(path, NOFOLLOW_LINKS))
                || !Files.readString(base.resolve("tools/oracle-image.txt")).strip()
                    .equals(Files.readString(lib.resolve("image.txt")))) {
            throw new IOException("PARAMS proof requires the binding's pinned libpq 18.6 chain");
        }
        Path dir = Files.createTempDirectory("stuntgres-params-fixture-",
            PosixFilePermissions.asFileAttribute(PosixFilePermissions.fromString("rwx------")))
            .toAbsolutePath();
        Path lease = dir.resolve(LEASE);
        try {
            Path shim = dir.resolve(NativeLoader.SHIM_NAME);
            buildShim(base, build, shim); // Compile before any credential is written.
            Files.createFile(lease,
                PosixFilePermissions.asFileAttribute(PosixFilePermissions.fromString("rw-------")));
            Files.writeString(lease, conninfo, UTF_8);
            var child = LoaderProbe.runWithFaultAgent(probeMain, Map.of(
                NativeLoader.TEST_SHIM_PROPERTY, shim.toString(),
                NativeLoader.TEST_LIBRARY_PROPERTY, chain,
                NativeLoader.TEST_PREFIX_PROPERTY, prefix, MODE, mode), lease.toString());
            if (child.exitCode() != 0) { // Retain the workspace; retire only an unread lease.
                String note = Files.deleteIfExists(lease) ? "lease removed" : "lease consumed";
                return new LoaderProbe.FailureOutcome(child.exitCode(), child.output()
                    + "\nretained PARAMS workspace: " + dir + " (" + note + ")\n");
            }
            if (!Files.notExists(lease, NOFOLLOW_LINKS)) {
                throw new IOException("PARAMS child did not consume the lease");
            }
            LoaderProbe.deleteTree(dir);
            return child;
        } catch (IOException | RuntimeException | Error failure) {
            try {
                Files.deleteIfExists(lease); // Credential hygiene only; child custody is unproven.
            } catch (IOException | RuntimeException cleanup) {
                suppress(failure, cleanup);
            }
            suppress(failure, new IOException("retained PARAMS workspace: " + dir));
            throw failure;
        }
    }

    /** Opens, unlinks, then reads the one-shot lease before the ordinary loader runs. */
    private static String openLease(String[] args) throws IOException, PqException {
        Path lease = args == null || args.length != 1 ? null : Path.of(args[0]);
        String shim = System.getProperty(NativeLoader.TEST_SHIM_PROPERTY, "");
        // The shim path is the parent's absolute workspace, so its sibling pins the lease path.
        if (PqLibrary.isLoaded() || lease == null || !lease.endsWith(LEASE)
                || !Files.isRegularFile(lease, NOFOLLOW_LINKS)
                || !lease.resolveSibling(NativeLoader.SHIM_NAME).toString().equals(shim)) {
            throw new IOException("PARAMS child requires one private lease beside its shim");
        }
        String conninfo;
        try (var input = Files.newInputStream(lease, NOFOLLOW_LINKS)) {
            Files.delete(lease);
            conninfo = new String(input.readAllBytes(), UTF_8);
        }
        String chain = System.getProperty(NativeLoader.TEST_LIBRARY_PROPERTY, "");
        Path provider = Path.of(chain.substring(chain.lastIndexOf(':') + 1));
        NativeLoader.ensureLoaded();
        if (!"PQ".equals(PqLibrary.prefix()) || PqLibrary.libVersion() != 180006
                || !provider.toString().equals(PqLibrary.path())) {
            throw new IOException("PARAMS child loaded the wrong provider");
        }
        LoaderProbe.disarmFault(); // Restore the original checked JNI table before begin0.
        return conninfo;
    }

    /** The exact owner, shipped converter and utility as three observed objects, one link. */
    private static void buildShim(Path base, Path build, Path shim) throws IOException {
        Path dir = shim.getParent(), home = Path.of(System.getProperty("java.home"));
        Path source = base.resolve("src/main/c"), headers = build.resolve("jni");
        if (!Files.isRegularFile(source.resolve("sjni_params.c"))
                || !Files.isRegularFile(headers.resolve("org_stuntgres_pq_ConnParams.h"))) {
            throw new IOException("missing actual PARAMS owner source or generated JNI header");
        }
        Path companion = dir.resolve("params-fault-fixture.c");
        try (var in = ParamsFaultFixture.class.getResourceAsStream("params-fault-fixture.c")) {
            if (in == null) throw new IOException("missing PARAMS companion resource");
            Files.copy(in, companion);
        }
        String cp = System.getProperty("surefire.test.class.path",
            System.getProperty("java.class.path"));
        Path java = base.resolve("src/test/java/org/stuntgres/pq/ParamsFaultFixture.java");
        compile("javac", List.of(home.resolve("bin/javac").toString(), "--release", "17",
            "-Xlint:all", "-Werror", "-proc:none", "-cp", cp, "-h", dir.toString(),
            "-d", dir.toString(), java.toString()), dir);
        String cc = System.getenv("CC");
        var flags = List.of(cc == null || cc.isEmpty() ? "cc" : cc, "-std=c11", "-D_GNU_SOURCE",
            "-O2", "-g", "-Wall", "-Wextra", "-Werror", "-fPIC", "-fvisibility=hidden",
            "-I" + home.resolve("include"), "-I" + home.resolve("include/linux"),
            "-I" + headers, "-I" + source, "-I" + dir);
        Path exports = dir.resolve("fixture.map");
        // The renamed body retains its source JNIEXPORT; keep it off the dynamic table.
        Files.writeString(exports, "{ local: params_fixture_body; };\n", UTF_8);
        var link = new ArrayList<>(flags);
        link.addAll(List.of("-shared", "-Wl,--no-undefined",
            "-Wl,-soname," + NativeLoader.SHIM_NAME, "-Wl,--version-script," + exports));
        for (String name : List.of("params", "result", "util")) {
            String mode = name.equals("params") ? "OWNER" : name.equals("util") ? "UTIL" : "RESULT";
            var command = new ArrayList<>(flags);
            command.addAll(List.of("-DPARAMS_FIXTURE_" + mode, "-include", companion.toString(),
                "-c", source.resolve("sjni_" + name + ".c").toString(), "-o", name + ".o"));
            compile(name, command, dir);
            link.add(dir.resolve(name + ".o").toString());
        }
        link.add(companion.toString());
        for (String name : List.of("load", "load_broker", "conn", "notice", "session")) {
            link.add(source.resolve("sjni_" + name + ".c").toString());
        }
        link.addAll(List.of("-o", shim.toString(), "-ldl", "-lpthread"));
        compile("link", link, dir);
    }

    /**
     * One owned compiler step in dir, bounded at 120 s. On failure it signals only the direct
     * compiler and its sampled descendants, observes their exits for at most 5 s and keeps dir.
     */
    private static void compile(String stage, List<String> command, Path dir) throws IOException {
        Process process = new ProcessBuilder(command).directory(dir.toFile())
            .redirectErrorStream(true).redirectOutput(dir.resolve(stage + ".out").toFile()).start();
        String result;
        try {
            result = process.waitFor(120, SECONDS) ? "exit " + process.exitValue() : "timeout";
        } catch (InterruptedException interrupted) {
            Thread.currentThread().interrupt();
            result = "interrupted";
        }
        if (result.equals("exit 0")) return;
        var owned = new ArrayList<ProcessHandle>();
        try (var descendants = process.descendants()) {
            descendants.forEach(owned::add);
        }
        owned.add(process.toHandle());
        owned.forEach(ProcessHandle::destroyForcibly);
        try {
            CompletableFuture.allOf(owned.stream().map(ProcessHandle::onExit)
                .toArray(CompletableFuture<?>[]::new)).get(5, SECONDS);
        } catch (InterruptedException interrupted) {
            Thread.currentThread().interrupt();
        } catch (ExecutionException | TimeoutException unconfirmed) {
            // Counted below: a sampled process still alive leaves retirement unproven.
        }
        long alive = owned.stream().filter(ProcessHandle::isAlive).count();
        throw new IOException("PARAMS compiler " + stage + ": " + result + " (see " + stage
            + ".out); sampled processes still alive: " + alive + "/" + owned.size()
            + ", full retirement unproved; retained workspace: " + dir);
    }
}
