package org.stuntgres.jdbc;

import java.sql.SQLException;

/** Statement completion and the extension point for limits and hints. */
abstract class StmtLimits extends StmtResults {
    StmtLimits(PgConnection connection, int type, int concurrency, int holdability) {
        super(connection, type, concurrency, holdability);
    }

    @Override
    public void closeOnCompletion() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            closeOnCompletion = true;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean isCloseOnCompletion() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return closeOnCompletion;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    void resultSetClosed(PgResultSet resultSet) throws SQLException {
        boolean lastDependent = closeOnCompletion && openResultSets.size() == 1
                && openResultSets.get(0) == resultSet;
        super.resultSetClosed(resultSet);
        if (!lastDependent) {
            return;
        }
        for (int index = resultIndex; index < results.size(); index++) {
            StmtResult pending = results.get(index);
            if (pending.rows != null && pending.resultSet == null) {
                return;
            }
        }
        close();
    }
}
