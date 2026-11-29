package org.stuntgres.pq;

import static org.junit.jupiter.api.Assertions.assertAll;
import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assertions.fail;

import java.io.ByteArrayInputStream;
import java.io.FilterInputStream;
import java.io.IOException;
import java.io.InputStream;
import java.lang.reflect.InvocationTargetException;
import java.net.URL;
import java.net.URLClassLoader;
import java.nio.charset.StandardCharsets;
import java.nio.file.DirectoryNotEmptyException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.nio.file.attribute.PosixFilePermission;
import java.nio.file.attribute.PosixFilePermissions;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.ArrayList;
import java.util.HexFormat;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.AfterAll;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.junit.jupiter.api.io.TempDir;
import org.stuntgres.testing.ChildJvm;
import org.stuntgres.testing.UnitTest;

@UnitTest
class NativeExtractorTest {
    private static final String SHIM = "libstuntgres_jni.so";
    private static final String TARGET = "libspq.so";
    private static final String INDEX = "natives.sha256";
    private static final String CACHE = "stuntgres.native.cache";
    private static final String ALL =
        "loaded prefix=SPQ features=1111111111111 file=libspq.so\n";
    private static final String LOAD = "cannot load the stuntgres native libraries: ";
    private static final String FAILED = "failed kind=2 message=";
    private static final String MAPS = "mapped shims=0 targets=0\n";
    private static final String ARCH = System.getProperty("os.arch").equals("amd64")
        ? "x86_64" : System.getProperty("os.arch");
    private static final String PREFIX = "META-INF/native/linux-" + ARCH + "/";
    private static Path N;
    private static Path R;
    private static byte[] manifest;
    private static String version;
    @TempDir Path cache;

    @BeforeAll
    static void prepareFixtures() throws IOException {
        try {
            N = LoaderProbe.prepareFixtures();
            R = Files.createTempDirectory("stuntgres-extractor-resources-");
            Path resources = Files.createDirectories(R.resolve(PREFIX));
            StringBuilder sums = new StringBuilder();
            for (String name : List.of(SHIM, TARGET)) {
                Path copy = Files.copy(N.resolve("full").resolve(name), resources.resolve(name));
                sums.append(digest(Files.readAllBytes(copy))).append("  ")
                    .append(name).append('\n');
            }
            manifest = sums.toString().getBytes(StandardCharsets.US_ASCII);
            Files.write(resources.resolve(INDEX), manifest);
            version = digest(manifest).substring(0, 32);
        } catch (IOException | RuntimeException | Error failure) {
            clean(failure, R, N);
            throw failure;
        }
    }

    @AfterAll
    static void removeFixtures() throws IOException {
        clean(null, R, N);
    }

    @Test
    void resourcesAreExtractedOnceAndReused() throws Throwable {
        assertEquals(ALL, run(R, cache, "load"));
        List<Path> versions = entries(cache);
        assertEquals(1, versions.size());
        Path dir = versions.get(0);
        assertEquals(version, dir.getFileName().toString());
        assertEquals(32, dir.getFileName().toString().length());
        assertEquals(mode("rwx------"), Files.getPosixFilePermissions(cache));
        List<Snapshot> before = snapshots(dir);
        for (String name : List.of(SHIM, TARGET)) {
            assertEquals(mode("r-x------"), Files.getPosixFilePermissions(dir.resolve(name)));
        }
        FileTime old = FileTime.fromMillis(1);
        Files.setLastModifiedTime(dir, old);
        assertEquals(ALL, run(R, cache, "load"));
        assertTrue(Files.getLastModifiedTime(dir).compareTo(old) > 0);
        unchanged(dir, before);
        try (Direct loader = new Direct(R, (name, stream) -> {
            if (!name.endsWith(INDEX)) throw new AssertionError("cached native resource opened");
            return stream;
        })) {
            assertEquals(dir, loader.extract(cache));
        }
        unchanged(dir, before);
        finalsOnly(dir);
    }

    @Test
    void concurrentJvmsExtractTheSameFiles() throws Exception {
        ExecutorService workers = Executors.newFixedThreadPool(8);
        CountDownLatch start = new CountDownLatch(1);
        List<Future<ChildJvm.Outcome>> futures = new ArrayList<>();
        List<Executable> checks = new ArrayList<>();
        try {
            for (int i = 0; i < 8; i++) {
                futures.add(workers.submit(() -> {
                    assertTrue(start.await(30, TimeUnit.SECONDS), "child start rendezvous");
                    return ChildJvm.run(LoaderProbe.class, Map.of(CACHE, cache.toString()),
                        List.of(R.toString()), "load");
                }));
            }
            start.countDown();
            for (Future<ChildJvm.Outcome> future : futures) {
                try {
                    ChildJvm.Outcome outcome = future.get(90, TimeUnit.SECONDS);
                    checks.add(() -> {
                        assertEquals(0, outcome.exitCode(), outcome.output());
                        assertEquals(ALL, outcome.output());
                    });
                } catch (Exception failure) {
                    checks.add(() -> { throw failure; });
                }
            }
        } finally {
            start.countDown();
            finish(workers);
        }
        assertAll(checks);
        Path dir = cache.resolve(version);
        finalsOnly(dir);
        for (String name : List.of(SHIM, TARGET)) {
            assertArrayEquals(Files.readAllBytes(R.resolve(PREFIX + name)),
                Files.readAllBytes(dir.resolve(name)));
        }
    }

    @Test
    void corruptResourceIsRejected() throws Throwable {
        for (String corrupt : List.of(TARGET, SHIM)) {
            for (boolean preseed : List.of(false, true)) {
                try (Case c = new Case(cache)) {
                    Files.writeString(c.root.resolve(PREFIX + corrupt), "not a library");
                    String cached = corrupt.equals(TARGET) ? SHIM : TARGET;
                    Snapshot before = null;
                    if (preseed) {
                        Files.createDirectories(c.dir);
                        Path seed = Files.copy(R.resolve(PREFIX + cached), c.dir.resolve(cached));
                        Files.setPosixFilePermissions(seed, mode("r--------"));
                        before = Snapshot.of(seed);
                    }
                    assertEquals(MAPS + FAILED + checksum(corrupt) + "\n" + MAPS,
                        run(c.root, c.base, "maps", "load", "maps"));
                    assertFalse(Files.exists(c.dir.resolve(corrupt)));
                    if (preseed) {
                        before.verify(c.dir.resolve(cached));
                        assertEquals(List.of(c.dir.resolve(cached)), entries(c.dir));
                    } else {
                        assertTrue(entries(c.dir).isEmpty());
                    }
                }
            }
        }
        peerPreservation();
        streamAndCleanupFailures();
    }

    @Test
    void incompleteIndexIsRejected() throws IOException {
        try (Case c = new Case(cache)) {
            String shimLine = new String(manifest, StandardCharsets.US_ASCII).split("\n")[0];
            Files.writeString(c.root.resolve(PREFIX + INDEX), shimLine + "\n",
                StandardCharsets.US_ASCII);
            assertEquals(FAILED + LOAD + "natives.sha256 does not list libspq.so\n",
                run(c.root, c.base, "load"));
            assertTrue(entries(c.base).isEmpty());
        }
    }

    @Test
    void cacheMustBePrivate() throws IOException {
        Files.setPosixFilePermissions(cache, mode("rwxrwxr-x"));
        String output = run(R, cache, "load");
        assertTrue(output.startsWith(FAILED + LOAD + "no directory to extract them to ("));
        assertTrue(output.contains(" is not a private directory of this user"));
    }

    @Test
    void indexFormat() throws IOException {
        String target = "30e5b1e470772750ba7515bb7bbdea1ac5f271eaa9aee84ac6e08f557ed215bd";
        String shim = "b9d00de3356b6c15422e86219a853de46ffc31aa67e2ed7f374efb9cd2f66588";
        byte[] bytes = (target + "  libspq.so\n" + shim + " *libstuntgres_jni.so\ngarbage\n")
            .getBytes(StandardCharsets.US_ASCII);
        assertEquals(Map.of(TARGET, target, SHIM, shim),
            NativeExtractor.readIndex(new ByteArrayInputStream(bytes)));
    }

    private void peerPreservation() throws Throwable {
        try (Case c = new Case(cache)) {
            Files.writeString(c.root.resolve(PREFIX + TARGET), "not a library");
            CountDownLatch reading = new CountDownLatch(1);
            CountDownLatch release = new CountDownLatch(1);
            ExecutorService worker = Executors.newSingleThreadExecutor();
            try (Direct failing = new Direct(c.root, (name, stream) -> name.endsWith(TARGET)
                    ? wrapped(stream, () -> {
                        reading.countDown();
                        try {
                            assertTrue(release.await(30, TimeUnit.SECONDS), "peer release");
                        } catch (InterruptedException interrupted) {
                            Thread.currentThread().interrupt();
                            throw new IOException("interrupted peer gate", interrupted);
                        }
                    }, () -> { }) : stream);
                    Direct peer = new Direct(R, (name, stream) -> stream)) {
                try {
                    Future<Throwable> outcome = worker.submit(() ->
                        assertThrows(Throwable.class, () -> failing.extract(c.base)));
                    assertTrue(reading.await(30, TimeUnit.SECONDS), "target read rendezvous");
                    assertFalse(Files.exists(c.dir.resolve(SHIM)));
                    assertFalse(Files.exists(c.dir.resolve(TARGET)));
                    Path shimTemp = temporary(c.dir, SHIM);
                    assertEquals(mode("r-x------"), Files.getPosixFilePermissions(shimTemp));
                    assertArrayEquals(Files.readAllBytes(R.resolve(PREFIX + SHIM)),
                        Files.readAllBytes(shimTemp));
                    assertEquals(c.dir, peer.extract(c.base));
                    List<Snapshot> published = snapshots(c.dir);
                    release.countDown();
                    Throwable failure = outcome.get(40, TimeUnit.SECONDS);
                    failure(failure, checksum(TARGET));
                    assertNull(failure.getCause());
                    assertEquals(0, failure.getSuppressed().length);
                    unchanged(c.dir, published);
                    finalsOnly(c.dir);
                } finally {
                    release.countDown();
                    finish(worker);
                }
            }
        }
    }

    private void streamAndCleanupFailures() throws Throwable {
        for (String scenario : List.of("missing", "corrupt-close", "read-close", "index-read",
                "index-close", "index-both", "corrupt-clean", "corrupt-clean-both",
                "read-clean", "success-clean")) {
            try (Case c = new Case(cache)) {
                Fault fault = new Fault(c, scenario);
                if (scenario.startsWith("corrupt")) {
                    Files.writeString(c.root.resolve(PREFIX + TARGET), "not a library");
                }
                if (scenario.equals("missing")) Files.delete(c.root.resolve(PREFIX + TARGET));
                Throwable thrown;
                try (Direct loader = new Direct(c.root, fault::open)) {
                    thrown = assertThrows(Throwable.class, () -> loader.extract(c.base));
                }
                Throwable primary;
                if (scenario.equals("missing") || scenario.startsWith("corrupt")) {
                    failure(thrown, scenario.equals("missing")
                        ? LOAD + PREFIX + TARGET + " is not on the class path" : checksum(TARGET));
                    assertNull(thrown.getCause());
                    primary = thrown;
                } else {
                    Throwable cause = scenario.equals("index-close") ? fault.close : fault.read;
                    if (scenario.equals("success-clean")) cause = thrown.getCause();
                    failure(thrown, scenario.startsWith("index")
                        ? LOAD + "reading natives.sha256: " + cause.getMessage()
                        : LOAD + "extracting to " + c.dir + ": " + cause);
                    assertSame(cause, thrown.getCause());
                    assertEquals(0, thrown.getSuppressed().length);
                    primary = cause;
                }
                if (scenario.equals("corrupt-close") || scenario.equals("read-close")
                        || scenario.equals("index-both")) {
                    assertArrayEquals(new Throwable[] {fault.close}, primary.getSuppressed());
                    assertEquals(0, fault.close.getSuppressed().length);
                } else if (!fault.obstructions.isEmpty()) {
                    Throwable deletion = scenario.equals("success-clean")
                        ? primary : onlySuppressed(primary);
                    DirectoryNotEmptyException first =
                        assertInstanceOf(DirectoryNotEmptyException.class, deletion);
                    assertEquals(fault.obstructions.get(0).toString(), first.getFile());
                    if (fault.obstructions.size() == 2) {
                        DirectoryNotEmptyException second = assertInstanceOf(
                            DirectoryNotEmptyException.class, onlySuppressed(first));
                        assertEquals(fault.obstructions.get(1).toString(), second.getFile());
                        assertEquals(0, second.getSuppressed().length);
                    } else {
                        assertEquals(0, first.getSuppressed().length);
                    }
                } else {
                    assertEquals(0, primary.getSuppressed().length);
                }
                if (scenario.startsWith("index")) {
                    assertTrue(entries(c.base).isEmpty());
                } else {
                    List<Path> expected = new ArrayList<>(fault.obstructions);
                    if (scenario.equals("success-clean")) {
                        fault.shim.verify(c.dir.resolve(SHIM));
                        fault.target.verify(c.dir.resolve(TARGET), mode("r-x------"));
                        expected.add(c.dir.resolve(SHIM));
                        expected.add(c.dir.resolve(TARGET));
                    }
                    assertEquals(Set.copyOf(expected), Set.copyOf(entries(c.dir)));
                }
            }
        }
    }

    private static final class Fault {
        final Case c;
        final String scenario;
        final IOException read = new IOException("extractor test read failure");
        final IOException close = new IOException("extractor test close failure");
        final List<Path> obstructions = new ArrayList<>();
        Snapshot shim;
        Snapshot target;

        Fault(Case c, String scenario) {
            this.c = c;
            this.scenario = scenario;
        }

        InputStream open(String name, InputStream stream) {
            String selected = scenario.startsWith("index") ? INDEX : TARGET;
            if (stream == null || !name.equals(PREFIX + selected)) return stream;
            return wrapped(stream, () -> {
                if (scenario.startsWith("read") || scenario.equals("index-read")
                        || scenario.equals("index-both")) throw read;
            }, () -> {
                if (scenario.contains("clean")) {
                    Path shimTemp = temporary(c.dir, SHIM);
                    if (scenario.equals("success-clean")) {
                        Path finalShim = Files.createLink(c.dir.resolve(SHIM), shimTemp);
                        shim = Snapshot.of(finalShim);
                        target = Snapshot.of(temporary(c.dir, TARGET));
                    }
                    obstruct(shimTemp);
                    if (scenario.endsWith("both")) obstruct(temporary(c.dir, TARGET));
                }
                if (scenario.endsWith("close") || scenario.equals("index-both")) throw close;
            });
        }

        private void obstruct(Path temporary) throws IOException {
            Files.delete(temporary);
            Files.createDirectory(temporary);
            obstructions.add(temporary);
            Files.writeString(temporary.resolve("blocker"), "owned test obstruction");
        }
    }

    @FunctionalInterface
    private interface IOAction {
        /** Runs a stream read or close callback. */
        void run() throws IOException;
    }

    @FunctionalInterface
    private interface Streams {
        /** Wraps the actual shipping class's resource stream. */
        InputStream open(String name, InputStream stream);
    }

    private static InputStream wrapped(InputStream stream, IOAction read, IOAction close) {
        return new FilterInputStream(stream) {
            /** Intercepts single-byte reads as well as bulk reads. */
            @Override
            public int read() throws IOException {
                read.run();
                return in.read();
            }

            /** Intercepts the production streaming and index-reading paths. */
            @Override
            public int read(byte[] bytes, int offset, int length) throws IOException {
                read.run();
                return in.read(bytes, offset, length);
            }

            /** Runs the callback after closing the underlying input. */
            @Override
            public void close() throws IOException {
                super.close();
                close.run();
            }
        };
    }

    private static final class Direct extends URLClassLoader {
        private final Streams streams;

        Direct(Path root, Streams streams) throws Exception {
            super(new URL[] {NativeLoader.class.getProtectionDomain().getCodeSource().getLocation(),
                root.toUri().toURL()}, ClassLoader.getPlatformClassLoader());
            this.streams = streams;
            try {
                for (String name : List.of("NativeExtractor", "NativeLoader", "PqLibrary",
                        "PqException")) {
                    assertSame(this, loadClass("org.stuntgres.pq." + name).getClassLoader());
                }
            } catch (Exception | Error failure) {
                try {
                    close();
                } catch (IOException cleanup) {
                    failure.addSuppressed(cleanup);
                }
                throw failure;
            }
        }

        /** Overrides only resource streams, never class bytes or filesystem operations. */
        @Override
        public InputStream getResourceAsStream(String name) {
            return streams.open(name, super.getResourceAsStream(name));
        }

        Path extract(Path base) throws Throwable {
            String previous = System.getProperty(CACHE);
            System.setProperty(CACHE, base.toString());
            try {
                var method = loadClass("org.stuntgres.pq.NativeExtractor")
                    .getDeclaredMethod("extract", String.class);
                method.setAccessible(true);
                try {
                    return (Path) method.invoke(null, ARCH);
                } catch (InvocationTargetException failure) {
                    throw failure.getCause();
                }
            } finally {
                if (previous == null) System.clearProperty(CACHE);
                else System.setProperty(CACHE, previous);
            }
        }
    }

    private static final class Case implements AutoCloseable {
        private Path root;
        private Path base;
        private Path dir;

        Case(Path parent) throws IOException {
            try {
                root = Files.createTempDirectory("stuntgres-extractor-case-");
                base = Files.createTempDirectory(parent, "cache-");
                dir = base.resolve(version);
                Path resources = Files.createDirectories(root.resolve(PREFIX));
                for (String name : List.of(SHIM, TARGET, INDEX)) {
                    Files.copy(R.resolve(PREFIX + name), resources.resolve(name));
                }
            } catch (IOException | RuntimeException | Error failure) {
                clean(failure, root, base);
                throw failure;
            }
        }

        /** Deletes only this subcase's resource and cache roots. */
        @Override
        public void close() throws IOException {
            clean(null, root, base);
        }
    }

    private record Snapshot(byte[] bytes, Set<PosixFilePermission> permissions,
            Object device, Object inode) {
        static Snapshot of(Path file) throws IOException {
            return new Snapshot(Files.readAllBytes(file),
                Set.copyOf(Files.getPosixFilePermissions(file)),
                Files.getAttribute(file, "unix:dev"), Files.getAttribute(file, "unix:ino"));
        }

        void verify(Path file) throws IOException {
            verify(file, permissions);
        }

        void verify(Path file, Set<PosixFilePermission> expectedPermissions) throws IOException {
            assertArrayEquals(bytes, Files.readAllBytes(file));
            assertEquals(expectedPermissions, Files.getPosixFilePermissions(file));
            assertEquals(device, Files.getAttribute(file, "unix:dev"));
            assertEquals(inode, Files.getAttribute(file, "unix:ino"));
        }
    }

    private static List<Snapshot> snapshots(Path dir) throws IOException {
        return List.of(Snapshot.of(dir.resolve(SHIM)), Snapshot.of(dir.resolve(TARGET)));
    }

    private static void unchanged(Path dir, List<Snapshot> before) throws IOException {
        before.get(0).verify(dir.resolve(SHIM));
        before.get(1).verify(dir.resolve(TARGET));
    }

    private static String run(Path root, Path base, String... steps) throws IOException {
        ChildJvm.Outcome outcome = ChildJvm.run(LoaderProbe.class,
            Map.of(CACHE, base.toString()), List.of(root.toString()), steps);
        assertEquals(0, outcome.exitCode(), outcome.output());
        return outcome.output();
    }

    private static void failure(Throwable failure, String message) throws Exception {
        assertEquals("org.stuntgres.pq.PqException", failure.getClass().getName());
        assertEquals(2, failure.getClass().getMethod("kind").invoke(failure));
        assertEquals(message, failure.getMessage());
    }

    private static String checksum(String name) {
        return LOAD + PREFIX + name + " does not match its checksum";
    }

    private static Throwable onlySuppressed(Throwable failure) {
        assertEquals(1, failure.getSuppressed().length);
        return failure.getSuppressed()[0];
    }

    private static List<Path> entries(Path dir) throws IOException {
        try (var files = Files.list(dir)) {
            return files.toList();
        }
    }

    private static Path temporary(Path dir, String name) throws IOException {
        List<Path> matches = entries(dir).stream().filter(file -> {
            String basename = file.getFileName().toString();
            return basename.startsWith(name) && basename.endsWith(".tmp");
        }).toList();
        assertEquals(1, matches.size(), "owned temporary for " + name);
        return matches.get(0);
    }

    private static void finalsOnly(Path dir) throws IOException {
        assertEquals(Set.of(dir.resolve(SHIM), dir.resolve(TARGET)), Set.copyOf(entries(dir)));
    }

    private static Set<PosixFilePermission> mode(String text) {
        return PosixFilePermissions.fromString(text);
    }

    private static String digest(byte[] bytes) {
        try {
            return HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256").digest(bytes));
        } catch (NoSuchAlgorithmException failure) {
            throw new AssertionError(failure);
        }
    }

    private static void finish(ExecutorService workers) throws InterruptedException {
        workers.shutdown();
        try {
            if (!workers.awaitTermination(90, TimeUnit.SECONDS)) {
                workers.shutdownNow();
                assertTrue(workers.awaitTermination(90, TimeUnit.SECONDS), "workers still running");
                fail("worker completion deadline exceeded");
            }
        } catch (InterruptedException interrupted) {
            workers.shutdownNow();
            try {
                assertTrue(workers.awaitTermination(90, TimeUnit.SECONDS), "interrupted workers");
            } catch (InterruptedException cleanup) {
                interrupted.addSuppressed(cleanup);
            }
            Thread.currentThread().interrupt();
            throw interrupted;
        }
    }

    private static void clean(Throwable primary, Path... roots) throws IOException {
        Throwable first = primary;
        for (Path root : roots) {
            if (root == null) continue;
            try {
                LoaderProbe.deleteTree(root);
            } catch (IOException | RuntimeException | Error cleanup) {
                if (first == null) first = cleanup;
                else first.addSuppressed(cleanup);
            }
        }
        if (primary != null || first == null) return;
        if (first instanceof IOException io) throw io;
        if (first instanceof RuntimeException runtime) throw runtime;
        throw (Error) first;
    }
}
