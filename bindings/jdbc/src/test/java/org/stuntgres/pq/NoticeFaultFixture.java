package org.stuntgres.pq;

import static java.nio.charset.StandardCharsets.UTF_8;
import static java.nio.file.LinkOption.NOFOLLOW_LINKS;
import static org.stuntgres.pq.PqException.CALL_FAILED;
import static org.stuntgres.pq.PqException.CLOSED;

import java.io.IOException;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.PosixFilePermissions;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HexFormat;
import java.util.List;
import java.util.Map;
import java.util.concurrent.TimeUnit;
import java.util.regex.Pattern;

/** Private child proof of actual notice allocation, drain, and discard ownership. */
final class NoticeFaultFixture {
    private static final String MODE = "stuntgres.test.mode";
    private static final String TARGET = "org/stuntgres/pq/ConnNotices";
    private static final String DRAIN = "drainNotices0";
    private static final String DRAIN_EXPORT = "Java_org_stuntgres_pq_ConnNotices_drainNotices0";
    private static final String CONTROL = "Java_org_stuntgres_pq_NoticeFaultFixture_";
    private static final String COMPANION = "notice-fault-fixture.c";
    private static final String OWNER_HEADER = "org_stuntgres_pq_ConnNotices.h";
    private static final String PROOF = "child-proof.txt";
    private static final String CLOSED_TEXT = "the connection is closed";
    private static final String RESIDUAL = "the native shim failed without an exception";
    private static final String THREE = "DO $$ BEGIN RAISE NOTICE 'proof-one'; "
        + "RAISE NOTICE 'proof-two'; RAISE NOTICE 'proof-three'; END $$";
    private static final String ONE = "DO $$ BEGIN RAISE NOTICE 'healthy'; END $$";
    private static final String OTHER = "DO $$ BEGIN RAISE NOTICE 'proof-other'; END $$";
    private static final List<String> FULL = List.of("proof-one", "proof-two", "proof-three");
    private static final List<String> SUFFIX = List.of("proof-two", "proof-three");
    private static final int HEADER = 3;
    private static final Pattern FUNCTION = Pattern.compile("(?m)^[0-9a-f]+ <([^>]+)>:$");

    // Codes are shared with the companion, not derived from Java notice contents.
    private enum Action { ALLOC, DRAIN_FREE, DISCARD_FREE }

    private record Node(int id, long handle, String owner) { }
    private record Call(Object value, Throwable error) { }

    private static final class ProofFailure extends AssertionError {
        private static final long serialVersionUID = 1L;
        ProofFailure(String detail) { super(detail); }
    }

    private static final class UncertainProcess extends IOException {
        private static final long serialVersionUID = 1L;
        UncertainProcess(String stage, Path dir, Throwable cause) {
            super(stage + ": retirement not established; retained private workspace " + dir, cause);
        }
    }

    @FunctionalInterface
    private interface Invocation { Object run() throws Throwable; }

    private final String conninfo;
    private final Method take = ConnNotices.class.getMethod("takeNotices");
    private final StringBuilder report;
    private final int[] totals = new int[3];
    private int nextId = 1;
    private int followups;
    private NoticeFaultFixture(String conninfo, StringBuilder report) throws NoSuchMethodException {
        this.conninfo = conninfo;
        this.report = report;
    }

    /** Runs the fixed proof with the ordinary agent launcher and optional private evidence. */
    static void run(String conninfo, Path evidenceDir) throws IOException {
        String mode = System.getProperty(MODE);
        Path base = absoluteProperty("stuntgres.test.basedir").toRealPath();
        Path build = absoluteProperty("stuntgres.test.builddir").toRealPath();
        check(("oracle".equals(mode) || "server".equals(mode)) && conninfo != null
            && build.equals(base.resolve("target")), "requires Oracle or Server binding build");
        String provider = System.getProperty(NativeLoader.TEST_LIBRARY_PROPERTY);
        String prefix = System.getProperty(NativeLoader.TEST_PREFIX_PROPERTY);
        requireProvider(base, build, provider, prefix, mode, evidenceDir);
        Path dir = Files.createTempDirectory("stuntgres-notice-fixture-", permissions("rwx------"))
            .toAbsolutePath();
        Throwable failure = null;
        try {
            Path shim = buildShim(base, build, dir, evidenceDir);
            Path lease = Files.createFile(dir.resolve("lease"), permissions("rw-------"));
            Files.writeString(lease, conninfo, UTF_8);
            var props = Map.of(MODE, mode, NativeLoader.TEST_SHIM_PROPERTY, shim.toString(),
                NativeLoader.TEST_LIBRARY_PROPERTY, provider, NativeLoader.TEST_PREFIX_PROPERTY,
                prefix);
            LoaderProbe.FailureOutcome child;
            try {
                child = LoaderProbe.runWithFaultAgent(NoticeFaultFixture.class, props,
                    lease.toString());
            } catch (RuntimeException | Error error) {
                throw new UncertainProcess("ordinary agent launch", dir, error);
            }
            boolean unlinked = Files.notExists(lease, NOFOLLOW_LINKS);
            if (evidenceDir != null) {
                Path proof = dir.resolve(PROOF);
                if (Files.isRegularFile(proof, NOFOLLOW_LINKS)) Files.copy(proof,
                    evidenceDir.resolve(PROOF));
                // Successful output is exact; never archive arbitrary provider diagnostics.
                receipt(evidenceDir, "child-run.txt", "exit=" + child.exitCode() + "\nreaped=true"
                    + "\nlease-unlinked=" + unlinked + "\nmerged stdout+stderr:\n"
                    + (child.output().isEmpty() ? "" : "[nonempty output withheld]\n"));
            }
            check(child.exitCode() == 0 && child.output().isEmpty(), "child exit="
                + child.exitCode() + "; merged output empty=" + child.output().isEmpty());
            check(unlinked, "child did not unlink the one-shot lease");
            check(Files.readString(dir.resolve(PROOF), UTF_8).endsWith("complete\n"),
                "child did not complete the notice proof");
        } catch (IOException | RuntimeException | Error error) {
            failure = error;
            throw error;
        } finally {
            try {
                if (failure instanceof UncertainProcess) {
                    receipt(evidenceDir, "retained.txt", "private workspace=" + dir + "\n");
                } else {
                    LoaderProbe.deleteTree(dir);
                    receipt(evidenceDir, "workspace-cleanup.txt", "private workspace removed\n");
                }
            } catch (IOException | RuntimeException | Error cleanup) {
                if (failure == null) throw cleanup;
                failure.addSuppressed(cleanup);
            }
        }
    }

    /** Runs only in the isolated ordinary LoaderProbe child with an absolute one-shot lease. */
    public static void main(String[] args) throws IOException {
        check(args.length == 1, "expected one private lease path");
        Path lease = Path.of(args[0]);
        check(lease.isAbsolute(), "expected an absolute lease path");
        Path dir = lease.getParent();
        var proof = new StringBuilder();
        try {
            String credential;
            try (var input = Files.newInputStream(lease)) {
                Files.delete(lease);
                credential = new String(input.readAllBytes(), UTF_8);
            }
            proof.append("lease opened, unlinked, read and closed before ordinary load\n");
            new NoticeFaultFixture(credential, proof).verify(dir, lease);
            proof.append("complete\n");
        } catch (Throwable error) {
            // A provider failure may contain connection details; keep only safe proof diagnostics.
            String detail = error instanceof ProofFailure ? error.getMessage()
                : error.getClass().getName() + (error instanceof PqException pq
                    ? " kind=" + pq.kind() : "");
            proof.append("failed: ").append(detail).append('\n');
            var safe = new ProofFailure(detail);
            safe.setStackTrace(error.getStackTrace());
            try {
                Files.writeString(dir.resolve(PROOF), proof, UTF_8);
            } catch (IOException | RuntimeException | Error write) {
                safe.addSuppressed(write);
            }
            throw safe;
        }
        Files.writeString(dir.resolve(PROOF), proof, UTF_8);
    }

    private void verify(Path dir, Path lease) throws Throwable {
        recordChild(lease);
        try (var boot = new Owned("bootstrap", "A")) {
            recordLoaded(boot.conn, dir);
            boot.initiallyEmpty(List.of());
        }
        ordinary();
        fault("EntryPending", 1, true, false);
        for (String op : List.of("FindClass", "NewObjectArray")) {
            fault(op, 1, false, false);
            fault(op, 1, true, false);
        }
        for (int n = 1; n <= 4; n++) {
            fault("NewByteArray", n, false, n >= 3);
            fault("NewByteArray", n, true, n >= 3);
            fault("SetByteArrayRegion:after", n, true, n >= 3);
            fault("SetObjectArrayElement:after", n, true, n >= 3);
        }
        closeWithSuffix();
        defensive();
        frame("final", null, List.of(), List.of());
        check(Arrays.equals(totals, new int[]{93, 91, 2}) && followups == 23,
            "wrong notice receipt or followup totals");
        report.append("totals ALLOC=93 DRAIN_FREE=91 DISCARD_FREE=2 followups=23\n");
    }

    private final class Owned implements AutoCloseable {
        final PqConnection conn;
        long handle;
        final String label;
        final String caseName;
        Owned(String caseName, String label) throws PqException {
            this.caseName = caseName;
            this.label = label;
            conn = PqConnection.connect(conninfo);
        }
        void initiallyEmpty(List<Node> live) throws Throwable {
            handle = conn.handle();
            frame(caseName + "/opened", null, List.of(), live);
            empty(this, "initial-empty", live);
        }
        void finish(String boundary, List<Node> freed, List<Node> live) {
            conn.close();
            check(conn.isClosed(), caseName + " did not close");
            frame(caseName + "/" + boundary, Action.DISCARD_FREE, freed, live);
        }
        /** Closes only if this interval did not already check explicit close. */
        @Override
        public void close() {
            if (!conn.isClosed()) finish("close", List.of(), List.of());
        }
    }

    private void ordinary() throws Throwable {
        try (var a = new Owned("fifo", "A")) {
            a.initiallyEmpty(List.of());
            List<Node> all = allocate(a, THREE, 3, List.of());
            notices("fifo/drain", invoke(take, a.conn), FULL);
            long[] want = expected(Action.DRAIN_FREE, all, List.of());
            long[] actual = frame("fifo/drain", Action.DRAIN_FREE, all, List.of(), want);
            rejected("truncated-header", Arrays.copyOf(actual, 2), want);
            mutate("invalid-header", actual, want, 0, 1);
            mutate("unknown-action", actual, want, HEADER, 99);
            rejected("missing-free", withoutLast(actual, 3, 1), want);
            long[] changed = actual.clone();
            System.arraycopy(actual, HEADER, changed, HEADER + 3, 3);
            rejected("duplicate-free", changed, want);
            System.arraycopy(actual, HEADER + 3, changed, HEADER, 3);
            rejected("out-of-order-frees", changed, want);
            mutate("wrong-phase", actual, want, HEADER, Action.DISCARD_FREE.ordinal() + 1);
            empty(a, "after-drain", List.of());
        }
    }

    private void fault(String op, int occurrence, boolean pending, boolean prefix) throws Throwable {
        String name = op + "#" + occurrence + (pending ? "/pending" : "/null-only");
        try (var a = new Owned(name, "A")) {
            a.initiallyEmpty(List.of());
            List<Node> all = allocate(a, THREE, 3, List.of());
            List<Node> freed = prefix ? all.subList(0, 1) : List.of();
            List<Node> remaining = prefix ? all.subList(1, 3) : all;
            faultDrain(a, op, occurrence, pending);
            frame(name + "/fault", Action.DRAIN_FREE, freed, remaining);
            notices(name + "/remainder", invoke(take, a.conn), prefix ? SUFFIX : FULL);
            frame(name + "/remainder", Action.DRAIN_FREE, remaining, List.of());
            empty(a, "after-remainder", List.of());
            empty(a, "repeated-empty", List.of());
        }
        healthy(name);
    }

    private void healthy(String after) throws Throwable {
        String name = after + "/healthy";
        try (var a = new Owned(name, "A")) {
            a.initiallyEmpty(List.of());
            List<Node> node = allocate(a, ONE, 1, List.of());
            notices(name + "/drain", invoke(take, a.conn), List.of("healthy"));
            long[] want = expected(Action.DRAIN_FREE, node, List.of());
            long[] actual = frame(name + "/drain", Action.DRAIN_FREE, node, List.of(), want);
            if (followups == 0) mutate("old-id-replay", actual, want, HEADER + 1, 1);
            empty(a, "after-drain", List.of());
        }
        followups++;
    }

    private void closeWithSuffix() throws Throwable {
        try (var a = new Owned("close-suffix/A", "A")) {
            a.initiallyEmpty(List.of());
            List<Node> all = allocate(a, THREE, 3, List.of());
            try (var b = new Owned("close-suffix/B", "B")) {
                b.initiallyEmpty(all);
                check(a.handle != b.handle, "simultaneous owners had one handle");
                List<Node> other = allocate(b, OTHER, 1, all);
                List<Node> live = List.of(all.get(1), all.get(2), other.get(0));
                List<Node> first = all.subList(0, 1);
                faultDrain(a, "SetObjectArrayElement:after", 4, true);
                long[] want = expected(Action.DRAIN_FREE, first, live);
                long[] actual = frame(a.caseName + "/fault", Action.DRAIN_FREE, first, live, want);
                mutate("wrong-known-id", actual, want, HEADER + 1, live.get(0).id());
                mutate("foreign-owner", actual, want, HEADER + 2, b.handle);
                rejected("missing-live", withoutLast(actual, 2, 2), want);
                mutate("altered-live-owner", actual, want, actual.length - 1, a.handle);
                a.finish("discard", all.subList(1, 3), other);
                a.finish("duplicate-close", List.of(), other);
                requireError(a.caseName + "/public-closed", capture(() -> invoke(take, a.conn)),
                    CLOSED, CLOSED_TEXT);
                frame(a.caseName + "/public-closed", null, List.of(), other);
                notices(b.caseName + "/drain", invoke(take, b.conn), List.of("proof-other"));
                frame(b.caseName + "/drain", Action.DRAIN_FREE, other, List.of());
                empty(b, "after-drain", List.of());
            }
        }
        healthy("close-suffix");
    }

    private void defensive() throws Throwable {
        Method drain = ConnNotices.class.getDeclaredMethod(DRAIN, long.class);
        drain.setAccessible(true);
        Invocation zero = () -> invoke(drain, null, 0L);
        requireError("native-closed", capture(zero), CLOSED, CLOSED_TEXT);
        frame("native-closed", null, List.of(), List.of());
        Call actual = armed("Throw", 1, null, zero);
        check(actual.error() == null && actual.value() == ConnNotices.class,
            "failed native CLOSED report must return the declaring class");
        report.append("failed-native-report returned ConnNotices.class\n");
        requireError("failed-native-report", capture(() ->
            PqLibrary.checkedNullable(actual.value(), ConnNotices.class)), CALL_FAILED, RESIDUAL);
        frame("failed-native-report", null, List.of(), List.of());
        healthy("failed-native-report");
    }

    private void empty(Owned owner, String boundary, List<Node> live) throws Throwable {
        String at = owner.caseName + "/" + boundary;
        notices(at, invoke(take, owner.conn), List.of());
        frame(at, null, List.of(), live);
    }

    private List<Node> allocate(Owned owner, String sql, int count, List<Node> existing)
            throws PqException {
        PqResult result = owner.conn.exec(sql);
        check(result.status() == ExecStatus.COMMAND_OK && "DO".equals(result.commandStatus()),
            owner.caseName + " expected COMMAND_OK / DO, got status " + result.status());
        report.append(owner.caseName).append(" COMMAND_OK / DO\n");
        var nodes = new ArrayList<Node>(count);
        for (int i = 0; i < count; i++) nodes.add(new Node(nextId++, owner.handle, owner.label));
        var live = new ArrayList<>(existing);
        live.addAll(nodes);
        frame(owner.caseName + "/allocate", Action.ALLOC, nodes, live);
        return nodes;
    }

    private void notices(String at, Object value, List<String> primaries) {
        if (!(value instanceof List<?> list) || list.size() != primaries.size()) {
            throw new ProofFailure(at + " expected a real list with " + primaries.size() + " notices");
        }
        for (int i = 0; i < primaries.size(); i++) {
            String primary = primaries.get(i);
            String message = "NOTICE:  " + primary;
            check(list.get(i) instanceof PqNotice notice
                && primary.equals(notice.field(DiagField.MESSAGE_PRIMARY))
                && "00000".equals(notice.field(DiagField.SQLSTATE))
                && message.equals(notice.message()), at + " expected tuple " + i + ": " + message);
        }
        report.append(at).append(" notices=").append(primaries.stream()
            .map(s -> "(" + s + ", 00000, NOTICE:  " + s + ")").toList()).append('\n');
    }

    private void faultDrain(Owned owner, String op, int occurrence, boolean pending)
            throws Throwable {
        var original = pending ? new PqException(CALL_FAILED, "injected " + owner.caseName) : null;
        Call call = armed(op, occurrence, original, () -> invoke(take, owner.conn));
        String at = owner.caseName + "/fault";
        if (pending) {
            check(call.error() == original, at + " did not throw the exact injected object");
            report.append(at).append(" identical pending throwable\n");
        } else {
            requireError(at, call, CALL_FAILED, RESIDUAL);
        }
    }

    private void requireError(String at, Call call, int kind, String message) {
        check(call.error() instanceof PqException error && error.kind() == kind
            && message.equals(error.getMessage()), at + " expected kind " + kind + ": " + message);
        report.append(at).append(" kind=").append(kind).append(" message=").append(message)
            .append('\n');
    }

    private static Object invoke(Method method, Object receiver, Object... args) throws Throwable {
        try {
            return method.invoke(receiver, args);
        } catch (InvocationTargetException wrapper) {
            throw wrapper.getCause();
        }
    }

    private static Call capture(Invocation call) {
        try {
            return new Call(call.run(), null);
        } catch (Throwable error) {
            return new Call(null, error);
        }
    }

    private static Call armed(String op, int occurrence, Throwable original, Invocation call)
            throws Throwable {
        LoaderProbe.armFault(TARGET, DRAIN, op, occurrence, original, "");
        Call result = null;
        try {
            result = capture(call);
            return result;
        } finally {
            try {
                LoaderProbe.disarmFault();
            } catch (RuntimeException | Error failure) {
                if (result != null && result.error() != null && result.error() != failure) {
                    result.error().addSuppressed(failure);
                    throw result.error();
                }
                throw failure;
            }
        }
    }

    private void frame(String at, Action action, List<Node> delta, List<Node> live) {
        frame(at, action, delta, live, expected(action, delta, live));
    }
    private long[] frame(String at, Action action, List<Node> delta, List<Node> live, long[] want) {
        long[] actual = snapshot0();
        int mismatch = frameMismatch(actual, want);
        check(mismatch < 0, at + " native frame mismatch at word " + mismatch);
        if (!delta.isEmpty()) totals[action.ordinal()] += (int) actual[1];
        report.append(at).append(" invalid=0 events=").append(delta.stream()
            .map(node -> action + "(" + node.id() + "," + node.owner() + ")").toList())
            .append(" live=").append(live.stream()
                .map(node -> node.id() + ":" + node.owner()).toList()).append('\n');
        return actual;
    }
    private static int frameMismatch(long[] actual, long[] expected) {
        return actual == null ? 0 : Arrays.mismatch(actual, expected);
    }
    private static long[] expected(Action action, List<Node> events, List<Node> live) {
        long[] frame = new long[HEADER + events.size() * 3 + live.size() * 2];
        frame[1] = events.size();
        frame[2] = live.size();
        int i = HEADER;
        for (Node node : events) {
            frame[i++] = action.ordinal() + 1;
            frame[i++] = node.id();
            frame[i++] = node.handle();
        }
        for (Node node : live) {
            frame[i++] = node.id();
            frame[i++] = node.handle();
        }
        return frame;
    }
    private static long[] withoutLast(long[] actual, int width, int headerWord) {
        long[] changed = Arrays.copyOf(actual, actual.length - width);
        changed[headerWord]--;
        return changed;
    }
    private void mutate(String name, long[] actual, long[] expected, int index, long value) {
        long[] changed = actual.clone();
        changed[index] = value;
        rejected(name, changed, expected);
    }
    private void rejected(String name, long[] changed, long[] expected) {
        check(frameMismatch(changed, expected) >= 0, "accepted mutated receipt: " + name);
        report.append("rejected ").append(name).append('\n');
    }
    private void recordChild(Path lease) throws IOException {
        Path proc = Path.of("/proc/self");
        Path exe = proc.resolve("exe").toRealPath();
        Path cwd = proc.resolve("cwd").toRealPath();
        List<String> argv = List.of(Files.readString(proc.resolve("cmdline"), UTF_8).split("\0"));
        check(exe.equals(Path.of(System.getProperty("java.home"), "bin/java").toRealPath())
            && argv.contains("-Xcheck:jni")
            && argv.stream().anyMatch(s -> s.startsWith("-agentpath:"))
            && argv.get(argv.size() - 2).equals(NoticeFaultFixture.class.getName())
            && argv.get(argv.size() - 1).equals(lease.toString()), "wrong ordinary child launch");
        report.append("jdk=").append(System.getProperty("java.version")).append("\nexe=")
            .append(exe).append("\ncwd=").append(cwd).append('\n').append(arguments(argv));
    }

    private void recordLoaded(PqConnection conn, Path dir) throws IOException, PqException {
        Path shim = dir.resolve(NativeLoader.SHIM_NAME).toRealPath();
        String companion = image0(false);
        String owner = image0(true);
        check(companion != null && owner != null && Path.of(companion).toRealPath().equals(shim)
            && Path.of(owner).toRealPath().equals(shim), "wrong loaded companion or owner image");
        String digest = sha256(shim);
        check(digest.equals(Files.readString(dir.resolve("shim.sha256"), UTF_8)),
            "loaded shim digest differs from linked candidate");
        report.append("loaded companion=").append(companion).append(" owner=").append(owner)
            .append(" sha256=").append(digest).append('\n');
        String classIdentity = classIdentity(classFile());
        check(classIdentity.equals(Files.readString(dir.resolve("class.sha256"), UTF_8)),
            "child ConnNotices differs from selected build class");
        report.append("ConnNotices class ").append(classIdentity);
        String chain = System.getProperty(NativeLoader.TEST_LIBRARY_PROPERTY);
        String provider = chain.substring(chain.lastIndexOf(':') + 1);
        check("PQ".equals(PqLibrary.prefix()) && PqLibrary.libVersion() == 180006
            && provider.equals(PqLibrary.path()), "wrong loaded libpq 18.6 provider");
        report.append("provider PQ 180006 ").append(provider).append('\n');
        int backend = conn.serverVersion();
        if ("oracle".equals(System.getProperty(MODE))) {
            PqResult r = conn.exec("SELECT current_setting('server_version_num'), "
                + "current_setting('server_encoding'), datcollate, datctype "
                + "FROM pg_database WHERE datname = current_database()");
            check(backend == 180006 && r.status() == ExecStatus.TUPLES_OK && r.rowCount() == 1
                && r.columnCount() == 4 && "180006".equals(r.string(0, 0))
                && "UTF8".equals(r.string(0, 1)) && "C".equals(r.string(0, 2))
                && "C".equals(r.string(0, 3)), "wrong Oracle backend version, encoding or locale");
            report.append("backend oracle 180006 encoding=UTF8 collate=C ctype=C\n");
        } else {
            check(backend > 0, "Server did not advertise a version");
            report.append("backend server advertised version=").append(backend).append('\n');
        }
    }

    private static void requireProvider(Path base, Path build, String provider, String prefix,
            String mode, Path evidence) throws IOException {
        Path dir = build.resolve("libpq18");
        List<Path> libraries = List.of(dir.resolve("liblber-2.5.so.0"),
            dir.resolve("libldap-2.5.so.0"), dir.resolve("libpq.so.5.18"));
        String image = Files.readString(base.resolve("tools/oracle-image.txt"), UTF_8).strip();
        check("PQ".equals(prefix) && libraries.stream().allMatch(Files::isRegularFile)
            && String.join(":", libraries.stream().map(Path::toString).toList()).equals(provider)
            && image.equals(Files.readString(dir.resolve("image.txt"), UTF_8)),
            "requires admitted dependency-first libpq 18.6");
        var facts = new StringBuilder("mode=").append(mode).append("\nimage=")
            .append(image).append("\nprovider=PQ ").append(provider).append('\n');
        if ("server".equals(mode)) {
            Path server = absoluteProperty("stuntgres.test.server.binary").toRealPath();
            check(server.equals(build.resolve("stuntgres")) && Files.isExecutable(server)
                && "127.0.0.1".equals(System.getProperty("stuntgres.test.host")),
                "requires the built loopback Server fixture");
            if (evidence != null) facts.append("server binary=").append(server).append(" sha256=")
                .append(sha256(server)).append('\n');
        }
        receipt(evidence, "harness.txt", facts.toString());
    }

    private static Path buildShim(Path base, Path build, Path dir, Path evidence)
            throws IOException {
        Path source = base.resolve("src/main/c");
        Path headers = build.resolve("jni");
        Path owner = source.resolve("sjni_notice.c");
        Path header = headers.resolve(OWNER_HEADER);
        Path companion = dir.resolve(COMPANION);
        Path fixture = base.resolve("src/test/java/org/stuntgres/pq/NoticeFaultFixture.java");
        check(Files.isRegularFile(owner) && Files.isRegularFile(header),
            "missing actual notice source or binding-generated owner JNI header");
        try (var input = NoticeFaultFixture.class.getResourceAsStream(COMPANION)) {
            check(input != null, "missing notice companion resource");
            Files.copy(input, companion);
        }
        Path home = absoluteProperty("java.home");
        String javac = home.resolve("bin/javac").toString();
        String classpath = System.getProperty("surefire.test.class.path",
            System.getProperty("java.class.path"));
        String cc = System.getenv("CC");
        if (cc == null || cc.isEmpty()) cc = "cc";
        if (evidence != null) {
            tool(dir, evidence, "javac-version", List.of(javac, "-version"));
            tool(dir, evidence, "cc-version", List.of(cc, "--version"));
        }
        tool(dir, evidence, "fixture-javac", List.of(javac, "--release", "17", "-Xlint:all",
            "-Werror", "-proc:none", "-cp", classpath, "-h", dir.toString(), "-d", dir.toString(),
            fixture.toString()));
        List<String> flags = List.of(cc, "-std=c11", "-D_GNU_SOURCE", "-O2", "-g", "-Wall",
            "-Wextra", "-Werror", "-fPIC", "-fvisibility=hidden", "-I" + home.resolve("include"),
            "-I" + home.resolve("include/linux"), "-I" + headers, "-I" + source, "-I" + dir);
        Path notice = dir.resolve("notice.o");
        Path observer = dir.resolve("companion.o");
        Path shim = dir.resolve(NativeLoader.SHIM_NAME);
        tool(dir, evidence, "owner-compile", command(flags, "-DNOTICE_FIXTURE_OWNER", "-include",
            companion.toString(), "-c", owner.toString(), "-o", notice.toString()));
        tool(dir, evidence, "companion-compile", command(flags, "-c", companion.toString(), "-o",
            observer.toString()));
        var link = command(flags, "-shared", "-Wl,--no-undefined", "-Wl,-soname," + shim.getFileName(),
            notice.toString(), observer.toString());
        for (String file : List.of("sjni_load", "sjni_load_broker", "sjni_conn", "sjni_util",
                "sjni_exec", "sjni_result", "sjni_session")) link.add(source + "/" + file + ".c");
        link.addAll(List.of("-o", shim.toString(), "-ldl", "-lpthread"));
        tool(dir, evidence, "private-link", link);
        Files.writeString(dir.resolve("shim.sha256"), sha256(shim), UTF_8);
        Path loaded = classFile();
        check(loaded.equals(build.resolve("classes").resolve(TARGET + ".class")),
            "ConnNotices was not loaded from the selected build");
        Files.writeString(dir.resolve("class.sha256"), classIdentity(loaded), UTF_8);
        if (evidence != null) {
            archiveBuild(evidence, owner, header, companion, notice, observer, shim, loaded,
                dir.resolve("org_stuntgres_pq_NoticeFaultFixture.h"));
            verifyBinary(dir, evidence, notice, observer, shim);
        }
        return shim;
    }

    private static void archiveBuild(Path evidence, Path... files) throws IOException {
        var hashes = new StringBuilder();
        for (Path file : files) {
            hashes.append(sha256(file)).append("  ").append(file).append('\n');
            Files.copy(file, evidence.resolve(file.getFileName()));
        }
        receipt(evidence, "sha256.txt", hashes.toString());
    }

    private static Path classFile() throws IOException {
        var origin = ConnNotices.class.getResource("ConnNotices.class");
        check(origin != null && "file".equals(origin.getProtocol()),
            "wrong ConnNotices class origin");
        try {
            return Path.of(origin.toURI()).toRealPath();
        } catch (java.net.URISyntaxException error) {
            throw new IOException("invalid ConnNotices class origin", error);
        }
    }

    private static String classIdentity(Path file) throws IOException {
        return sha256(file) + "  " + file + "\n";
    }

    private static void verifyBinary(Path dir, Path evidence, Path notice, Path observer, Path shim)
            throws IOException {
        String owner = tool(dir, evidence, "owner-objdump",
            List.of("objdump", "-dr", notice.toString()));
        String wrapper = tool(dir, evidence, "companion-objdump",
            List.of("objdump", "-dr", observer.toString()));
        tool(dir, evidence, "linked-symbols", List.of("readelf", "-Ws", shim.toString()));
        String reloc = tool(dir, evidence, "linked-relocations",
            List.of("readelf", "-rW", shim.toString()));
        String dynamic = tool(dir, evidence, "dynamic-symbols",
            List.of("readelf", "--dyn-syms", "-W", shim.toString()));
        check(bodyHas(owner, "receive", "notice_fixture_malloc")
            && bodyHas(owner, DRAIN_EXPORT, "notice_fixture_free")
            && bodyHas(owner, "sjni_notice_discard", "notice_fixture_free")
            && bodyHas(wrapper, "notice_fixture_malloc", "malloc")
            && bodyHas(wrapper, "notice_fixture_free", "free")
            && symbol(reloc, "malloc") && symbol(reloc, "free"), "missing real allocator forwarding");
        for (String entry : List.of("Java_org_stuntgres_pq_PqLibrary_load0", DRAIN_EXPORT,
                CONTROL + "snapshot0", CONTROL + "image0")) {
            check(dynamic.lines().anyMatch(line -> !line.contains(" UND ")
                && line.endsWith(" " + entry)), "missing private shim export " + entry);
        }
        check(!dynamic.contains("notice_fixture_malloc") && !dynamic.contains("notice_fixture_free"),
            "allocator wrappers escaped the private image");
    }

    private static boolean bodyHas(String code, String function, String name) {
        var matches = FUNCTION.matcher(code);
        while (matches.find()) {
            if (!matches.group(1).equals(function)) continue;
            int start = matches.end();
            int end = matches.find() ? matches.start() : code.length();
            return symbol(code.substring(start, end), name);
        }
        return false;
    }
    private static boolean symbol(String text, String name) {
        return Pattern.compile("(?m)\\s" + name + "(?:[-+@\\s]|$)").matcher(text).find();
    }

    private static String tool(Path dir, Path evidence, String stage, List<String> argv)
            throws IOException {
        Path output = dir.resolve(stage + ".out");
        String preamble = "cwd=" + dir + "\n" + arguments(argv);
        receipt(evidence, stage + ".txt", preamble + "no completed process outcome\n");
        Process process = new ProcessBuilder(argv).directory(dir.toFile()).redirectErrorStream(true)
            .redirectOutput(output.toFile()).start();
        try {
            if (!process.waitFor(120, TimeUnit.SECONDS)) throw new IOException("120 s timeout");
        } catch (InterruptedException | IOException | RuntimeException | Error stop) {
            boolean interrupted = stop instanceof InterruptedException;
            var failure = new UncertainProcess(stage, dir, stop);
            try {
                retire(process, failure);
                receipt(evidence, stage + ".txt", preamble + "abnormal: " + stop.getMessage()
                    + "\nmerged stdout+stderr retained privately at " + output + "\n");
            } catch (IOException | RuntimeException | Error cleanup) {
                failure.addSuppressed(cleanup);
            } finally {
                if (interrupted) Thread.currentThread().interrupt();
            }
            throw failure;
        }
        int exit = process.exitValue();
        String merged = Files.readString(output, UTF_8);
        receipt(evidence, stage + ".txt", preamble + "exit=" + exit
            + "\nreaped=true\nmerged stdout+stderr:\n" + merged);
        if (exit != 0) throw new IOException(stage + " exited " + exit);
        return merged;
    }

    private static void retire(Process process, IOException failure) {
        // Use only identities obtained from the exact process we started.
        try (var children = process.descendants()) {
            children.forEach(ProcessHandle::destroyForcibly);
        } catch (RuntimeException error) {
            failure.addSuppressed(error);
        }
        process.destroyForcibly();
        long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(5), left;
        boolean interrupted = false;
        try {
            while ((left = deadline - System.nanoTime()) > 0) {
                try {
                    if (process.waitFor(left, TimeUnit.NANOSECONDS)) return;
                } catch (InterruptedException error) {
                    interrupted = true;
                }
            }
            failure.addSuppressed(new IOException("direct process was not reaped"));
        } finally {
            if (interrupted) Thread.currentThread().interrupt();
        }
    }

    private static ArrayList<String> command(List<String> prefix, String... tail) {
        var argv = new ArrayList<>(prefix);
        argv.addAll(List.of(tail));
        return argv;
    }

    private static String arguments(List<String> argv) {
        var text = new StringBuilder();
        for (int i = 0; i < argv.size(); i++) text.append("argv[").append(i).append("]=")
            .append(argv.get(i)).append('\n');
        return text.toString();
    }

    private static String sha256(Path path) throws IOException {
        try (var input = Files.newInputStream(path)) {
            MessageDigest digest = MessageDigest.getInstance("SHA-256");
            byte[] bytes = new byte[8192];
            for (int n; (n = input.read(bytes)) >= 0;) digest.update(bytes, 0, n);
            return HexFormat.of().formatHex(digest.digest());
        } catch (NoSuchAlgorithmException impossible) {
            throw new AssertionError(impossible);
        }
    }

    private static void receipt(Path evidence, String name, String text) throws IOException {
        if (evidence != null) Files.writeString(evidence.resolve(name), text, UTF_8);
    }
    private static Path absoluteProperty(String name) {
        String value = System.getProperty(name);
        check(value != null && Path.of(value).isAbsolute(), "missing absolute " + name);
        return Path.of(value);
    }
    private static java.nio.file.attribute.FileAttribute<?> permissions(String mode) {
        return PosixFilePermissions.asFileAttribute(PosixFilePermissions.fromString(mode));
    }

    private static void check(boolean condition, String detail) {
        if (!condition) throw new ProofFailure(detail);
    }
    private static native long[] snapshot0();
    private static native String image0(boolean owner);
}
