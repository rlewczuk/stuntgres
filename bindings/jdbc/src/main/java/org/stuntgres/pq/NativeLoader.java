package org.stuntgres.pq;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.Paths;
import java.nio.file.StandardCopyOption;
import java.util.Arrays;
import java.util.Collections;
import java.util.List;
import java.util.Locale;

/**
 * Finds and loads the two native files: the shim {@code libstuntgres_jni.so} and the
 * target library {@code libspq.so}. The only class that calls {@code System.load}.
 * Nothing is loaded while a class is initialized: the first connection attempt calls
 * {@link #ensureLoaded()}.
 */
public final class NativeLoader {
    /** System property: a directory that holds both native files. */
    public static final String DIR_PROPERTY = "stuntgres.native.dir";
    /** System property: the directory extracted native files are kept in. */
    public static final String CACHE_PROPERTY = "stuntgres.native.cache";

    /** File name of the shim. */
    static final String SHIM_NAME = "libstuntgres_jni.so";
    /** File name of the target library. */
    static final String LIBRARY_NAME = "libspq.so";
    /** Resource that lists the checksums of the native files of one platform. */
    static final String INDEX_NAME = "natives.sha256";

    // Test seam, not part of the consumer contract.
    static final String TEST_SHIM_PROPERTY = "stuntgres.test.native.shim";
    static final String TEST_LIBRARY_PROPERTY = "stuntgres.test.native.library";
    static final String TEST_PREFIX_PROPERTY = "stuntgres.test.native.prefix";

    private static final Object LOCK = new Object();
    private static boolean shimLoaded;
    private static Thread flightOwner;

    private NativeLoader() {
    }

    /**
     * Loads the native files unless they are loaded already.
     *
     * @throws PqException kind UNSUPPORTED_PLATFORM or LOAD_FAILED
     */
    public static void ensureLoaded() throws PqException {
        if (PqLibrary.isLoaded()) {
            return;
        }
        Thread current = Thread.currentThread();
        boolean interrupted = false;
        boolean ownsFlight = false;
        boolean reentry = false;
        try {
            synchronized (LOCK) {
                while (flightOwner != null) {
                    if (flightOwner == current) {
                        reentry = true;
                        break;
                    }
                    try {
                        LOCK.wait();
                    } catch (InterruptedException e) {
                        interrupted = true;
                    }
                }
                if (!reentry) {
                    flightOwner = current;
                    ownsFlight = true;
                }
            }
            if (reentry) {
                throw failed("recursive native library loading");
            }
            if (PqLibrary.isLoaded()) {
                return;
            }
            String arch = platform();
            String testShim = System.getProperty(TEST_SHIM_PROPERTY);
            String dir = System.getProperty(DIR_PROPERTY);
            Path shim;
            List<String> libraries;
            String prefix = "SPQ";
            if (testShim != null) {
                String list = System.getProperty(TEST_LIBRARY_PROPERTY, "");
                if (list.isEmpty()) {
                    throw failed(TEST_LIBRARY_PROPERTY + " is not set");
                }
                shim = Paths.get(testShim);
                libraries = Arrays.asList(list.split(":"));
                prefix = System.getProperty(TEST_PREFIX_PROPERTY, "SPQ");
            } else if (dir != null) {
                Path base = Paths.get(dir);
                if (!base.isAbsolute()) {
                    throw failed(DIR_PROPERTY + "=" + dir + ": the path is not absolute");
                }
                shim = base.resolve(SHIM_NAME);
                Path library = base.resolve(LIBRARY_NAME);
                for (Path file : new Path[] {shim, library}) {
                    if (!Files.isRegularFile(file)) {
                        throw failed(DIR_PROPERTY + "=" + dir + ": " + file.getFileName()
                            + " not found");
                    }
                }
                libraries = Collections.singletonList(library.toString());
            } else {
                Path base = NativeExtractor.extract(arch);
                shim = base.resolve(SHIM_NAME);
                libraries = Collections.singletonList(base.resolve(LIBRARY_NAME).toString());
            }
            if (!shimLoaded) {
                loadShim(shim);
                synchronized (LOCK) {
                    shimLoaded = true;
                }
            }
            int last = libraries.size() - 1;
            PqLibrary.load(libraries.subList(0, last), libraries.get(last), prefix);
        } finally {
            if (ownsFlight) {
                synchronized (LOCK) {
                    flightOwner = null;
                    LOCK.notifyAll();
                }
            }
            if (interrupted) {
                current.interrupt();
            }
        }
    }

    static PqException failed(String reason) {
        return new PqException(PqException.LOAD_FAILED,
            "cannot load the stuntgres native libraries: " + reason);
    }

    /**
     * Checks the platform.
     *
     * @return the architecture name used in resource paths: x86_64 or aarch64
     */
    static String platform() throws PqException {
        String os = System.getProperty("os.name", "");
        String cpu = System.getProperty("os.arch", "");
        String arch = null;
        if (cpu.equals("amd64") || cpu.equals("x86_64")) {
            arch = "x86_64";
        } else if (cpu.equals("aarch64") || cpu.equals("arm64")) {
            arch = "aarch64";
        }
        if (!os.toLowerCase(Locale.ROOT).startsWith("linux") || arch == null) {
            throw new PqException(PqException.UNSUPPORTED_PLATFORM,
                "stuntgres supports Linux with glibc on x86_64 and aarch64 only; this JVM"
                    + " runs on " + os + " " + cpu);
        }
        if (usesMusl(Paths.get("/proc/self/maps"))) {
            throw new PqException(PqException.UNSUPPORTED_PLATFORM,
                "stuntgres supports Linux with glibc on x86_64 and aarch64 only; this JVM"
                    + " runs on musl libc");
        }
        return arch;
    }

    /** True when the memory map of the process shows the musl C library. */
    static boolean usesMusl(Path maps) {
        try {
            for (String line : Files.readAllLines(maps, StandardCharsets.ISO_8859_1)) {
                int slash = line.lastIndexOf('/');
                String file = slash < 0 ? "" : line.substring(slash + 1);
                if (file.startsWith("ld-musl-") || file.startsWith("libc.musl-")) {
                    return true;
                }
            }
        } catch (IOException e) {
            return false;
        }
        return false;
    }

    /**
     * Calls System.load for the shim. A second class loader of the same JVM cannot
     * load the same file, so it loads a private copy and deletes it at once.
     */
    private static void loadShim(Path shim) throws PqException {
        try {
            System.load(shim.toString());
        } catch (UnsatisfiedLinkError e) {
            String message = String.valueOf(e.getMessage());
            if (!message.contains("already loaded in another classloader")) {
                throw new PqException(PqException.LOAD_FAILED,
                    "cannot load the stuntgres native libraries: " + message, e);
            }
            Path copy = null;
            try {
                copy = Files.createTempFile("stuntgres-jni-", ".so");
                Files.copy(shim, copy, StandardCopyOption.REPLACE_EXISTING);
                System.load(copy.toString());
            } catch (IOException | UnsatisfiedLinkError e2) {
                throw new PqException(PqException.LOAD_FAILED,
                    "cannot load the stuntgres native libraries: " + e2.getMessage(), e2);
            } finally {
                if (copy != null) {
                    try {
                        Files.deleteIfExists(copy);
                    } catch (IOException ignored) {
                        // The copy stays in the temporary directory.
                    }
                }
            }
        }
    }
}
