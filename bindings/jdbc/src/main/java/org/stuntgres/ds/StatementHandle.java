package org.stuntgres.ds;

import java.sql.Connection;
import java.sql.Statement;

/**
 * Stub for the statement handles of POOL-02-STATEMENTS: it returns the physical statement
 * unchanged, so no statement call reaches the connection handle in this part.
 */
final class StatementHandle {
    private StatementHandle() {
    }

    /**
     * Returns the statement handed to the caller.
     *
     * @param handle the connection handle that created the statement
     * @param proxy the connection proxy that created the statement
     * @param statement the physical statement
     * @return {@code statement} unchanged; POOL-02-STATEMENTS replaces this
     */
    static Statement wrap(ConnectionHandle handle, Connection proxy, Statement statement) {
        return statement;
    }
}