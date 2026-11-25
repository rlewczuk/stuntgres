package org.stuntgres.pq;

import java.lang.ref.Reference;

/** The libspq extensions that work on a connected database; a real libpq has none of them. */
public final class PqExt {
    private PqExt() {
    }

    /**
     * Removes all persistent objects and data of the connected database.
     *
     * @param connection an open connection
     * @throws PqException kind CALL_FAILED with the connection's message
     */
    public static void reset(ConnBase connection) throws PqException {
        try {
            PqLibrary.require(Feature.EXT_RESET);
            if (PqLibrary.checkedNonnegative(reset0(connection.handle())) == 0) {
                throw new PqException(PqException.CALL_FAILED,
                    "resetting the database failed: " + connection.errorMessage());
            }
        } finally {
            Reference.reachabilityFence(connection);
        }
    }

    /**
     * Serializes the connected database.
     *
     * @param connection an open connection
     * @return the dump
     * @throws PqException kind CALL_FAILED with the connection's message
     */
    public static byte[] dump(ConnBase connection) throws PqException {
        try {
            PqLibrary.require(Feature.EXT_DUMP);
            byte[] dump = (byte[]) PqLibrary.checkedNullable(
                dump0(connection.handle()), PqExt.class);
            if (dump == null) {
                throw new PqException(PqException.CALL_FAILED,
                    "dumping the database failed: " + connection.errorMessage());
            }
            return dump;
        } finally {
            Reference.reachabilityFence(connection);
        }
    }

    /**
     * Replaces the connected database with the content of a dump.
     *
     * @param connection an open connection
     * @param dump a nonnull dump made by {@link #dump(ConnBase)}
     * @throws PqException kind BAD_ARGUMENT with {@code the dump is null} for null
     *         after feature and live handle admission
     * @throws PqException kind CALL_FAILED with the connection's message
     */
    public static void restore(ConnBase connection, byte[] dump) throws PqException {
        try {
            PqLibrary.require(Feature.EXT_RESTORE);
            long handle = connection.handle();
            if (dump == null) {
                throw new PqException(PqException.BAD_ARGUMENT, "the dump is null");
            }
            if (PqLibrary.checkedNonnegative(restore0(handle, dump)) == 0) {
                throw new PqException(PqException.CALL_FAILED,
                    "restoring the database failed: " + connection.errorMessage());
            }
        } finally {
            Reference.reachabilityFence(connection);
        }
    }

    private static native int reset0(long handle) throws PqException;

    private static native Object dump0(long handle) throws PqException;

    private static native int restore0(long handle, byte[] dump) throws PqException;
}
