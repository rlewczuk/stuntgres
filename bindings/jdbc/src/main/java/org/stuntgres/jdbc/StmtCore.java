package org.stuntgres.jdbc;

import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.SQLWarning;
import java.sql.Statement;
import java.util.ArrayList;
import java.util.List;
import org.stuntgres.pq.PqResult;

/** Statement state, including shared result membership. */
abstract class StmtCore implements Statement {
    private static final ResultData EMPTY_KEYS =
            new MemoryResultData(new String[0], new int[0], List.of());

    final PgConnection connection;
    final int resultSetType;
    final int resultSetConcurrency;
    final int resultSetHoldability;

    // Guarded by connection.lock.
    boolean closed;
    int maxRows;
    int maxFieldSize;
    int fetchSize;
    int fetchDirection = ResultSet.FETCH_FORWARD;
    boolean escapeProcessing = true;
    long timeoutMillis;
    boolean poolable;
    boolean closeOnCompletion;
    final List<StmtResult> results = new ArrayList<>();
    int resultIndex;
    final List<PqResult> keyParts = new ArrayList<>();
    boolean keysRequested;
    private PgResultSet capturedKeys;
    final List<PgResultSet> openResultSets = new ArrayList<>();
    long lastOid;
    private SQLWarning warnings;
    private SQLWarning warningTail;

    // Read without the connection lock by cancellation.
    volatile boolean executing;

    StmtCore(PgConnection connection, int type, int concurrency, int holdability) {
        super();
        this.connection = connection;
        this.resultSetType = type;
        this.resultSetConcurrency = concurrency;
        this.resultSetHoldability = holdability;
        this.fetchSize = connection.getDefaultFetchSize();
        // The connection's current whole-second value; int seconds times 1000L stays in long.
        this.timeoutMillis = connection.getQueryTimeout() * 1000L;
    }

    // The caller holds connection.lock.
    final void checkOpen() throws SQLException {
        connection.checkOpen();
        checkStatementOpen();
    }

    private void checkStatementOpen() throws SQLException {
        if (closed) {
            throw Errors.closedStatement();
        }
    }

    // The caller holds connection.lock.
    final void addWarning(SQLWarning warning) {
        if (warningTail == null) {
            warnings = warning;
        } else {
            warningTail.setNextWarning(warning);
        }
        SQLWarning tail = warning;
        for (SQLWarning next; (next = tail.getNextWarning()) != null;) {
            tail = next;
        }
        warningTail = tail;
    }

    // The caller holds connection.lock.
    final void closeResults() throws SQLException {
        Throwable primary = null;
        try {
            // Each result removes itself through resultSetClosed; closing the tail avoids shifting.
            while (!openResultSets.isEmpty()) {
                openResultSets.get(openResultSets.size() - 1).close();
            }
            SQLException unhanded = closeUnhandedResults(null);
            resultIndex = 0;
            // Keep keysRequested: parsing sets the next execution's intent before this cleanup.
            lastOid = 0;
            clearWarningChain();
            if (unhanded != null) {
                throw unhanded;
            }
        } catch (Throwable failure) {
            primary = failure;
            throw failure;
        } finally {
            try {
                retireKeys();
            } catch (Throwable failure) {
                if (primary == null) {
                    throw failure;
                }
                Errors.suppress(primary, failure);
            }
        }
    }

    // The caller holds connection.lock; a keys cursor is not a closeOnCompletion dependent.
    final void retireKeys() throws SQLException {
        PgResultSet old = capturedKeys;
        try {
            if (old != null) {
                capturedKeys = null;
                old.close();
            }
        } finally {
            keyParts.clear();
        }
    }

    int keyCursorType() {
        return resultSetType;
    }

    // The caller holds connection.lock; empty cursors share immutable data but not identity,
    // and keys are not closeOnCompletion dependents.
    private PgResultSet keyCursor(ResultData data) {
        return new PgResultSet(this, connection, data, keyCursorType(), ResultSet.CONCUR_READ_ONLY,
                resultSetHoldability, 0, maxFieldSize);
    }

    @Override
    public ResultSet getGeneratedKeys() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (keyParts.isEmpty()) {
                return keyCursor(EMPTY_KEYS);
            }
            if (capturedKeys == null) {
                capturedKeys = keyCursor(new PqResultData(keyParts));
            }
            return capturedKeys;
        } finally {
            connection.lock.unlock();
        }
    }

    // The caller holds connection.lock. Closes the row data of an outcome that was never
    // handed out; a handed-out result set owns its own close.
    final void closeUnhanded(StmtResult result) throws SQLException {
        if (result.resultSet == null && result.rows instanceof SliceRows slices) {
            slices.close();
        }
    }

    /**
     * Closes every outcome whose result set was never handed out and clears the outcome
     * list. The caller holds connection.lock.
     *
     * @param primary a failure the close failures are recorded on, or null
     * @return the first close failure when primary is null, otherwise null
     */
    final SQLException closeUnhandedResults(Throwable primary) {
        SQLException failure = null;
        for (StmtResult result : results) {
            try {
                closeUnhanded(result);
            } catch (SQLException closeFailure) {
                if (primary != null) {
                    Errors.suppress(primary, closeFailure);
                } else if (failure == null) {
                    failure = closeFailure;
                } else {
                    Errors.suppress(failure, closeFailure);
                }
            }
        }
        results.clear();
        return failure;
    }

    void startTimer() {
    }

    void stopTimer() {
    }

    // Called with connection.lock held.
    void resultSetClosed(PgResultSet resultSet) throws SQLException {
        openResultSets.remove(resultSet);
    }

    @Override
    public void close() throws SQLException {
        connection.lock.lock();
        try {
            if (closed) {
                return;
            }
            closeResults();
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

    @Override
    public Connection getConnection() throws SQLException {
        return connection;
    }

    @Override
    public SQLWarning getWarnings() throws SQLException {
        connection.lock.lock();
        try {
            checkStatementOpen();
            return warnings;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void clearWarnings() throws SQLException {
        connection.lock.lock();
        try {
            clearWarningChain();
        } finally {
            connection.lock.unlock();
        }
    }

    private void clearWarningChain() {
        warnings = null;
        warningTail = null;
    }
}
