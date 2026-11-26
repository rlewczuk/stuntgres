package org.stuntgres.jdbc;

import java.sql.SQLException;

/** Shared result ownership and close state; navigation is RS-01A-FORWARD. */
abstract class RsCore extends ResultSetRoot {
    final StmtCore statement;
    final PgConnection connection;

    // Guarded by connection.lock; null after close.
    ResultData data;

    RsCore(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super();
        this.statement = statement;
        this.connection = connection;
        this.data = data;
    }

    @Override
    public void close() throws SQLException {
        connection.lock.lock();
        try {
            if (data == null) {
                return;
            }
            data = null;
            if (statement != null) {
                statement.resultSetClosed((PgResultSet) this);
            }
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean isClosed() throws SQLException {
        connection.lock.lock();
        try {
            return data == null;
        } finally {
            connection.lock.unlock();
        }
    }
}
