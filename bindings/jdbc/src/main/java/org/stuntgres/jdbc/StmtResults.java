package org.stuntgres.jdbc;

import java.sql.ResultSet;
import java.sql.SQLException;

/** Reads and advances the outcomes published by statement execution. */
abstract class StmtResults extends StmtExecute {
    StmtResults(PgConnection connection, int type, int concurrency, int holdability) {
        super(connection, type, concurrency, holdability);
    }

    @Override
    public ResultSet getResultSet() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return resultSet(resultIndex);
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int getUpdateCount() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            long count = currentCount();
            return count > Integer.MAX_VALUE ? SUCCESS_NO_INFO : (int) count;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public long getLargeUpdateCount() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return currentCount();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean getMoreResults() throws SQLException {
        return getMoreResults(CLOSE_ALL_RESULTS);
    }

    @Override
    public boolean getMoreResults(int current) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            switch (current) {
                case KEEP_CURRENT_RESULT -> {
                    // Retain the current result if it was handed out.
                }
                case CLOSE_CURRENT_RESULT -> {
                    StmtResult result = currentResult();
                    if (result != null) {
                        if (result.resultSet != null) {
                            result.resultSet.close();
                        } else {
                            closeUnhanded(result);
                        }
                    }
                }
                case CLOSE_ALL_RESULTS -> {
                    // Release the unhanded current outcome (a portal closes its portal and
                    // named statement) before the cursor advances; handed-out results close
                    // below.
                    StmtResult result = currentResult();
                    if (result != null) {
                        closeUnhanded(result);
                    }
                    // Each close removes its own membership without moving the cursor.
                    while (!openResultSets.isEmpty()) {
                        openResultSets.get(openResultSets.size() - 1).close();
                    }
                }
                default -> throw Errors.invalidValue("current", current);
            }
            if (resultIndex < results.size()) {
                resultIndex++;
            }
            StmtResult next = currentResult();
            return next != null && next.rows != null;
        } finally {
            connection.lock.unlock();
        }
    }

    // The caller holds connection.lock.
    private StmtResult currentResult() {
        return resultIndex < results.size() ? results.get(resultIndex) : null;
    }

    private long currentCount() {
        StmtResult result = currentResult();
        return result == null ? -1 : result.count;
    }
}
