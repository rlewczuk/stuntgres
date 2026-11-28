package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;
import java.util.concurrent.Executor;
import org.stuntgres.pq.ExecStatus;
import org.stuntgres.pq.PqCancel;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqResult;

/** Connection validity, abort and the stored network timeout (CONN-06-VALID). */
abstract class ConnValid extends ConnSettings {
    private volatile boolean aborted;   // Set by abort before its task; seen by isClosed().
    private int networkTimeout;         // Guarded by lock.

    ConnValid(Properties info, String url) throws SQLException {
        super(info, url);
    }

    @Override
    public boolean isClosed() {
        return aborted || super.isClosed();
    }

    @Override
    public boolean isValid(int timeout) throws SQLException {
        if (timeout < 0) {
            throw Errors.invalidValue("timeout", timeout);
        }
        if (isClosed()) {
            return false;
        }
        lock.lock();
        try {
            if (isClosed()) {
                return false;
            }
            Object armed = timeout > 0
                    ? CancelTimer.schedule(this::cancelQuietly, timeout * 1000L) : null;
            try {
                PqResult result = pq().exec("");
                if (result.status() == ExecStatus.EMPTY_QUERY) {
                    return true;
                }
                return result.status() == ExecStatus.FATAL_ERROR
                        && "25P02".equals(result.sqlState());
            } catch (PqException | SQLException broken) {
                return false;
            } finally {
                if (armed != null) {
                    CancelTimer.cancel(armed);
                }
            }
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void abort(Executor executor) throws SQLException {
        if (executor == null) {
            throw new SQLException("executor is null");
        }
        if (isClosed()) {
            return;
        }
        aborted = true;
        executor.execute(this::abortNow);
    }

    @Override
    public void setNetworkTimeout(Executor executor, int milliseconds) throws SQLException {
        lock.lock();
        try {
            if (isClosed()) {
                throw Errors.closedConnection();
            }
            if (milliseconds < 0) {
                throw Errors.invalidValue("networkTimeout", milliseconds);
            }
            networkTimeout = milliseconds;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public int getNetworkTimeout() throws SQLException {
        lock.lock();
        try {
            if (isClosed()) {
                throw Errors.closedConnection();
            }
            return networkTimeout;
        } finally {
            lock.unlock();
        }
    }

    private void cancelQuietly() {
        PqCancel handle = cancelHandle();
        if (handle == null) {
            return;
        }
        try {
            handle.cancel();
        } catch (PqException ignored) {
            // A failed cancel leaves the command to its own end; there is no caller to tell.
        }
    }

    private void abortNow() {
        cancelQuietly();
        try {
            close();
        } catch (SQLException ignored) {
            // The session is abandoned; a Runnable has no caller to report the close to.
        }
    }
}