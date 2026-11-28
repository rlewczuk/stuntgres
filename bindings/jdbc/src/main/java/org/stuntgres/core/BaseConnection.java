package org.stuntgres.core;

import java.sql.Connection;
import java.sql.SQLException;
import org.stuntgres.PGConnection;
import org.stuntgres.copy.CopyOperation;
import org.stuntgres.pq.TransactionStatus;

/**
 * The connection surface the public packages use: JDBC, the Stuntgres extensions and the
 * feature entry points of this driver.
 */
public interface BaseConnection extends PGConnection, Connection {
    /**
     * Starts a COPY operation for the given SQL statement.
     *
     * @param sql the COPY statement
     * @return the operation in progress
     * @throws SQLException when the statement fails, a copy is already in progress
     *         ({@code 55000}) or the connection is closed ({@code 08003})
     */
    CopyOperation startCopy(String sql) throws SQLException;

    /**
     * Returns the transaction status of the session.
     *
     * @return a {@link TransactionStatus} constant
     * @throws SQLException when the connection is closed ({@code 08003})
     */
    int transactionStatus() throws SQLException;
}
