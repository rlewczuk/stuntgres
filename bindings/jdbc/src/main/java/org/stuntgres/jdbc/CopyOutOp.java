package org.stuntgres.jdbc;

import java.sql.SQLException;
import org.stuntgres.copy.CopyOut;
import org.stuntgres.pq.ExecStatus;
import org.stuntgres.pq.PqCancel;
import org.stuntgres.pq.PqConnection;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqResult;
import org.stuntgres.util.PSQLException;

/**
 * A COPY TO STDOUT in progress: the operation hands out the server's rows one at a time
 * and returns null at the end of the copy, where the handled row count is taken from the
 * server's command tag; cancelling discards the rows the server still sends. Every public
 * method holds the connection lock, and a pq failure is mapped to a JDBC exception.
 */
final class CopyOutOp extends CopyOp implements CopyOut {
    // The driver's own abort text sent when draining a following copy from the client.
    private static final String CANCEL_TEXT = "COPY cancelled by the client.";

    CopyOutOp(ConnCopyState connection, PqResult start, int token) {
        super(connection, start, token);
    }

    /** Reads the next row, or returns null once the end of the copy is drained. */
    @Override
    public byte[] readFromCopy() throws SQLException {
        connection.lock.lock();
        try {
            checkActive();
            PqConnection pq = connection.pq();
            byte[] row;
            try {
                row = pq.getCopyData();
            } catch (PqException e) {
                throw failCopy(e);
            }
            return row != null ? row : endOfCopy(pq);
        } finally {
            connection.lock.unlock();
        }
    }

    /** Reads the next row; the argument is ignored because only the blocking read exists. */
    @Override
    public byte[] readFromCopy(boolean block) throws SQLException {
        return readFromCopy();
    }

    /** Cancels the copy, discards what the server still sends and finishes it. */
    @Override
    public void cancelCopy() throws SQLException {
        connection.lock.lock();
        try {
            checkActive();
            PqCancel handle = connection.cancelHandle();
            if (handle != null) {
                try {
                    handle.cancel();
                } catch (PqException ignored) {
                    // Best effort; the local state is finished below.
                }
            }
            PqConnection pq = connection.pq();
            try {
                while (pq.getCopyData() != null) {
                    // Discard the rows the server still sends.
                }
            } catch (PqException ignored) {
                // Best effort; the result drain below keeps the connection usable.
            }
            try {
                while (pq.getResult() != null) {
                    // Discard the abort result; a cancel records no row count.
                }
            } catch (PqException ignored) {
                // Best effort; the operation is finished regardless.
            }
            try {
                connection.drainNotices(connection::addWarning);
            } catch (SQLException ignored) {
                // Notices are best effort here; the operation is finished regardless.
            }
            connection.copyFinished(this, true);
        } finally {
            connection.lock.unlock();
        }
    }

    /** The lock is held; drain the end of the copy and return null. */
    private byte[] endOfCopy(PqConnection pq) throws SQLException {
        long count = -1;
        boolean sawCommandOk = false;
        boolean aborted = false;
        PqResult error = null;
        try {
            for (PqResult result; (result = pq.getResult()) != null;) {
                int status = result.status();
                if (status == ExecStatus.COMMAND_OK && !sawCommandOk) {
                    sawCommandOk = true;
                    String tuples = result.commandTuples();
                    if (!tuples.isEmpty()) {
                        count = Long.parseLong(tuples);
                    }
                } else if (isError(status) && error == null) {
                    error = result;
                } else if (status == ExecStatus.COPY_OUT) {
                    while (pq.getCopyData() != null) {
                        // Discard data of a following copy to the client.
                    }
                } else if ((status == ExecStatus.COPY_IN || status == ExecStatus.COPY_BOTH)
                        && !aborted) {
                    aborted = true;
                    pq.putCopyEnd(CANCEL_TEXT);
                }
            }
        } catch (PqException e) {
            throw failCopy(e);
        }
        SQLException noticeFailure = null;
        try {
            connection.drainNotices(connection::addWarning);
        } catch (SQLException e) {
            noticeFailure = e;
        }
        if (error != null) {
            PSQLException primary = Errors.server(error, connection.logServerErrorDetail());
            if (noticeFailure != null) {
                suppress(primary, noticeFailure);
            }
            try {
                connection.copyFinished(this, true);
            } catch (SQLException | RuntimeException | Error failure) {
                suppress(primary, failure);
            }
            throw primary;
        }
        handledRowCount(count);
        try {
            connection.copyFinished(this, false);
        } catch (SQLException | RuntimeException | Error failure) {
            if (noticeFailure != null) {
                suppress(failure, noticeFailure);
            }
            throw failure;
        }
        if (noticeFailure != null) {
            throw noticeFailure;
        }
        return null;
    }
}