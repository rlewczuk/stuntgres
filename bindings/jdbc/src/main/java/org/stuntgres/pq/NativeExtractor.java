package org.stuntgres.pq;

import java.nio.file.Path;

/** Stub: no extraction yet. JDBC-PQ-03B-EXTRACT replaces this file. */
final class NativeExtractor {
    private NativeExtractor() {
    }

    /**
     * Extracts the native files of the class path.
     *
     * @param arch x86_64 or aarch64
     * @return the directory that holds them
     * @throws PqException kind LOAD_FAILED: extraction is not available
     */
    static Path extract(String arch) throws PqException {
        throw NativeLoader.failed("no native files for linux-" + arch + " on the class path"
            + " (META-INF/native/linux-" + arch + "/" + NativeLoader.INDEX_NAME + ") and "
            + NativeLoader.DIR_PROPERTY + " is not set");
    }
}
