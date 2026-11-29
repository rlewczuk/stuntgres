package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.List;
import java.util.Properties;
import org.stuntgres.PGNotification;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqNotification;

/**
 * The notification API of the connection: returns the notifications that arrived on the
 * channels this session listens to. A wait is split into slices so that a concurrent
 * close is delayed by at most one slice.
 */
abstract class ConnNotifications extends ConnCopyState {
    private static final long SLICE_MILLIS = 500L;
    private static final PGNotification[] EMPTY = new PGNotification[0];

    ConnNotifications(Properties info, String url) throws SQLException {
        super(info, url);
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
                    return EMPTY;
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
            return EMPTY;
        }
        PGNotification[] result = new PGNotification[found.size()];
        for (int index = 0; index < result.length; index++) {
            PqNotification notification = found.get(index);
            result[index] = new NotificationImpl(notification.channel(),
                    notification.backendPid(), notification.payload());
        }
        return result;
    }
}