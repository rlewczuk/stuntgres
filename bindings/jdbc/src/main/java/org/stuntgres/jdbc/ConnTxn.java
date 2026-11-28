package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;
import org.stuntgres.core.NativeStatement;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.TransactionStatus;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/** JDBC autocommit and transaction boundaries. */
abstract class ConnTxn extends ConnOwnSql {
    private static final int ATOMIC_AUTO_BEGIN = 1;

    // Guarded by the connection lock. Transaction state itself comes from pq.
    private boolean autoCommit = true;

    ConnTxn(Properties info, String url) throws SQLException {
        super(info, url);
    }

    @Override
    public boolean getAutoCommit() throws SQLException {
        lock.lock();
        try {
            checkOpen();
            return autoCommit;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void setAutoCommit(boolean on) throws SQLException {
        lock.lock();
        try {
            checkOpen();
            if (autoCommit == on) {
                return;
            }
            if (on && transactionStatus() != TransactionStatus.IDLE) {
                execOwn("COMMIT");
                checkSession();
            }
            autoCommit = on;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void commit() throws SQLException {
        lock.lock();
        try {
            checkOpen();
            if (autoCommit) {
                throw new PSQLException("Cannot commit when autoCommit is enabled.",
                        PSQLState.NO_ACTIVE_SQL_TRANSACTION);
            }
            if (transactionStatus() != TransactionStatus.IDLE) {
                // An aborted transaction may complete this COMMIT with a successful ROLLBACK.
                execOwn("COMMIT");
                checkSession();
            }
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void rollback() throws SQLException {
        lock.lock();
        try {
            checkOpen();
            if (autoCommit) {
                throw new PSQLException("Cannot rollback when autoCommit is enabled.",
                        PSQLState.NO_ACTIVE_SQL_TRANSACTION);
            }
            if (transactionStatus() != TransactionStatus.IDLE) {
                execOwn("ROLLBACK");
                checkSession();
            }
        } finally {
            lock.unlock();
        }
    }

    @Override
    int beginExecute(NativeStatement first, boolean atomic) throws SQLException {
        if ((!autoCommit || atomic) && transactionStatus() == TransactionStatus.IDLE) {
            execOwn(beginSql());
            return autoCommit ? ATOMIC_AUTO_BEGIN : 0;
        }
        return 0;
    }

    @Override
    void endExecute(int token, boolean failed) throws SQLException {
        if ((token & ATOMIC_AUTO_BEGIN) != 0) {
            // Only the backend knows whether the transaction failed or already ended.
            int status = transactionStatus();
            if (status == TransactionStatus.INTRANS) {
                execOwn("COMMIT");
            } else if (status == TransactionStatus.INERROR) {
                execOwn("ROLLBACK");
            }
        }
        super.endExecute(token, failed);
    }

    private int transactionStatus() throws SQLException {
        try {
            return pq().transactionStatus();
        } catch (PqException e) {
            throw failure(e);
        }
    }
}
