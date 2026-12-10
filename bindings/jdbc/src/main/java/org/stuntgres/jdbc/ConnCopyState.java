package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.List;
import java.util.Properties;
import org.stuntgres.PGProperty;
import org.stuntgres.copy.CopyManager;
import org.stuntgres.copy.CopyOperation;
import org.stuntgres.core.NativeSql;
import org.stuntgres.core.NativeStatement;
import org.stuntgres.pq.ExecStatus;
import org.stuntgres.pq.PqConnection;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqResult;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * The COPY state of one connection: starts a COPY in either direction, owns the operation
 * in progress and refuses other statement execution while it runs. The caller holds the
 * connection lock for {@link #beginExecute}, {@link #checkNoCopy} and
 * {@link #copyFinished}.
 */
abstract class ConnCopyState extends ConnExtensions {
    private static final String[] NO_RETURNING_COLUMNS = new String[0];
    private static final String COPY_IN_PROGRESS =
            "A COPY operation is in progress on this connection.";
    private static final String NOT_A_COPY =
            "The statement did not start a COPY operation.";
    private static final String COPY_BOTH_UNSUPPORTED =
            "A COPY in both directions is not supported.";

    CopyOp activeCopy;

    ConnCopyState(Properties info, String url) throws SQLException {
        super(info, url);
    }

    /**
     * Starts a COPY in either direction and returns the operation in progress.
     *
     * @param sql the COPY statement
     * @return the active copy operation
     * @throws SQLException with SQLState 55000 when the text does not start a COPY in
     *         either direction or a copy is already in progress, 42809 for a COPY in both
     *         directions, or the server's error
     */
    public CopyOperation startCopy(String sql) throws SQLException {
        lock.lock();
        try {
            checkOpen();
            checkNoCopy();
            List<NativeStatement> statements = parseCopy(sql);
            int token = statements.isEmpty() ? 0 : beginExecute(statements.get(0), false);
            PqConnection pq;
            PqResult result;
            try {
                pq = pq();
                pq.sendQuery(sql);
                result = pq.getResult();
            } catch (PqException e) {
                SQLException primary = failure(e);
                endAndSuppress(token, true, primary);
                throw primary;
            }
            int status = result == null ? -1 : result.status();
            if (status == ExecStatus.COPY_IN) {
                CopyInOp op = new CopyInOp(this, result, token);
                activeCopy = op;
                return op;
            }
            if (status == ExecStatus.COPY_OUT) {
                CopyOutOp op = new CopyOutOp(this, result, token);
                activeCopy = op;
                return op;
            }
            if (status == ExecStatus.COPY_BOTH) {
                PSQLException primary =
                        new PSQLException(COPY_BOTH_UNSUPPORTED, PSQLState.WRONG_OBJECT_TYPE);
                drainClientCopy(pq, primary);
                endAndSuppress(token, false, primary);
                throw primary;
            }
            if (CopyOp.isError(status)) {
                PSQLException primary = Errors.server(result, logServerErrorDetail());
                drainResults(pq, NOT_A_COPY, primary);
                observeServerError(primary);
                endAndSuppress(token, true, primary);
                throw primary;
            }
            PSQLException primary =
                    new PSQLException(NOT_A_COPY, PSQLState.OBJECT_NOT_IN_STATE);
            drainResults(pq, NOT_A_COPY, primary);
            endAndSuppress(token, false, primary);
            throw primary;
        } finally {
            lock.unlock();
        }
    }

    /**
     * Returns a COPY manager for this connection.
     *
     * @return the manager
     * @throws SQLException when the connection is closed ({@code 08003})
     */
    public CopyManager getCopyAPI() throws SQLException {
        lock.lock();
        try {
            checkOpen();
            return new CopyManager(this);
        } finally {
            lock.unlock();
        }
    }

    /** Refuses statement execution while a copy runs; the caller holds the lock. */
    @Override
    int beginExecute(NativeStatement first, boolean atomic) throws SQLException {
        checkNoCopy();
        return super.beginExecute(first, atomic);
    }

    /** Refuses a new operation while an active copy runs; the caller holds the lock. */
    final void checkNoCopy() throws SQLException {
        CopyOp op = activeCopy;
        if (op != null && op.isActive()) {
            throw new PSQLException(COPY_IN_PROGRESS, PSQLState.OBJECT_NOT_IN_STATE);
        }
    }

    /** Ends the operation's execution state; the caller holds the lock. */
    final void copyFinished(CopyOp op, boolean failed) throws SQLException {
        if (activeCopy == op) {
            activeCopy = null;
        }
        op.markInactive();
        endExecute(op.token, failed);
    }

    private List<NativeStatement> parseCopy(String sql) throws SQLException {
        if (sql == null) {
            throw Errors.invalidValue("sql", null);
        }
        if (sql.indexOf('\0') >= 0) {
            throw new PSQLException("The statement text contains a NUL character.",
                    PSQLState.PROTOCOL_VIOLATION);
        }
        return NativeSql.parse(sql, standardConformingStrings(), false, NO_RETURNING_COLUMNS,
                PGProperty.QUOTE_RETURNING_IDENTIFIERS.getBoolean(info));
    }

    private void drainClientCopy(PqConnection pq, Throwable primary) {
        try {
            while (pq.getCopyData() != null) {
                // Discard the rows of a copy to the client.
            }
        } catch (PqException e) {
            Errors.suppress(primary, failure(e));
        }
        drainResults(pq, NOT_A_COPY, primary);
    }

    private void drainResults(PqConnection pq, String abortText, Throwable primary) {
        boolean aborted = false;
        try {
            for (PqResult result; (result = pq.getResult()) != null;) {
                int status = result.status();
                if (status == ExecStatus.COPY_OUT) {
                    while (pq.getCopyData() != null) {
                        // Discard the rows of a copy to the client.
                    }
                } else if ((status == ExecStatus.COPY_IN
                        || status == ExecStatus.COPY_BOTH) && !aborted) {
                    aborted = true;
                    pq.putCopyEnd(abortText);
                }
            }
            clearTransactionFailureIfRecovered();
        } catch (PqException e) {
            Errors.suppress(primary, failure(e));
        }
        try {
            drainNotices(this::addWarning);
        } catch (Throwable failure) {
            Errors.suppress(primary, failure);
        }
    }

    private void endAndSuppress(int token, boolean failed, Throwable primary) {
        try {
            endExecute(token, failed);
        } catch (Throwable failure) {
            Errors.suppress(primary, failure);
        }
    }
}