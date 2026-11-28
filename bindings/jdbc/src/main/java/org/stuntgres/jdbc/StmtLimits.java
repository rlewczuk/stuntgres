package org.stuntgres.jdbc;

import java.sql.ResultSet;
import java.sql.SQLException;

/** Statement limits, hints and completion. */
abstract class StmtLimits extends StmtResults {
    StmtLimits(PgConnection connection, int type, int concurrency, int holdability) {
        super(connection, type, concurrency, holdability);
    }

    @Override
    public int getMaxFieldSize() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return maxFieldSize;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void setMaxFieldSize(int size) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (size < 0) {
                throw Errors.invalidValue("maxFieldSize", size);
            }
            maxFieldSize = size;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int getMaxRows() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return maxRows;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void setMaxRows(int rows) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (rows < 0) {
                throw Errors.invalidValue("maxRows", rows);
            }
            maxRows = rows;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void setEscapeProcessing(boolean enable) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            escapeProcessing = enable;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void setCursorName(String name) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void setFetchDirection(int direction) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            fetchDirection = switch (direction) {
                case ResultSet.FETCH_FORWARD, ResultSet.FETCH_REVERSE, ResultSet.FETCH_UNKNOWN ->
                        direction;
                default -> throw Errors.invalidValue("fetchDirection", direction);
            };
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int getFetchDirection() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return fetchDirection;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void setFetchSize(int size) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (size < 0) {
                throw Errors.invalidValue("fetchSize", size);
            }
            fetchSize = size;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int getFetchSize() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return fetchSize;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int getResultSetConcurrency() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return resultSetConcurrency;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int getResultSetType() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return resultSetType;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int getResultSetHoldability() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return resultSetHoldability;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void setPoolable(boolean poolable) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            this.poolable = poolable;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean isPoolable() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return poolable;
        } finally {
            connection.lock.unlock();
        }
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
