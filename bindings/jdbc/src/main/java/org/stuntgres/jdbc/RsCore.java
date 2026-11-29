package org.stuntgres.jdbc;

import java.sql.ResultSet;
import java.sql.ResultSetMetaData;
import java.sql.SQLException;
import java.sql.SQLWarning;
import java.sql.Statement;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/** Shared result ownership, lifetime and forward cursor state. */
abstract class RsCore extends ResultSetRoot {
    final StmtCore statement;
    final PgConnection connection;
    final int type;
    final int concurrency;
    final int holdability;
    final int maxFieldSize;
    // The row limit of this result set and its lazily fetched slices, if any.
    final int rowLimit;
    final SliceRows slices;

    // Guarded by connection.lock. Data is null after close.
    ResultData data;
    int rowCount;
    int row = -1;
    int fetchSize;
    int fetchDirection;
    private PgResultSetMetaData metadata;

    RsCore(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super();
        this.statement = statement;
        this.connection = connection;
        this.data = data;
        this.type = type;
        this.concurrency = concurrency;
        this.holdability = holdability;
        this.maxFieldSize = maxFieldSize;
        this.rowLimit = maxRows > 0 ? maxRows : Integer.MAX_VALUE;
        this.slices = data instanceof SliceRows slice ? slice : null;
        int availableRows = data.rowCount();
        this.rowCount = Math.min(rowLimit, availableRows);
        this.fetchSize = statement == null ? 0 : statement.fetchSize;
        this.fetchDirection = statement == null ? ResultSet.FETCH_FORWARD : statement.fetchDirection;
    }

    @Override
    public void close() throws SQLException {
        connection.lock.lock();
        try {
            if (data == null) {
                return;
            }
            data = null;
            SQLException failure = null;
            try {
                if (slices != null) {
                    slices.close();
                }
            } catch (SQLException releaseFailure) {
                failure = releaseFailure;
            }
            try {
                if (statement != null) {
                    statement.resultSetClosed((PgResultSet) this);
                }
            } catch (SQLException notifyFailure) {
                if (failure == null) {
                    failure = notifyFailure;
                } else {
                    StmtRun.suppress(failure, notifyFailure);
                }
            }
            if (failure != null) {
                throw failure;
            }
        } finally {
            connection.lock.unlock();
        }
    }

    // The caller holds connection.lock. At least one row is always asked for: the caller
    // only fetches below the row limit.
    private int clampedSize() {
        int remaining = rowLimit - rowCount;
        return fetchSize == 0 ? remaining : Math.min(fetchSize, remaining);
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

    // The caller holds connection.lock. The copied rows outlive the connection.
    final void checkOpen() throws SQLException {
        if (data == null) {
            throw Errors.closedResultSet();
        }
    }

    // The caller holds connection.lock.
    final void checkScrollable() throws SQLException {
        checkOpen();
        if (type == ResultSet.TYPE_FORWARD_ONLY) {
            throw new PSQLException(
                    "The operation requires a scrollable ResultSet, but this one is FORWARD_ONLY.",
                    PSQLState.INVALID_CURSOR_STATE);
        }
    }

    @Override
    public boolean next() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (slices != null && row + 1 >= rowCount && rowCount < rowLimit
                    && !slices.complete()) {
                slices.fetchSlice(clampedSize());
                rowCount = Math.min(rowLimit, slices.rowCount());
            }
            if (row < rowCount) {
                row++;
            }
            return row < rowCount;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean isBeforeFirst() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return rowCount > 0 && row < 0;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean isAfterLast() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return rowCount > 0 && row >= rowCount
                    && (slices == null || slices.complete() || rowCount >= rowLimit);
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean isFirst() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return rowCount > 0 && row == 0;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean isLast() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            boolean last = rowCount > 0 && row == rowCount - 1;
            if (!last || slices == null || slices.complete() || rowCount >= rowLimit) {
                return last;
            }
            // pgjdbc's isLast() spends one round trip to answer exactly.
            slices.fetchSlice(clampedSize());
            rowCount = Math.min(rowLimit, slices.rowCount());
            return rowCount <= row + 1;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int getRow() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return row >= 0 && row < rowCount ? row + 1 : 0;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public Statement getStatement() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return statement;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int getType() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return type;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int getConcurrency() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return concurrency;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public String getCursorName() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return null;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public SQLWarning getWarnings() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return null;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void clearWarnings() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public ResultSetMetaData getMetaData() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (metadata == null) {
                metadata = new PgResultSetMetaData(connection, data);
            }
            return metadata;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public <T> T unwrap(Class<T> iface) throws SQLException {
        connection.lock.lock();
        try {
            if (iface.isInstance(this)) {
                return iface.cast(this);
            }
            throw Errors.cannotUnwrap(iface);
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean isWrapperFor(Class<?> iface) throws SQLException {
        connection.lock.lock();
        try {
            return iface.isInstance(this);
        } finally {
            connection.lock.unlock();
        }
    }
}
