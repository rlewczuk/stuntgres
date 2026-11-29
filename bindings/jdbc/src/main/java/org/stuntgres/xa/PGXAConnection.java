package org.stuntgres.xa;

import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.util.ArrayList;
import java.util.List;
import javax.transaction.xa.XAException;
import javax.transaction.xa.XAResource;
import javax.transaction.xa.Xid;
import org.stuntgres.core.BaseConnection;
import org.stuntgres.pq.TransactionStatus;
import org.stuntgres.util.PSQLState;

/**
 * The prepared-transaction operations of an XA connection (JDBC-FEATURES 10.2-10.3):
 * {@code prepare}, {@code commit}, {@code rollback} and {@code recover}, on top of the
 * branch state machine of {@link XaBranch}. A branch is started with autocommit off; a
 * successful prepare, one-phase commit or active rollback restores the value read at
 * {@code start}, and the two-phase completion statements run with autocommit switched on
 * around them.
 */
public class PGXAConnection extends XaBranch {
    private static final String RECOVER_SQL =
            "SELECT gid FROM pg_catalog.pg_prepared_xacts"
            + " WHERE database = pg_catalog.current_database()"
            + " AND pg_catalog.pg_has_role(owner, 'MEMBER')";

    /**
     * Creates an XA connection over the given physical connection.
     *
     * @param connection the physical connection this branch drives
     * @throws SQLException when the pooled connection cannot be created
     */
    public PGXAConnection(BaseConnection connection) throws SQLException {
        super(connection);
    }

    /**
     * Prepares the ended branch as a PostgreSQL prepared transaction (JDBC-FEATURES 10.3).
     * On success the branch returns to {@link #IDLE}, retains the xid as prepared and
     * restores the autocommit value read at {@code start}; a server error changes no state
     * and leaves autocommit off.
     *
     * @param xid the branch identifier of the ended branch
     * @return {@code XA_OK}
     * @throws XAException on a refused call, with the code of the state table, or when the
     *         server refuses the statement
     */
    @Override
    public int prepare(Xid xid) throws XAException {
        if (currentXid == null && preparedXid != null) {
            throw fail("prepare: the branch was already prepared.", null,
                    XAException.XAER_PROTO);
        }
        if (currentXid == null) {
            throw fail("prepare: no branch is associated with this connection.", null,
                    XAException.XAER_NOTA);
        }
        if (!currentXid.equals(xid)) {
            throw fail("prepare: the branch was started with another xid.", null,
                    XAException.XAER_RMERR);
        }
        if (state != ENDED) {
            throw fail("prepare: the branch has not ended.", null, XAException.XAER_INVAL);
        }
        try (Statement statement = connection.createStatement()) {
            statement.execute("PREPARE TRANSACTION "
                    + connection.escapeLiteral(RecoveredXid.xidToString(xid)));
        } catch (SQLException e) {
            throw fail("prepare: cannot prepare the branch.", e, commitError(e));
        }
        state = IDLE;
        preparedXid = currentXid;
        currentXid = null;
        try {
            connection.setAutoCommit(localAutoCommit);
        } catch (SQLException e) {
            throw fail("prepare: cannot restore autocommit.", e, completionError(e));
        }
        return XAResource.XA_OK;
    }

    /**
     * Completes the branch, one-phase or two-phase (JDBC-FEATURES 10.3). A one-phase
     * commit commits the ended branch and records it in {@code committedXid}; a two-phase
     * commit completes the prepared transaction and leaves the prepared xid in place. A
     * failed one-phase commit leaves the branch ended and autocommit off so that the
     * transaction manager can roll it back.
     *
     * @param xid the branch identifier
     * @param onePhase whether the branch is committed with one phase
     * @throws XAException on a refused call, with the code of the state table, or when
     *         the server refuses the completion
     */
    @Override
    public void commit(Xid xid, boolean onePhase) throws XAException {
        if (xid == null) {
            throw fail("commit: the xid is null.", null, XAException.XAER_INVAL);
        }
        if (!onePhase) {
            commitTwoPhase(xid);
            return;
        }
        if (xid.equals(preparedXid)) {
            throw fail("commit: a one-phase commit cannot follow a prepare.", null,
                    XAException.XAER_PROTO);
        }
        if (currentXid == null) {
            throw fail("commit: no branch is associated with this connection.", null,
                    XAException.XAER_NOTA);
        }
        if (!xid.equals(currentXid)) {
            throw fail("commit: the branch was started with another xid.", null,
                    XAException.XAER_RMERR);
        }
        if (state != ENDED) {
            throw fail("commit: the branch has not ended.", null, XAException.XAER_PROTO);
        }
        try {
            connection.commit();
        } catch (SQLException e) {
            throw fail("commit: cannot commit the branch.", e, commitError(e));
        }
        state = IDLE;
        currentXid = null;
        committedXid = xid;
        try {
            connection.setAutoCommit(localAutoCommit);
        } catch (SQLException e) {
            throw fail("commit: cannot restore autocommit.", e, completionError(e));
        }
    }

    /**
     * Rolls back the branch: the active branch with {@code Connection.rollback()}, any
     * other xid as a prepared transaction (JDBC-FEATURES 10.3). A prepared xid is refused
     * while a local transaction is in progress on the connection, so that switching
     * autocommit on cannot commit it. A successful rollback changes no prepared or
     * committed xid.
     *
     * @param xid the branch identifier or the prepared xid
     * @throws XAException on a refused call, with the code of the state table or
     *         {@code XAER_RMFAIL} during a local transaction, or when the server refuses
     *         the rollback
     */
    @Override
    public void rollback(Xid xid) throws XAException {
        if (currentXid != null && currentXid.equals(xid)) {
            try {
                connection.rollback();
            } catch (SQLException e) {
                throw fail("rollback: cannot roll back the branch.", e, completionError(e));
            }
            state = IDLE;
            currentXid = null;
            try {
                connection.setAutoCommit(localAutoCommit);
            } catch (SQLException e) {
                throw fail("rollback: cannot restore autocommit.", e, completionError(e));
            }
            return;
        }
        int status;
        try {
            status = connection.transactionStatus();
        } catch (SQLException e) {
            throw fail("rollback: cannot read the transaction status.", e, completionError(e));
        }
        if (status != TransactionStatus.IDLE) {
            throw fail("rollback: a local transaction is in progress on this connection.", null,
                    XAException.XAER_RMFAIL);
        }
        boolean previous;
        try {
            previous = connection.getAutoCommit();
            if (!previous) {
                connection.setAutoCommit(true);
            }
        } catch (SQLException e) {
            throw fail("rollback: cannot switch autocommit on.", e, completionError(e));
        }
        PGXAException failure = null;
        try (Statement statement = connection.createStatement()) {
            statement.execute("ROLLBACK PREPARED "
                    + connection.escapeLiteral(RecoveredXid.xidToString(xid)));
        } catch (SQLException e) {
            failure = fail("rollback: cannot roll back the prepared transaction.", e,
                    completionError(e));
        } finally {
            try {
                connection.setAutoCommit(previous);
            } catch (SQLException e) {
                if (failure == null) {
                    failure = fail("rollback: cannot restore autocommit.", e,
                            completionError(e));
                }
            }
        }
        if (failure != null) {
            throw failure;
        }
    }

    /**
     * Returns the recovered prepared transactions of the current database whose owner the
     * current user is or is a member of (JDBC-FEATURES 10.3). Only the flags
     * {@code TMNOFLAGS}, {@code TMSTARTRSCAN}, {@code TMENDRSCAN} and their union are
     * accepted; without {@code TMSTARTRSCAN} the result is empty and no query runs.
     *
     * @param flag the recovery scan flags
     * @return the decoded prepared xids, in no particular order
     * @throws XAException {@code XAER_INVAL} for other flags, {@code XAER_RMERR} when the
     *         query fails
     */
    @Override
    public Xid[] recover(int flag) throws XAException {
        if (flag != TMNOFLAGS && flag != TMSTARTRSCAN && flag != TMENDRSCAN
                && flag != (TMSTARTRSCAN | TMENDRSCAN)) {
            throw fail("recover: invalid flags.", null, XAException.XAER_INVAL);
        }
        if ((flag & TMSTARTRSCAN) == 0) {
            return new Xid[0];
        }
        List<Xid> xids = new ArrayList<>();
        try (Statement statement = connection.createStatement();
                ResultSet result = statement.executeQuery(RECOVER_SQL)) {
            while (result.next()) {
                Xid xid = RecoveredXid.stringToXid(result.getString(1));
                if (xid != null) {
                    xids.add(xid);
                }
            }
        } catch (SQLException e) {
            throw fail("recover: cannot read the prepared transactions.", e,
                    XAException.XAER_RMERR);
        }
        return xids.toArray(new Xid[0]);
    }

    private void commitTwoPhase(Xid xid) throws XAException {
        if (state != IDLE) {
            throw fail("commit: the XA state or the connection transaction is not idle.",
                    null, XAException.XAER_RMERR);
        }
        int status;
        try {
            status = connection.transactionStatus();
        } catch (SQLException e) {
            throw fail("commit: cannot read the transaction status.", e, completionError(e));
        }
        if (status != TransactionStatus.IDLE) {
            throw fail("commit: the XA state or the connection transaction is not idle.",
                    null, XAException.XAER_RMERR);
        }
        boolean previous;
        try {
            previous = connection.getAutoCommit();
            if (!previous) {
                connection.setAutoCommit(true);
            }
        } catch (SQLException e) {
            throw fail("commit: cannot switch autocommit on.", e, completionError(e));
        }
        PGXAException failure = null;
        try {
            try (Statement statement = connection.createStatement()) {
                statement.execute("COMMIT PREPARED "
                        + connection.escapeLiteral(RecoveredXid.xidToString(xid)));
            }
            committedXid = xid;
        } catch (SQLException e) {
            failure = fail("commit: cannot commit the prepared transaction.", e,
                    completionError(e));
        } finally {
            try {
                connection.setAutoCommit(previous);
            } catch (SQLException e) {
                if (failure == null) {
                    failure = fail("commit: cannot restore autocommit.", e,
                            completionError(e));
                }
            }
        }
        if (failure != null) {
            throw failure;
        }
    }

    private static int commitError(SQLException e) {
        String state = e.getSQLState();
        if (state != null && state.startsWith("23")) {
            return XAException.XA_RBINTEGRITY;
        }
        return XAException.XAER_RMFAIL;
    }

    private static int completionError(SQLException e) {
        String state = e.getSQLState();
        if (PSQLState.UNDEFINED_OBJECT.getState().equals(state)) {
            return XAException.XAER_NOTA;
        }
        if (PSQLState.isConnectionError(state)) {
            return XAException.XAER_RMFAIL;
        }
        return XAException.XAER_RMERR;
    }
}