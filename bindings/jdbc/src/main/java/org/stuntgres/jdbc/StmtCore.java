package org.stuntgres.jdbc;

import java.sql.SQLException;

/** Owned by STMT-01A-STATE. */
abstract class StmtCore extends StatementRoot {
    final PgConnection connection;

    // Guarded by connection.lock.
    boolean closed;

    StmtCore(PgConnection connection, int type, int concurrency, int holdability) {
        super();
        this.connection = connection;
    }

    @Override
    public void close() throws SQLException {
        connection.lock.lock();
        try {
            closed = true;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean isClosed() throws SQLException {
        connection.lock.lock();
        try {
            return closed;
        } finally {
            connection.lock.unlock();
        }
    }
}
