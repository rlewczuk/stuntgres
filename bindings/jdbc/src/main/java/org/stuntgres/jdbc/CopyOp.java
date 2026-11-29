package org.stuntgres.jdbc;

import java.sql.SQLException;
import org.stuntgres.copy.CopyOperation;
import org.stuntgres.pq.ExecStatus;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqResult;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * The state and metadata shared by a COPY in either direction: the data formats, the
 * active flag, the handled row count and the connection token of the operation.
 * Every state read and write happens under the connection lock.
 */
abstract class CopyOp implements CopyOperation {
    private static final String INACTIVE_COPY =
            "This COPY operation is no longer active.";

    final ConnCopyState connection;
    final int token;

    private final int[] fieldFormats;
    private final int format;

    // Guarded by connection.lock.
    private boolean active = true;
    private long handled = -1;

    CopyOp(ConnCopyState connection, PqResult start, int token) {
        this.connection = connection;
        this.token = token;
        int count = start.columnCount();
        fieldFormats = new int[count];
        for (int i = 0; i < count; i++) {
            fieldFormats[i] = start.format(i);
        }
        format = count == 0 ? 0 : fieldFormats[0];
    }

    @Override
    public final int getFieldCount() {
        connection.lock.lock();
        try {
            return fieldFormats.length;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public final int getFormat() {
        connection.lock.lock();
        try {
            return format;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public final int getFieldFormat(int field) {
        connection.lock.lock();
        try {
            return fieldFormats[field];
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public final boolean isActive() {
        connection.lock.lock();
        try {
            return active && !connection.isClosed();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public final long getHandledRowCount() {
        connection.lock.lock();
        try {
            return handled;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public abstract void cancelCopy() throws SQLException;

    /** Marks the operation inactive; the caller holds the connection lock. */
    final void markInactive() {
        active = false;
    }

    /** Records the handled row count; the caller holds the connection lock. */
    final void handledRowCount(long count) {
        handled = count;
    }

    final void checkActive() throws SQLException {
        if (!active || connection.isClosed()) {
            throw new PSQLException(INACTIVE_COPY, PSQLState.OBJECT_NOT_IN_STATE);
        }
    }

    final SQLException failCopy(PqException e) {
        markInactive();
        SQLException primary = connection.failure(e);
        try {
            connection.copyFinished(this, true);
        } catch (Throwable secondary) {
            suppress(primary, secondary);
        }
        return primary;
    }

    static boolean isError(int status) {
        return status == ExecStatus.FATAL_ERROR || status == ExecStatus.NONFATAL_ERROR
                || status == ExecStatus.BAD_RESPONSE;
    }

    static void suppress(Throwable primary, Throwable secondary) {
        if (primary != secondary) {
            try {
                primary.addSuppressed(secondary);
            } catch (Throwable ignored) {
                // Recording a secondary failure must not replace the primary.
            }
        }
    }
}