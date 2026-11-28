package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.sql.Savepoint;
import java.util.Properties;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.TransactionStatus;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/** JDBC savepoints of one connection. */
abstract class ConnSavepoints extends ConnTxnOptions {
    private static final String AUTOCOMMIT_MESSAGE =
            "Cannot use a savepoint in auto-commit mode.";

    // Guarded by the connection lock. Never reset: unnamed savepoints are numbered
    // monotonically per connection, starting at 1 (design 6.4).
    private int savepointCount;

    ConnSavepoints(Properties info, String url) throws SQLException {
        super(info, url);
    }

    @Override
    public Savepoint setSavepoint() throws SQLException {
        lock.lock();
        try {
            checkOpen();
            if (getAutoCommit()) {
                throw new PSQLException(AUTOCOMMIT_MESSAGE,
                        PSQLState.NO_ACTIVE_SQL_TRANSACTION);
            }
            PSQLSavepoint savepoint = new PSQLSavepoint(++savepointCount);
            beginIfIdle();
            execOwn("SAVEPOINT " + savepoint.getPGName());
            return savepoint;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public Savepoint setSavepoint(String name) throws SQLException {
        lock.lock();
        try {
            checkOpen();
            if (getAutoCommit()) {
                throw new PSQLException(AUTOCOMMIT_MESSAGE,
                        PSQLState.NO_ACTIVE_SQL_TRANSACTION);
            }
            PSQLSavepoint savepoint = new PSQLSavepoint(name);
            beginIfIdle();
            execOwn("SAVEPOINT " + savepoint.getPGName());
            return savepoint;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void rollback(Savepoint savepoint) throws SQLException {
        lock.lock();
        try {
            checkOpen();
            PSQLSavepoint target = (PSQLSavepoint) savepoint;
            execOwn("ROLLBACK TO SAVEPOINT " + target.getPGName());
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void releaseSavepoint(Savepoint savepoint) throws SQLException {
        lock.lock();
        try {
            checkOpen();
            PSQLSavepoint target = (PSQLSavepoint) savepoint;
            execOwn("RELEASE SAVEPOINT " + target.getPGName());
            target.invalidate();
        } finally {
            lock.unlock();
        }
    }

    private void beginIfIdle() throws SQLException {
        if (transactionStatus() == TransactionStatus.IDLE) {
            execOwn(beginSql());
        }
    }

    private int transactionStatus() throws SQLException {
        try {
            return pq().transactionStatus();
        } catch (PqException e) {
            throw failure(e);
        }
    }
}