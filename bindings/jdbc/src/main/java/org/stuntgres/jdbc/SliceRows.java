package org.stuntgres.jdbc;

import java.sql.SQLException;

/** Row data that arrives in slices and can be released before it is complete. */
interface SliceRows extends ResultData {
    /** Returns whether every slice has been fetched. */
    boolean complete();

    /**
     * Fetches the next slice and appends it. The caller holds connection.lock.
     *
     * @param size the maximum number of rows to request; at least one
     * @return whether the fetch added rows
     * @throws SQLException when the fetch fails or a finished portal cannot be released
     */
    boolean fetchSlice(int size) throws SQLException;

    /** Releases the server-side cursor; idempotent. The caller holds connection.lock. */
    void close() throws SQLException;
}