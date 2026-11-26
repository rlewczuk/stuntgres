package org.stuntgres.jdbc;

import java.sql.SQLException;
import org.stuntgres.pq.PqCancel;
import org.stuntgres.pq.PqException;

/** Cancels an active statement without taking the connection lock. */
abstract class StmtCancel extends StmtLimits {
    // Written under connection.lock. Odd epochs denote active runs, even at timeout zero.
    private volatile long executionEpoch;
    private Object timer; // Guarded by connection.lock.

    StmtCancel(PgConnection connection, int type, int concurrency, int holdability) {
        super(connection, type, concurrency, holdability);
    }

    @Override
    public int getQueryTimeout() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return (int) (timeoutMillis / 1000L);
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void setQueryTimeout(int seconds) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (seconds < 0) {
                throw Errors.invalidValue("queryTimeout", seconds);
            }
            timeoutMillis = seconds * 1000L;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void cancel() throws SQLException {
        long epoch = executionEpoch;
        if ((epoch & 1L) == 0 || !executing || connection.isClosed()) {
            return;
        }
        PqCancel handle = connection.cancelHandle();
        if (handle == null) {
            return;
        }
        try {
            synchronized (handle) {
                if (executionEpoch == epoch && executing && !connection.isClosed()) {
                    handle.cancel();
                }
            }
        } catch (PqException failure) {
            throw Errors.pq(failure);
        }
    }

    // Called with connection.lock held.
    @Override
    void startTimer() {
        if (closed || connection.isClosed()) {
            return;
        }
        ++executionEpoch;
        if (timeoutMillis > 0) {
            timer = CancelTimer.schedule(this::cancelFromTimer, timeoutMillis);
        }
    }

    // Called with connection.lock held.
    @Override
    void stopTimer() {
        Object scheduled = timer;
        timer = null;
        try {
            if ((executionEpoch & 1L) != 0) {
                ++executionEpoch;
                PqCancel handle = connection.cancelHandle();
                if (handle != null) {
                    synchronized (handle) {
                        // Drain any dispatch admitted before the epoch was retired.
                    }
                }
            }
        } finally {
            // A claimed callback may need the cancel monitor before it can finish.
            if (scheduled != null) {
                CancelTimer.cancel(scheduled);
            }
        }
    }

    private void cancelFromTimer() {
        try {
            cancel();
        } catch (SQLException ignored) {
            // Only the execution thread can report the command's actual outcome.
        }
    }
}
