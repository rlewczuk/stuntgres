package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.ArrayList;
import java.util.List;

/** Statement state, including shared result membership. */
abstract class StmtCore extends StatementRoot {
    final PgConnection connection;

    // Guarded by connection.lock.
    boolean closed;
    final List<PgResultSet> openResultSets = new ArrayList<>();

    StmtCore(PgConnection connection, int type, int concurrency, int holdability) {
        super();
        this.connection = connection;
    }

    // Called with connection.lock held.
    void resultSetClosed(PgResultSet resultSet) throws SQLException {
        openResultSets.remove(resultSet);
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
