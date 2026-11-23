package org.stuntgres.pq;

import java.nio.charset.StandardCharsets;
import java.util.List;

/**
 * The target library behind the shim: libspq, or a real libpq in tests. One library
 * is loaded per process, by {@link NativeLoader}; this class answers questions about it.
 */
public final class PqLibrary {
    private static final Object LOCK = "org.stuntgres.pq.PqLibrary/process-target-load";
    private static Thread flightOwner;
    private static volatile boolean loaded;
    private static int features;
    private static int libVersion;
    private static String path;
    private static String prefix;

    private PqLibrary() {
    }

    /**
     * Loads the target library through the shim; the shim itself must already be loaded
     * with {@code System.load}. A repeated call with the same path and prefix does nothing.
     *
     * @param dependencies absolute paths of libraries to open first, in order
     * @param libraryPath absolute path of the target library
     * @param symbolPrefix {@code "SPQ"} for libspq, {@code "PQ"} for a real libpq
     * @throws PqException kind LOAD_FAILED with the reason
     */
    static void load(List<String> dependencies, String libraryPath, String symbolPrefix)
            throws PqException {
        Thread current = Thread.currentThread();
        boolean interrupted = false;
        boolean ownsFlight = false;
        boolean reentry = false;
        boolean publish = false;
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
                    publish = !loaded;
                }
            }
            if (reentry) {
                throw new PqException(PqException.LOAD_FAILED,
                    "cannot load " + libraryPath + ": recursive target library loading");
            }
            byte[][] deps = new byte[dependencies.size()][];
            for (int i = 0; i < deps.length; i++) {
                deps[i] = PqText.cstring(dependencies.get(i), "a library path");
            }
            if (!load0(deps, PqText.cstring(libraryPath, "the library path"),
                    symbolPrefix.getBytes(StandardCharsets.US_ASCII))) {
                throw nativeFailure();
            }
            if (publish) {
                int loadedFeatures = checkedNonnegative(features0());
                int loadedVersion = checkedNonnegative(libVersion0());
                synchronized (LOCK) {
                    features = loadedFeatures;
                    libVersion = loadedVersion;
                    path = libraryPath;
                    prefix = symbolPrefix;
                    loaded = true;
                }
            }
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

    /**
     * Tells whether the target library is loaded.
     *
     * @return true after a successful load
     */
    public static boolean isLoaded() {
        return loaded;
    }

    /**
     * Tells whether the loaded library has an optional function.
     *
     * @param feature a constant of {@link Feature}
     * @return true when the function exists; false when no library is loaded
     */
    public static boolean hasFeature(int feature) {
        return loaded && (features & (1 << feature)) != 0;
    }

    /**
     * Returns what the library's {@code libVersion} function reports (180006 for
     * libspq and for libpq 18.6). Never decide on features with it; use
     * {@link #hasFeature(int)}.
     *
     * @return the version number, 0 when no library is loaded
     */
    public static int libVersion() {
        return loaded ? libVersion : 0;
    }

    /**
     * Returns the absolute path of the loaded library.
     *
     * @return the path, or null when no library is loaded
     */
    public static String path() {
        return loaded ? path : null;
    }

    /**
     * Returns the symbol prefix of the loaded library.
     *
     * @return {@code "SPQ"} or {@code "PQ"}, or null when no library is loaded
     */
    public static String prefix() {
        return loaded ? prefix : null;
    }

    /**
     * Fails unless the loaded library has an optional function.
     *
     * @param feature a constant of {@link Feature}
     * @throws PqException kind NOT_LOADED or UNSUPPORTED
     */
    static void require(int feature) throws PqException {
        if (!loaded) {
            throw new PqException(PqException.NOT_LOADED, "the native library is not loaded");
        }
        if (!hasFeature(feature)) {
            throw new PqException(PqException.UNSUPPORTED,
                "the loaded library does not provide " + prefix + Feature.name(feature));
        }
    }

    static PqException nativeFailure() {
        return new PqException(PqException.CALL_FAILED,
            "the native shim failed without an exception");
    }

    static <T> T checkedRequired(T value) throws PqException {
        if (value == null) {
            throw nativeFailure();
        }
        return value;
    }

    static Object checkedNullable(Object value, Class<?> failure) throws PqException {
        if (value == failure) {
            throw nativeFailure();
        }
        return value;
    }

    static int checkedNonnegative(int value) throws PqException {
        if (value < 0) {
            throw nativeFailure();
        }
        return value;
    }

    static int checkedCode(int value) throws PqException {
        if (value == -2) {
            throw nativeFailure();
        }
        return value;
    }

    static long checkedHandle(long value) throws PqException {
        if (value == 0) {
            throw nativeFailure();
        }
        return value;
    }

    private static native boolean load0(byte[][] dependencies, byte[] path, byte[] prefix)
        throws PqException;

    private static native int features0() throws PqException;

    private static native int libVersion0() throws PqException;
}
