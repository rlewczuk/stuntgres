package org.stuntgres.jdbc;

import java.sql.Blob;
import java.sql.Clob;
import java.sql.Connection;
import java.sql.NClob;
import java.sql.SQLException;
import java.sql.Struct;
import java.util.List;
import java.util.Properties;
import org.stuntgres.PGConnection;
import org.stuntgres.PGNotification;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqExt;
import org.stuntgres.pq.PqNotification;
import org.stuntgres.pq.TransactionStatus;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/** Stuntgres implementation of a JDBC connection. */
public final class PgConnection extends ConnCopyState implements Connection, PGConnection {
    private static final long SLICE_MILLIS = 500L;
    private static final PGNotification[] EMPTY_NOTIFICATIONS = new PGNotification[0];
    private static final String IN_TRANSACTION =
            "This operation cannot run inside a transaction.";
    private static final String NULL_DUMP = "The dump must not be null.";

    /**
     * Creates a connection from the parsed connection properties and JDBC URL.
     *
     * @param info the parsed connection properties
     * @param url the JDBC URL
     * @throws SQLException if opening the connection fails
     */
    public PgConnection(Properties info, String url) throws SQLException {
        super(info, url);
        VersionCheck.check(this);
    }

    /**
     * Returns the notifications received since the last call, without waiting.
     *
     * @return the notifications in arrival order; an empty array when none arrived
     * @throws SQLException when the connection is closed ({@code 08003}) or a copy is
     *         in progress ({@code 55000})
     */
    @Override
    public PGNotification[] getNotifications() throws SQLException {
        return getNotifications(-1);
    }

    /**
     * Returns the notifications received, waiting as the timeout asks.
     *
     * @param timeoutMillis the longest wait in milliseconds; zero waits until one
     *        notification arrives, a negative value does not wait
     * @return the notifications in arrival order; an empty array when the wait ended
     *         without a notification
     * @throws SQLException when the connection is closed ({@code 08003}) or a copy is
     *         in progress ({@code 55000})
     */
    @Override
    public PGNotification[] getNotifications(int timeoutMillis) throws SQLException {
        if (timeoutMillis < 0) {
            lock.lock();
            try {
                return convert(collectLocked(0L));
            } finally {
                lock.unlock();
            }
        }
        long deadline = timeoutMillis == 0
                ? Long.MAX_VALUE
                : System.nanoTime() + timeoutMillis * 1_000_000L;
        while (true) {
            long slice = SLICE_MILLIS;
            if (timeoutMillis > 0) {
                long remainingNanos = deadline - System.nanoTime();
                if (remainingNanos <= 0) {
                    return EMPTY_NOTIFICATIONS;
                }
                long remainingMillis = (remainingNanos + 999_999L) / 1_000_000L;
                slice = Math.min(SLICE_MILLIS, remainingMillis);
            }
            List<PqNotification> found;
            lock.lock();
            try {
                found = collectLocked(slice);
            } finally {
                lock.unlock();
            }
            if (!found.isEmpty()) {
                return convert(found);
            }
            if (isClosed()) {
                throw Errors.closedConnection();
            }
        }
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

    @Override
    public Clob createClob() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "createClob()");
    }

    @Override
    public Blob createBlob() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "createBlob()");
    }

    @Override
    public NClob createNClob() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "createNClob()");
    }

    @Override
    public Struct createStruct(String arg0, Object[] arg1) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "createStruct(String, Object[])");
    }

    /** Collects under the connection lock; the caller holds the lock. */
    private List<PqNotification> collectLocked(long timeoutMillis) throws SQLException {
        checkOpen();
        checkNoCopy();
        try {
            List<PqNotification> found = pq().notifies(timeoutMillis);
            drainNotices(this::addWarning);
            return found;
        } catch (PqException e) {
            throw failure(e);
        }
    }

    private static PGNotification[] convert(List<PqNotification> found) {
        if (found.isEmpty()) {
            return EMPTY_NOTIFICATIONS;
        }
        PGNotification[] result = new PGNotification[found.size()];
        for (int index = 0; index < result.length; index++) {
            PqNotification notification = found.get(index);
            result[index] = new NotificationImpl(notification.channel(),
                    notification.backendPid(), notification.payload());
        }
        return result;
    }

    /** Raises 25001 unless the pq transaction status is idle; the caller holds the lock. */
    private void checkIdle() throws SQLException {
        if (transactionStatus() != TransactionStatus.IDLE) {
            throw new PSQLException(IN_TRANSACTION, PSQLState.ACTIVE_SQL_TRANSACTION);
        }
    }
}
