package org.stuntgres.pq;

import static java.nio.charset.StandardCharsets.UTF_8;
import static java.nio.file.LinkOption.NOFOLLOW_LINKS;
import static java.util.concurrent.TimeUnit.SECONDS;
import static org.stuntgres.pq.PreparedFaultFixture.Action.*;
import static org.stuntgres.pq.PreparedFaultFixture.Entry.*;
import static org.stuntgres.pq.PreparedFaultFixture.Kind.*;
import static org.stuntgres.pq.PreparedFaultFixture.Resource.*;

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

/** Private child proof of input, result and pending ownership at the four PREPARED entries. */
final class PreparedFaultFixture {
    private static final String MODE = "stuntgres.test.mode", LEASE = "lease";
    private static final String TARGET = "org/stuntgres/pq/ConnPrepared", NAME_TEXT = "sg_prep";
    private static final String MIXED_SQL =
        "SELECT $1::int4+1 AS t,$2::int4+1 AS b,$3::text AS n,$4::text AS e";
    private static final String RESIDUAL = "the native shim failed without an exception";
    private static final String MISSING = "prepared statement \"sg_prep\" does not exist";
    private static final int[] OIDS = {23, 23, 25, 25};
    private static final int HEADER = 4, WIDTH = 4, MAX_EVENTS = 32, MAX_DETAIL = 4096;
    private static final int RECOVERIES = 14, ALTERATIONS = 12;
    private static final Action[] ACTIONS = Action.values();
    private static final Resource[] RESOURCES = Resource.values();
    private static final Entry[] ENTRIES = Entry.values();
    private static final Kind[] KINDS = Kind.values();
    private static final List<Scenario> ORDER = order();

    /** The four checked entries, with the source-derived ExceptionCheck index of each guard. */
    enum Entry {
        PREPARE("prepare0", 10), EXEC("execPrepared0", 16), DESCRIBE("describePrepared0", 5),
        CLOSE("closePrepared0", 5);

        private final String method;
        private final int guard;

        Entry(String method, int guard) {
            this.method = method;
            this.guard = guard;
        }
    }

    /** Closed outcome kinds; INPUT exists only for prepare (types) and execute (values). */
    enum Kind { OK, DIAG, BAD, REPORT_NULL, CONSTRUCT_NULL, GUARD_PENDING, INPUT }

    /** One closed scenario (code = wire value), with its one armed agent fault, if any. */
    record Scenario(Entry entry, Kind kind) {
        int code() { return entry.ordinal() * KINDS.length + kind.ordinal(); }
        boolean injected() { return kind.ordinal() >= REPORT_NULL.ordinal(); }
        String operation() {
            return switch (kind) {
                case REPORT_NULL -> "FindClass";
                case CONSTRUCT_NULL -> "NewObject";
                case GUARD_PENDING -> "EntryPending";
                case INPUT -> entry == PREPARE ? "GetIntArrayRegion:after"
                    : "GetByteArrayRegion:after";
                default -> null;
            };
        }
        /** The types region is prepare's first; the binary value is execute's third copy. */
        int occurrence() {
            return kind == GUARD_PENDING ? entry.guard : kind == INPUT && entry == EXEC ? 3 : 1;
        }
        /** Whether the measured owner first holds sg_prep through the ordinary prepare path. */
        boolean setup() {
            return kind != BAD && kind != REPORT_NULL && (entry == PREPARE) == (kind == DIAG);
        }
        @Override public String toString() { return entry + "_" + kind; }
    }

    // Ordinal codes are shared with prepared-fault-fixture.c.
    enum Action {
        ENTER, ACQUIRE, COPY, FAULT, REPORT, DISPATCH, PROVIDER_NULL, PROVIDER_RESULT,
        HELPER_FREE, OWNER_FREE, CONVERT, GUARD, ASSEMBLE, CONSTRUCT, CLEAR, PENDING, RETURN
    }
    enum Resource { NONE, NAME, SQL, TYPES, VALUES, LENGTHS, ARENA, FORMATS, RESULT }

    record Event(Action action, Resource resource, int token, int detail) { }
    record Receipt(Scenario scenario, long generation, int invocations, List<Event> events) {
        Receipt {
            check(scenario != null && events != null, "null PREPARED receipt facts");
            events = List.copyOf(events);
        }
    }
    private record Call(PqResult result, Throwable thrown, Receipt receipt) { }

    /** The checked owner calls under proof: the owning test passes the PqConnection methods. */
    @FunctionalInterface
    interface CheckedPrepare {
        PqResult prepare(PqConnection owner, String name, String sql, int[] types)
            throws PqException;
    }
    @FunctionalInterface
    interface CheckedExec {
        PqResult exec(PqConnection owner, String name, byte[][] values, int[] formats)
            throws PqException;
    }
    @FunctionalInterface
    interface CheckedNamed {
        PqResult call(PqConnection owner, String name) throws PqException;
    }
    private record Calls(CheckedPrepare prepare, CheckedExec exec, CheckedNamed describe,
            CheckedNamed close) { }

    private PreparedFaultFixture() { }

    /** Child body: consumes the lease, then runs the whole matrix on this platform thread. */
    static void probe(String[] args, CheckedPrepare prepare, CheckedExec exec,
            CheckedNamed describe, CheckedNamed close) throws IOException, PqException {
        String conninfo = openLease(args), phase = "matrix";
        try {
            check(prepare != null && exec != null && describe != null && close != null,
                "missing checked PREPARED call");
            check(PqLibrary.hasFeature(Feature.CLOSE_PREPARED), "PREPARED lacks closePrepared");
            var calls = new Calls(prepare, exec, describe, close);
            var receipts = new ArrayList<Receipt>(ORDER.size());
            int recoveries = 0;
            for (Scenario scenario : ORDER) {
                phase = scenario + " #" + (receipts.size() + 1);
                // Accepted generations are consecutive from 1, so the count is the previous one.
                receipts.add(step(calls, conninfo, scenario, receipts.size()));
                if (scenario.kind() == OK && receipts.size() > 1
                        && ORDER.get(receipts.size() - 2).injected()) recoveries++;
            }
            phase = "alterations";
            int rejected = alterations(receipts.get(ORDER.indexOf(new Scenario(EXEC, OK))),
                receipts.get(ORDER.indexOf(new Scenario(EXEC, INPUT))));
            System.out.print(transcript(PqLibrary.prefix(), PqLibrary.libVersion(), receipts,
                recoveries, rejected));
            System.out.flush();
        } catch (Throwable failure) {
            // Only the phase and safe facts: no conninfo, provider text or native addresses.
            throw new AssertionError("PREPARED probe failed at " + phase + ": " + safe(failure));
        }
    }

    /** Requires exit 0 and the complete merged transcript independently expected here. */
    static void verify(LoaderProbe.FailureOutcome outcome) {
        check(outcome != null, "missing PREPARED child outcome");
        var want = new ArrayList<Receipt>(ORDER.size());
        for (Scenario s : ORDER) want.add(new Receipt(s, want.size() + 1, 1, expected(s)));
        String transcript = transcript("PQ", 180006, want, RECOVERIES, ALTERATIONS);
        check(outcome.exitCode() == 0 && transcript.equals(outcome.output()),
            "PREPARED child exited " + outcome.exitCode() + " with an unexpected transcript:\n"
                + outcome.output());
    }

    /** Per entry: success, diagnostic and lost-connection controls, then each injected fault
     *  followed by a fresh unarmed recovery of the same entry. */
    private static List<Scenario> order() {
        var order = new ArrayList<Scenario>();
        for (Entry entry : ENTRIES) {
            for (Kind kind : KINDS) {
                if (kind == INPUT && (entry == DESCRIBE || entry == CLOSE)) continue;
                var scenario = new Scenario(entry, kind);
                order.add(scenario);
                if (scenario.injected()) order.add(new Scenario(entry, OK));
            }
        }
        return List.copyOf(order);
    }

    /** One fresh owner (BAD kinds: an observed lost victim) for one measured checked call. */
    private static Receipt step(Calls calls, String conninfo, Scenario scenario, long previous)
            throws PqException {
        Throwable original = switch (scenario.kind()) {
            case INPUT -> scenario.entry() == EXEC
                ? new PqException(PqException.CALL_FAILED, "original PREPARED region fault")
                : new IllegalStateException("original " + scenario);
            case GUARD_PENDING -> new IllegalStateException("original " + scenario);
            default -> null;
        };
        Call call;
        try (var owner = PqConnection.connect(conninfo)) {
            if (scenario.kind() != BAD && scenario.kind() != REPORT_NULL) {
                if (scenario.setup()) {
                    PqResult held = calls.prepare().prepare(owner, NAME_TEXT, MIXED_SQL, OIDS);
                    check(held.status() == ExecStatus.COMMAND_OK, "PREPARED setup failed");
                }
                call = measure(calls, owner, scenario, original);
                if (scenario.kind() == OK && scenario.entry() == PREPARE) {
                    described(calls.describe().call(owner, NAME_TEXT)); // the provider kept it
                } else if (scenario.kind() == OK && scenario.entry() == CLOSE) {
                    diagnostic(calls.describe().call(owner, NAME_TEXT), "26000", MISSING);
                }
            } else {
                try (var victim = PqConnection.connect(conninfo)) {
                    // The integrated lost-connection sequence; the victim stays owned.
                    PqResult killed = owner.exec("SELECT pg_terminate_backend("
                        + victim.backendPid() + ")");
                    check(killed.status() == ExecStatus.TUPLES_OK && killed.rowCount() == 1
                        && "t".equals(killed.string(0, 0)), "PREPARED victim was not terminated");
                    try {
                        check(victim.exec("SELECT 1").status() == ExecStatus.FATAL_ERROR,
                            "PREPARED victim survived termination");
                    } catch (PqException lost) {
                        check(lost.kind() == PqException.CALL_FAILED, "wrong PREPARED loss kind");
                    }
                    check(victim.status() == ConnStatus.BAD, "PREPARED victim is not BAD");
                    call = measure(calls, victim, scenario, original);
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
    private static Call measure(Calls calls, PqConnection owner, Scenario scenario,
            Throwable original) throws PqException {
        boolean open = false, armed = false;
        PqResult result = null;
        Throwable thrown = null;
        try {
            begin0(scenario.code(), scenario.entry().ordinal(), owner.handle());
            open = true;
            if (scenario.operation() != null) {
                armed = true; // A failed arm still disarms below.
                LoaderProbe.armFault(TARGET, scenario.entry().method, scenario.operation(),
                    scenario.occurrence(), original, "");
            }
            try {
                result = invoke(calls, owner, scenario.entry());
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

    /** The one measured checked call: fixed name, SQL, requested types and mixed values. */
    private static PqResult invoke(Calls calls, PqConnection owner, Entry entry)
            throws PqException {
        return switch (entry) {
            case PREPARE -> calls.prepare().prepare(owner, NAME_TEXT, MIXED_SQL, OIDS.clone());
            case EXEC -> calls.exec().exec(owner, NAME_TEXT,
                new byte[][] {"41".getBytes(UTF_8), {0, 0, 1, 0}, null, new byte[0]},
                new int[] {0, 1, 0, 0});
            case DESCRIBE -> calls.describe().call(owner, NAME_TEXT);
            case CLOSE -> calls.close().call(owner, NAME_TEXT);
        };
    }

    /** The independent Java outcome of each scenario, on Oracle and Server alike. */
    private static void outcome(Scenario scenario, Call call, Throwable original) {
        PqResult r = call.result();
        boolean clean = call.thrown() == null && r != null;
        switch (scenario.kind()) {
            case OK -> {
                check(clean, "PREPARED success did not return a result");
                switch (scenario.entry()) {
                    case PREPARE, CLOSE -> command(r);
                    case EXEC -> mixed(r);
                    case DESCRIBE -> described(r);
                }
            }
            case DIAG -> {
                check(clean, "PREPARED diagnostic did not return a result");
                switch (scenario.entry()) {
                    case PREPARE -> diagnostic(r, "42P05",
                        "prepared statement \"sg_prep\" already exists");
                    case EXEC, DESCRIBE -> diagnostic(r, "26000", MISSING);
                    case CLOSE -> command(r); // closing an unknown name is not an error
                }
            }
            case BAD -> failed(call, "the command failed: no connection to the server");
            case REPORT_NULL, CONSTRUCT_NULL -> failed(call, RESIDUAL);
            default -> check(r == null && original != null && call.thrown() == original,
                "PREPARED lost the original pending throwable");
        }
    }
    private static void command(PqResult r) {
        check(r.status() == ExecStatus.COMMAND_OK && r.rowCount() == 0 && r.columnCount() == 0
            && "".equals(r.commandStatus()), "wrong PREPARED command result");
    }
    private static void fields(PqResult r) {
        check(r.columnCount() == OIDS.length, "wrong PREPARED field count");
        for (int c = 0; c < OIDS.length; c++) {
            check("tbne".substring(c, c + 1).equals(r.fieldName(c)) && r.typeOid(c) == OIDS[c]
                && r.format(c) == 0, "wrong PREPARED field");
        }
    }
    private static void mixed(PqResult r) {
        check(r.status() == ExecStatus.TUPLES_OK && r.rowCount() == 1
            && "SELECT 1".equals(r.commandStatus()), "wrong PREPARED execute result shape");
        fields(r);
        check("42".equals(r.string(0, 0)) && "257".equals(r.string(0, 1)) && r.isNull(0, 2)
            && r.string(0, 2) == null && !r.isNull(0, 3) && "".equals(r.string(0, 3)),
            "wrong PREPARED execute values");
    }
    private static void described(PqResult r) {
        check(r.status() == ExecStatus.COMMAND_OK && r.rowCount() == 0
            && r.parameterCount() == OIDS.length, "wrong PREPARED description shape");
        fields(r);
        for (int i = 0; i < OIDS.length; i++) {
            check(r.parameterType(i) == OIDS[i], "wrong PREPARED parameter type");
        }
    }
    private static void diagnostic(PqResult r, String state, String message) {
        check(r.status() == ExecStatus.FATAL_ERROR && state.equals(r.sqlState())
            && message.equals(r.errorField(DiagField.MESSAGE_PRIMARY)),
            "wrong PREPARED diagnostic, expected: " + message);
    }
    private static void failed(Call call, String message) {
        check(call.result() == null && call.thrown() instanceof PqException failure
            && failure.kind() == PqException.CALL_FAILED && message.equals(failure.getMessage()),
            "wrong PREPARED failure, expected: " + message);
    }

    /** Strict detached decode: framing, header and every ordinal and bound of each event. */
    private static Receipt decode(Scenario scenario, long[] wire) {
        check(wire != null && wire.length >= HEADER && wire.length <= HEADER + WIDTH * MAX_EVENTS
            && (wire.length - HEADER) % WIDTH == 0 && wire[0] > 0 && wire[1] == scenario.code()
            && wire[2] == scenario.entry().ordinal() && wire[3] >= 0
            && wire[3] <= Integer.MAX_VALUE, "bad PREPARED receipt frame");
        var events = new ArrayList<Event>((wire.length - HEADER) / WIDTH);
        for (int i = HEADER; i < wire.length; i += WIDTH) {
            long action = wire[i], resource = wire[i + 1], token = wire[i + 2];
            long detail = wire[i + 3];
            check(action >= 0 && action < ACTIONS.length && resource >= 0
                && resource < RESOURCES.length && token >= 0 && token <= MAX_EVENTS
                && (resource != NONE.ordinal() || token == 0) && detail >= 0
                && detail <= MAX_DETAIL, "unknown PREPARED receipt fact");
            events.add(new Event(ACTIONS[(int) action], RESOURCES[(int) resource], (int) token,
                (int) detail));
        }
        return new Receipt(scenario, wire[0], (int) wire[3], events);
    }

    /** Checks scenario, exact next generation, one actual invocation and the exact ledger. */
    private static void validate(Receipt receipt, Scenario scenario, long previous) {
        check(receipt != null && receipt.scenario().equals(scenario), "wrong PREPARED scenario");
        check(receipt.generation() == previous + 1, "wrong PREPARED generation");
        check(receipt.invocations() == 1, "wrong PREPARED invocation count");
        check(expected(scenario).equals(receipt.events()), "wrong PREPARED ownership sequence");
    }

    /** Independently composes, from literals, the ordered facts each scenario must produce. */
    private static List<Event> expected(Scenario scenario) {
        var l = new Ledger();
        Entry entry = scenario.entry();
        Kind kind = scenario.kind();
        l.bare(ENTER, entry.ordinal()).take(ACQUIRE, NAME, NAME_TEXT.length() + 1)
            .put(COPY, NAME, NAME_TEXT.length());
        List<Resource> helper = List.of(), owner = List.of(NAME);
        switch (entry) {
            case PREPARE -> {
                int sql = MIXED_SQL.getBytes(UTF_8).length;
                l.take(ACQUIRE, SQL, sql + 1).put(COPY, SQL, sql).take(ACQUIRE, TYPES, 16)
                    .put(COPY, TYPES, 4);
                // The failure label frees types first; the success path frees them last.
                if (kind == INPUT) {
                    return l.put(FAULT, TYPES, 0).free(List.of(), List.of(TYPES, NAME, SQL))
                        .pending();
                }
                owner = List.of(NAME, SQL, TYPES);
                l.put(DISPATCH, NAME, 4);
            }
            case EXEC -> {
                l.take(ACQUIRE, VALUES, 4).take(ACQUIRE, LENGTHS, 16).take(ACQUIRE, ARENA, 9)
                    .put(COPY, ARENA, 2).put(COPY, ARENA, 4);
                if (kind == INPUT) { // The helper retires the partial set, then the caller.
                    return l.put(FAULT, ARENA, 0).free(List.of(VALUES, LENGTHS, ARENA), owner)
                        .pending();
                }
                l.take(ACQUIRE, FORMATS, 16).put(COPY, FORMATS, 4).put(DISPATCH, NAME, 4);
                helper = List.of(VALUES, LENGTHS, FORMATS, ARENA);
            }
            default -> l.put(DISPATCH, NAME, 0);
        }
        return switch (kind) {
            case BAD, REPORT_NULL -> {
                l.bare(PROVIDER_NULL, 0).free(helper, owner).bare(CONVERT, 0).bare(GUARD, 0);
                yield kind == BAD ? l.bare(REPORT, 1).pending() : l.bare(REPORT, 0).returned(0);
            }
            case GUARD_PENDING -> l.take(PROVIDER_RESULT, RESULT, 0).free(helper, owner)
                .put(CONVERT, RESULT, 0).put(GUARD, RESULT, 1).put(CLEAR, RESULT, 0).pending();
            case CONSTRUCT_NULL -> l.result(helper, owner, 0);
            default -> l.result(helper, owner, 1);
        };
    }

    /** Symbolic tokens: each real acquisition takes the next interval-wide number from 1. */
    private static final class Ledger {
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
        /** Completed frees of the actual acquisitions: sjni_params_free's, then the owner's. */
        Ledger free(List<Resource> helper, List<Resource> owner) {
            for (Resource r : helper) put(HELPER_FREE, r, 0);
            for (Resource r : owner) put(OWNER_FREE, r, 0);
            return this;
        }
        List<Event> returned(int q) { return bare(RETURN, q).list(); }
        List<Event> pending() { return bare(PENDING, 0).returned(0); }
        /** Actual result, retirement, clean conversion, constructor q and matching clear. */
        List<Event> result(List<Resource> helper, List<Resource> owner, int q) {
            return take(PROVIDER_RESULT, RESULT, 0).free(helper, owner).put(CONVERT, RESULT, 0)
                .put(GUARD, RESULT, 0).put(ASSEMBLE, RESULT, 0).put(CONSTRUCT, RESULT, q)
                .put(CLEAR, RESULT, 0).returned(q);
        }
        List<Event> list() { return List.copyOf(events); }
    }

    /** Twelve single alterations of actual receipts (no extra measured calls) must fail. */
    private static int alterations(Receipt exec, Receipt fault) {
        List<Event> e = exec.events();
        int dispatch = find(e, DISPATCH, NAME), free = find(e, HELPER_FREE, VALUES);
        int nameFree = find(e, OWNER_FREE, NAME), values = find(e, ACQUIRE, VALUES);
        int clear = find(e, CLEAR, RESULT), assemble = find(e, ASSEMBLE, RESULT);
        int returned = find(e, RETURN, NONE), retire = find(fault.events(), HELPER_FREE, VALUES);
        Event wrongToken = new Event(OWNER_FREE, NAME, e.get(values).token(), 0);
        Event wrongResource = new Event(HELPER_FREE, LENGTHS, e.get(free).token(), 0);
        Scenario ok = exec.scenario();
        long before = exec.generation() - 1;
        int rejected = 0;
        for (Receipt altered : List.of(edit(exec, l -> l.remove(free)),
                edit(exec, l -> l.add(clear, l.get(clear))),
                edit(exec, l -> l.set(nameFree, wrongToken)),
                edit(exec, l -> l.set(free, wrongResource)),
                edit(exec, l -> l.add(dispatch, l.remove(free))),
                edit(exec, l -> l.add(assemble, l.remove(clear))),
                new Receipt(ok, exec.generation(), 2, e),
                edit(exec, l -> l.set(returned, new Event(RETURN, NONE, 0, 0))),
                edit(exec, l -> l.remove(clear)),
                new Receipt(new Scenario(DESCRIBE, OK), exec.generation(), 1, e))) {
            rejected += rejects(altered, ok, before);
        }
        rejected += rejects(edit(fault, l -> l.add(retire, e.get(dispatch))), fault.scenario(),
            fault.generation() - 1);
        rejected += rejects(exec, ok, exec.generation()); // replay of an accepted generation
        validate(exec, ok, before); // the actual receipts stay immutable and valid
        validate(fault, fault.scenario(), fault.generation() - 1);
        check(rejected == ALTERATIONS, "wrong PREPARED alteration count");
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
        throw new AssertionError("an altered PREPARED receipt was accepted");
    }
    private static int find(List<Event> events, Action action, Resource resource) {
        for (int i = 0; i < events.size(); i++) {
            if (events.get(i).action() == action && events.get(i).resource() == resource) return i;
        }
        throw new AssertionError("PREPARED receipt lacks " + action + " " + resource);
    }

    /** The canonical bounded transcript: provider and mode facts, receipts and counts. */
    private static String transcript(String prefix, int version, List<Receipt> receipts,
            int recoveries, int rejected) {
        var out = new StringBuilder("prepared provider=" + prefix + " version=" + version
            + " mode=" + System.getProperty(MODE) + "\n");
        for (Receipt r : receipts) {
            out.append("receipt " + r.generation() + " " + r.scenario() + " calls="
                + r.invocations() + "\n");
            for (Event e : r.events()) {
                out.append("  " + e.action() + " " + e.resource() + " " + e.token() + " "
                    + e.detail() + "\n");
            }
        }
        return out.append("prepared receipts=" + receipts.size() + " recoveries=" + recoveries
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
    private static native void begin0(int scenario, int entry, long handle);
    private static native long[] end0(boolean abandon);

    static LoaderProbe.FailureOutcome run(Class<?> probeMain, String conninfo) throws IOException {
        String mode = System.getProperty(MODE);
        String baseDir = System.getProperty("stuntgres.test.basedir");
        String buildDir = System.getProperty("stuntgres.test.builddir");
        if (probeMain == null || conninfo == null || baseDir == null || buildDir == null
                || !("oracle".equals(mode) || "server".equals(mode))) {
            throw new IOException("PREPARED proof admits only an Oracle or Server binding run");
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
            throw new IOException("PREPARED proof requires the binding's pinned libpq 18.6 chain");
        }
        Path dir = Files.createTempDirectory("stuntgres-prepared-fixture-",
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
                    + "\nretained PREPARED workspace: " + dir + " (" + note + ")\n");
            }
            if (!Files.notExists(lease, NOFOLLOW_LINKS)) {
                throw new IOException("PREPARED child did not consume the lease");
            }
            LoaderProbe.deleteTree(dir);
            return child;
        } catch (IOException | RuntimeException | Error failure) {
            try {
                Files.deleteIfExists(lease); // Credential hygiene only; child custody is unproven.
            } catch (IOException | RuntimeException cleanup) {
                suppress(failure, cleanup);
            }
            suppress(failure, new IOException("retained PREPARED workspace: " + dir));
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
            throw new IOException("PREPARED child requires one private lease beside its shim");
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
            throw new IOException("PREPARED child loaded the wrong provider");
        }
        LoaderProbe.disarmFault(); // Restore the original checked JNI table before begin0.
        return conninfo;
    }

    /** The exact owner, loader, shipped converter and utility as four observed objects. */
    private static void buildShim(Path base, Path build, Path shim) throws IOException {
        Path dir = shim.getParent(), home = Path.of(System.getProperty("java.home"));
        Path source = base.resolve("src/main/c"), headers = build.resolve("jni");
        if (!Files.isRegularFile(source.resolve("sjni_prepared.c"))
                || !Files.isRegularFile(headers.resolve("org_stuntgres_pq_ConnPrepared.h"))) {
            throw new IOException("missing actual PREPARED owner source or generated JNI header");
        }
        Path companion = dir.resolve("prepared-fault-fixture.c");
        try (var in = PreparedFaultFixture.class.getResourceAsStream("prepared-fault-fixture.c")) {
            if (in == null) throw new IOException("missing PREPARED companion resource");
            Files.copy(in, companion);
        }
        String cp = System.getProperty("surefire.test.class.path",
            System.getProperty("java.class.path"));
        Path java = base.resolve("src/test/java/org/stuntgres/pq/PreparedFaultFixture.java");
        compile("javac", List.of(home.resolve("bin/javac").toString(), "--release", "17",
            "-Xlint:all", "-Werror", "-proc:none", "-cp", cp, "-h", dir.toString(),
            "-d", dir.toString(), java.toString()), dir);
        String cc = System.getenv("CC");
        var flags = List.of(cc == null || cc.isEmpty() ? "cc" : cc, "-std=c11", "-D_GNU_SOURCE",
            "-O2", "-g", "-Wall", "-Wextra", "-Werror", "-fPIC", "-fvisibility=hidden",
            "-I" + home.resolve("include"), "-I" + home.resolve("include/linux"),
            "-I" + headers, "-I" + source, "-I" + dir);
        Path exports = dir.resolve("fixture.map");
        // The renamed bodies retain their source JNIEXPORT; keep them off the dynamic table.
        Files.writeString(exports, "{ local: prepared_fixture_prepare; prepared_fixture_exec; "
            + "prepared_fixture_describe; prepared_fixture_close; };\n", UTF_8);
        var link = new ArrayList<>(flags);
        link.addAll(List.of("-shared", "-Wl,--no-undefined",
            "-Wl,-soname," + NativeLoader.SHIM_NAME, "-Wl,--version-script," + exports));
        for (String object : List.of("prepared OWNER", "params PARAMS", "result RESULT",
                "util UTIL")) {
            String name = object.substring(0, object.indexOf(' '));
            var command = new ArrayList<>(flags);
            command.addAll(List.of("-DPREPARED_FIXTURE_" + object.substring(name.length() + 1),
                "-include", companion.toString(), "-c",
                source.resolve("sjni_" + name + ".c").toString(), "-o", name + ".o"));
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
        throw new IOException("PREPARED compiler " + stage + ": " + result + " (see " + stage
            + ".out); sampled processes still alive: " + alive + "/" + owned.size()
            + ", full retirement unproved; retained workspace: " + dir);
    }
}
