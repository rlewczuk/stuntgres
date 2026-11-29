package org.stuntgres.jdbc;

import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.SQLWarning;
import java.util.ArrayList;
import java.util.List;
import org.stuntgres.pq.PqResult;

/** Statement state, including shared result membership. */
abstract class StmtCore extends StatementRoot {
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
        this.fetchSize = connection.defaultRowFetchSize;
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
        // Each result removes itself through resultSetClosed; closing the tail avoids shifting.
        while (!openResultSets.isEmpty()) {
            openResultSets.get(openResultSets.size() - 1).close();
        }
        results.clear();
        resultIndex = 0;
        keyParts.clear();
        // Keep keysRequested: parsing sets the next execution's intent before this cleanup.
        lastOid = 0;
        clearWarningChain();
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
