package org.stuntgres.pq;

import java.lang.annotation.Native;

/** Optional functions of the loaded library; see {@link PqLibrary#hasFeature(int)}. */
public final class Feature {
    /** {@code closePrepared}. */
    @Native public static final int CLOSE_PREPARED = 0;
    /** {@code closePortal}. */
    @Native public static final int CLOSE_PORTAL = 1;
    /** {@code socketPoll}. */
    @Native public static final int SOCKET_POLL = 2;
    /** {@code getCurrentTimeUSec}. */
    @Native public static final int CURRENT_TIME_USEC = 3;
    /** {@code setChunkedRowsMode}. */
    @Native public static final int CHUNKED_ROWS = 4;
    /** {@code SPQXversion}. */
    @Native public static final int EXT_VERSION = 5;
    /** {@code SPQXclusterDrop}. */
    @Native public static final int EXT_CLUSTER_DROP = 6;
    /** {@code SPQXreset}. */
    @Native public static final int EXT_RESET = 7;
    /** {@code SPQXdump}. */
    @Native public static final int EXT_DUMP = 8;
    /** {@code SPQXrestore}. */
    @Native public static final int EXT_RESTORE = 9;
    /** {@code SPQXbindPortal}. */
    @Native public static final int EXT_BIND_PORTAL = 10;
    /** {@code SPQXexecutePortal}. */
    @Native public static final int EXT_EXECUTE_PORTAL = 11;
    /** {@code SPQXresultSuspended}. */
    @Native public static final int EXT_RESULT_SUSPENDED = 12;
    /** Number of features. */
    @Native public static final int COUNT = 13;

    private static final String[] NAMES = {
        "closePrepared", "closePortal", "socketPoll", "getCurrentTimeUSec",
        "setChunkedRowsMode", "Xversion", "XclusterDrop", "Xreset", "Xdump", "Xrestore",
        "XbindPortal", "XexecutePortal", "XresultSuspended",
    };

    private Feature() {
    }

    /**
     * Returns the function name of a feature without the library prefix.
     *
     * @param feature a constant of this class
     * @return for example {@code "closePrepared"}
     */
    public static String name(int feature) {
        return NAMES[feature];
    }
}
