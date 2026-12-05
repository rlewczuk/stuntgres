package org.stuntgres.jdbc;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.sql.SQLException;
import org.stuntgres.copy.CopyIn;
import org.stuntgres.pq.ExecStatus;
import org.stuntgres.pq.PqConnection;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqResult;
import org.stuntgres.util.ByteStreamWriter;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * A COPY FROM STDIN in progress: sends the client's rows, ends or cancels the copy and
 * reports the row count of the server's command tag.
 */
final class CopyInOp extends CopyOp implements CopyIn {
    private static final String CANCEL_TEXT = "COPY cancelled by the client.";

    CopyInOp(ConnCopyState connection, PqResult start, int token) {
        super(connection, start, token);
    }

    @Override
    public void writeToCopy(byte[] buf, int off, int siz) throws SQLException {
        connection.lock.lock();
        try {
            checkActive();
            connection.pq().putCopyData(buf, off, siz);
        } catch (PqException e) {
            throw failCopy(e);
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void writeToCopy(ByteStreamWriter from) throws SQLException {
        connection.lock.lock();
        try {
            checkActive();
            ByteArrayOutputStream buffer =
                    new ByteArrayOutputStream(Math.max(0, from.getLength()));
            try {
                from.writeTo(() -> buffer);
            } catch (IOException e) {
                throw new PSQLException("Writing the COPY data failed.",
                        PSQLState.CONNECTION_FAILURE, e);
            }
            byte[] bytes = buffer.toByteArray();
            connection.pq().putCopyData(bytes, 0, bytes.length);
        } catch (PqException e) {
            throw failCopy(e);
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void flushCopy() throws SQLException {
        connection.lock.lock();
        try {
            checkActive();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public long endCopy() throws SQLException {
        connection.lock.lock();
        try {
            checkActive();
            PqConnection pq = connection.pq();
            long count = -1;
            boolean sawCommandOk = false;
            boolean aborted = false;
            PqResult error = null;
            try {
                pq.putCopyEnd(null);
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
                            // Discard data of a copy to the client that follows the text.
                        }
                    } else if ((status == ExecStatus.COPY_IN
                            || status == ExecStatus.COPY_BOTH) && !aborted) {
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
                PSQLException primary = connection.serverError(error);
                if (noticeFailure != null) {
                    Errors.suppress(primary, noticeFailure);
                }
                try {
                    connection.copyFinished(this, true);
                } catch (SQLException | RuntimeException | Error failure) {
                    Errors.suppress(primary, failure);
                }
                throw primary;
            }
            handledRowCount(count);
            try {
                connection.copyFinished(this, false);
            } catch (SQLException | RuntimeException | Error failure) {
                if (noticeFailure != null) {
                    Errors.suppress(failure, noticeFailure);
                }
                throw failure;
            }
            if (noticeFailure != null) {
                throw noticeFailure;
            }
            return count;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void cancelCopy() throws SQLException {
        connection.lock.lock();
        try {
            checkActive();
            PqConnection pq = connection.pq();
            boolean aborted = false;
            try {
                pq.putCopyEnd(CANCEL_TEXT);
                for (PqResult result; (result = pq.getResult()) != null;) {
                    int status = result.status();
                    if (status == ExecStatus.COPY_OUT) {
                        while (pq.getCopyData() != null) {
                            // Discard the rest of a copy to the client before cancelling.
                        }
                    } else if ((status == ExecStatus.COPY_IN
                            || status == ExecStatus.COPY_BOTH) && !aborted) {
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
            try {
                connection.copyFinished(this, true);
            } catch (SQLException | RuntimeException | Error failure) {
                if (noticeFailure != null) {
                    Errors.suppress(failure, noticeFailure);
                }
                throw failure;
            }
            if (noticeFailure != null) {
                throw noticeFailure;
            }
        } finally {
            connection.lock.unlock();
        }
    }
}