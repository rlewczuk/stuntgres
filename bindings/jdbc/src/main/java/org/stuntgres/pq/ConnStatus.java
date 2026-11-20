package org.stuntgres.pq;

import java.lang.annotation.Native;

/** Connection status values of the library ({@code SPQConnStatusType}). */
public final class ConnStatus {
    /** The connection is usable. */
    @Native public static final int OK = 0;
    /** The connection attempt failed or the connection was lost. */
    @Native public static final int BAD = 1;

    private ConnStatus() {
    }

    /**
     * Returns the libpq name of a status value.
     *
     * @param status a status value
     * @return {@code "CONNECTION_OK"}, {@code "CONNECTION_BAD"} or {@code "CONNECTION_<n>"}
     */
    public static String name(int status) {
        switch (status) {
            case OK:
                return "CONNECTION_OK";
            case BAD:
                return "CONNECTION_BAD";
            default:
                return "CONNECTION_" + status;
        }
    }
}
