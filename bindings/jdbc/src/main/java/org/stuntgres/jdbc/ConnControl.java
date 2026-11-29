package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqExt;
import org.stuntgres.pq.TransactionStatus;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/** Database reset, dump and restore: the cluster control methods of {@code PGConnection}. */
abstract class ConnControl extends ConnNotifications {
    private static final String IN_TRANSACTION =
            "This operation cannot run inside a transaction.";
    private static final String NULL_DUMP = "The dump must not be null.";

    ConnControl(Properties info, String url) throws SQLException {
        super(info, url);
    }

    /**
     * Reduces the connected database to an empty one; the cluster, its roles, the other
     * databases and this connection stay.
     *
     * @throws SQLException when the connection is closed ({@code 08003}), a copy is in
     *         progress ({@code 55000}), a transaction is open ({@code 25001}) or the
     *         loaded library is not libspq ({@code 0A000})
     */
    @Override
    public void resetDatabase() throws SQLException {
        lock.lock();
        try {
            checkOpen();
            checkNoCopy();
            checkIdle();
            try {
                PqExt.reset(pq());
            } catch (PqException e) {
                throw failure(e);
            }
            columnInfo.clear();
        } finally {
            lock.unlock();
        }
    }

    /**
     * Serializes the connected database in the engine's native dump format.
     *
     * @return the dump
     * @throws SQLException when the connection is closed ({@code 08003}), a copy is in
     *         progress ({@code 55000}), a transaction is open ({@code 25001}) or the
     *         loaded library is not libspq ({@code 0A000})
     */
    @Override
    public byte[] dump() throws SQLException {
        lock.lock();
        try {
            checkOpen();
            checkNoCopy();
            checkIdle();
            try {
                return PqExt.dump(pq());
            } catch (PqException e) {
                throw failure(e);
            }
        } finally {
            lock.unlock();
        }
    }

    /**
     * Replaces the connected database with a dump.
     *
     * @param dump the dump, not null
     * @throws SQLException when the dump is null ({@code 22023}), the connection is
     *         closed ({@code 08003}), a copy is in progress ({@code 55000}), a
     *         transaction is open ({@code 25001}) or the loaded library is not libspq
     *         ({@code 0A000})
     */
    @Override
    public void restore(byte[] dump) throws SQLException {
        lock.lock();
        try {
            checkOpen();
            checkNoCopy();
            checkIdle();
            if (dump == null) {
                throw new PSQLException(NULL_DUMP, PSQLState.INVALID_PARAMETER_VALUE);
            }
            try {
                PqExt.restore(pq(), dump);
            } catch (PqException e) {
                throw failure(e);
            }
            columnInfo.clear();
        } finally {
            lock.unlock();
        }
    }

    /** Raises 25001 unless the pq transaction status is idle; the caller holds the lock. */
    private void checkIdle() throws SQLException {
        try {
            if (pq().transactionStatus() != TransactionStatus.IDLE) {
                throw new PSQLException(IN_TRANSACTION, PSQLState.ACTIVE_SQL_TRANSACTION);
            }
        } catch (PqException e) {
            throw failure(e);
        }
    }
}