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
        int availableRows = data.rowCount();
        this.rowCount = maxRows > 0 ? Math.min(maxRows, availableRows) : availableRows;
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
            return rowCount > 0 && row >= rowCount;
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
            return rowCount > 0 && row == rowCount - 1;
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
